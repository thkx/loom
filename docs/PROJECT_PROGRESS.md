# Loom Project Progress Ledger

Last updated: 2026-12-10 (UTC)

This is the working engineering ledger for Loom. Update it after each meaningful delivery. A task is not marked complete merely because it was discussed or planned.

## Status rules

- **Done**: implementation or audit artifact exists and its evidence is recorded.
- **In progress**: implementation or review is underway.
- **Waiting for CI**: code is committed, but exact-head automated validation is not complete.
- **Blocked**: progress requires an external decision, unavailable capability, or unresolved prerequisite.
- **Planned**: not started.

For code changes, record the branch, PR, exact head SHA, and CI run/result separately. A passing CI run does not mean merged or locally accepted. Never merge without explicit authorization.

## Current execution queue

| ID | Work item | Status | Evidence / next action |
|---|---|---|---|
| H-00 | Baseline repository and architecture audit | Done | `docs/BASELINE_AUDIT_2026-12-09.md`, commit `d737f8b3a4741dd9c555cfdcc78119b344d86339` |
| H-01 | Replay final-answer persistence must fail closed | Done — CI passed; awaiting review | PR #32, branch `fix/dag-replay-save-failure`, head `2c4a3a36d08b0d176203facd8e1bd825d82ee11a`; PR CI run #928 / `48206340158` succeeded |
| H-02 | JobEnd terminal persistence errors must reach callers | Done — exact-head CI passed; awaiting review | PR #34, branch `fix/job-end-persistence-main`, head `409ddaa66add1ba236e1778f9686e2cf617c2a8b`; CI run #929 / `48208087625` succeeded |
| H-03 | Atomic DAG plan persistence and completeness validation | Implemented; exact-head CI passed; integration review required | PR #36, head `c3384a411164bba6fd04ced2256a4e6f52db9757`; CI run `48214276883` succeeded. PR #35 characterization head `865b749f1d13224c010e194f789e2112760a626b` also passed run `48208696728`; #36 is the solution candidate. Marker currently validates expected step count, not a content hash. |
| H-04 | Tool side-effect outcome-unknown recovery contract | Implemented on PR #38; exact-head CI passed; integration review required | PR #38, head `85b2d48075dc7d59cc4f683ecf072df06d86d776`; CI run `48242063000` succeeded. Adds durable attempt-start/result/reconciliation events, fail-closed Resume, typed recovery-blocked errors, and `loom reconcile`. PR #38 is a 53-commit branch that diverges from PR #36 and does not contain #36's atomic-plan implementation; do not integrate as-is. |
| H-05 | Resume lock-release error handling and recovery observability | Implemented; exact-head CI passed; awaiting review | PR #43, branch `fix/resume-lock-release-error`, head `7c9c93ab4a6761b2cf97bb895a2bd8ed8e46619f`; exact-head CI run `48336920568` succeeded: Go formatting, vet, race tests, command builds, and linux/darwin/windows amd64/arm64 cross-builds all passed. |
| H-06 | Durable child-job result lookup for delegation recovery | Implemented; exact-head CI passed | PR #52, branch `feature/sqlite-job-result-snapshot`, head `9eeb7d808b4b7832f5e4dba9c1a10b638a880f72`; exact-head run `48482941146` succeeded across Go checks and all six cross-build targets. Includes `JobEnd` JSON-encoding error propagation and regression coverage |
| MA-01 | Versioned parent-child delegation contract | Implemented; stacked Draft PR; validation pending | PR #48, branch `feature/delegation-contract-v1`, head `75f922f9852bd8a1e4d403ae2c8ab81551657040`; adds validated task/report contracts, explicit JSON schema, tool allowlist and budget checks. Runtime wiring and CI validation remain pending. |

## Project roadmap

