# PR #54 / #106 / #126 custom shared-blob semantic review

Date: 2026-12-15
Candidate: PR #126 `integration/runtime-artifact-v1-stack`
Candidate code SHA: `7d1d82a319ee081a0c36760a0c0dd0773391890c`
Sources: PR #54 `integration/multi-agent-runtime-20261210`; PR #106 `feat/eventlog-trace-correlation`.

## Scope

Source-level comparison of seven of the fourteen PR #126 custom shared-path blobs:

- `kernel/eventlog/replay.go`
- `kernel/session/loop.go`
- `plugins/orchestrate/dag/dag.go`
- `plugins/orchestrate/loop/app.go`
- `plugins/orchestrate/loop/app_reconcile.go`
- `plugins/store/sqlite/store.go`
- `cmd/loom/main.go`

This review reads the three branch versions. Blob provenance and keyword presence are treated as navigation aids, not correctness proof.

## Findings

### Replay

PR #54's 298-line implementation predates the PR #106 hardening. PR #106 adds contiguous sequence validation, rejection of user input interrupting an unfinished tool round, accepted-turn and explicit tool-availability semantics, and rejection of unsupported session event kinds. PR #126 retains these semantics and adds duplicate tool-call ID checks, duplicate attempt-start detection, duplicate result/reconciliation outcome detection, and additional invalid-order checks. The candidate does not appear to drop the identified PR #106 replay guards. No concrete defect was confirmed in this comparison.

### Session tool execution

PR #54's 345-line implementation lacks the later bounded-batch dispatch and panic handling visible in PR #106. PR #106 bounds concurrent calls, drains every call already launched in a batch before evaluating whether another batch may start, stops later batches after an error/unknown outcome, and records panic after invocation as unknown. PR #126 retains these behaviors. The durable attempt-start event remains before external function invocation; failure to persist a result remains an unknown outcome.

### DAG and Steer

PR #54 contains `TrySetRunning` and attempt-oriented session identity. PR #106 adds generation-fenced transitions and durable Steer reset serialization. PR #126 retains the pending-step claim path and the generation-fenced transition/reset machinery. It adds `GenerationStepDefinitionResetter` so the SQLite reset checks that the in-memory plan definition still matches the persisted row before advancing generation.

A meaningful custom change exists in `runOne`: PR #106 only propagated a stale-generation failure to the newer generation when the old error was already classified as recovery-blocked. PR #126 broadens this to any late error after Steer. The reason is sound: a provider/model error can occur after an earlier tool call in the same Agent run already produced an external side effect. Leaving the new generation Pending could repeat that side effect. The candidate therefore blocks the new generation for reconciliation. This is conservative behavior, not a proven regression.

### App Resume and reconciliation

PR #126 checks Job execution mode while the Job lock is held. Archive Jobs and unsupported modes cannot enter the live Resume path. A done Job returns its durable terminal result; a cancelled Job is not restarted. Reconciliation now resolves the EventLog session ID from the persisted Step generation, preventing an operator from reconciling the wrong generation's history.

### SQLite Store and CLI integration

The candidate composes multiple independent contracts in the Store: a persistent generation high-water ledger; versioned JSON dependency encoding with legacy CSV compatibility; execution_mode migration; live-only queue/recovery paths; transactional live crash repair; definition-checked generation reset; Artifact schema/foreign-key integration; and stable StepID rows when definitions change. The stable logical StepID row preserves Artifact provenance while generation distinguishes new execution history. Artifact-referenced Step deletion is guarded and rolls back the plan transaction.

The CLI change adds Memory import dispatch and routes export through atomic no-replace publication. These are cumulative integrations; they are not byte-for-byte source branch copies.

## Disposition

No confirmed correctness defect was found in these seven custom shared-path files. Their source-level behavior is semantically reconciled to the inspected PR #54/#106 versions and the additional PR #126 integration contracts.

This closes only the first seven priority files. Seven other custom shared-path files remain to audit. A real isolated Git three-way merge-tree has not been run; GitHub source comparison is not a substitute. P0 therefore remains IN_PROGRESS.

Exact-head evidence for candidate SHA `7d1d82a319ee081a0c36760a0c0dd0773391890c`:

- Standard CI run `49545987318`: SUCCESS.
- Executor Host Runtime run `49545986719`: SUCCESS (Linux Bubblewrap and macOS Seatbelt).

These CI results do not establish live external Provider or multi-Agent acceptance. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main unchanged.


## Paired test-path reconciliation

The seven paired test files were compared across PR #54, PR #106 and PR #126:

- Replay tests retain PR #106 cancellation, sequence, parallel reconciliation and unknown-kind cases; PR #126 adds duplicate starts/results, late start, duplicate/empty model tool-call IDs.
- Session tests retain durable start-before-call, cancellation-before-launch, panic/error unknown outcomes, bounded batch draining and tracing; PR #126 adds unknown-outcome diagnostic preservation.
- DAG tests retain dependency revalidation, persistence-failure blocking, sibling completion, generation fencing, Steer/completion barriers, stale success and stale unknown-outcome tests. PR #126 adds generic late-error and invalid identity cases.
- Unknown-tool recovery retains both base recovery cases and the PR #106 stale-generation replay uncertainty case.
- Job-lock tests retain acquire/release semantics and lease ownership checks.
- Steer tests combine atomic reset/rollback and transition-race coverage, adding rejection while an Agent call is in flight.
- SQLite plan tests retain atomic plan/completed-step invariants and add missing-plan-row and running-Step reset checks. The PR #54-specific `TestSavePlanPreservesGenerationAcrossChangedAndReintroducedIDs` name is absent in PR #126. The implementation now uses `dag_step_generations` as a high-water ledger and stable StepID rows, but test equivalence is not assumed. A focused search for equivalent regression coverage remains open.

Thus the fourteen custom shared-path files have now been inventoried and compared at source/test level. No new concrete correctness defect was confirmed. The generation high-water regression-test equivalence is the remaining semantic-audit question. An isolated Git three-way merge-tree has still not been executed, so P0 remains IN_PROGRESS.


## Follow-up regression test

The PR #54 StepID changed/reintroduced generation test was not present under an equivalent explicit test name in the candidate. A new test was added to PR #126, `TestSavePlanPreservesGenerationWhenStepIDIsRemovedAndReintroduced`, which checks generation 0 -> removal -> reintroduction at generation 1 and rejects a stale generation-0 write. Commit: `f859813813d96d6d41ba55a72a3435adbc27cae0`. Exact-head Standard CI `49552907663` is in progress and Host Runtime `49552907608` is queued; prior-head successes are not reusable evidence.


## Remaining divergent PR #54-only paths

The five remaining paths that differed on the PR #54 and PR #106 heads were compared directly:

- CI workflow: PR #126 retains PR #106's Chromium browser E2E and expanded branch triggers, adding the runtime integration trigger; no PR #54-only job was lost.
- `go.mod` / `go.sum`: PR #126 retains PR #106's JSON Schema and `x/text` dependencies, absent from the older PR #54 branch.
- Intent classifier: PR #126 retains PR #106's `ClassificationTrace` / `ClassifyWithTrace` so fallback model tokens are attributable to the owning Job.
- App acceptance test: PR #126 retains PR #54's parent/child delegation integration scenario and PR #106's additional parent/child TraceID persistence and restart assertions.

No behavior loss or new correctness defect was found in these five paths. This completes source-level semantic reconciliation of the 14 custom shared paths plus these five divergent #54-only paths. It still does not constitute a Git three-way merge-tree execution.

Host Runtime exact-head retry: first macOS Seatbelt job was cancelled; a specific job rerun is now in progress. Linux Bubblewrap passed. Standard CI on exact SHA `f859813813d96d6d41ba55a72a3435adbc27cae0` is SUCCESS.


## Actual Git three-way merge-tree result

An isolated GitHub Actions runner with full Git history executed `git merge-tree --write-tree` against:
- PR #54 `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`
- PR #106 `74d05b71c234452317ae533423a0d18894caba72`
- Merge base `0d3a7dc74cae36f22169865cf7f809123284f276`

The output tree ID is `92abfadd460d4b917141bffeaed82dbe39ccb7c7` and the actual Git conflict set is eight paths: `dag/dag.go`, `dag/dag_test.go`, `loop/app.go`, `loop/app_reconcile.go`, `loop/app_tool_reconcile_test.go`, `sqlite/dag_plan_atomic_test.go`, `sqlite/job_result_test.go`, and `sqlite/store.go` (full paths are recorded in MASTER_PLAN §6.44). The output contains unmerged stages and is not itself a clean integration.

All eight paths now have an explicit candidate resolution: six are custom semantic integrations already reviewed; `app_tool_reconcile_test.go` and `job_result_test.go` intentionally retain PR #106 versions, whose test inventory was checked against PR #54. The first diagnostic workflow revision had quoting defects and is not used as evidence; corrected workflow run `49569612270` produced the artifact and conflict inventory. The merge-tree output was diagnostic only and was not applied to any branch.

This closes the immediate #54/#106 source-conflict audit, not the full repository-wide P0 inventory or live Provider/multi-Agent product acceptance. PR #126 remains Draft/Open/unmerged.
