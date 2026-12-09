# Loom Project Progress

Last updated: 2026-12-09

This ledger records repository-verifiable progress. A task is not marked complete merely because it was discussed or drafted. Code completion, commit creation, CI validation, review, merge, and local acceptance are tracked separately.

## Current baseline

- Default branch: `main`
- Baseline commit inspected: `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`
- The baseline currently does not contain this ledger; this document is being introduced on a documentation branch.
- No pull request has been merged as part of this work.

## Workstreams

| Work item | Status | Evidence / next action |
|---|---|---|
| Baseline architecture and risk audit | Documented on audit branch | See `docs/BASELINE_AUDIT_2026-12-09.md`; audit branch is separate from main |
| Replay completion persistence failure | Implemented on PR branch; CI passed | PR #32, head `2c4a3a36d08b0d176203facd8e1bd825d82ee11a`; run 48206340158 success; open Draft, not merged |
| JobEnd terminal persistence errors | Implemented on PR branch; CI passed | PR #34, head `409ddaa66add1ba236e1778f9686e2cf617c2a8b`; run 48208087625 success; open Draft, not merged |
| Atomic DAG plan persistence | Implemented on PR branch; CI pending | PR #36, latest head `c3384a411164bba6fd04ced2256a4e6f52db9757`; SQLite transaction, insert-missing semantics, conflict/extra-row checks, completeness marker, failure-injection rollback test. Draft, not merged. Earlier run 48213990063 failed because SQL schema comments used `//`; corrected on latest head. Run 48214276883 passed for exact SHA `c3384a411164bba6fd04ced2256a4e6f52db9757`. PR remains Draft, not merged |
| DAG plan completeness on Resume | Implemented on PR branch; CI pending | PR #36 adds `dag_plans` marker validation before Resume reconstruction. Legacy jobs without markers remain on the prior compatibility path. Draft, not merged |
| Tool side-effect outcome-unknown recovery | Audited; design decision required before implementation | `kernel/session.execTool` invokes `Tool.Fn` before its deferred `LogToolCall`. If the side effect completes but the event append fails or the process exits, Replay sees an incomplete tool round and can call the tool again. `Tool.Idempotent` / `Irreversible` are declared but this recovery path does not consult them. Safe next step: persist a durable attempt-start event before invoking the tool; treat an unmatched start as outcome-unknown and fail closed, preserving old `tool_call` event replay. A user-facing reconciliation path is still needed before any automatic retry policy |
| Context / Memory lifecycle | Not started in this reliability pass | Revisit after Harness reliability work |

## Verification rules

1. Record the exact commit SHA for every code change.
2. Record CI only when a workflow run exists for that exact SHA and the relevant event.
3. A successful PR workflow does not mean the PR is merged.
4. Do not merge PRs without explicit user authorization.
5. Do not claim local tests were run unless they were actually executed in a local or CI environment.
6. Preserve compatibility with existing SQLite databases and historical session/event records.

## Current execution sequence

1. Complete DAG plan persistence design and failure-injection tests.
2. Implement transactional bulk plan persistence without overwriting already-progressed steps.
3. Define how Resume distinguishes complete new plans from legacy/incomplete plan records.
4. Design tool-attempt outcome-unknown semantics and backward-compatible replay behavior.
5. Return to Context / Memory lifecycle review.
