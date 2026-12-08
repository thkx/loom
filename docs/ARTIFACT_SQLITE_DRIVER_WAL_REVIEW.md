# SQLite BLOB binding and WAL snapshot review

> Status: design review only. This note inspects the exact SQLite driver pinned by Loom and records consequences for a future Artifact implementation. It does not change the driver, schema, or storage implementation.

## 1. Pinned driver and BLOB binding

Loom's current `go.mod` pins `modernc.org/sqlite v1.33.1`.

In that driver version, `database/sql` values of type `[]byte` are handled by the driver's `bindBlob` path. The driver allocates a native/libc buffer of `len(value)`, copies the complete Go slice into that buffer, and binds the native buffer to SQLite. The allocation is retained until statement execution completes and is then freed.

Consequences:

- A normal `ExecContext(..., payload []byte)` requires the complete payload in Go memory.
- Binding adds another full-size native allocation and copy for the duration of statement execution.
- The SQLite pager/WAL and filesystem may add further memory and I/O costs; these are not quantified by this source inspection.
- A streaming archive parser therefore does not make the SQL insertion path constant-memory. At minimum, a one-payload-at-a-time implementation must budget the Go payload plus the driver's native copy, in addition to SQLite page-cache/WAL overhead.

The driver source for the pinned tag is the authoritative implementation reference: `modernc.org/sqlite v1.33.1`, `sqlite.go`, `bindBlob` and the `[]byte` case in parameter binding.

## 2. Incremental BLOB I/O is not a drop-in database/sql feature here

SQLite itself provides `sqlite3_blob_open/read/write/close`, and the generated `modernc.org/sqlite/lib` package contains the low-level entry points.

However, the public high-level driver API in v1.33.1 does not expose a supported `io.Reader`/writer BLOB handle. Its connection hook receives the `ExecQuerierContext` interface, not the underlying SQLite database pointer and libc TLS. `database/sql.Conn.Raw` exposes the driver's connection value, but its concrete implementation and native connection state are private.

Therefore, calling the low-level `sqlite3_blob_*` functions from ordinary Loom Store code is not currently a clean, supported extension point. Making it work would require a deliberate driver-level bridge/fork or another maintained API layer; unsafe reflection/pointer extraction is not acceptable.

This is an important decision boundary: do not assume that `zeroblob + sqlite3_blob_write` can be implemented safely using only the current `database/sql` surface.

## 3. Storage decision implications

The existing microbenchmarks show a size-dependent trade-off: SQLite NORMAL is attractive for small payloads, while filesystem CAS has better durable write and verified-read latency in the tested 256 KiB–1 MiB range. Those hosted-runner measurements are not production guarantees.

The driver inspection strengthens the case for an explicit per-blob size limit if SQLite BLOB is selected:

- Keep one payload in memory at a time.
- Budget for at least one Go copy and one driver-native copy during binding.
- Benchmark peak RSS and Go heap separately; Go heap alone misses the driver's native allocation.
- Include WAL growth, checkpoint behavior, and concurrent export in the end-to-end test.

Do not add a custom driver bridge solely to remove this copy until representative artifact sizes demonstrate that the bounded allocation is unacceptable. Conversely, do not select SQLite BLOB for arbitrarily large artifacts based only on the convenience of transactional lifecycle management.

## 4. WAL snapshot lifetime

The V4 exporter needs one read transaction so that jobs, steps, events, artifact refs, and blob bytes all come from one database snapshot.

In WAL mode, readers remember a fixed end mark and writers may continue appending commits. A checkpoint can run alongside readers, but it cannot advance past pages needed by an active reader. A long-running export transaction can therefore delay checkpoint completion and WAL reset/reuse; sustained overlapping readers can cause checkpoint starvation and WAL growth.

Implications for export:

- Keep the snapshot transaction only for the duration needed to stream the archive.
- Do not load all blobs into memory before writing the archive.
- Do not hold the snapshot while waiting for unrelated user interaction or remote network operations.
- Record export duration and WAL size/checkpoint progress in stress tests.
- Test a slow archive destination while capture/GC writes continue, and verify both snapshot consistency and bounded operational impact.

SQLite's WAL documentation describes the fixed reader end mark, concurrent writer behavior, and checkpoint limitation for long-running readers.

## 5. Required benchmark additions before a storage decision

1. For 16 KiB, 256 KiB, 1 MiB, and a representative upper-bound payload, compare SQL `[]byte` insertion with equivalent filesystem CAS writes.
2. Record wall time, Go `allocs/op` and `B/op`, sampled Go heap, process RSS, database/WAL size, and post-checkpoint size. Report Go heap and RSS separately.
3. Measure a multi-blob import one blob at a time; verify peak memory does not scale with aggregate payload size.
4. Run export under a deliberately slow destination while concurrent capture/GC commits occur; measure WAL growth and checkpoint recovery after the read transaction closes.
5. Keep driver-level incremental BLOB I/O as a separate prototype only if the measured bounded SQLite path fails the target memory or latency budget.

## 6. Current conclusion

SQLite BLOB remains a reasonable first-version candidate only with explicit per-blob and aggregate limits and measured peak RSS. The current driver copies each BLOB into native memory during binding, and its v1.33.1 public API does not provide a direct incremental BLOB writer. Filesystem CAS remains a credible alternative for larger payloads, but must retain the already documented workspace isolation, crash/orphan recovery, export-vs-GC lifetime, and transactional publication rules.

No production storage choice is made by this review.
