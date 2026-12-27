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


## Additional findings and changes

5. **Unknown JSON fields were silently discarded**
   - Duplicate object keys were already rejected by the pre-scan, but default `json.Unmarshal` ignores unknown struct fields.
   - Import decoding now uses `json.Decoder.DisallowUnknownFields` and verifies EOF after the decoded value.
   - Added top-level and nested unknown-field regressions.

6. **Invalid V3 execution mode could be exported**
   - V3 import accepts only `live` or `archive`; export now validates the stored mode before writing.
   - Added a regression fixture using a dedicated SQLite connection with CHECK constraints temporarily ignored to represent malformed legacy/corrupt data.

7. **CLI and atomic publication**
   - Corrected the import success line terminator.
   - Added tests for atomic no-replace publication, existing-target preservation, temporary-file cleanup on writer failure, and concurrent publishers (one winner, no partial output).

Latest code candidate is now `94390b04c80434f8b0252201e58c23a2d1fbef6a`. The exact-head CI and host-runtime runs have not yet been observed for this SHA; previous-head runs are not reusable evidence.


## Additional finding — commit outcome versus spool cleanup (2026-12-15)

8. **Import cleanup could report failure after a successful commit**
   - The spool Close/Remove cleanup was deferred until function return. Since the transaction commit occurred first, a cleanup error could change the returned error after the imported rows were already durable. A caller could reasonably retry an import reported as failed and then collide with the already-populated destination.
   - Fixed on PR #126 by closing and removing the spool after all replay/count verification but before the SQLite transaction commit. The deferred cleanup remains as a fallback for earlier failure paths. Cleanup failure now aborts before commit, preserving an unambiguous transaction outcome.
   - Code commit: `1e544ba01cb0516e376ca0b002cd444738a00b7f`.
   - Exact-head Standard CI and Host Runtime runs have not yet appeared for this SHA. No test pass is claimed.

Remaining scope: V2/V3 round-trip edge cases, import rollback/collision coverage, retention call sites, CLI path/flag behavior, and exact-head CI/Host Runtime verification. Keep review IN PROGRESS.


9. **Retention removed history needed by failed single-Agent Resume**
   - The Resume lifecycle explicitly accepts `failed` live Jobs. When a failed Job has no DAG steps, `resumeSingleAgent` loads and replays its durable Session Events before deciding whether to resume from prior messages or execute the original task.
   - The previous retention predicate protected only `running` Jobs and Jobs with unfinished steps. A failed single-Agent Job with no Step rows therefore became eligible for pruning, even though its event history was still required for explicit Resume.
   - Fixed the live-job eligibility predicate: live events are now prunable only when Job status is `done` or `cancelled` and no unfinished Step remains. Queued/claimed/running/failed states remain protected; archive history retains its separate policy.
   - Added `event-failed-no-steps` to the retention regression fixture and asserted it remains after pruning.
   - Code commits: `5d32404bbb04e476a3cb14d2565d3f369a9e26be` and `a08f740fb9a87e9294d9915d504b00a20270c7ca`.

10. **Exact-head formatting correction**
   - Standard CI first failed only because `memory_export_test.go` contained gofmt differences. Corrected the reported formatting and confirmed the latest exact-head Go checks advanced past the formatting step and Vet; race tests are running.
   - Formatting commit: `66599f17e0b525603688171a1337e150106212ff`.

