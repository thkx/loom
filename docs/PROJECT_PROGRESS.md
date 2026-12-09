# Loom Project Progress Ledger

Last updated: 2026-12-09 (UTC)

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
| H-03 | Atomic DAG plan persistence and completeness validation | In progress — failure-injection test awaiting CI | PR #35, branch `test/dag-plan-partial-write`, latest head `865b749f1d13224c010e194f789e2112760a626b`; run #930 was triggered on prior head `4c8a8af0cbe12a0ccfe502e941613e2eb16eb188`; latest head needs its own CI run |
| H-04 | Tool side-effect outcome-unknown recovery contract | Planned | Design separately; preserve historical event replay compatibility; never assume arbitrary external tools are exactly-once |
| H-05 | Resume lock-release error handling and recovery observability | Planned | Revisit after terminal state handling; keep scope narrow |

## Project roadmap

| Stage | Scope | Status | Exit criteria |
|---|---|---|---|
| 0. Baseline audit | Repository inventory, PR/dependency map, current architecture, identity/data boundaries, execution risks | Done | Risks and existing foundations documented with source evidence |
| 1. Harness reliability | Replay, terminal job writes, DAG plan durability, resume correctness, tool side-effect recovery | In progress | Failure paths are covered by tests; persistence ambiguity is explicit; exact-head CI passes |
| 2. Context and memory lifecycle | Session/history model, RAW-RAG boundaries, provenance, retention, import/export, deletion and recovery | Planned | Clear lifecycle and ownership semantics; retrieval choices justified by measured quality |
| 3. Domain capability expansion | Skills, plugins, MCP/tools, browser and external service capabilities | Planned | Capabilities are composable, permissioned, observable, and not hard-coded to coding |
| 4. Personal Workspace | Unified interaction, user context, resource integration, planning, execution, proactive assistance | Planned | A person can delegate real multi-step work and inspect/control the result |
| 5. Team and multi-user collaboration | Identity, ownership, shared/private context, authorization, approvals, audit, collaboration | Planned | Tenant and personal-data boundaries are enforced end-to-end |
| 6. Product surface and ecosystem | Web/CLI/API/SDK, workflows, extension points, onboarding | Planned | Consistent user-facing entry points over the same core execution model |
| 7. Production hardening | Reliability, security model, backup/restore, observability, scaling and operations | Planned | Production requirements are evidence-based and validated without premature infrastructure |

## Decision principles

1. Keep Loom a general autonomous workspace; do not reduce the product to a coding agent or a narrow personal assistant.
2. Distinguish multi-agent execution from multi-user collaboration. They are separate engineering concerns.
3. Treat personal, project, and organization context as separate scopes with explicit access rules.
4. Prefer the smallest verifiable change. Do not add distributed infrastructure, vector databases, or new abstractions without evidence.
5. Review existing code and open PRs before starting parallel work. Avoid duplicate branches and duplicate fixes.
6. Keep implementation, CI validation, merge, and user acceptance as distinct states.
7. Re-evaluate this roadmap when evidence changes; the stage order is a working plan, not an immutable specification.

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
