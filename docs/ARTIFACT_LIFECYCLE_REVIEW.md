# Artifact lifecycle and SQLite integration review

> Status: source review and design gates only. No artifact schema or lifecycle code is implemented by this document.

## 1. What the current code establishes

Reviewed against the Memory Import branch `feature/memory-import-apply`:

- `jobs.id` is the primary key. `steps` has primary key `(job, id)`, but the current schema does not declare a foreign key from steps to jobs.
- `session_events` is append-only through the Store API and is associated with jobs by the session ID convention: exact job ID or `jobID + ":" + child-session-suffix`. The current schema does not declare an ownership foreign key to jobs.
- `PruneSessionEventsBefore` deletes eligible raw events in a transaction. The existing delete trigger removes the corresponding redacted projection/FTS row. It does not delete jobs, steps, or other memory data.
- The original Memory Import branch review found that its SQLite DSN lacked `foreign_keys(ON)`. This was subsequently corrected on the Memory Import branch by commits `df41819` and `d146a36`; the latter adds a four-connection enforcement test. The PR #9 branch also carries the same DSN correction and multi-connection test. Both branch-level CI runs passed, but neither change is merged into `main` yet.
- SQLite foreign-key enforcement remains connection-local. Any future branch integration or DSN refactor must preserve the pragma on every pooled connection and retain the multi-connection test.

These details mean that proposed artifact provenance constraints are not currently guaranteed by the existing schema. They must be introduced explicitly in the eventual integrated implementation.

## 2. Required schema constraints

For the proposed `artifact_refs` model:

- Add a unique parent key/index on `jobs(workspace_id, id)` and a composite foreign key from `artifact_refs(workspace_id, job_id)`. Keep the nullable job provenance case valid.
- A non-null step reference requires a non-null job reference. Add a CHECK for the all-null/all-present pair and a composite foreign key to `steps(job, id)`.
- A simple event_id foreign key is not sufficient: event ownership is derived from `session_events.session_id` and its job-prefix convention. Validate event ownership in the capture transaction when the event exists. Retention may already have removed the event; in that case preserve event_id as historical provenance without recreating the event or requiring a live FK.
- Do not cascade event retention into artifact refs/blobs. Do not silently cascade job/step deletion either; use RESTRICT while refs exist. Workspace erasure must explicitly delete refs and blobs within the workspace.
- Enable `PRAGMA foreign_keys=ON` for every SQLite connection through the DSN, and retain the multi-connection enforcement test after branch integration. A foreign-key declaration without enforcement is not a safety property.

## 3. Transaction and concurrency rules

### Capture

1. Begin a write transaction.
2. Validate workspace, job, step, and event provenance inside that transaction.
3. Insert the immutable blob if absent, verifying an existing row's declared size and content hash rather than trusting only the hash key.
4. Insert the provenance reference.
5. Commit once.

The source file/path guard is outside SQLite and has its own TOCTOU boundary; the capture API must consume the already-opened/guarded file handle or otherwise narrow the check/read race. SQLite transactionality cannot make filesystem path validation atomic.

### Last-reference collection

- Delete refs using both workspace_id and ref ID.
- In the same transaction, delete a blob only when no refs remain for the same workspace/hash.
- Never perform a global hash-only delete.
- Capture racing with GC must result in either a complete capture or a complete deletion, never a committed dangling reference. If SQLite rejects a deferred read-to-write upgrade due to a concurrent writer, fail safely and let the caller retry the whole operation; do not continue with stale assumptions.

### Event retention

The current retention transaction deletes raw events and relies on the event-delete trigger for projection/FTS cleanup. Artifact refs are intentionally outside that cascade. Capture validates event ownership inside its write transaction when the event row still exists. If retention commits first and the event is absent, capture preserves the supplied event ID as historical provenance, matching the V4 import contract; it does not recreate the event or require a live foreign key. If capture commits first, later retention leaves the new ref intact. The absent-event case is intentionally an opaque historical claim, not a currently verifiable ownership link.

### Export snapshot

The existing exporter starts one read-only transaction and performs jobs, steps, and event queries through that transaction. V4 must query artifact refs and blob bytes through that same transaction handle—not through `s.DB`—so a concurrent capture or GC cannot produce a mixed snapshot. Close each result set before issuing the next query, preserving the current exporter pattern. Emit each workspace-scoped blob once and its refs deterministically.