| Stage | Scope | Status | Exit criteria |
|---|---|---|---|
| 0. Baseline audit | Repository inventory, PR/dependency map, current architecture, identity/data boundaries, execution risks | Done | Risks and existing foundations documented with source evidence |
| 1. Harness reliability | Replay, terminal job writes, DAG plan durability, resume correctness, tool side-effect recovery | In progress — implementation candidates exist; integration is the blocker | #32/#34/#36/#38/#43 have exact-head CI successes. Need a coherent main-based integration line and focused review of #38's broad diff. No PR merged. |
| 2. Dynamic Multi-Agent orchestration | Main Agent delegation, reusable/temporary child instances, parallel execution, structured handoff and aggregation | In progress — contract/persistence slices validated; runtime not wired | A main Agent delegates independent work to short-lived children, verifies structured results, and returns one accepted outcome |
| 3. Agent lifecycle and recovery | Definition/instance/execution separation, bounded nested delegation, cancellation, resume, resource release | Planned | Ephemeral runtime instances can stop without losing durable task/event/deliverable records |
| 4. Context, memory and User Intelligence | RAW-RAG boundaries, provenance, retention, user/project context and on-demand specialist analysis | Planned | Context is scoped, traceable, correctable, and selectively supplied to tasks |
| 5. Domain capability expansion and validation | Skills, plugins, MCP/tools, browser and real software/travel/research tasks | Planned | Capabilities are composable, permissioned, observable, and validated beyond coding |
| 6. Product surface and collaboration | Personal Workspace, Web/CLI/API/SDK, approvals, optional team/multi-user boundaries | Planned | Consistent user-facing entry points with explicit personal/shared data boundaries |
| 7. Production hardening | Security, backup/restore, observability, scaling and operations | Planned | Production requirements are evidence-based and validated without premature infrastructure |

## Decision principles

1. Keep Loom a general autonomous workspace; do not reduce the product to a coding agent or a narrow personal assistant.
2. The main Agent owns the user-facing task and final acceptance; child agents are invoked on demand, reusable or temporary, and may be released after execution.
3. Distinguish Agent Definition, running Instance, Task/Delegation, and durable Execution Record; do not conflate their lifecycles.
4. Distinguish multi-agent execution from multi-user collaboration. They are separate engineering concerns.
5. Treat personal, project, and organization context as separate scopes with explicit access rules.
6. Prefer the smallest verifiable change. Do not add distributed infrastructure, vector databases, or new abstractions without evidence.
7. Review existing code and open PRs before starting parallel work. Avoid duplicate branches and duplicate fixes.
8. Keep implementation, CI validation, merge, and user acceptance as distinct states.
9. Re-evaluate this roadmap when evidence changes; the stage order is a working plan, not an immutable specification.

## Progress log

### 2026-12-09

- Completed baseline audit and recorded architecture/runtime findings in `BASELINE_AUDIT_2026-12-09.md`.
- Added Replay completion persistence regression coverage and fail-closed behavior. PR #32 exact-head CI passed (run `48206340158`).
- Implemented checked terminal JobEnd persistence for single-agent, DAG, and Resume completion/failure paths. Added tests for persistence failure, combined execution+persistence failure, and preserving the original execution error. PR #34 exact-head CI run `48208087625` passed all jobs.
- Discovered the CI workflow only triggers pull-request runs when the base is `main`. A temporary stacked PR #33 was closed unmerged; the independent main-based PR #34 is the validation path. No PR was merged.
- Local test execution was not possible from the current environment because GitHub could not be resolved from the container. Do not treat that as a test pass; rely on the exact-head GitHub Actions result when complete.

### H-03 design findings (2026-12-09)

