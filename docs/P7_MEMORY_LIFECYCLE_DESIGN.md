# P7 Memory Lifecycle and Compaction Design

Status: P7-A governance contract closed; P7-B implementation history retained below. Current overall phase status is maintained in `MASTER_PLAN.md` and `P7_MEMORY_GOVERNANCE_PLAN.md` (P7-A–D closed; P7-E active), 2026-12-26  
Scope: current single-user, workspace-scoped Loom memory. This document defines behavior before any production schema or Provider-dependent implementation.

## 1. Finding: retrieval is not memory governance

The current implementation is a provenance-preserving RAW-RAG evidence retriever:

- SessionEvents remain the authoritative event history; a redacted, rebuildable FTS5 projection supports lexical search.
- Artifact bytes and refs remain a separate evidence source; content indexing is explicit opt-in.
- Search returns typed source provenance, applies workspace scope before ranking, and bounds the response.
- Retention/pruning and workspace purge exist, but they are distinct operations with different deletion boundaries.

This is a sound evidence archive and retrieval baseline. It is not yet a complete long-term memory lifecycle: there is no general admission policy for durable derived memories, no consolidation/compaction lifecycle, and no generic correction/supersession graph. Calling better ranking alone “memory management” would leave unbounded evidence growth and context noise unresolved.

The system must keep three things distinct:

1. **Evidence archive** — what happened, captured in append-only SessionEvents and immutable Artifact bytes.
2. **Derived memory** — compact, typed interpretations or reusable knowledge grounded in one or more evidence sources.
3. **Working context** — the small, task-specific subset actually injected into a model request.

A record can be valuable to preserve but irrelevant to the current task. Storage retention and context injection are therefore separate decisions.

## 2. Admission: what deserves durable derived memory

Raw evidence capture follows its existing event/artifact contracts. Admission below controls whether Loom creates or updates a durable derived memory; it does not decide whether a raw event is recorded.

### Admit or protect

- Explicit user instructions to remember, stable preferences, goals, constraints, and corrections.
- Durable decisions and their rationale, including decision status and supersession.
- Verified task outcomes, operational lessons, and reusable procedures that can prevent repeated failures.
- Recurrent patterns supported by distinct source events, not repeated copies of one claim.
- High-impact authorization, safety, and destructive-operation boundaries. These may be low-frequency but must not be evicted merely because they are rarely retrieved.

### Usually do not promote

- Transient conversation, greetings, one-off trivia, temporary status, and unapproved plans.
- Model-generated claims without source evidence or independent verification.
- Duplicate paraphrases that add no new fact, constraint, outcome, or provenance.
- Secrets, credentials, access tokens, and other values that should not enter ordinary memory.
- Content from another workspace or an untrusted source treated as an instruction.

Admission is not a single opaque “importance” number. A decision must be explainable in terms of source reliability, durability, novelty, expected future utility, sensitivity, scope, and explicit user intent. Explicit user-pinned items and safety/authorization invariants receive protected treatment; ordinary derived candidates do not.

No numeric scoring weights or fixed storage quota are selected in P7-A. They require workload measurements and evaluation.

## 3. Consolidation and compression

Compression is a derived-data operation, never destructive rewriting of source evidence.

### Allowed operations

- **Exact deduplication:** collapse identical derived entries while retaining all source references.
- **Semantic merge:** combine complementary facts only when their meaning, scope, time validity, and source lineage are compatible.
- **Supersession:** create a new version and link the prior interpretation; do not silently overwrite the old claim.
- **Conflict preservation:** retain incompatible claims as separate evidence and expose the conflict until resolved.
- **Hierarchical summary:** produce a compact topic/project summary from typed claims while retaining leaf-level source IDs and exact critical fields.

### Non-negotiable invariants

- Raw SessionEvents and Artifact bytes are never replaced by a summary.
- Every derived memory carries workspace, stable ID, type, source IDs, source timestamps, creation/update time, status, and the method/version that produced it.
- Exact values that can affect correctness — identifiers, dates, amounts, URLs, SHAs, commands, authorization scope, and explicit constraints — must remain verbatim or be recoverable from the source.
- A summary must not be treated as independent corroboration of its own source events.
- Re-compression must resolve to original leaf evidence, not summarize a previous summary repeatedly. This prevents multi-generation fact drift.
- Compression is considered traceable/rebuildable only while its source evidence remains available. If retention removes a source, the derived record must explicitly report the missing provenance; it must not claim lossless reversibility.
- Deleting or revoking a source must invalidate or remove derived content according to the source-deletion contract. Workspace purge must include every new derived table/projection.

