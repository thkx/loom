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
| Replay completion persistence failure | Implemented; exact-head CI passed | PR #32, head `2c4a3a36d08b0d176203facd8e1bd825d82ee11a`; run `48206340158` succeeded; Draft, open, unmerged. The same behavior and regression test are also preserved in PR #38 to avoid a later overlapping DAG change reverting this fix |
| JobEnd terminal persistence errors | Implemented on PR branch; CI passed | PR #34, head `409ddaa66add1ba236e1778f9686e2cf617c2a8b`; run 48208087625 success; open Draft, not merged |
| Atomic DAG plan persistence | Implemented; exact-head CI passed | PR #36, head `c3384a411164bba6fd04ced2256a4e6f52db9757`; SQLite transaction, insert-missing semantics, definition conflict and extra-row checks, completeness marker, failure-injection rollback test. Exact-head run `48214276883` passed (`go vet`, race tests, command build, six cross-builds). PR remains Draft, open, and unmerged |
| DAG plan completeness on Resume | Implemented; exact-head CI passed | PR #36 validates the atomic plan marker before Resume reconstructs a DAG; legacy jobs without markers remain on the compatibility path. Covered by the same exact-head run `48214276883`. Draft, not merged |
| Tool side-effect outcome-unknown recovery | Implemented; integration hardening exact-head CI passed | PR #38, head `85b2d48075dc7d59cc4f683ecf072df06d86d776`. Includes durable tool-attempt starts, unknown-outcome replay blocking, operator reconciliation CLI/audit trail/timestamps, durable-log requirement for tool-enabled orchestrated agents, empty-result preservation, preservation of PR #32's replay-completion persistence fix, and a separate persistence-blocked sentinel that prevents replanning after successful execution cannot be saved. Reconciliation methods isolated in `app_reconcile.go` to reduce overlap with PR #34. Exact-head run `48242063000` succeeded: formatting, vet, race tests, command build, and all six cross-builds. PR remains Draft, open, and unmerged. |
| Retrieval evaluation harness | Implemented; exact-head CI passed | PR #39, latest head `e4ee96bc10c1c9078c3d2425ea0e0ff25d6a84d1`; run `48251722364` succeeded (formatting, vet, race tests, command build, six cross-builds). Deterministic task-derived set across eight Loom engineering topics reports Precision@3 / Recall@3 / MRR@3 and rejects workspace leakage. `docs/MEMORY_RETRIEVAL_EVAL.md` defines how to build a user-approved local real-history set without committing private session data. This is a smoke/regression set, not a semantic benchmark. PR remains Draft and unmerged.
| Artifact read and metadata search APIs | Implemented; exact-head CI passed | PR #31, head `1c25ad8fcb22d0a560cded742a0949f8ccf1ae4f`, stacked on `feature/raw-artifact-store-v1`; exact-head run `48185891555` passed all 8 jobs (formatting, vet, race tests, command build, native macOS runtime tests, and six cross-builds). `ReadArtifact` requires an explicit positive byte limit, checks stored/actual BLOB length, verifies SHA-256, and resolves refs within the requested workspace. `SearchArtifacts` returns provenance metadata only and never reads Blob payloads; result count is capped at 100, but scan work remains proportional to workspace provenance rows. PR remains Draft, open, and unmerged; review integration with PR #29's artifact baseline before any merge.
| Natural-language lexical fallback | Implemented; exact-head CI passed | PR #40, latest head `7d495ca281876a95d5152c03d6a43bb67a716136`; run `48274835474` succeeded: formatting, vet, race tests, command build, and six cross-builds. Preserves strict AND first, then bounded pairwise matching (at least two distinct terms), capped at 12 terms. CJK runs are split into overlapping trigrams for Chinese/Japanese/Korean queries without spaces; long queries are sampled across their span. Regression coverage includes English natural-language retrieval, the unrelated `Redis vector database` negative case, and a CJK natural-language query with a one-overlap decoy. PR remains Draft, open, and unmerged.
| Context / Memory lifecycle | Existing implementation audited; quality decision still open | Main baseline `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` already has raw `session_events`, workspace-scoped SQLite FTS5/trigram over a separate redacted projection, provenance IDs, adjacent-event expansion, deduplication, response budget, retrieval trace, and a read-only `memory_search` tool. No embedding/vector database is present. Current deterministic query tests prove basic lexical/scope behavior, not broad semantic precision/recall. Remaining gaps documented in `docs/MEMORY_RAW_RAG.md`: real-task retrieval evaluation, token-aware budgeting, artifact capture, retention/deletion lifecycle, and raw-at-rest encryption/export protection. Do not add embeddings or a vector service until measured lexical recall gaps justify it. |

## Integration notes

- PRs #32, #34, #36, and #38 are all open Draft PRs targeting the same baseline `main` commit `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`; each has a successful workflow for its current exact head and currently reports GitHub mergeability as clean against main.
- They touch some of the same files. PR #38 now carries PR #32's replay-completion persistence fix and regression test. Its reconciliation methods were moved into `app_reconcile.go` to reduce insertion-point overlap with PR #34.
- Suggested integration order if/when explicitly authorized: #34 (terminal JobEnd persistence), #32 (replay completion persistence), #36 (atomic plan persistence/Resume marker), then #38 (unknown tool outcomes and persistence-blocked replan guard). Re-check mergeability and exact-head CI after each integration.
- No PR has been merged. Do not infer merge authorization from passing CI or a clean mergeability state.

## Verification rules

1. Record the exact commit SHA for every code change.
2. Record CI only when a workflow run exists for that exact SHA and the relevant event.
3. A successful PR workflow does not mean the PR is merged.
4. Do not merge PRs without explicit user authorization.
5. Do not claim local tests were run unless they were actually executed in a local or CI environment.
6. Preserve compatibility with existing SQLite databases and historical session/event records.

## Current execution sequence

1. Finish the cross-PR integration review and preserve the suggested ordering above; do not merge without explicit authorization.
2. Once reliability changes are integrated, run a single exact-mainline validation pass and verify existing SQLite/legacy event-log compatibility.
3. PR #39's task-derived retrieval smoke set is green on its exact head. PR #40's bounded lexical fallback and CJK extension are green on exact head `7d495ca` (run `48274835474`). Both PRs remain Draft/unmerged.
4. After PR #40's exact-head CI, inspect the measured behavior and continue the lexical evaluation. Only with an explicitly user-approved sanitized local export, build the real-history labelled evaluation described in `docs/MEMORY_RETRIEVAL_EVAL.md`; do not commit private session data.
5. Use measured recall/precision and failure categories to decide whether lexical FTS is enough. Keep embeddings/vector storage deferred unless evidence shows a concrete gap.
6. Treat artifact lifecycle, retention/deletion, and raw-at-rest protection as separate R1 decisions rather than expanding the retrieval engine speculatively.
