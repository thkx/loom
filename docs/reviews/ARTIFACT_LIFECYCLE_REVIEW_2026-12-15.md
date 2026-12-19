# Artifact Lifecycle Review — 2026-12-15

## Scope

Reviewed the Artifact V1/V4 implementation on `integration/runtime-artifact-v1-stack` at candidate head `5d8539cb647975171f171912aefc5a3008e2a375`.

Source files:
- `plugins/store/sqlite/artifact.go`
- `plugins/store/sqlite/artifact_read.go`
- `plugins/store/sqlite/artifact_search.go`
- `plugins/store/sqlite/artifact_export_v4.go`
- `plugins/store/sqlite/artifact_import_v4.go`
- `plugins/store/sqlite/artifact_import_v4_preflight.go`
- `plugins/store/sqlite/artifact_import_v4_reader.go`
- `plugins/store/sqlite/artifact_import_v4_spool.go`
- `plugins/store/sqlite/artifact_import_helpers.go`
- `plugins/store/sqlite/workspace_purge_preview.go`
- `plugins/store/sqlite/workspace_purge_apply.go`

Related tests reviewed:
- Artifact capture, provenance, rooted file access, symlink escape, root identity, ref/blob GC, concurrency and owner-delete guards.
- Artifact read/search workspace isolation, size/integrity checks, bounded result behavior and documented ASCII-only case folding.
- V4 framing, strict metadata decoding, payload budgets, archive checksum/EOF, blob digest, preflight closure, same-spool import/replay, global identity collision, transaction rollback, trace/span preservation, redacted search projection and opaque pruned-event provenance.
- Workspace purge ownership, isolation, idempotency and rollback.

## Findings

No confirmed correctness or security defect was identified in the reviewed Artifact lifecycle paths.

Verified contracts from source and regression coverage:
1. **Capture and ownership**
   - Workspace-root capture uses an opened `os.Root` and passes the already-open file handle into the bounded read path; it does not check a path and then reopen it.
   - Symlink escape and mismatched Job workspace root are rejected.
   - Job, Step and extant Event ownership are checked inside the capture transaction. Pruned Event IDs are intentionally retained as opaque historical provenance.
   - Blob insertion, digest/size verification and Ref insertion are atomic. Blob deduplication is scoped by workspace; Ref IDs are unique within a workspace.
2. **Blob lifecycle**
   - Deleting one Ref collects its Blob only after the final same-workspace Ref is gone.
   - Workspace artifact deletion removes Refs before Blobs in one transaction.
   - Owner deletion is guarded while Artifact provenance exists; purge explicitly removes Artifact rows before owner rows.
   - Concurrent capture/GC regression coverage checks both orphan-Blob and dangling-Ref closure.
3. **Read and search**
   - Read is workspace-scoped, requires an explicit positive byte limit, checks stored size before loading the payload, and verifies SHA-256 after reading.
   - Search returns metadata only, is workspace-scoped, and caps result count. Its ASCII-only case-insensitive behavior is explicit and tested; it does not claim Unicode case folding or payload search.
4. **V4 export**
   - Export reads from one SQLite read snapshot, emits deterministic record ordering, checks orphan/dangling Blob closure, validates source paths and provenance joins, and verifies Blob size/digest.
   - Event payload bytes and optional trace/span IDs are retained. Pruned Event provenance remains exportable as an opaque ID.
   - Writer errors and cancellation are propagated.
5. **V4 import**
   - Input is copied to a private 0600 temporary spool under an archive-size bound. Preflight and transactional replay operate on that same spool, with archive hash and record-summary comparison.
   - Framing, strict JSON shape/unknown fields/duplicate keys, physical EOF, checksum, per-record and aggregate payload budgets, Blob digest, duplicate identities, dependency closure and Ref-to-Blob/Job/Step/Event ownership are checked before commit.
   - Imported Jobs are forced to `archive`; raw event payloads are preserved while redacted search projections are rebuilt.
   - Destination emptiness, global Job-ID/orphan collisions, transactional count verification, cancellation and rollback are covered.
6. **Workspace purge**
   - Apply takes a fresh Job ownership snapshot under the SQLite writer reservation; preview counts are not deletion authority.
   - It deletes Artifact Refs/Blobs before dependent owner rows, and the transaction rolls back all deletions on injected failure.

## Explicit boundaries / non-findings

- Artifact capture/read is currently a Store-layer contract. A complete user-facing App/CLI capture/read workflow is not present in this candidate and remains a separate product/API phase.
- Duplicate Ref IDs are rejected by the unique constraint; the current API does not promise retry-idempotent capture semantics. This is not treated as a defect without a caller-level retry contract.
- This was a source-and-test review through GitHub, not a fresh local execution of the suite. Exact-head GitHub Actions evidence is recorded below.
- This review does not resolve the separate P0 Git three-way integration blocker between the historical #54/#106 lines.

## Verification evidence

Candidate SHA: `5d8539cb647975171f171912aefc5a3008e2a375`

- Standard CI run `49501486649`: completed, success.
- Executor host runtime run `49501486604`: completed, success.
- Both runs are associated with the exact candidate SHA. No source code was changed during this review, so no new code-head CI run was required.

## Conclusion

Artifact V1/V4 lifecycle review: **REVIEWED — no confirmed blocking defect found in the inspected scope**.

PR #126 remains Draft and unmerged. This review does not elevate the repository-wide P0 integration state, live Provider/multi-Agent acceptance, or final product acceptance.