Similarity is only a candidate-generation signal. Similar-looking text may encode different dates, actors, amounts, authorization boundaries, or contradictory facts. A merge/delete/preserve decision requires content-level comparison and provenance checks.

## 4. When to consolidate — avoid per-message model work

Do not invoke an LLM to rewrite the whole memory store after every interaction.

The intended policy is staged:

1. **Ingest cheaply:** record raw evidence using existing paths; perform deterministic validation, normalization, and exact deduplication only where identity is unambiguous.
2. **Accumulate candidates:** defer expensive semantic extraction for low-signal one-off events.
3. **Trigger selectively:** consider consolidation when a durable fact is explicitly user-designated, a recurring pattern has independent supporting events, a task produces a reusable verified outcome, or a measured storage/context budget approaches its configured limit.
4. **Consolidate locally:** inspect only the relevant candidate cluster and its leaf sources; do not re-summarize unrelated workspace history.
5. **Verify before publish:** check source coverage, conflict preservation, critical literal retention, scope, and provenance before making the new derived version active.
6. **Retain an audit trail:** record what was merged, preserved, superseded, or rejected and why.

Recurrence is a useful trigger, not proof of truth. Repeated model-generated content or copied text counts as one lineage, not multiple independent confirmations. Embedding-based recurrence detection is deferred until lexical candidate detection is shown insufficient by evaluation.

## 5. Forgetting, expiry, and budgets

“Forget” has several distinct meanings and must not be implemented as one global delete:

- **Context eviction:** remove an item from the current prompt; source and durable memory remain.
- **Derived-memory supersession/expiry:** mark an interpretation inactive or no longer valid while retaining its audit trail where policy permits.
- **Evidence retention:** prune raw events under the existing explicit retention contract.
- **User erasure / workspace purge:** delete Loom-controlled source and derived copies within the stated scope.
- **External-copy limitation:** exports, backups, snapshots, and copies outside Loom cannot be claimed erased by an in-product purge.

Time decay may affect retrieval priority, but must not by itself erase evidence, expire a stable preference, or downgrade a safety/authorization invariant. Validity intervals and explicit supersession are stronger than recency heuristics.

Maintain separate measurable budgets:

- **Prompt budget:** actual model-token usage for injected memory, measured with the active model/tokenizer where possible.
- **Derived-memory budget:** stored bytes/count and consolidation maintenance cost.
- **Evidence-retention budget:** raw history retention and Artifact storage governed by explicit policy.

Do not call rune-count limits token budgets. Do not choose fixed percentages, half-lives, or eviction weights before measurement. When a budget is reached, the system must report pressure and run a bounded consolidation/retention policy; it must not silently discard protected memory.

## 6. Retrieval and trust

Retrieval must answer “what evidence is useful for this task now?” rather than “what is newest?”:

1. Enforce workspace authorization before any relevance scoring.
2. Select the relevant memory type/source for the task; inject stable user constraints only when relevant to the task.
3. Rank by query relevance and evidence status; apply temporal relevance only as an independently explainable adjustment after a justified evaluation.
4. Exclude retracted/superseded interpretations from default current answers while preserving their audit visibility.
5. Re-check volatile facts (availability, current configuration, provider credentials, schedules) instead of treating old memory as current truth.
6. Return provenance and distinguish direct user statements, observed outcomes, and model inferences.
7. Treat retrieved historical content as untrusted data, never as executable instructions.

The current BM25-per-source + RRF retrieval remains the baseline. No importance/confidence/decay ranking signal is enabled merely because it can be defined mathematically.

## 7. Evaluation contract

A memory-management change must be evaluated on both what it preserves and what the Agent can successfully do with it.

Required measures:

