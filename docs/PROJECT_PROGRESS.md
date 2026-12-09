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
| Atomic DAG plan persistence | Implemented; exact-head CI passed | PR #36, head `c3384a411164bba6fd04ced2256a4e6f52db9757`; SQLite transaction, insert-missing semantics, definition conflict and extra-row checks, completeness marker, failure-injection rollback test. Exact-head run `48214276883` passed (`go vet`, race tests, command build, six cross-builds). PR remains Draft, open, and unmerged |
| DAG plan completeness on Resume | Implemented; exact-head CI passed | PR #36 validates the atomic plan marker before Resume reconstructs a DAG; legacy jobs without markers remain on the compatibility path. Covered by the same exact-head run `48214276883`. Draft, not merged |
| Tool side-effect outcome-unknown recovery | Implemented on PR branch; integration hardening CI in progress | PR #38, current head `016ae041527b6e434c2b7bbbe60cf69a3f2527c6`. Includes durable tool-attempt starts, unknown-outcome replay blocking, operator reconciliation CLI/audit trail/timestamps, durable-log requirement for tool-enabled orchestrated agents, empty-result preservation, and suppression of automatic replan for both unknown side effects and successful steps whose persistence fails. Ported PR #32's replay-completion persistence fix and regression test to prevent the later branch from reverting it; moved reconciliation methods into `app_reconcile.go` to reduce overlap with PR #34's terminal-job persistence changes. Exact-head run `48241838311`: formatting, vet, and six cross-builds passed; race tests still running. Previous exact-head run `48240949550` passed before these integration additions. PR remains Draft, open, and unmerged. |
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