- `Executor.persistPlan` first loads existing step rows, then loops through planned steps and calls `SaveStep` separately for each missing step. The SQLite implementation performs a standalone `DB.Exec` per step, not one transaction.
- A process or storage failure during that loop can therefore leave a non-empty partial plan.
- `App.Resume` reconstructs the DAG from every row returned by `LoadSteps`; current validation rejects zero rows and blank Agent values, but has no expected step count, plan hash, or completion marker to prove the row set is complete.
- Existing `plan_persist_test.go` proves all plan rows are visible before the first agent starts on the happy path. It does not inject a failure after one successful step-row write.
- Design implication: a transaction-backed bulk write addresses new partial publications, but by itself does not prove completeness for legacy or previously partial row sets. The recovery contract likely needs a small persisted plan manifest/completion marker written atomically with the rows, plus an explicit compatibility policy for jobs created before that marker existed. Do not implement a schema/API expansion until the failure-injection test and legacy behavior are specified.

- Added PR #35 characterization test for a failure during the second DAG plan row write. It asserts no agent starts and documents that one partial row remains. Latest head is `865b749f1d13224c010e194f789e2112760a626b`; run #930 was triggered against the earlier head before a test-import correction, so the latest head is not yet validated.
- Confirmed current SQLite `SaveStep` performs one standalone upsert per row. The safe forward design is an atomic plan-publication operation plus a manifest (expected count + deterministic plan metadata hash) for newly published plans. Existing pre-manifest jobs must remain explicitly legacy/unverified; do not silently backfill a manifest from whatever rows happen to exist, because that would certify potentially incomplete plans.


### Mainline return review (2026-12-09, second pass)

- Rechecked current `main`: still `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`. Interview Edition remains isolated in PR #41; no mainline PR was merged or retargeted.
- Exact-head CI recheck:
  - PR #32 `2c4a3a36d08b0d176203facd8e1bd825d82ee11a`: run `48206340158` succeeded.
  - PR #34 `409ddaa66add1ba236e1778f9686e2cf617c2a8b`: run `48208087625` succeeded.
  - PR #35 `865b749f1d13224c010e194f789e2112760a626b`: run `48208696728` succeeded.
  - PR #36 `c3384a411164bba6fd04ced2256a4e6f52db9757`: run `48214276883` succeeded.
  - PR #38 `85b2d48075dc7d59cc4f683ecf072df06d86d776`: run `48242063000` succeeded.
  - PR #39 `e4ee96bc10c1c9078c3d2425ea0e0ff25d6a84d1`: run `48251722364` succeeded.
  - PR #40 `7d495ca281876a95d5152c03d6a43bb67a716136`: run `48274835474` succeeded.
- H-03 implementation review: PR #36 adds `AtomicPlanSaver`, SQLite transaction-backed `SavePlan`, and a `dag_plans.step_count` marker. `App.Resume` calls `ValidatePlan` when supported; legacy jobs without markers remain readable. The marker detects row-count incompleteness but is not a plan-content hash. PR #35 is a passing characterization test and is superseded as the implementation path by #36.
- H-04 implementation review: PR #38 adds `tool_attempt_started` before calling the tool, records the result after invocation, and treats missing/failed outcomes as unknown. It blocks automatic replan/retry, requires explicit reconciliation, records an audit event, and documents that idempotency metadata alone is not proof that a side effect did not occur.
- Critical integration finding: PR #38 and PR #36 are not a linear stack. Comparing #36 head `c3384a4` with #38 head `85b2d48` reports divergence (53 commits ahead, 10 behind, common base `main`). PR #38's DAG changes include recovery-blocked behavior but do not include #36's `AtomicPlanSaver` / SQLite `SavePlan`. A passing leaf PR is therefore not evidence that the combined reliability path is ready. The next code task is to create one clean integration branch from current main and port the smallest reviewed changes in dependency order, preserving all tests; do not merge #38 as-is.
- PR #39/#40 are separate retrieval evaluation/query improvements. Both exact-head CI runs passed, but they should follow the reliability integration and be reviewed as one retrieval slice rather than mixed into the runtime recovery branch.
- H-05 is now implemented on PR #43 with exact-head CI success (run `48336920568`). Its Go checks (format, vet, race tests, command builds) and six cross-build targets all passed. The PR remains Draft and unmerged.
- Local native execution and real-model acceptance are still separate from hosted GitHub CI and remain unclaimed.


