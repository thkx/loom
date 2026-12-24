# P7-C — Selective Consolidation Plan

> Status: ACTIVE (opened 2026-12-24 after P7-B closure).  
> Code baseline: PR #126 `bd6ee42ff7c92db1ae3ecc57a25ae823e5e49f65`.  
> Scope: provider-independent candidate and policy core first. No paid Provider calls, no automatic destructive consolidation, and no retrieval-ranking changes in the initial slice.

## Objective

Reduce redundant or overlong derived memory without turning similarity into truth, silently losing critical facts, or making provenance unrecoverable.

P7-C is not “summarize everything.” It is a selective, evidence-preserving lifecycle operation. Consolidation is justified only when it improves durable utility or relieves a measured storage/context pressure while preserving the information needed by future tasks.

## Stage separation

The implementation must keep these stages explicit and independently testable:

1. **Trigger / admission:** decide whether a consolidation pass is warranted (repeated recurrence, explicit user pin/request, or measured budget pressure). No per-turn model call.
2. **Candidate generation:** nominate potentially related records using deterministic, bounded signals. This stage may have false positives; it cannot merge, delete, or rewrite.
3. **Eligibility / safety screening:** reject candidates across workspaces, incompatible kinds, non-current lineage heads, protected records, invalid provenance, unresolved correction/conflict state, or records with critical details that the proposed operation cannot preserve.
4. **Decision:** deterministic policy may accept only exact duplicates. Any semantic merge/refine decision is a separate model-assisted proposal, with structured output and explicit validation. Model output is untrusted input.
5. **Application:** append a new derived-memory revision with complete source union and supersession parents. Never mutate prior rows. Erasure and source lifecycle semantics from P7-B remain authoritative.
6. **Post-check:** validate provenance, critical-fact preservation, chronology, size effect, and lineage. Reject the whole operation if any invariant fails.

Candidate output must explain why each pair/group was nominated (shared terms, recurrence, or another measured signal) and expose the signal values. It must not label a candidate “duplicate” or “safe to merge.”

## Candidate generation: initial deterministic slice

Start with a pure Go implementation and no database/index schema changes:

- Input is an explicit bounded set of active current lineage heads from one workspace.
- Enforce a hard maximum input count and content-byte budget at the API boundary; fail closed on overflow rather than silently sampling.
- Normalize only for candidate comparison: Unicode-aware case folding and whitespace normalization. Preserve original content unchanged.
- Use bounded lexical features (distinct normalized terms and/or CJK trigrams) to nominate pairs. Do not use stop-word-only overlap; require at least two informative shared features unless an exact duplicate path applies.
- Keep candidate generation deterministic: stable ordering, stable tie-breaks, explicit thresholds, and no wall-clock dependency.
- Avoid all-pairs growth beyond the configured small batch limit. If the bounded input cannot be processed safely, return a typed limit error.
- Keep source IDs, timestamps, numeric literals, URLs, code identifiers, and negation terms available as protected features. Candidate generation must not strip these from the underlying records.

The first slice should report candidate pairs and evidence only. It must not create merged records, alter retrieval, or persist scores. Thresholds are provisional policy constants and must be calibrated against labelled data before enabling automatic semantic consolidation.

## Eligibility and protection rules

A candidate group is ineligible if any of the following holds:

- workspace mismatch or invalid/missing source lineage;
- incompatible MemoryKind unless an explicit reviewed mapping exists;
- any record is retracted, provenance-incomplete, or not a current lineage head;
- unresolved correction, contradiction, or supersession relationship;
- user-pinned/protected record without an explicit operation that preserves the pin;
- candidate contains exact numbers, dates, URLs, paths, identifiers, API names, code symbols, negation, or conditional language that the proposed result cannot preserve exactly;
- candidate group exceeds byte/token/record limits;
- a merge would cross source-erasure boundaries or make an erased source's content reappear.

Critical details are not merely a string blacklist. The deterministic first pass should conservatively detect structured literals and preserve them verbatim; uncertain cases are rejected for semantic compression, not guessed safe.

## Decision policy

- Exact byte-identical duplicate merge remains the P7-B deterministic operation.
- Lexical similarity is only a candidate signal.
- No semantic merge is accepted solely from a similarity score, recurrence count, model confidence, or a single LLM response.
- Model-assisted proposals must return structured content plus explicit source-to-output coverage, preserved literals, uncertainty, and rationale. Validate schema and facts in Go.
- Any unsupported claim, omitted protected literal, contradictory source, or provenance mismatch rejects the proposal.
- If the model is unavailable or returns malformed output, preserve all inputs and continue without consolidation.
- Real Provider calls are not part of CI and require separate explicit user approval before any paid invocation.

