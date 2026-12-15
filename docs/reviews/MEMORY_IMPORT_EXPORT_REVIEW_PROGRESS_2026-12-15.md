# Memory Import/Export Review — Progress — 2026-12-15

## Status

**IN PROGRESS — resource-bound parity hardened in source; exact-head CI and remaining path review pending.**

Candidate code SHA: `97b762bb2d8036c5fa14d9d9f1a7b7edbdd1bfd7` on `integration/runtime-artifact-v1-stack` (PR #126).

## Confirmed defects corrected

1. **Per-record export bound mismatch**
   - Import validation rejects JSONL records larger than 8 MiB.
   - Export previously emitted unbounded records.
   - Export now uses a bounded line writer and rejects an oversized record before reporting success.
   - Regression: `TestExportWorkspaceRejectsRecordLargerThanImportLimit`.

2. **Invalid legacy Job identity export**
   - Export could emit an empty Job ID or an ID containing characters the importer rejects.
   - Export now rejects invalid Job identity; it also rejects invalid Step/Event identity and malformed Event timestamp/sequence.
   - Empty derived session Job IDs are mapped to SQL NULL in the workspace-scoped event query.
   - Regression: `TestExportWorkspaceRejectsEmptyJobIdentity`.

3. **Archive resource-bound mismatch**
   - Import enforces 512 MiB total archive bytes, 1,000,000 records including header, 1 KiB per retained identity field and 64 MiB aggregate identity bytes.
   - Export now enforces the same limits. The total-byte writer includes the checksum trailer; the record counter includes the header and excludes the checksum trailer, matching import validation.
   - Added focused tests for total archive bytes, record count and identity field bounds.

4. **Import spool cleanup errors**
   - Import previously ignored deferred spool Close/Remove errors.
   - Cleanup now runs Close then Remove and joins cleanup errors with the primary return error, avoiding silent success when temporary-file cleanup fails.

## Remaining review scope

- Complete inspection of Memory import/export and retention regression tests, including collision/preflight/transaction rollback, V2/V3 round-trip details, raw-event projection/redaction and trace/span preservation.
- CLI export atomic no-replace publication and CLI import/export argument/path behavior.
- Retention/GC semantics and call sites.
- Verify exact-head standard CI and Executor host runtime acceptance on the same final code SHA.

## Verification

At documentation time:
- PR #126 head: `97b762bb2d8036c5fa14d9d9f1a7b7edbdd1bfd7`.
- Standard CI run `49538815348`: pending.
- Executor host runtime run `49538815309`: pending.
- No fresh local test execution is claimed. Earlier-head CI results are not treated as proof for this candidate.

## Disposition

Do not mark Memory review complete yet. No merge was performed. PR #126 remains Draft/Open/unmerged. The separate repository-wide P0 #54/#106 three-way Git integration blocker remains unresolved.