### H-05 implementation slice (2026-12-09)

- Source review confirmed `App.Resume` acquired `JobLock` and correctly used an independent background context for deferred release, but discarded the returned `Release` error. This made a future distributed lock backend's unlock failure invisible to the caller.
- Added a narrow main-based fix in PR #43: `Resume` now uses named return values and joins a release failure with any existing execution error using `errors.Join`. The original task/execution error remains discoverable with `errors.Is`; successful work is not reported as fully successful if the lock release failed.
- Added `TestResumeSurfacesJobLockReleaseErrorAlongsideExecutionError` with a lock fake that acquires successfully but fails on release, and a Store fake that returns an independent task lookup error.
- PR #43 updated head: `7c9c93ab4a6761b2cf97bb895a2bd8ed8e46619f`. First CI run `48336713104` found only gofmt alignment/spacing; corrected. Exact-head run `48336920568` succeeded across Go formatting, vet, race tests, command builds, and six cross-build targets (linux/darwin/windows, amd64/arm64). No local Go test is claimed.


### Multi-Agent baseline review (2026-12-10)

- Confirmed that main already has a useful static multi-agent foundation: `AgentDef`, model-planned DAG steps with named agents, concurrent execution of independent ready steps, per-step session construction, a process-local session registry, and durable job/step/event storage.
- Confirmed the key gap: the current planner chooses only pre-registered agent names and is a separate planning call. It does not yet implement the intended main-Agent-owned task conversation, dynamic child creation/reuse, explicit parent-child delegation, structured child reports, or first-class definition/instance/execution lifecycle separation.
- Recorded the source-level review and MVP boundary in `docs/MULTI_AGENT_BASELINE_2026-12-10.md`. No production code changed and no local Go or real-model acceptance is claimed.
- Roadmap order now places Dynamic Multi-Agent orchestration immediately after reliability integration, with lifecycle/recovery and User Intelligence following it. This is a prioritization update, not an immediate runtime rewrite.
- Reconfirmed branch divergence precisely: comparing PR #36 head `c3384a4` to PR #38 head `85b2d48` reports 53 commits ahead and 10 behind from common base `e3239da`; do not merge #38 as-is.


### Reliability integration candidate (2026-12-10)

- Created Draft PR #44 from `integration/reliability-mainline-20261210`, based directly on main `e3239da` (23 commits ahead, 0 behind at PR creation).
- Combined PR #38 tool outcome recovery/reconciliation, PR #36 atomic DAG plan persistence, PR #34 terminal JobEnd error propagation, and PR #43 Resume lock-release error handling. Overlapping `dag.go` and `app.go` changes were combined manually rather than merging source branches wholesale.
- Exact-head hosted CI run `48346317863` completed successfully: Go formatting, vet, race tests, command builds, and all six cross-build jobs passed.
- PR #44 is Draft and unmerged. No local Go tests or real-model acceptance are claimed.


- Added `docs/MULTI_AGENT_MVP_PLAN_2026-12-10.md`: a bounded implementation plan for a main-Agent-owned delegation path, explicit child contracts/reports, reuse of DAG/session infrastructure, and durable lifecycle/recovery. It explicitly defers org charts, arbitrary recursion, always-on agents, multi-user, and distributed runners.


### Multi-Agent contract slice (2026-12-10)

- Started the first production-code slice on branch `feature/delegation-contract-v1`, stacked on reliability integration PR #44 rather than changing main.
- Added `plugins/orchestrate/delegation`: versioned task contract, reusable or task-scoped Agent selection, context references, explicit acceptance criteria, tool allowlist, bounded step/cost/deadline fields, and structured child reports with status, artifacts, verification evidence, unresolved issues, and retryability.
- Validation rejects missing/ambivalent Agent selection, invalid budgets, temporary Agent limits beyond the parent task budget, tools outside the delegation allowlist, incomplete context references, and malformed reports. Added focused unit tests including stable JSON field-name round-trip.
- Draft PR #48 targets `integration/reliability-mainline-20261210`; it changes only the new delegation package. It is intentionally not wired into runtime or persistence yet.
- PR #48 does not trigger the repository CI because the current workflow only runs PR checks against `main`. No local Go test/gofmt run is claimed; automated validation is pending. Do not treat this contract slice as a usable Multi-Agent feature yet.


