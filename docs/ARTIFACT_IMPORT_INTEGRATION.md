# Artifact V4 import integration contract

> Status: design review only. This document defines how a future V4 importer should reuse the existing V2/V3 history-import safety model. It does not add a V4 parser, schema, Store API, or CLI.

## 1. Existing importer boundary

The current Memory Import implementation on `feature/memory-import-apply` has a useful, concrete safety shape:

1. Copy caller input into a private temporary spool, with a total-byte ceiling; sync it and rewind it.
2. Run a read-only streaming preflight over that spool. The validator retains bounded identity sets, but not raw event payloads.
3. Only after preflight succeeds, open one SQLite write transaction.
4. Replay the exact private spool inside the transaction. Revalidate the archive while applying rows.
5. Compare the second pass content digest, header, and summary with preflight; verify stored row/projection counts; check cancellation immediately before commit.
6. Commit once. Any parse, checksum, SQL, projection, constraint, or verification error rolls the transaction back.

The current implementation also has explicit limits: 512 MiB total JSONL spool, 8 MiB per line, 1,000,000 records, 1 KiB per retained identity field, and 64 MiB aggregate retained identity bytes. V4 must not silently inherit these values as appropriate artifact limits: the format and resource policy need separate, explicit limits.

The current validator is JSONL-specific (`walkMemoryExport`) and its callback receives fully decoded job/step/event records. The current Store apply is also record-type-specific. V4 therefore needs a format dispatcher and a V4-specific streaming walker; it should reuse the two-pass transaction model, not force binary frames through the JSONL decoder.

## 2. Recommended V4 import flow

### Spool phase

- Accept an `io.Reader`, copy it once into a private temporary file with restrictive permissions, and enforce the configured maximum total archive bytes while copying.
- Do not trust caller-provided seekability or reread the original source.
- Sync/close/rewind errors are fatal. Always remove the spool on success, failure, and cancellation.
- The outer archive byte ceiling and V4 aggregate payload ceiling are separate checks. The former includes framing, metadata, and trailer bytes; the latter counts decoded blob payload bytes only.

### Preflight phase (no destination DB writes)

- Dispatch from the exact V4 magic or a V2/V3 JSONL header. Once V4 magic matches, malformed/truncated V4 must remain a V4 error; never fall back to JSONL. Otherwise accept only supported V2/V3 headers.
- Stream each V4 frame. Bound metadata before allocation; validate strict UTF-8, JSON structure, duplicate/fold-equivalent keys, record grammar, and canonical metadata rules.
- Stream payload bytes through a fixed-size buffer while computing both per-blob SHA-256 and archive SHA-256. Do not retain payload bytes or Base64 copies in memory.
- Verify framed length, metadata-declared length, actual copied length, and per-blob digest agree. Reject truncation, overflow, zero-progress readers, unsupported record types, duplicate identities, and trailing bytes.
- Retain only the bounded metadata needed for closure checks: unique blob identities/digests, reference IDs, reference-to-blob edges, and provenance identities. Apply explicit per-field and aggregate identity budgets as the current importer does.
- Validate that every ref resolves to exactly one blob in the same source workspace; reject orphan refs, duplicate refs/blobs, conflicting blob metadata, and unreferenced blobs if the V4 contract chooses to prohibit them.
- Validate job/step/event provenance against records in the same archive using the existing ownership rules. Event IDs may remain provenance-only when retention has removed the corresponding event, as already specified by the Artifact Capture design.
- Verify the final archive trailer and physical EOF before any destination write transaction is opened.

The V4 preflight must not create destination artifact rows, temporary final blob paths, or other externally visible state. The archive spool itself is private temporary input, not destination state.

### Apply phase (one SQLite transaction)

- Rewind and replay the same private spool; never reopen the caller's original source.
- Re-run parsing, bounds, per-blob hashes, archive digest, record counts, and reference closure while applying. Do not assume that a successful first pass makes the second pass infallible.
- Remap all workspace ownership to the explicitly selected destination. Never trust source workspace IDs or paths as destination identity.
- Insert imported jobs with `execution_mode='archive'`, preserving historical job/step statuses exactly as the current importer does.
- Insert blobs and refs in the same transaction. A ref must never become visible without its blob, and no imported blob/ref may leak if a later frame or trailer check fails.
- Compare second-pass header, archive digest, record counts, blob/ref summaries, and provenance summary against preflight before commit.
- Verify stored job/step/event/projection/blob/ref counts and key invariants before commit; check context cancellation immediately before commit.
- Any parse, checksum, hash, ownership, constraint, projection, count, or cancellation failure rolls back the entire transaction.

The current history importer writes rows while the second pass is still validating later records, but only inside a transaction; a bad final checksum therefore causes rollback. V4 may use the same pattern. It must never publish rows or blobs outside that transaction before the complete second pass succeeds.

## 3. Payload memory and SQLite binding

A fixed-size archive reader buffer does not by itself bound all import memory. The implementation must account for:

- the private archive spool on disk;
- bounded preflight identity maps and metadata;
- one current metadata record;
- at most one current blob payload materialized for SQLite binding, if the selected SQLite driver requires `[]byte`;
- SQLite/driver copies and transaction/WAL overhead.

Do not accumulate every blob payload in a slice or map. Do not Base64-decode a whole archive record into a second full-size string/byte slice.

The current Store uses `database/sql` and inserts ordinary values. Before implementation, verify the selected SQLite driver’s BLOB binding behavior. If it requires a complete `[]byte`, the per-blob limit must bound that allocation and be selected from end-to-end measurements. The aggregate payload limit and archive limit must also be explicit. Do not claim that streaming the archive means constant-memory SQLite insertion.