Latest candidate: `a08f740fb9a87e9294d9915d504b00a20270c7ca` (PR #126). Exact-head Standard CI run `49541273510` is in progress; Host Runtime run `49541273404` is queued/in progress. Do not claim full verification until both finish on this exact SHA.

Remaining review: retain review status IN PROGRESS pending exact-head CI/Host Runtime, plus final V2/V3 and CLI edge-case pass. No merge performed.


## Latest verification and test-harness follow-up — 2026-12-15

Current code candidate: `7d1d82a319ee081a0c36760a0c0dd0773391890c` on PR #126 (Draft/Open/unmerged).

### Findings and corrections during exact-head validation

1. `TestExportWorkspaceRejectsInvalidExecutionMode` held a dedicated SQLite connection while calling `ExportWorkspace`, which needed a pool connection. This caused a single-connection pool wait and the 10-minute Race-test timeout. The fixture now closes its dedicated connection before export.
2. The first real Seatbelt cancellation run reported a delayed descendant side effect. The host acceptance test had cancelled after observing only the parent shell's start marker, before confirming the background child had been created. Seatbelt and Bubblewrap host tests now wait for the descendant PID file before cancellation.
3. On parent SHA `17fbcc96ae0cc79a811043b366496ec0eb5bf8e5`, exact-head host-runtime run `49544742589` passed both real Seatbelt and Bubblewrap cancellation checks. The same host-runtime checks also passed on SHA `81c4856cdb1eb49dae13f2af5876b8dd426ae9df` in run `49545723682`.
4. The first full Race run reached Memory tests and revealed that unknown-field fixtures were incorrectly included in the duplicate-key test group. The duplicate-key tests now assert duplicate-key errors only; a separate test verifies top-level and nested unknown fields are rejected.
5. CI then caught an extra blank line, an accidentally removed invalid-UTF8 fixture, and an unused local fixture in the new unknown-field test. These test-only issues were corrected. No production Memory import/export behavior changed in these test-harness corrections.

### Current exact-head verification

- Current code SHA: `7d1d82a319ee081a0c36760a0c0dd0773391890c`.
- Standard CI run `49545987318`: **SUCCESS**.
- Executor host-runtime run `49545986719`: **SUCCESS** — both Linux Bubblewrap and macOS Seatbelt passed on the exact candidate SHA.
- No local test execution is claimed; all verification claims below are based on exact-head GitHub Actions.

### Disposition

The exact-head verification gate is closed. The final V2/V3, collision/preflight/rollback, retention and CLI argument/path audit is summarized in the later review conclusion. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main is unchanged.


## Exact-head Standard CI result — 2026-12-15

Current code SHA: `7d1d82a319ee081a0c36760a0c0dd0773391890c`.

- Standard CI run `49545987318`: **SUCCESS**.
  - Changed-Go formatting: passed.
  - `go vet ./...`: passed.
  - Full `go test -race ./...`: passed.
  - Command builds: passed.
  - All six cross-build jobs: passed.
  - Chromium browser E2E: passed.
- Executor host-runtime run `49545986719`: **SUCCESS** — Linux Bubblewrap and macOS Seatbelt both passed on this exact SHA.
- No local test execution is claimed; verification is based on exact-head GitHub Actions.

The verification gate is closed. The final Memory contract review conclusion follows below. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main is unchanged. The separate P0 #54/#106 real Git three-way integration blocker remains open.


## Exact-head verification closure — 2026-12-15

Candidate code SHA: `7d1d82a319ee081a0c36760a0c0dd0773391890c`.

- Standard CI run `49545987318`: **SUCCESS** — changed-Go formatting, `go vet ./...`, full `go test -race ./...`, command builds, all six cross-builds, Chromium browser E2E.
- Executor host-runtime run `49545986719`: **SUCCESS** — real Linux Bubblewrap and real macOS Seatbelt descendant-cancellation checks both passed on the same SHA.
- No local test execution is claimed; this verification is based on exact-head GitHub Actions evidence.
- The test fixture connection deadlock was fixed by closing the dedicated connection before export. The host cancellation tests now wait for the descendant PID file before cancellation, ensuring the descendant exists before asserting it is killed. The JSON duplicate-key and unknown-field cases now have separate error assertions.

The exact-head verification gate is closed. The Memory review itself remains IN PROGRESS until the final V2/V3 compatibility, collision/rollback, retention and CLI path audit is explicitly closed. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main is unchanged. P0 #54/#106 real three-way integration remains open.


## Memory import/export contract review conclusion — 2026-12-15

The final source/test pass covered V2/V3 archive compatibility, strict validation, destination collision protection, transactional application, retention interaction, and CLI entry points.

### Reviewed and covered

- **V2/V3 compatibility:** V2 archives without `execution_mode` remain accepted; V3 requires `live` or `archive`. Imports always force `execution_mode=archive`, preserving historical Job status and optional Job error/result fields. V3 raw event `trace_id`/`span_id` survive import; the primary fixture verifies both fields and raw payload preservation.
- **Archive integrity and bounds:** SHA-256 trailer verification, exact record counts, ordered record phases, duplicate Job/Step/Event/sequence rejection, strict unknown-field rejection, duplicate JSON-key rejection, UTF-8/surrogate checks, JSON nesting, per-line, total archive, per-identity and aggregate identity limits. Export enforces matching importer bounds and refuses invalid stored execution modes or invalid retained identities.
- **Destination safety:** explicit destination workspace must be empty; Job ID collisions and orphaned ownership in jobs/facts/usage/decisions/events/steps/artifact_refs/session_events are checked inside the write transaction. Collision checks are bounded in batches of 256. Session ownership uses exact-or-prefix matching and indexed range predicates; tests cover Unicode prefixes and adjacent false positives.
- **Atomicity:** archive preflight occurs before the write transaction; apply revalidates the spooled bytes and compares digest/header/summary; raw events and redacted search projections are inserted transactionally; projection failure rolls back all imported rows. Concurrent imports to the same destination yield exactly one winner. Spool close/remove happens before commit so cleanup failure cannot report a failed import after durable commit.
- **Retention:** imported Jobs remain archive-only; historical events may be pruned according to archive retention policy while Job/Step history remains. Live failed single-Agent histories needed by explicit Resume are protected by the separate retention correction recorded in the master plan.
- **CLI:** export is workspace-scoped and refuses output overwrite using same-directory temporary publication; import requires explicit existing destination workspace and archive path, maps records to that destination, rejects duplicate imports, and does not create the database before validating the destination workspace.

### Review conclusion

No additional confirmed correctness defect was found in the reviewed Memory import/export contract on this pass. The code-level Memory archive review is **REVIEWED**; this is not equivalent to final product acceptance. Provider behavior, real multi-Agent workflows, and final user acceptance remain separate product gates.

### Explicit limitations retained

- Atomic export publication guarantees atomic visibility and no-replace behavior, but does not fsync the parent directory; do not claim stronger crash-durable directory-entry semantics.
- Spool cleanup failure injection is not covered by a dedicated test harness; cleanup-before-commit ordering was directly reviewed.
- CLI deferred close errors are not surfaced separately; no data-loss path was demonstrated, so no abstraction was added solely for that hypothetical.
- This review does not close P0 #54/#106 real Git three-way integration, nor overall P6 product acceptance.

Evidence: exact code SHA `7d1d82a319ee081a0c36760a0c0dd0773391890c`, Standard CI `49545987318` SUCCESS, Host Runtime `49545986719` SUCCESS (both Seatbelt and Bubblewrap). PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main unchanged.