### Delegation recovery boundary review (2026-12-10)

- Source inspection found that the existing `App.Resume` path is DAG-step oriented; normal single-Agent jobs have no step rows and are not resumable through it.
- Reusing the parent job's DAG step rows for child tasks would conflate parent conversation recovery with child execution recovery. The parent needs a durable link to child execution records, and Resume must explicitly restore the parent Agent conversation.
- A parent delegation tool call can be interrupted after child execution starts but before its result is durably recorded. Child creation therefore needs a stable idempotency key and durable lookup/recovery semantics, or explicit operator reconciliation. The current step-scoped reconciliation API is not yet sufficient for a parent single-Agent session.
- Added this constraint and required failure-injection scenarios to `docs/MULTI_AGENT_MVP_PLAN_2026-12-10.md`. Runtime delegation wiring remains deliberately unstarted until this boundary is designed and tested.


- Follow-up design decision: prefer a one-step `main` DAG for the parent conversation, with child executions in separate durable jobs linked by delegation records. Do not put child steps into the parent's DAG. This preserves the existing Resume substrate while keeping parent conversation and child execution lifecycles distinct; Steer must route to the parent `job:main` session.


### Multi-Agent implementation update (2026-12-10)

- Consolidated the active contract work onto PR #46 (`feature/multi-agent-contract-v1-main`, based directly on `main`). PR #48 was identified as a duplicate contract-only branch stacked on the reliability integration candidate; no further implementation is being added there.
- PR #46 now includes the versioned delegation plan/report contract plus a SQLite persistence slice:
  - atomic creation of all child execution identities for one parent job + tool-call ID;
  - stable child job IDs on idempotent retry of the same tool call;
  - rejection when the same parent/tool-call identity is reused with a different plan;
  - durable child execution status and report records;
  - report ownership/status validation and immutable terminal results.
- Added tests for plan ordering, idempotent retry, conflicting plan reuse, transaction rollback on child-ID uniqueness conflict, report ownership, status consistency, and terminal immutability.
- Latest PR #46 head: `c2a6103029057c71eb3ea76a1b2859325a88a274`; exact-head CI run `48440536357` is queued. The earlier contract-only head passed CI run `48353732068`; that result does not validate the newer persistence code.
- This slice persists child identities and outcomes but does not yet launch Agents or expose a delegation tool. Runtime integration and recovery tests remain outstanding.


- Reliability candidate PR #44 latest head `e611f645ac0cd33046d83de2dfd80afdf597de5b` has now passed exact-head GitHub Actions run `48352677319`: formatting, vet, race tests, command builds, and all six Linux/Darwin/Windows amd64/arm64 cross-builds succeeded. PR #44 remains Draft/Open/Unmerged pending code review and explicit acceptance.
- Closed duplicate PR #48 as superseded by PR #46; no code was merged from #48. PR #46 is the sole active Multi-Agent contract/persistence implementation branch.
- PR #46's first persistence CI attempt exposed formatting-only failures; formatting corrections were committed at `26ca3aa838fe47377849fccba3e585b02f1feb9e`. Exact-head CI for that correction is still pending.


- PR #46 latest head is now `7557205c8aad6d376332e64fd5b0f3c107685d0a`. Exact-head CI run `48440859002` has passed changed-file formatting and `go vet`, and all six platform cross-builds; `go test -race ./...` is still running. A disk-backed close/reopen test was added for durable child records. No final CI pass is claimed yet.


