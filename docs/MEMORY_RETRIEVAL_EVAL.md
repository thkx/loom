# Memory retrieval evaluation

## Purpose

The current SQLite FTS5/trigram implementation has deterministic regression coverage, but that is not yet evidence of semantic retrieval quality. This evaluation separates three questions:

1. **Safety and scope:** does retrieval stay inside the requested workspace and return traceable evidence?
2. **Lexical effectiveness:** does the current query formulation retrieve the expected source events and rank them near the top?
3. **Semantic effectiveness:** can natural task descriptions retrieve evidence when they do not reuse the source's exact vocabulary?

The automated test `plugins/store/sqlite/memory_retrieval_eval_test.go` is a small, deterministic task-derived smoke set. It exercises real Loom engineering topics (unknown tool outcomes, DAG resume, redacted projections, WAL recovery, terminal job persistence, index rebuild, workspace isolation, and RAW-RAG provenance), with an unrelated decoy and a duplicate relevant topic in another workspace. It is deliberately not described as a benchmark over private production history. It logs aggregate Precision@3/5, Recall@1/3/5, MRR@5, and empty-result rate; only Recall@3 and workspace isolation are hard assertions.

## Metrics

For each query, the test records:

- **Recall@3:** whether the expected evidence appears in the first three results.
- **Precision@3:** one expected relevant event divided by the fixed cutoff of three, even when fewer than three results are returned; this keeps the smoke score comparable across queries.
- **MRR@5:** reciprocal rank of the expected event within the first five results; a miss contributes zero.

Workspace leakage is a hard failure, not a metric trade-off. The current smoke test requires Recall@3 = 1.0. Its scores should be treated as a regression signal only; the corpus is small and queries intentionally share vocabulary with the target records.

## Next evaluation against real session history

Do not copy private session logs into the repository or CI fixtures. Build the next dataset from a user-approved, locally exported sample:

1. Select a modest sample of completed Loom tasks across different project areas and task types.
2. Remove secrets and personal/business-sensitive content before annotation; preserve stable synthetic IDs and enough surrounding text to test retrieval.
3. Write task-shaped queries without looking at the indexed payload wording where practical.
4. Have a human label relevant event IDs, partially relevant context, and hard negatives. Keep labels separate from the query corpus.
5. Run the same query set against the current lexical retriever and record Recall@1/3/5, Precision@3/5, MRR, empty-result rate, and workspace leakage.
6. Inspect misses by category: vocabulary mismatch, short query, AND-query overconstraint, redaction removing useful terms, missing artifact content, or ranking failure.

A practical first sample is 20–30 queries over 50–100 events, with at least a few queries deliberately phrased as paraphrases. The goal is to discover repeatable failure modes, not to produce a statistically representative research benchmark.

## Decision gates

- Keep FTS-only if task-shaped queries retrieve the needed evidence reliably and misses are explainable/fixable through query construction or modest lexical ranking changes.
- Consider query expansion or hybrid lexical retrieval if paraphrase misses are frequent but the relevant words exist in the source corpus.
- Consider embeddings only if a labelled evaluation shows a material semantic-recall gap that lexical/query-expansion approaches cannot close at acceptable latency and complexity.
- Consider artifact indexing separately if relevant evidence is absent because files/patches/reports never entered `session_events`. Embeddings cannot retrieve content that was never captured.
- Do not call rune-count limits “token budgets”; measure actual model-token consumption before implementing tokenizer-aware packing.

## Current known limits

- `trigramMatchQueries` first tries a bounded strict AND query, then only when it returns no evidence uses a bounded pairwise-AND fallback. This improves lexical recall without accepting a single generic matching word.
- CJK runs are split into overlapping trigrams; queries with no usable trigram terms retain a bounded workspace-scoped substring fallback. None of these paths is semantic matching.
- BM25 orders lexical matches; current retrieval does not incorporate task state, artifact type, explicit recency weighting, or user feedback.
- The memory response budget counts Unicode runes, not model tokens.
- Session-event retrieval cannot find relevant file artifacts that were never captured in the event log.

These are hypotheses to test against labelled misses, not a mandate to add more ranking machinery now.
