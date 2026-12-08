# RAW-RAG Retrieval Evaluation

## Purpose

This is a small deterministic regression set for the current SQLite FTS5 trigram retriever. It protects workspace isolation, expected evidence retrieval, and obvious false-positive cases. It is not a semantic-search benchmark and does not establish production retrieval quality.

## Current fixture coverage

The Go test `TestSearchEventsOfflineQuerySet` creates eight event fixtures across two workspaces and evaluates seven queries:

| Scenario | Query | Expected evidence |
|---|---|---|
| Pool saturation diagnosis | `PostgreSQL connection pool` | Pool saturation and pool tuning records |
| WAL checkpoint recovery | `SQLite WAL checkpoint` | WAL checkpoint record |
| SQLite lock retry | `SQLite busy_timeout` | Lock/timeout record |
| Interrupted DAG recovery | `DAG resume retry idempotency` | DAG resume record |
| Sandbox mount permissions | `Docker sandbox permission denied` | Sandbox permission record |
| Workspace isolation | `PostgreSQL connection pool saturation` | Only the matching record in the selected workspace |
| Unrelated query | `Redis vector database` | No records |

The test checks exact expected result sets, duplicate IDs, and macro precision/recall. The current fixture set is intentionally lexically aligned with queries because the implementation is lexical FTS5, not semantic retrieval.

## What the score means

A perfect score means the implementation behaves as expected on these fixtures. It does **not** mean real-world precision/recall is 100%. The corpus is small, authored by the maintainers, and does not model paraphrases, misspellings, multilingual synonymy, large histories, or ambiguous multi-project queries.

The current retriever uses trigram matching with AND semantics for multi-term queries, plus a workspace-scoped substring fallback for short queries. Therefore, a task phrased with different words from the historical evidence can be missed. This limitation should be measured before changing ranking or adding embeddings.

## Next evaluation step

Collect a small, privacy-reviewed set of real engineering tasks and relevant historical event IDs. For each query, record:
- task/query text as originally phrased;
- workspace scope;
- relevant event/artifact IDs judged by a human;
- known hard negatives;
- whether evidence is exact lexical, paraphrased, or multilingual.

Report precision@5, recall@5, MRR, and zero-result rate. Keep raw secrets out of fixtures. Do not add embeddings or automatic context injection solely to improve this synthetic set.