- Final CI result for PR #46 latest head `7557205c8aad6d376332e64fd5b0f3c107685d0a`: run `48440859002` completed successfully. Formatting, `go vet ./...`, race-enabled `go test -race ./...`, command builds, and all six Linux/Darwin/Windows amd64/arm64 cross-builds passed.


### Multi-Agent persistence and identity validation (2026-12-10, follow-up)

- PR #46 latest exact head is `256f544981495fd9e7675d6e0761a5f5bc3edb00`. GitHub Actions run `48478467276` completed successfully across all seven jobs:
  - Go checks: changed-file formatting, `go vet ./...`, race-enabled `go test -race ./...`, and command builds.
  - Six cross-builds: Linux, Darwin, and Windows on amd64 and arm64.
- Source review confirms PR #46 now materializes the stable child `jobs` row in the same SQLite transaction that advances the delegation record from planned to running, and inherits the parent workspace identity. Retries reuse the same child ID and fail closed on identity mismatch or a missing child row after execution has advanced.
- PR #51 exact head `a1f1f85ace14fb3ee0ef5c6c5a2845cf530a4017` has exact-head CI run `48476187033` fully passed. It propagates the model-issued Tool Call ID to tool handlers out-of-band alongside Job ID. It remains a separate Draft PR; runtime integration must include this change or an equivalent reviewed implementation.
- PR #44 exact head `e611f645ac0cd33046d83de2dfd80afdf597de5b` remains validated by run `48352677319` across formatting, vet, race tests, command builds, and six cross-builds. It remains Draft/Open/Unmerged.
- No PR was merged and `main` remains unchanged. CI success is not local acceptance or real-model end-to-end acceptance.

### Runtime integration source review (2026-12-10, follow-up)

- The current `JobStore` interface in `plugins/orchestrate/loop/app.go` exposes only job start/end, task/workspace lookup, and DAG step save/load. PR #46's delegation persistence methods exist on concrete SQLite Store but are not yet available through the runtime's storage abstraction. Add only the narrow delegation methods needed by the runtime; do not widen a global Store interface.
- Child job completion is currently persisted by `JobEnd` as JSON in `jobs.result`, but there is no public Store method to retrieve the terminal result/status/error. Runtime recovery needs a narrow job snapshot/result reader before it can reconstruct a terminal child report after a crash.
- `EnsureDelegatedJob` reconciles a planned delegation record with an existing running child job and creates a missing child job atomically. It does not itself reconcile a terminal child `jobs` row into a terminal delegation report. The runtime must inspect the existing child job and persist the corresponding validated report; it must never re-run a child whose durable job result is already terminal.
- A normal single-Agent parent is not resumable through current `App.Resume`; the existing Resume path reconstructs DAG step rows. The preferred parent-as-one-step-DAG shape remains viable, but the resumed runner must reconstruct the same parent-only delegation tool and runtime policy. The current generic `buildExecutor`/ `dagAgentRunner` does not inject that tool, so simply representing the parent as a one-step DAG is not sufficient.
- Parent and child execution must remain separate durable jobs. Child tasks must not be written as steps in the parent's DAG. A child can initially use its own one-step DAG to reuse step persistence and replay, while the parent DAG stores only the main conversation step.
- `Steer` currently treats every DAG as step-reset-only; the parent-as-one-step-DAG path needs an explicit route for ordinary user input to the `job:main` session without weakening ordinary DAG step-reset semantics.
- The runtime must enforce maximum task count, concurrency, and registered Agent/tool allowlists before persistence/launch. The current contract validator checks structural shape but receives its task-count limit from the caller; SQLite persistence alone is not a policy boundary.
- Parent tool-call recovery must combine PR #44's fail-closed unknown-outcome semantics with stable `(parent_job_id, tool_call_id)` idempotency. A durable child plan can make reconciliation safe, but a missing or ambiguous outcome must not be silently replayed as an ordinary side-effecting tool.

### Next implementation slice