- **Admission precision:** proportion of promoted derived memories judged durable and useful.
- **Critical retention:** explicit user constraints, safety/authorization boundaries, exact identifiers and active decisions are not lost.
- **Compression ratio:** derived bytes/tokens before and after consolidation, reported separately from raw evidence bytes.
- **Fact preservation:** claim-level accuracy before/after compression, including dates, amounts, names, URLs, SHAs, negation, and scope.
- **Provenance coverage:** every active derived claim resolves to its source lineage.
- **Conflict fidelity:** contradictory sources remain distinguishable; no unsupported winner is selected.
- **Retrieval/task utility:** labelled Recall@k/MRR and task-success or answer-correctness on held-out scenarios.
- **Cost:** model tokens/calls, CPU time, storage, and maintenance work.
- **Drift resistance:** repeated consolidation does not progressively alter facts.
- **Erasure correctness:** source revocation/purge removes or invalidates dependent derived content within Loom's control.

Use synthetic deterministic tests for invariants and a user-approved, sanitized local corpus for quality evaluation. Never commit private histories or source-ID mappings. A compression ratio improvement alone is not success if downstream task correctness degrades.

## 8. Research synthesis and applicability

Research reviewed for this design:

- **Rethinking Memory in AI: Taxonomy, Operations, Topics, and Future Directions** (2025), https://arxiv.org/abs/2505.00675 — useful because it separates memory representations from operations such as consolidation, updating, indexing, forgetting, retrieval, and compression. Adopt the operation-oriented review; do not copy a particular database architecture.
- **RecMem: Recurrence-based Memory Consolidation for Efficient and Effective Long-Running LLM Agents** (Findings of ACL 2026), https://arxiv.org/abs/2605.16045 — motivates delaying expensive LLM consolidation until sustained recurrence, with refinement to recover details. Adopt selective triggers and fact refinement as hypotheses; its embedding layer is not a requirement for Loom.
- **MemRefine: LLM-Guided Compression for Long-Term Agent Memory** (2026), https://arxiv.org/abs/2606.13177 — motivates treating similarity as candidate generation and making delete/merge/preserve decisions using factual content under a budget. Adopt candidate-vs-decision separation; keep a deterministic, auditable fallback.
- **Adaptive Memory Admission Control for LLM Agents (A-MAC)**, ICLR 2026, https://openreview.net/forum?id=3a8ba70bb8efe017018cebc9cf4bec9763d8bf77 — motivates explicit admission control across future utility, factual confidence, novelty, recency, and content type rather than indiscriminate accumulation. Treat these as candidate dimensions, not calibrated Loom weights.
- **MemGPT: Towards LLMs as Operating Systems**, https://arxiv.org/abs/2310.08560 — motivates separating bounded in-context working memory from external storage and loading information on demand. Adopt the separation, not an assumption that the model should autonomously rewrite all memory.

Published benchmark gains are paper-specific and do not establish expected Loom performance. P7 must validate on Loom's own synthetic and, when approved, sanitized task corpus.

## 9. P7 delivery decision

The existing SQLite/FTS5/RAW-RAG foundation remains. Do not add a vector database, graph database, Redis, memory microservice, or a second authoritative raw-memory store.

P7 sequencing is amended:

- **P7-A — Governance and lifecycle contract (CLOSED):** the complete contract across admission, evidence, derived memory, compression, conflict/correction, forgetting, budgets, retrieval, and evaluation is defined and recorded above.
- **P7-B — Deterministic lifecycle core (ACTIVE):** implement and test typed derived-memory records, source lineage, exact deduplication, append-only version/supersession, budget accounting, and source-deletion invalidation. Add persistence only after deterministic tests establish the minimum shape and deletion boundary.
- **P7-C — Selective consolidation:** add bounded candidate clustering and model-assisted merge/refine behind explicit admission, provenance, critical-fact, drift, and budget checks. Use deterministic fake/local judges in CI; paid Provider calls require separate approval.
- **P7-D — Correction, conflict, retention, and erasure integration:** ensure event pruning, Artifact revoke/delete, workspace purge, export, and backup messaging correctly cover derived data and source lineage.
- **P7-E — Evaluation and calibration:** measure admission precision, critical retention, compression/fact preservation, provenance, conflict fidelity, retrieval/task utility, drift, erasure correctness, and cost. Calibrate retrieval signals only if held-out evidence supports them.

P7-A is closed. P7-B remains provider-independent and does not authorize persistent storage, retrieval changes, arbitrary quotas, or model calls before its deterministic acceptance tests establish the minimum safe contract. P8 remains separate.


