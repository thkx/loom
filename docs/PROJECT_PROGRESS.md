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
| Replay completion persistence failure | Implemented on PR branch; CI passed | PR #32, head `2c4a3a36d08b0d176203facd8e1bd825d82ee11a`; run 48206340158 success; open Draft, not merged; Prior equivalent head `66c5ccf4e3bdbd24fa8f790ae3c10d624fe893cc` passed full CI run 48220532494; clean one-commit PR #38 is being revalidated on its own exact SHA |
| JobEnd terminal persistence errors | Implemented on PR branch; CI passed | PR #34, head `409ddaa66add1ba236e1778f9686e2cf617c2a8b`; run 48208087625 success; open Draft, not merged |
| Atomic DAG plan persistence | Implemented on PR branch; CI pending | PR #36, latest head `c3384a411164bba6fd04ced2256a4e6f52db9757`; SQLite transaction, insert-missing semantics, conflict/extra-row checks, completeness marker, failure-injection rollback test. Draft, not merged. Earlier run 48213990063 failed because SQL schema comments used `//`; corrected on latest head. Run 48214276883 passed for exact SHA `c3384a411164bba6fd04ced2256a4e6f52db9757`. PR remains Draft, not merged |
| DAG plan completeness on Resume | Implemented on PR branch; CI pending | PR #36 adds `dag_plans` marker validation before Resume reconstruction. Legacy jobs without markers remain on the prior compatibility path. Draft, not merged |
| Tool side-effect outcome-unknown recovery | Implemented on PR branch; CI revalidation in progress | PR #38, current branch head `60cfb4ac08593b599404a7dd5bbd846ea713e15e`; durable `tool_attempt_started` before Fn, executed/completed distinction, typed recovery-blocked propagation that suppresses automatic replan, fail-closed replay, partial parallel result preservation, explicit reconciliation CLI and audit event. Follow-up fixes preserve legitimate empty tool results, require durable event storage for tool-enabled orchestrated agents, and show attempt start timestamps in reconciliation listing. Draft, not merged. Exact-head CI run `48240949550`: formatting and vet passed, six cross-build jobs running/passed so far, race test in progress. Previous run `48240727174` failed only because a Plan Mode test fixture omitted the now-required event backend; fixture corrected on current head. |
| Context / Memory lifecycle | Not started in this reliability pass | Revisit after Harness reliability work |

## Verification rules

1. Record the exact commit SHA for every code change.
2. Record CI only when a workflow run exists for that exact SHA and the relevant event.
3. A successful PR workflow does not mean the PR is merged.
4. Do not merge PRs without explicit user authorization.
5. Do not claim local tests were run unless they were actually executed in a local or CI environment.
6. Preserve compatibility with existing SQLite databases and historical session/event records.

## Current execution sequence

1. Finish exact-head CI validation for PR #38 and resolve any remaining failures.
2. Complete the event-log-unavailable and operator-reconciliation safety review.
3. Recheck PR #36 DAG plan persistence and Resume behavior against its exact current head.
4. Return to Context / Memory lifecycle review after execution and recovery reliability are verified.
