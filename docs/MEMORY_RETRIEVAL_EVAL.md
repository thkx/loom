# Memory retrieval evaluation

## Purpose

The current SQLite FTS5/trigram implementation has deterministic regression coverage, but that is not yet evidence of semantic retrieval quality. This evaluation separates three questions:

1. **Safety and scope:** does retrieval stay inside the requested workspace and return traceable evidence?
2. **Lexical effectiveness:** does the current query formulation retrieve the expected source events and rank them near the top?
3. **Semantic effectiveness:** can natural task descriptions retrieve evidence when they do not reuse the source's exact vocabulary?

The automated test `plugins/store/sqlite/memory_retrieval_eval_test.go` is a small, deterministic task-derived smoke set. It exercises real Loom engineering topics (unknown tool outcomes, DAG resume, redacted projections, WAL recovery, terminal job persistence, index rebuild, workspace isolation, and RAW-RAG provenance), with an unrelated decoy and a duplicate relevant topic in another workspace. It is deliberately not described as a benchmark over private production history. It logs aggregate Precision@3/5, Recall@1/3/5, MRR@5, and empty-result rate; only Recall@3 and workspace isolation are hard assertions.

## Metrics

For each query, the smoke test records:

- **Recall@1/3/5:** whether the single expected evidence event appears within each cutoff.
- **Precision@3/5:** the single expected relevant event contributes 1/k when it appears within the first k results, using the fixed cutoff denominator even when fewer than k results are returned.
- **MRR@5:** reciprocal rank of the expected event within the first five results; a miss contributes zero.
- **Empty-result rate:** the fraction of queries that return no evidence.

These are single-label smoke metrics. The separate local labelled-dataset protocol below supports multiple relevant events and uses macro-averaged per-query precision, recall, and reciprocal rank.

Workspace leakage is a hard failure, not a metric trade-off. The current smoke test requires Recall@3 = 1.0. Its scores should be treated as a regression signal only; the corpus is small and queries intentionally share vocabulary with the target records.

## Next evaluation against real session history

Do not copy private session logs into the repository or CI fixtures. Build the next dataset from a user-approved, locally exported sample:

1. Select a modest sample of completed Loom tasks across different project areas and task types.
2. Remove secrets and personal/business-sensitive content before annotation; preserve stable synthetic IDs and enough surrounding text to test retrieval.
3. Write task-shaped queries without looking at the indexed payload wording where practical.
4. Have a human label typed SessionEvent/Artifact evidence aliases, partially relevant context, and hard negatives. Keep labels separate from the query corpus.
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

## Local labelled dataset contract

Keep the labelled evaluation set outside the repository and CI. Use UTF-8 JSON Lines (one query record per line) so it can be reviewed and processed without introducing a database or benchmark framework. A record has this shape:

```json
{
  "query_id": "q-001",
  "workspace_id": "ws-a",
  "query": "Find the evidence explaining why an unknown tool outcome must not be retried automatically.",
  "relevant_evidence": [
    {"kind": "session_event", "id": "evidence-001"},
    {"kind": "artifact", "id": "evidence-002"}
  ],
  "partially_relevant_evidence": [
    {"kind": "session_event", "id": "evidence-003"}
  ],
  "hard_negative_evidence": [
    {"kind": "artifact", "id": "evidence-009"}
  ],
  "category": "paraphrase",
  "split": "evaluation"
}
```

Contract:

- `query_id` is unique and stable within a dataset version.
- `workspace_id` is a synthetic workspace alias, never a real customer/project name.
- Each evidence label is a typed pair: `kind` (`session_event` or `artifact`) plus a stable synthetic `id` alias. Keep the `(kind, alias)` to real source mapping in a separate local-only adapter/file; never commit it. The same alias string may be reused for different source kinds because the kind is part of identity.
- `relevant_evidence` contains every typed evidence item judged directly useful for answering the query. Do not label only the expected top result when multiple events are genuinely relevant.
- `partially_relevant_evidence` records useful context that does not independently answer the query. Report this separately; do not silently count it as fully relevant.
- `hard_negative_evidence` identifies plausible but non-answering evidence, especially same-vocabulary items from the same workspace. A hard negative must not also appear in either relevant set.
- `category` describes the query style or known challenge (for example `literal`, `paraphrase`, `short`, `CJK`, `redaction-sensitive`, or `artifact-missing`).
- `split` distinguishes any tuning/development queries from the held-out evaluation queries. Do not tune query rules against the held-out set and then report it as an untouched evaluation.

For a multi-relevant query, calculate Precision@k as the number of fully relevant results in the first k slots divided by k; Recall@k as the number of fully relevant results in the first k divided by the total number of fully relevant labels; and reciprocal rank as the reciprocal of the first fully relevant result's rank (zero when absent). Average per-query scores (macro average) so large workspaces do not dominate. Keep the current one-relevant-event smoke test's simpler assertions distinct from this multi-label protocol.

Every result page must be checked for workspace leakage, including results after the first relevant hit. Leakage is a hard failure even if relevance metrics are high. Record the evaluation commit SHA, query-set version, local corpus snapshot identifier, retrieval/index policy version, cutoffs, and runtime version alongside aggregate output. Keep raw payloads, source mappings, and per-event result excerpts local; share only sanitized queries/labels and aggregate or synthetic-ID diagnostics when needed.

Before running, verify that every label resolves to the same authoritative source kind and declared workspace, and that relevant/partial/hard-negative typed-reference sets are disjoint. Retrieval results are checked against the same authoritative lookup before scoring; adapter-supplied kind/workspace claims are not trusted. Annotation should be based on the source task and surrounding event context, not on whether the current retriever happens to return an event.


## Reproducible local corpus snapshot

The bootstrap command retains the exact private SQLite online-backup snapshot used to discover annotation candidates as `source-snapshot.sqlite` (file mode 0600 inside the private output directory). The private source manifest records its SHA-256. The evaluator requires that snapshot and verifies its digest against the manifest before opening it read-only; it no longer silently evaluates a later copy of the mutable working database. Keep the snapshot, source manifest, and worksheet together in the same private local corpus directory. The snapshot contains the selected Loom database, not just the sampled workspace, so treat it as sensitive local data and never upload or commit it.

Example evaluation invocation:

```sh
loom memory corpus-evaluate -snapshot /path/to/private-memory-corpus/source-snapshot.sqlite -manifest /path/to/private-memory-corpus/source-manifest.private.json -dataset /path/to/anonymous.jsonl -split evaluation -retriever session_event -out /path/to/private-report.json
```