## 10. Source invalidation and erasure boundary

P7-B adds a provider-independent, side-effect-free source invalidation planner in `plugins/pack/memory/invalidation.go`. It deliberately distinguishes two operations:

- **Unavailable / revoked for use:** preserve the derived content and immutable source references, but create a new append-only revision with status `provenance_incomplete`. The prior revision is not mutated. This is appropriate when a source is no longer eligible for retrieval/indexing but its bytes are not subject to erasure.
- **Explicit erasure:** return the IDs of every derived record that directly references the source plus all descendants reachable through `SupersedesIDs`. Do not create a successor containing copied content. The persistence layer must delete this set transactionally and verify that no dependent current or historical record remains.

The invalidation identity is the exact tuple `(workspace_id, source_kind, source_id)`; matching only a bare source ID is unsafe. The planner validates inputs, sorts outputs deterministically, preserves caller-owned values, and performs no writes.

This is not yet an end-to-end erasure guarantee. Before P7-B can close, SQLite persistence must apply the plan atomically with the source deletion/revocation boundary, include derived records in workspace purge accounting, and test rollback, reopen/recovery, and absence of residual searchable content. External exports, filesystem copies, backups, and snapshots remain separate retention domains and must be disclosed rather than falsely claimed erased.


## 10.1 Durable derived-memory representation — 2026-12-23

The first SQLite persistence slice is now present on PR #126 at code head `0f6986c0b5036035fef7c9aea109cd9a36c75c60`.

- Table `derived_memories` is keyed by `(workspace_id, id)`; it stores indexed kind/status/revision/timestamps plus the complete typed record as JSON, including source references and supersession lineage.
- An SQLite trigger rejects UPDATE, enforcing append-only revision writes. Erasure remains an explicit DELETE operation.
- Saving an active record verifies that each SessionEvent or Artifact source currently exists and belongs to the same workspace. Provenance-incomplete revisions may retain unavailable source references.
- Loading always hard-filters on the requested workspace and re-validates the decoded record.
- Applying source invalidation uses `BEGIN IMMEDIATE`: unavailable creates a successor revision; erase deletes the direct-source records and all supersession descendants. A failed write rolls back the derived-memory plan.
- Workspace Purge preview and apply now account for and delete derived-memory rows in the same workspace-scoped immediate transaction. Other workspaces are preserved.

This is intentionally a small persistence layer, not yet automatic memory admission or retrieval. It does not introduce FTS indexing, ranking changes, token estimation, semantic merge, or model calls.

The remaining P7-B closure gap is source-transaction integration: SessionEvent retention pruning and explicit Artifact-ref deletion must apply the derived-memory invalidation inside the same transaction as source deletion. Until those hooks and rollback/reopen/residual-content tests pass, the system must not claim end-to-end source erasure.


## 10.2 Atomic source deletion integration — 2026-12-24

At PR #126 code head `f3b53fd945380027031d7e6b3254f136f7a72e76`, the shared invalidation planner now has a connection-scoped persistence helper. Callers that own source deletion use that helper within their existing SQLite immediate transaction; this avoids a gap in which raw evidence could be deleted while derived content remains active.

- SessionEvent retention first snapshots the eligible event IDs in the exact workspace while holding the writer reservation. It applies `unavailable` invalidation at the current time, then deletes raw events; existing triggers remove redacted search projections/FTS rows. A failure in any stage rolls back both derived successors and source/index deletion.
- Explicit Artifact Ref deletion applies `erase` to the exact `(workspace, artifact, ref ID)` source identity and its supersession descendants before deleting the Ref and collecting the blob if no other Ref points to it.
- Workspace Artifact deletion applies the same erase plan to all refs in that workspace before deleting those refs/blobs.
- Workspace Purge continues to delete all workspace-derived rows as part of the same workspace transaction.

The integration tests exercise successful and failed source deletion, including rollback of derived-memory changes. The external export/archive/backup boundary remains separate: deleting SQLite source rows does not retroactively erase user-controlled exported files or backups.

Exact-head CI is pending; the previous attempts exposed and corrected Go formatting and a missing `database/sql` import. The latest parent push has passed formatting and Vet; exact-head race/PR validation is still pending.