1. Expose a narrow delegation store interface implemented by SQLite, including plan creation/list/update, stable child-job materialization, and a terminal job snapshot reader.
2. Build a parent-only delegation tool without mutating the global plugin Slot registry; child Agents must not receive this tool in the first MVP.
3. Run the parent conversation through a resumable one-step DAG and make Resume rebuild the same parent runner/tool configuration.
4. Execute each child as a separate durable job with bounded parallelism and its own one-step DAG/session.
5. Reconcile existing terminal child jobs into immutable structured reports before scheduling any unfinished work.
6. Add process-interruption tests for: after plan persistence, after child-job materialization, after child completion but before report persistence, and after report persistence but before parent tool-result persistence.
7. Only after these deterministic recovery tests pass, run a real-model end-to-end delegation acceptance task.

These are source-review findings and implementation requirements, not claims that runtime behavior has already been implemented.


### Durable child-job result lookup slice (2026-12-10)

- Added PR #52 from current main: `feature/sqlite-job-result-snapshot`, head `ffeb1eefb7790a6a37a0bb2b9051bfa6cd825422`.
- Adds `Store.JobResult` to retrieve the persisted job status, result JSON, and error. Malformed persisted JSON is rejected rather than passed into recovery logic.
- Tests cover successful terminal results, failed terminal results, missing jobs, and malformed persisted JSON.
- Exact-head CI run `48482503015` was queued and then running at the time of this ledger update. No local test result is claimed.
- This is a narrow storage prerequisite for the runtime to reconstruct a child report if the child JobEnd succeeded but the delegation report write was interrupted. It does not itself implement child launch, resume, or report reconciliation.


### Durable child-job result lookup slice (2026-12-10, CI confirmed)

- PR #52 from current main: `feature/sqlite-job-result-snapshot`, head `ffeb1eefb7790a6a37a0bb2b9051bfa6cd825422`.
- Adds `Store.JobResult` to retrieve the persisted job status, result JSON, and error. Malformed persisted JSON is rejected rather than passed into recovery logic.
- Tests cover successful terminal results, failed terminal results, missing jobs, and malformed persisted JSON.
- Exact-head CI run `48482503015` completed successfully: changed-file formatting, `go vet ./...`, race-enabled `go test -race ./...`, command builds, and Linux/Darwin/Windows amd64/arm64 cross-builds.
- This is a storage prerequisite for reconstructing a child report if child JobEnd succeeded but report persistence was interrupted. It does not implement child launch, resume, or report reconciliation.


- Follow-up review found that `JobEnd` ignored `json.Marshal` errors. That could mark a job terminal while persisting an empty/invalid result, defeating reliable report reconstruction. PR #52 now propagates result-encoding errors and tests that an unencodable result does not transition the job out of running. The updated exact-head run `48482941146` is still in progress; the earlier head's green CI does not validate this follow-up yet.


### Durable child-job result lookup slice (2026-12-10, follow-up CI confirmed)

- PR #52 latest head `9eeb7d808b4b7832f5e4dba9c1a10b638a880f72` completed exact-head GitHub Actions run `48482941146` successfully.
- All seven jobs passed: changed-file formatting, `go vet ./...`, race-enabled `go test -race ./...`, command builds, and Linux/Darwin/Windows amd64/arm64 cross-builds.
- The follow-up `JobEnd` fix is therefore validated: JSON serialization errors are returned before the database update, and the regression test confirms an unencodable result does not mark the job terminal.
- Runtime recovery can now read the durable child status/result/error through `JobResult`; the runtime must still check the status and reconstruct/validate the report before deciding whether to launch or resume a child.
- PR #46 remains independently validated at head `256f544981495fd9e7675d6e0761a5f5bc3edb00` (run `48478467276`); PR #51 remains validated at head `a1f1f85ace14fb3ee0ef5c6c5a2845cf530a4017` (run `48476187033`). PR #44 remains validated at head `e611f645ac0cd33046d83de2dfd80afdf597de5b` (run `48352677319`).
- Source review confirms the contract validator enforces task identity, assignment, dependencies, budgets, and report shape. It intentionally does not detect dependency cycles; runtime plan conversion must validate the complete dependency graph before persisting or launching tasks. This remains an explicit integration guard.
- No PR was merged and `main` remains unchanged. CI success is not local acceptance or real-model end-to-end acceptance.