## Storage and budget policy

Keep the three budgets separate:
1. working-context token budget (actual tokenizer measurement required before token claims);
2. derived-memory serialized bytes and record count (already available in P7-B);
3. raw evidence archive retention/storage (not a consolidation target).

Budget pressure may trigger candidate generation; it does not authorize eviction or merge. No arbitrary default quotas, auto-pruning, or source deletion are introduced in P7-C.

## P7-C acceptance gates

- deterministic candidate generation has bounded complexity, stable ordering, explicit evidence, and overflow rejection;
- tests cover English and CJK lexical candidates, exact duplicates, generic/stop-word-only overlap, negation and numeric/URL/code-literal preservation, cross-workspace isolation, non-current heads, invalid provenance, and input limits;
- candidate generation cannot mutate inputs or write persistence;
- safety screening rejects protected, conflicting, incomplete, or non-current records;
- deterministic exact-duplicate behavior remains unchanged;
- model-assisted proposal validation is provider-independent and uses fake outputs in CI;
- append-only application preserves all source refs and parent links and cannot resurrect erased content;
- no retrieval ranking changes or paid Provider calls are included without separate evidence and approval.

## Explicitly deferred

- Embeddings/vector database, graph database, Redis, or a separate memory service.
- Always-on or per-turn consolidation.
- Autonomous deletion/eviction based on score.
- Production model selection, provider routing, paid calls, and latency/cost tuning.
- Ranking decay/importance/confidence calibration (P7-E).
- Versioned derived-memory archive export/import and correction UI (P7-D).

## First implementation sequence

1. Add pure candidate data types and bounded deterministic lexical nomination.
2. Add eligibility/protection checks and structured rejection reasons.
3. Add tests and a small synthetic labelled candidate fixture set.
4. Review false-positive/false-negative behavior before implementing any semantic decision interface.
5. Only then define a model proposal contract and append-only apply path.

## Implementation progress — 2026-12-24

The first two provider-independent slices are implemented on PR #126:

1. **Bounded candidate nomination**: stable lexical candidates with English tokens and CJK trigrams, exact-content evidence, protected literals, source provenance, superseded-record exclusion, and fail-closed record/input limits.
2. **Eligibility screening**: validates nominated evidence and requires an explicit complete policy snapshot for current lineage heads, source availability, user protection, and unresolved corrections/conflicts. Eligibility means review-only; it is not merge approval.

A follow-up hardening slice adds NFKC + Unicode full case-fold + whitespace normalization for comparison features only. Stored memory content remains unchanged. The input byte budget now includes record identity/type/status/revision/timestamps, supersession IDs, and source metadata, not only content.

Current code head: `d35e9f751945e359f00dcc814509cd526c837b6e`. The preceding exact head `e31fb61666129f7b44e7a1715e38bf994696cd84` passed both Linux Bubblewrap and macOS Seatbelt host-runtime jobs; its Standard Go gate failed only because of import formatting, which was corrected in the current head. Exact-head Standard validation for `d35e9f7` has not yet been observed. Do not treat these slices as fully accepted until exact-head CI completes.

Review caveats retained for the next integration slice:
- `PolicySnapshotComplete` is a caller assertion, not proof. The future storage caller must build it from authoritative, complete workspace lineage, pin/correction state, and source-store results.
- Current-head IDs must not be inferred from the bounded candidate batch.
- No model proposal, SQLite apply path, retrieval-ranking change, or automatic merge/delete exists yet.

## Proposal validation slice — 2026-12-24

A provider-independent proposal validator has now been added to PR #126:

- Re-screens the candidate against the supplied complete policy snapshot; an ineligible pair cannot proceed.
- Requires a new active derived-memory ID, same workspace and memory kind, exact two-parent supersession, and the next revision number.
- Requires proposal chronology not to precede either input's latest update.
- Requires the exact deterministic union of source references, including immutable observed timestamps.
- Re-extracts protected literals from proposed content and rejects dropped numbers, identifiers, URLs, negation, and conditional markers.
- Performs no model call, database write, mutation, or automatic merge.

Tests cover accepted proposals, dropped protected literals, provenance/lineage tampering, ineligible candidates, and input immutability.

Current proposal-validation code head: `5eb0915c9af481c2a28f40fd8cbf1c79bde3db4f`. Exact-head CI and host-runtime validation are pending. This validator is not an apply path. The future transactional apply must re-check that both inputs are still current heads and policy/source state has not changed at commit time; validation against an earlier snapshot alone cannot prevent a race.
