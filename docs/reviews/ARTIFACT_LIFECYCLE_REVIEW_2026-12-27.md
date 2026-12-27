# Artifact Lifecycle Re-review — 2026-12-27

## Review baseline

- Code branch: `integration/runtime-artifact-v1-stack`
- Initial source-review baseline: `d9b43902006bc0b553cc4766ba3d3ce27aca1270`
- Follow-up code HEAD: `0d8e79c14b6aa3ea29bc2779a4d2209b1502b67b`
- Follow-up Standard CI: run `52084627319`, SUCCESS.
- Follow-up Executor Host Runtime: run `52084627286`, SUCCESS.
- Documentation branch: `docs/loom-master-plan`, HEAD `99d1908c871a514d0edb5347a1b0aca6f171e50c`; full PR CI `52084546768` and Documentation CI `52084546827`, both SUCCESS at that exact docs HEAD.

This is a source-and-test re-review supplementing the historical 2026-12-15 review. The follow-up test commit is test-only. It does not claim that the remaining filesystem fault-injection gate is closed.

## Scope inspected

- Capture, rooted workspace reads, path normalization, provenance ownership, blob/ref lifecycle.
- Artifact read integrity and workspace scoping.
- V4 export snapshot behavior, writer errors, cancellation, and metadata validation.
- V4 import spool, preflight/replay, transaction rollback, same-destination concurrency, and archive cleanup.
- Workspace purge transaction, dependent-row deletion, publication blockers, and rollback.
- Associated SQLite regression tests.

## Confirmed implementation and test evidence

1. **Capture and blob/ref integrity**
   - Workspace capture opens through `os.OpenRoot`, opens the relative source through the root, requires a regular file, and compares the opened root identity with the Job's stored workspace/execution root.
   - The opened file handle is passed into the bounded read path; the code does not check a path and reopen it by name.
   - Capture reads at most `MaxBytes+1`, checks cancellation before persistence, verifies an existing content-addressed blob byte-for-byte, and inserts the Ref in the same SQLite transaction.
   - Source tests cover normal rooted capture, symlink escape, non-regular files, symlink roots, different Job roots, provenance rejection, and size bounds.

2. **Concurrent blob lifecycle**
   - `TestArtifactCaptureAndGCConcurrentConnectionsPreserveBlobClosure` runs concurrent capture/delete operations through two Store instances against one database and checks that no dangling Ref or orphan Blob remains.
   - This test checks the final integrity invariant; it does not assert that every contending operation succeeds without transient SQLite lock errors.
   - Ref deletion and last-reference Blob collection use an immediate connection transaction.

3. **Read and export**
   - Artifact reads check stored size before loading the payload, enforce a caller-supplied positive limit, and verify SHA-256.
   - Export uses one read snapshot; `TestExportArtifactArchiveUsesOneReadSnapshot` verifies a concurrent writer can commit while the archive remains snapshot-consistent.
   - Export tests cover writer failure, cancellation between records, malformed stored metadata, and opaque pruned-event provenance.

4. **V4 import**
   - Import copies the caller stream into a bounded private temporary spool, syncs and rewinds it, then uses the same spool for preflight and transactional replay.
   - The import transaction verifies record counts and projections, removes the private spool before commit, and rolls back on failure.
   - Tests cover concurrent imports to one destination (exactly one winner), invalid archive rejection before mutation, global identity collision, and injected Ref-insert failure with full rollback.
   - Spool tests cover private permissions, rewind, size bounds, pre-cancelled context, and partial-file cleanup when the caller-owned source reader fails after yielding bytes. The latter is covered by `TestSpoolArtifactV4ArchiveRemovesPartialFileOnSourceReadFailure`, added in `0d8e79c` and passing in both follow-up CI runs above.

5. **Workspace purge**
   - Purge takes a fresh Job-ID snapshot under an immediate writer transaction; preview counts are not deletion authority.
   - Artifact Refs/Blobs are deleted before dependent owner rows. Pending Child Artifact publication and immutable verification reconciliation block purge.
   - Tests cover workspace isolation, idempotency, Artifact-only workspaces, late injected delete failure with full rollback, and Child Artifact acceptance-ledger cleanup.

## Findings

No confirmed production correctness or security defect was found in this source-and-test pass at the stated code HEAD.

## Remaining verification gap

The broader Artifact lifecycle fault-injection gate is **not closed**. Existing tests provide meaningful SQLite concurrency, snapshot, rollback, cancellation, writer-error, and caller-source-read-error cleanup coverage, but do not constitute deterministic operating-system filesystem fault injection.

Still unverified:
- Failure during rooted source-file reads after a successful open, and cleanup/close errors on the read path.
- Temporary spool filesystem failures at create/write/sync/seek/close/remove boundaries. The added source-reader failure test does not simulate a failed write to the temporary file or a failed removal.
- A deterministic test of the documented behavior when capture, import, or purge contend across separate processes (as distinct from multiple Store connection pools in one process).
- Whether the product-level workspace lifecycle contract intends a purge to prevent new unowned Artifact writes into the same workspace ID after purge; the current Store API has no workspace tombstone, so this needs an explicit contract decision before treating it as a defect.

Do not add a generic filesystem abstraction solely to make tests injectable. First choose the smallest deterministic test seam or supported host environment that can exercise the real filesystem operations. Preserve the current fail-closed ownership and transaction semantics.

## Decision

- Keep the Artifact lifecycle implementation in the current integrated baseline.
- Do not claim the full fault-injection review complete.
- No production code change is justified by the findings in this pass.
- Next bounded review: define the purge-versus-new-capture lifecycle contract, then add targeted filesystem failure tests for the operations whose cleanup guarantees matter.