### Delegation dependency-graph validation (2026-12-10)

- Extended PR #46 (feature/multi-agent-contract-v1-main) with delegation.ValidateGraph, which first applies the bounded contract validator and then converts task dependencies to the canonical dag.New validator. This rejects cycles before persistence or child launch without duplicating DAG cycle-detection logic.
- Added tests for a valid dependency chain, a two-node cycle, and task-count enforcement.
- Latest head: f5e83ba0f75ab043de594eb99164c1c5f5d082fc. No exact-head Actions run was visible at the time of this update; validation is pending. No local Go test is claimed.
- PR #46 remains Draft/Open/Unmerged. Its runtime launch/tool wiring is still out of scope; this change only closes the plan graph-validation gap.



### Multi-Agent graph validation CI confirmed (2026-12-10)

- PR #46 latest head `f5e83ba0f75ab043de594eb99164c1c5f5d082fc` completed exact-head GitHub Actions run `48488077630` successfully. All seven jobs passed: formatting, `go vet ./...`, race-enabled `go test -race ./...`, command builds, and Linux/Darwin/Windows amd64/arm64 cross-builds.
- This closes the dependency-graph validation slice: cyclic delegation plans are rejected through the canonical DAG validator before runtime persistence/launch.
- Rechecked PR #44, #51, and #52 metadata: all remain open, Draft, unmerged, and based on main `e3239da`; their previously recorded exact-head CI results remain the available evidence. No merge or mainline change occurred.
- Runtime source review reconfirmed that the current generic `buildExecutor` only builds registered Agent runners and cannot inject a parent-only delegation tool. The child path also cannot call the existing `runDAG` unchanged because it always allocates a new Job ID and calls `JobStart`, while `EnsureDelegatedJob` already materializes the reserved child row. Runtime needs an explicit existing-job execution path, not a second JobStart.
- The next implementation must preserve the boundary: parent conversation is one resumable `main` step; each child is a separate durable job with its own `main` step; parent-only delegation capability is injected into the parent runner on both initial run and Resume; ordinary DAG Steer semantics remain unchanged.
- Before launch, runtime must enforce a fixed task-count and concurrency cap, verify each Agent definition and its tool allowlist, validate the full dependency graph, and reject unsupported context references rather than silently ignoring them.
- CI success remains distinct from integration review, local acceptance, and real-model end-to-end acceptance. No PR was merged and `main` remains unchanged.



### Invocation-scoped Agent tool construction (2026-12-10)

- Opened Draft PR #53 from `feature/runtime-agent-tool-injection-main`, based directly on main. Latest head `1f1e737f96adf82c70de297fa10fe6e56b8fdf46`.
- Added `buildAgentWithExtraTools`: invocation-scoped tools are combined with the selected AgentDef's registered tools without mutating the global plugin Slot registry. Existing `buildAgent` remains the no-extra-tools path.
- The helper rejects blank/mismatched tool identities and collisions, and refuses to expose any tool without a durable event log. Regression tests assert the injected capability is present on the parent Agent, absent from a separately built child Agent, and absent from the global Slot registry.
- Exact-head GitHub Actions run `48489633993` has started; all seven jobs were queued or in progress at the last check. No CI pass is claimed yet.
- This is only the capability-injection seam. It does not implement delegation execution, child scheduling, persistence integration, or recovery. The temporary implementation branch based on PR #44 was not used for the PR; #53 is independently based on main to avoid duplicating the reliability integration diff.
- No PR was merged and `main` remains unchanged.