If large artifacts make a single-blob allocation unacceptable, that is a storage/API decision gate: evaluate an incremental BLOB write mechanism or filesystem CAS with crash/orphan recovery and export-vs-GC coordination. Do not add a filesystem sidecar merely to avoid measuring the current SQLite path.

## 4. Export snapshot and lifecycle interaction

- V4 export must read jobs, steps, raw events, artifact refs, and blob bytes under one SQLite read snapshot. A ref and its blob must not be observed from different database states.
- Emit each unique workspace-scoped blob once, then the references that point to it, in a deterministic order. Verify stored byte length and SHA-256 while exporting.
- The archive digest covers the exact V4 magic, all frame prefixes, metadata bytes, payload-length fields, and payload bytes; only the fixed trailer is excluded.
- Capture, ref deletion, last-reference blob GC, and export must use database transactions with workspace-scoped predicates. SQLite BLOB keeps these operations within the same transactional/snapshot domain.
- Event retention must not cascade into artifact refs or blobs. Job/step deletion with references remains RESTRICT by default. Workspace erasure is a separate explicit operation.

## 5. Required tests before production implementation

1. V2 and V3 import/export compatibility remains unchanged; exact V4 magic dispatches only to V4.
2. Malformed or truncated V4 never falls back to JSONL; unknown legacy versions fail closed.
3. Large payloads are streamed during preflight without retaining complete payloads; enforce per-blob, aggregate-payload, metadata, record-count, and total-archive bounds independently.
4. Hash mismatch, length mismatch, duplicate blob/ref identity, missing blob, dangling ref, invalid ownership, malformed metadata, trailer mismatch, truncation, and trailing bytes all fail.
5. A failure in a late frame or final trailer leaves no jobs, steps, events, projections, blobs, or refs committed.
6. Cancellation during spool, preflight, replay, and immediately before commit leaves no partial destination state. Document that a blocked underlying Reader.Read cannot be interrupted by context alone.
7. Two concurrent imports targeting the same destination yield at most one complete success.
8. Export snapshot racing with capture or last-ref GC yields a self-consistent archive; no exported ref may lack its blob.
9. Capture racing with last-reference GC cannot leave a dangling ref or delete a newly referenced blob.
10. Re-import into a non-empty destination and global identity collisions are rejected under the existing history-import rules.

## 6. Decision gates

Do not start production Artifact schema/API work until:

- the V4 record grammar and canonical metadata are specified;
- independent V4 byte/count limits are selected from representative end-to-end fixtures;
- SQLite BLOB binding/allocation behavior is measured with the actual driver;
- export snapshot, two-pass preflight/apply, rollback, cancellation, and lifecycle race tests are designed;
- the V2/V3 importer can be extended without changing its wire semantics or weakening its existing tests.

This is an integration contract and review checklist, not an implementation claim. PR #9 remains design-only.

## 7. Current test-fixture boundaries (important)

There are currently two intentionally separate test-only readers; neither is a production V4 importer:

- `readArtifactArchive` in `artifact_blob_bench_test.go` handles the small blob-frame probe shape (`type/id/sha256/size`). It streams payload bytes to an `io.Writer`, verifies each payload hash and the archive trailer/physical EOF, and retains only the per-frame headers. It does **not** understand the full header/job/step/session-event/blob/ref record grammar or provenance/closure rules.
- `readFullArtifactArchive` in `artifact_blob_full_archive_test.go` handles the full record-envelope fixture and validates record ordering, field sets, identities, provenance, blob hashes, and ref closure. It currently reads the entire archive into memory and retains decoded payloads and record objects. Its 64 MiB total-input bound is a test safety guard, not a production limit. It is **not** suitable for measuring streaming preflight, bounded-memory apply, or production importer RSS.

The two fixture formats must not be conflated. The next useful experiment is a separate test-only full-record streaming walker that reads the same full-record envelope from a seekable private spool, hashes payloads in fixed-size chunks, retains only bounded metadata/identity state, and invokes a callback with one payload at a time during apply. That experiment should be small and should measure the complete spool/preflight/replay/SQLite-transaction path, including late-trailer rollback and cancellation cleanup. It must not introduce production schema/API or claim to implement V4.

The proposed test-only full-record streaming walker and spool/preflight/replay probe have now been added in `artifact_blob_full_archive_stream_test.go`; see Section 8 of [RAW_ARTIFACT_CAPTURE_BENCHMARKS.md](RAW_ARTIFACT_CAPTURE_BENCHMARKS.md) for its verified synthetic baseline. This closes the experiment proposed above, but does not close the production decision gates.

The probe deliberately remains narrower than the production contract: its limits are fixture guards, its identity maps are not governed by a separately budgeted identity-byte policy, it does not enforce an independent aggregate-payload ceiling, and its SQLite table is a test-only sink rather than Loom's Artifact schema/projections. The benchmark also uses a prebuilt in-memory fixture copied to a local temporary spool; it does not measure a caller-controlled slow/non-seekable Reader, disk-full behavior, OS-level interruption, concurrent imports, destination ownership remapping, or export/capture/GC races. Its transaction tests establish rollback behavior for late checksum failure and replay cancellation, not the complete production transaction lifecycle.

Recent SQLite driver and aggregate-process measurements are recorded in [RAW_ARTIFACT_CAPTURE_BENCHMARKS.md](RAW_ARTIFACT_CAPTURE_BENCHMARKS.md). The latest aggregate process RSS figures belong to separate benchmark processes containing both the 64 MiB and 256 MiB fixtures; they are not per-fixture RSS or end-to-end importer measurements. Those synthetic measurements do not freeze any V4 resource ceiling.