## 4. Required concurrency and rollback tests

- Two identical captures produce one immutable blob and two independent refs.
- Two concurrent captures of the same new blob cannot create duplicate blobs or lose refs.
- Capture racing with deletion of the last ref/GC never leaves a dangling ref or deletes a blob that has a committed ref.
- Two concurrent GC attempts are idempotent and workspace-scoped.
- Capture with a job/step/event from another workspace or another job is rejected.
- Event retention racing with capture follows a deterministic outcome; retained refs survive later event pruning.
- Export snapshot racing with capture or GC contains either the complete pre-change or complete post-change state, never a ref without its blob.
- Trigger/constraint failures roll back both blob and ref writes.
- Job/step deletion is rejected while refs exist; workspace erasure removes only that workspace's refs/blobs.
- Foreign-key enforcement is verified on multiple simultaneously held pooled connections.

## 5. Current test-only concurrency probes

PR #9 now has probe-table tests for the principal SQLite orderings described above:

- Concurrent identical captures and workspace-scoped blob identity.
- Concurrent last-reference GC retries and Capture-vs-GC of the same blob.
- Export snapshots racing with both Capture and GC.
- Event retention before/after Capture, preserving the explicit pruned-event provenance rule.
- A forced ref-publication failure after blob insertion, proving transaction rollback.
- Slow export destination pressure, WAL growth, blocked checkpoint progress, and checkpoint recovery.

The tests use isolated probe tables and real SQLite Store connections. They validate the underlying transaction/snapshot behaviors, not a production Artifact schema or runtime implementation. The latter remains a separate implementation gate.

## 6. Implementation ordering

1. Preserve the now-present foreign-key DSN correction on both the Memory Import and Artifact design branches; confirm it survives their eventual integration.
2. Add parent unique indexes and composite constraints only after checking existing databases for rows that would violate them; migrations must fail clearly rather than silently orphan or delete data.
3. Implement capture and last-ref GC in transaction-scoped Store methods.
4. Implement V4 export queries using the same read transaction as history rows.
5. Implement V4 two-pass import only after the separate V4 integration contract is satisfied.
6. Run race, rollback, migration, and snapshot-vs-GC tests before considering any runtime API.

PR #9 remains design-only. The review does not claim these schema constraints or runtime behaviors already exist.


## 7. Concrete filesystem TOCTOU finding in the existing pack tools

A source-level check confirms that the path-guard limitation is present in current call sites, not merely a hypothetical concern:

- `pathguard.Resolve` performs lexical containment checks, resolves the workspace root and nearest existing ancestor with `EvalSymlinks`, then returns a pathname. Its own comment warns that path components can be replaced between validation and I/O.
- `plugins/pack/code` then calls `os.ReadFile(full)`, and for writes calls `os.MkdirAll(filepath.Dir(full), ...)` followed by `os.WriteFile(full, ...)`.
- `plugins/pack/files` similarly calls `os.ReadDir(full)` and `os.Stat(full)` after Resolve.

Therefore the existing guard blocks ordinary lexical and symlink escapes, but it does not make the subsequent filesystem operation atomic with validation. A process able to mutate workspace path components concurrently may redirect the operation after the check. The current code and tests explicitly scope this out; do not describe the path guard as race-safe.

For Artifact Capture, the implementation should not accept a pathname that it resolves and opens later. Open the workspace root once and perform the final open relative to that root (Go's `os.Root` APIs are available at the repository's Go 1.27 baseline), then pass the already-open file handle into the capture reader. This narrows the path-swap escape window and makes the opened file descriptor—not a re-resolved pathname—the object being read. Keep the workspace-relative source path separately as provenance metadata.

This does **not** make a concurrently modified regular file an atomic content snapshot: another writer can still change bytes while the open descriptor is being read. The first implementation must either require that the selected output is no longer being written / the workspace has no untrusted concurrent writer, or add a separately justified snapshot/stability mechanism. A before/after stat check is useful diagnostics but should not be presented as a proof against a hostile writer. Capture must hash the exact bytes it stores and publish blob plus ref only after the read and validation succeed.

This finding does not justify changing every existing pack tool in the Artifact design PR. It is an explicit implementation gate for the future capture API; any broader pathguard hardening should be a separately scoped change with cross-platform tests.
