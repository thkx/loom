# Memory Import / Export Review — 2026-12-15

## Status

**IN PROGRESS — two export/import compatibility defects corrected; exact-head verification pending; additional limit parity remains open.**

Reviewed on cumulative code branch `integration/runtime-artifact-v1-stack`. Latest candidate at time of this note: `c7851b3622633dd75ea719a96e54fb07f0c06d88`.

## Scope reviewed

- `plugins/store/sqlite/memory_export.go`
- `plugins/store/sqlite/memory_import.go`
- `plugins/store/sqlite/memory_import_validate.go`
- `plugins/store/sqlite/memory_redaction.go`
- `plugins/store/sqlite/memory_retention.go`
- `cmd/loom/main.go` Memory import/export command paths
- `cmd/loom/memory_export_atomic.go`
- Related export/import validation, collision, projection, retention and CLI regression tests.

## Contracts checked

- V2/V3 JSONL schema, deterministic record phases/order, checksum over exact preceding lines and physical EOF after checksum.
- Duplicate JSON key detection (including case/Unicode simple-fold aliases), UTF-8 and surrogate validation, identity/record/line/archive bounds, duplicate IDs and session sequence checks.
- Private 0600 spool, archive-size bound, read-only preflight, same-spool replay/revalidation, explicit destination mapping, transaction rollback, bounded global Job-ID collision checks.
- Imported Job execution mode is forced to `archive`; historical status/step state is retained but cannot be resumed or queued by the live execution boundary.
- Raw event payloads are retained; redacted search projections are rebuilt transactionally.
- Export uses one SQLite read snapshot and CLI publication uses a private temporary file plus atomic no-replace link.
- Retention is workspace-scoped; active live Jobs/unfinished steps are protected, archive history is eligible, preview is not deletion authority, and projection/FTS deletion rolls back with raw-event deletion.

## Confirmed findings and corrections

1. **Export could emit a JSONL record larger than the importer's 8 MiB line limit.**
   - The importer rejected such an archive, while the exporter previously returned success.
   - Corrected in PR #126: export now uses a line-bounded writer sharing `memoryImportMaxLineBytes`, without making a second full encoded-record buffer.
   - Added `TestExportWorkspaceRejectsRecordLargerThanImportLimit`.

2. **Export could emit invalid Job identity from a legacy empty-ID row.**
   - `JobStart` permits an empty ID in the current Store API; the importer correctly rejects empty/whitespace Job IDs. The old exporter could therefore create an archive that its importer rejected.
   - Corrected in PR #126: exporter rejects invalid Job IDs (empty/whitespace, reserved colon, NUL), rejects invalid Step/Event identities and event timestamps/sequences, rejects NUL workspace IDs, and maps an empty derived session Job ID to SQL NULL using `NULLIF`.
   - Added `TestExportWorkspaceRejectsEmptyJobIdentity`.

## Remaining compatibility gap

The importer also enforces a 512 MiB total archive limit, a 1,000,000-record limit, and a 64 MiB aggregate / 1 KiB per-field identity budget. The exporter does not yet enforce all of those same limits. Very large exports or unusually long identity values may still be emitted successfully but rejected by the current importer. This parity work remains open; do not mark Memory import/export review complete yet.

The Memory import spool cleanup currently defers `Close` and `Remove` without surfacing cleanup errors. The temporary file is created privately, but cleanup-error reporting remains a low-priority follow-up.

## Exact-head verification

- Latest code head: `c7851b3622633dd75ea719a96e54fb07f0c06d88`.
- Standard CI run `49538216301`: pending at this update.
- Executor host runtime run `49538216677`: in progress at this update.
- Earlier attempts for superseded heads were cancelled; their results are not evidence for the latest SHA.
- No local execution was performed; GitHub Actions is the verification source.

## Disposition

Memory import/export and retention source review is substantially advanced but **not closed**. Keep PR #126 Draft/unmerged. Next: finish exporter/importer parity for total archive, record-count and identity budgets; then obtain exact-head standard CI + host-runtime success and update this review. Repository-wide P0 Git three-way integration remains a separate blocker.
