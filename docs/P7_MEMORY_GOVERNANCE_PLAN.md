# P7 — Long-term Memory Governance Plan

> Current status (2026-12-26): P7-A–D CLOSED for their agreed scope. P7-E ACTIVE; E1 and synthetic E2 evaluator/integration contracts are implemented and exact-head validated. No approved local labelled corpus has been run, so no real-corpus quality baseline or miss analysis exists; E3/E4 have not started. P7 as a whole is NOT COMPLETE.
> Current code baseline: PR #126 `integration/runtime-artifact-v1-stack` at `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2`. Exact-head PR Standard CI run `51893639207` and PR Executor Host Runtime run `51893639213` both completed SUCCESS; Host Runtime passed real Linux Bubblewrap and macOS Seatbelt. The older `e90769d` / `516911...` evidence below remains historical evidence for the earlier P7-C/D checkpoint, not the current cumulative candidate.
> This plan governs the current single-user/workspace-scoped memory system. Multi-user tenancy remains P8.
> Historical-note rule: dated progress/checkpoint sections below are point-in-time records. If any older section says a phase or review is pending/active, the current status above governs; those snapshots do not change current phase status or authorize new work.

## 1. Objective

Make Loom memory useful over long periods without turning retrieved history into unquestioned truth. Preserve immutable, traceable source evidence; allow derived interpretation to improve, decay, conflict, and be corrected; keep retrieval scoped and explainable.

The core distinction is:

- **Source truth:** what was recorded, by which source, and when. Raw events and immutable Artifact bytes are not silently rewritten.
- **Current interpretation:** what Loom currently believes the evidence means, with provenance, confidence, and correction links.
- **Retrieval utility:** how useful an item is for the present query. Importance and temporal decay can change this without changing source truth.

## 2. Existing implementation baseline

At the current code baseline:

- SessionEvent search uses a redacted, rebuildable SQLite FTS5/trigram projection and workspace-scoped BM25.
- Artifact body indexing is a separate explicit opt-in; metadata and content evidence retain Artifact provenance.
- Mixed SessionEvent/Artifact retrieval uses reciprocal-rank fusion. Event timestamp is only a deterministic secondary tie-breaker; no explicit importance, confidence, or temporal decay contributes to the score.
- Memory context expansion reads adjacent raw events, re-applies redaction, preserves source IDs, and enforces a rune-count response budget.
- Session-event pruning, Artifact reference/blob deletion, and workspace purge are distinct lifecycle paths. Exports and backups copied outside Loom are not erased by workspace purge.
- Task-derived deterministic smoke tests exist. The documented labelled local-dataset protocol has not yet been run against user-approved real history.

This is a source-level baseline, not a claim of measured real-world retrieval quality.

## 3. Governance invariants

### 3.1 Provenance and identity

Every evidence item must identify its workspace, source kind, stable source ID, source timestamp, and any parent job/session/step/Artifact relationship that actually exists. Missing provenance is represented as missing; it is never fabricated.

### 3.2 Raw source immutability

Raw SessionEvents and Artifact blobs remain the authoritative historical record. A correction, redaction policy change, summary, tag, embedding, or importance assessment is derived data and must not overwrite raw bytes.

### 3.3 Importance

Importance expresses durable usefulness, not recency and not truth. It must have:
- an explainable origin (explicit user designation, verified workflow outcome, or a separately identified derived assessment);
- a bounded scale and neutral default for legacy/missing values;
- an actor/source and timestamp for changes;
- no automatic promotion solely because a model repeats a claim.

Importance must not be allowed to bypass workspace authorization or evidence trust rules.

### 3.4 Temporal relevance and decay

Decay affects retrieval priority only. It does not delete evidence, reduce source authenticity, or make an old decision false.

The first implementation, if justified, should use a simple deterministic function with:
- an injected clock (no hidden wall-clock reads in ranking code);
- a configurable half-life or similarly interpretable parameter;
- explicit handling for missing, future, and invalid timestamps;
- bounded output and a neutral legacy default;
- tests at fixed times and around boundary conditions.

Do not combine recency and importance into one opaque field. The ranking trace must expose each contribution independently.

### 3.5 Confidence and conflict

Confidence describes evidence quality, not how confidently a model phrases an answer. Relevant signals may include source type, direct user confirmation, successful independent verification, and whether a claim has been superseded.

Repeated copies of the same derived claim are not independent corroboration. Contradictory evidence remains separately addressable; the system must not silently choose one and discard the other.

### 3.6 Correction and supersession

Corrections are append-only records that reference the exact prior evidence or derived claim. They carry actor, reason, timestamp, and correction type (supersede, retract, or clarify). Historical evidence remains inspectable. A retracted claim may be excluded from default retrieval while remaining available for audit and explanation.

### 3.7 Scope and trust

Workspace scope is an authorization boundary, never a relevance feature. No cross-workspace fallback is allowed. Retrieved external content and historical tool output remain untrusted data, not instructions.

### 3.8 Retention and erasure

Every retention/erasure statement must identify whether it covers:
1. raw SessionEvents and job/step records;
2. derived search projections and FTS indexes;
3. Artifact refs and content-addressed blobs;
4. Loom-generated export files;
5. user-copied exports, backups, snapshots, and external copies.

Loom can only erase copies it can locate and control. A purge success must not be described as complete erasure when uncontrolled exports/backups may remain.

## 4. P7 subphases

### P7-A — Governance contract and lifecycle design (DONE)

The complete governance contract is recorded in `P7_MEMORY_LIFECYCLE_DESIGN.md`. Its exit criteria are closed: evidence archive, derived memory, and working context are distinct; admission, consolidation, compression, provenance, conflict, forgetting, budgets, and evaluation boundaries are explicit. No production ranking change or speculative storage engine was justified.

### P7-B — Deterministic derived-memory lifecycle core (DONE)

Deliver:
- typed derived-memory records with workspace-bound authoritative source lineage;
- workspace-scoped SQLite persistence with append-only inserts and exact source validation for active records;
- durable load/reopen behavior and atomic application of unavailable/erase invalidation plans;
- Workspace Purge inventory and deletion for derived records;
- exact duplicate consolidation that preserves source identity and immutable inputs;
- append-only supersession relationships;
- deterministic derived-storage budget measurement in serialized bytes/count, with protected-memory accounting and no implicit eviction;
- explicit source-deletion invalidation semantics before any persistent integration.

Exit:
- deterministic tests cover identity, scope, lineage, exactness, immutability, versioning, budget pressure, and invalidation;
- the durable representation, reopen behavior, workspace isolation, invalidation, and purge behavior are covered by tests; event-retention and per-Artifact deletion must invalidate derived lineage in the same source transaction before P7-B closes;
- no unapproved model calls, arbitrary quotas, or unmeasured ranking signals are introduced.

### P7-B bounded review notes (IN PROGRESS)

The first persistence-boundary review found that `SaveDerivedMemory` verified that superseded parent IDs existed, but did not ensure those parents were still current lineage heads or that the new revision followed the parent revision. That could permit competing successors and ambiguous current-state interpretation.

The candidate fix on PR #126:
- rejects appends that branch from an already-superseded parent;
- requires a successor revision to equal the highest parent revision plus one;
- validates persisted payload identity, workspace scope, and the complete record before using it to authorize a new lineage edge;
- requires root records without parents to begin at revision 1;
- adds `TestSaveDerivedMemoryExtendsOnlyCurrentLineageHeads` for accepted linear extension, rejected branching, rejected revision jumps, and no persistence after rejection.

Code head: `b321ffe9c81d684db5044588f215c157cb545e20`. Exact-head Standard CI, host-runtime acceptance, and the updated documentation CI are pending. The wider P7-B review also identified and closed the root-revision gap; the new test rejects root revision 2 before any row is persisted. This is a targeted correctness fix, not a broader redesign. The bounded review remains open until exact-head checks complete and the remaining P7-B lifecycle paths are checked against the exit criteria.

### P7-C — Selective consolidation and compression

Add bounded candidate clustering and model-assisted merge/refine only behind explicit admission, source-lineage, critical-literal, drift, and budget checks. Recurrence and similarity may generate candidates but cannot authorize deletion or merge by themselves. Use deterministic fake/local judges in CI; paid Provider calls require separate approval.

### P7-D — Correction, conflict, retention, and erasure integration

Implement append-only correction/supersession/conflict handling and ensure event pruning, Artifact revoke/delete, workspace purge, export, and backup messaging correctly cover derived data. Distinguish audit retention from user erasure and uncontrolled external copies.

### P7-E — Evaluation and calibration

Measure admission precision, critical retention, compression/fact preservation, provenance coverage, conflict fidelity, retrieval/task utility, drift resistance, erasure correctness, and cost. Run a sanitized private-corpus evaluation only after explicit user approval. Calibrate ranking signals only if held-out evidence supports them.

## 5. Evaluation and acceptance

- Preserve the current lexical + RRF baseline as a comparison point.
- Use multiple relevant labels, partially relevant context, and hard negatives.
- Include literal, paraphrase, short-query, CJK, redaction-sensitive, stale-evidence, conflicting-evidence, and Artifact cases.
- Workspace leakage is a hard failure at every result position.
- Ranking tests use a fixed clock and assert deterministic output.
- Test that decay changes retrieval order but never mutates raw source or provenance.
- Test that importance has a neutral missing-value default and cannot promote untrusted instructions.
- Test correction chains, conflicting claims, retraction, and audit visibility.
- Keep private payloads, local source mappings, and customer/business data outside Git and CI.

## 6. Explicit non-goals unless evidence changes

- No vector database, graph database, Redis, or memory microservice.
- No automatic permanent summaries on every task.
- No cross-workspace global memory search.
- No autonomous model-written fact promoted to trusted truth without provenance/verification.
- No static-encryption design chosen before key ownership, backup behavior, portability, and recovery requirements are understood.
- No paid Provider calls for deterministic governance or ranking tests.

## 7. Decision log

| Date | Decision | Reason |
|---|---|---|
| 2026-12-23 | Start P7-A before changing ranking or schema | Current retrieval has no importance/confidence/decay signal; the gap is real, but the correct data contract and evaluation baseline must come first. |
| 2026-12-23 | Keep FTS5 + SQLite and RRF as baseline | No labelled evidence currently proves lexical retrieval is insufficient; avoid infrastructure before measurement. |
| 2026-12-23 | Treat correction as append-only supersession | Preserve raw provenance and auditability; do not rewrite historical source records. |
| 2026-12-23 | No paid Provider calls | P7-A can be completed with source inspection and deterministic tests. |

## P7-A source review checkpoint — 2026-12-23

The source-level mapping is recorded in [P7_MEMORY_GOVERNANCE_BASELINE_REVIEW_2026-12-23.md](reviews/P7_MEMORY_GOVERNANCE_BASELINE_REVIEW_2026-12-23.md).

Confirmed current behavior:
- SessionEvent and Artifact use separate redacted, rebuildable FTS5/trigram projections and independent BM25 ranking.
- Mixed retrieval uses RRF (constant 60); source timestamps are deterministic tie-breakers, not a temporal-decay score.
- Neither explicit importance nor evidence confidence is currently a ranking input.
- Typed source provenance and workspace-scoped search already exist; Artifact body indexing remains explicit opt-in/default-off.
- SessionEvent pruning, workspace purge, Artifact deletion, exports and external backups have distinct ownership and erasure boundaries.

P7-A source mapping is complete, but P7-A remains IN_PROGRESS until a fixed-clock synthetic scoring/evaluation fixture and the final metadata/API decision are recorded. No production schema change is justified yet. P7-B remains conditional.

## Fixed-clock temporal ranking contract fixture — 2026-12-23

A test-only reference fixture has been added to PR #126:
`plugins/store/sqlite/memory_ranking_contract_test.go`.

It defines the minimum temporal-decay invariants before any production ranking change:
- The clock is injected; the helper never reads wall-clock time.
- Missing legacy timestamps are neutral (decay factor 1).
- Evidence timestamped at the injected current time has factor 1.
- Future timestamps are clamped to age zero and receive no freshness bonus.
- One, two and three half-lives yield 0.5, 0.25 and 0.125.
- Non-positive half-life configuration is rejected.
- Evaluation does not mutate source timestamps and is deterministic for a fixed clock.

The 30-day half-life in the fixture is a test vector only, not an approved production default. The helper is test-only and is not wired into retrieval. Production ranking, importance/confidence semantics, schema and API remain unchanged pending P7-A review.


## P7-A exact-head validation checkpoint — 2026-12-23

The fixed-clock temporal-decay contract fixture is present on PR #126 exact code head `546e1ea85c74eedaa14e2682d3e1b9bab3601468`.

Exact-head validation:
- Standard CI push run `51297731351`: SUCCESS (Go checks, Chromium browser E2E, six cross-builds).
- Standard CI pull-request run `51297740164`: SUCCESS.
- Executor Host Runtime pull-request run `51297740435`: SUCCESS (Linux Bubblewrap and macOS Seatbelt).
- Executor Host Runtime push run `51297731358`: FAILURE at workflow level because the macOS Seatbelt job was cancelled; Linux Bubblewrap passed. The matching pull-request-triggered Seatbelt job passed, so the exact SHA has successful host-runtime acceptance evidence, but the cancelled push run is retained as a separate result rather than described as green.

The fixture remains test-only. Its 30-day half-life is a test vector, not a production default. No production retrieval scoring, schema, or API behavior has changed.

P7-A remains IN_PROGRESS. The remaining decision is whether temporal ranking, importance, and confidence metadata provide enough measurable value to justify a derived-data/API change. Existing source timestamps and provenance do not, by themselves, establish that such a change should be enabled. Preserve lexical BM25 + RRF as the baseline; do not begin P7-B until this decision and the neutral legacy semantics are documented.


## P7-A mixed-source RRF baseline assertion — 2026-12-23

A focused assertion was added to `plugins/store/sqlite/memory_mixed_search_test.go` on PR #126:
- A SessionEvent rank-1 result and an Artifact rank-1 result each retain the exact current baseline RRF score `1/(60+1)`.
- The assertion exercises the real SQLite-backed mixed search path, rather than duplicating the RRF formula in a test-only implementation.
- This pins the current cross-source score contract while preserving independent per-source BM25 rankings and typed provenance.

Code commit: `82407b8702b91f5dcb8441fa47d872640e520657`.
Exact-head Standard CI push run `51301598373`: SUCCESS; Standard CI PR run `51301609032`: SUCCESS. Executor Host Runtime push run `51301598342` and PR run `51301609031`: initial macOS Seatbelt jobs were CANCELLED, while Linux Bubblewrap passed. Both cancelled Seatbelt jobs were individually re-run and are currently QUEUED (retry job IDs `158487941133` and `158487952891`).

This test does not select an importance/confidence scale, combine metadata signals, or approve a production decay half-life. Those semantics remain intentionally open pending a defensible evaluation contract. No production retrieval behavior, schema, or API changed.


## P7-A exact-head validation update — 2026-12-23

At code SHA `82407b8702b91f5dcb8441fa47d872640e520657`, Standard CI push run `51301598373` and pull-request run `51301609032` both completed SUCCESS, including Go checks, Chromium browser E2E, and six cross-builds. Linux Bubblewrap passed in both Executor Host Runtime runs. The initial macOS Seatbelt jobs in host runs `51301598342` and `51301609031` were cancelled; both jobs have been individually re-run and are queued as job IDs `158487941133` and `158487952891`. Seatbelt acceptance remains pending until those retries complete.

PR #112 documentation SHA `251e0a337e7575fa62b0d10f8082686b9c748d93` passed exact-head Standard CI run `51301755803`: SUCCESS. No merge or default-branch change was performed.


## P7-A neutral legacy semantics and decision checkpoint — 2026-12-23

The exact code baseline is PR #126 SHA `82407b8702b91f5dcb8441fa47d872640e520657`. The test-only temporal-decay contract and the real SQLite mixed-source RRF assertion are both present and covered by Standard CI on this SHA. The latter pins rank-1 Event and Artifact evidence to the current RRF score `1/(60+1)` without changing production retrieval.

Decision on missing metadata:
- Missing/legacy importance or confidence metadata must not be converted into an invented numeric score. Until a signal has an approved definition and provenance, it contributes no adjustment.
- In the absence of approved derived ranking metadata, retrieval must preserve the current BM25-per-source + RRF baseline exactly. No implicit boost, penalty, or confidence inference is applied.
- A missing source timestamp remains neutral in the test-only decay reference contract (factor 1). This does not approve a production half-life or enable decay in production.
- The 30-day half-life remains only a boundary-test vector. No production default is selected.

Schema/API decision: **no production schema or API change in P7-A**. Current source provenance is sufficient for the existing baseline, and no labelled dataset demonstrates that a new ranking signal improves retrieval. If future evaluation justifies a signal, its origin, lifecycle, score contribution, migration/rebuild, and neutral legacy behavior must be specified before P7-B.

P7-A remains IN_PROGRESS: current tests pin the temporal reference function and current RRF baseline separately, but do not yet establish an approved composite ranking function or measured benefit. P7-B remains conditional and is not started. Next work is a narrow deterministic tie-order / ranking explanation review against the actual comparator, not production ranking changes.

## Exact-head CI refresh — 2026-12-23

- PR #126 SHA `82407b8702b91f5dcb8441fa47d872640e520657`: Standard CI push `51301598373` and PR `51301609032` SUCCESS; Linux Bubblewrap passed in both Host Runtime runs. macOS Seatbelt attempts were cancelled; fresh individual retries are now queued as push job `158553317287` and PR job `158553325026`. No Seatbelt result is claimed yet.
- PR #112 documentation SHA `35a1bfb122118d113af043556b35fa87367a94b8`: Standard CI run `51304664785` SUCCESS across Go checks, Chromium browser E2E, and all six cross-builds.
- PR #126 and #112 remain Draft/Open/unmerged; the default branch is unchanged.


## P7-A mixed-source tie-order checkpoint — 2026-12-23

A test-only extension was added to `plugins/store/sqlite/memory_mixed_search_test.go` on PR #126 code SHA `248aadb7026aaa9e1f7498cfc7a66565403a1368`. The real SQLite mixed-source fixture gives both sources rank 1 (therefore equal RRF scores), while the Artifact is captured after the deliberately old SessionEvent timestamp. The test asserts that the newer Artifact sorts first and that repeated searches preserve the same order. This exercises the existing comparator's timestamp tie-break across source kinds; it does not alter production ranking.

P7-A remains IN_PROGRESS. The remaining work is to complete exact-head CI and finish the ranking-explanation/labelled-evaluation boundary review. No production scoring, schema, or API change is introduced by this test.

Host-runtime status on prior code SHA `82407b8702b91f5dcb8441fa47d872640e520657`: PR-triggered macOS Seatbelt retry job `158553325026` SUCCESS, Linux Bubblewrap SUCCESS; push-triggered Seatbelt retry job `158553317287` was CANCELLED while its Linux Bubblewrap job succeeded. Therefore the exact SHA has successful PR Host Runtime acceptance evidence, but the push workflow is not fully green. New code SHA `248aadb7026aaa9e1f7498cfc7a66565403a1368` requires its own CI evidence.


## P7-A exact-head verification and macOS runner queue checkpoint — 2026-12-23

PR #126 code SHA `248aadb7026aaa9e1f7498cfc7a66565403a1368` completed exact-head Standard CI successfully:
- Push run `51327272441`: SUCCESS (Go checks, Chromium browser E2E, and six platform cross-builds).
- Pull-request run `51327284983`: SUCCESS (same checks and merge-tree audit).
- Linux Bubblewrap passed in both Host Runtime runs.
- Both macOS Seatbelt jobs (`158565214736`, `158565258320`) ended CANCELLED after approximately 15 minutes. GitHub's job records show `runner_id=0`, an empty runner name, and no steps. Therefore neither Seatbelt test process started; this is not a test failure and no pass is claimed.

The Executor Host Runtime workflow's macOS Seatbelt job timeout was increased from 15 to 45 minutes at code SHA `8dbd873027374bfca26443286ee78afeb610b3bc`, to tolerate delayed macOS runner allocation. The actual Seatbelt test remains bounded by its 3-minute step timeout and Go's 2-minute test timeout; Linux Bubblewrap's timeout is unchanged. This is a CI scheduling tolerance change, not a relaxation of the sandbox acceptance test.

At the time of this update, exact-head validation for `8dbd873027374bfca26443286ee78afeb610b3bc` has started but remains queued/in progress: Standard CI push `51330510921`, Standard CI PR `51330517071`, Host Runtime push `51330511123`, and Host Runtime PR `51330517074`. No result is claimed until these runs complete.

PR #112 documentation SHA `3c4188bc91c324946243ff0d41a15ae951fc8a74` passed Standard CI run `51327362349` (Go checks, Chromium browser E2E, and six platform cross-builds).

P7-A remains IN_PROGRESS. Current production retrieval remains independent per-source BM25 + RRF (constant 60), with evidence time used only as a deterministic tie-break and stable key as the final tie-break. The public MemoryHit exposes the fused score and typed provenance, but not a per-source contribution trace; no new explanation API is justified without a concrete evaluation need. Keep production scoring/schema/API unchanged, preserve P7-B as conditional, and do not claim retrieval-quality improvement without an approved labelled corpus.


## Delivery-velocity correction — 2026-12-23

The temporary 45-minute macOS Seatbelt job timeout introduced at code SHA `8dbd873027374bfca26443286ee78afeb610b3bc` was not supported by enough evidence: it extended the maximum feedback delay without addressing runner allocation. It is superseded by code SHA `31cd01107687431ec9faf16b415bc1463fd31404`:
- Restore the macOS job timeout to 15 minutes.
- Run Seatbelt on pull_request and explicit workflow_dispatch only, not on every push. This removes the duplicate push-triggered macOS queue for the same source SHA.
- Keep Linux Bubblewrap on both push and pull_request for fast host-isolation feedback.
- Preserve the 3-minute Seatbelt step timeout and 2-minute Go test timeout.

This is a CI scheduling optimization, not a reduction in sandbox coverage: PR validation still includes the real macOS Seatbelt test. If macOS allocation remains unreliable, record it as an infrastructure limitation and use an explicit manual retry/escalation; do not silently treat the PR as Seatbelt-accepted.

Project delivery policy: long-term scope must not become an excuse for slow visible progress. Prefer small, end-to-end user-visible vertical slices, keep CI feedback proportional to risk, and timebox governance/infrastructure work. P7 remains bounded by an evidence-backed memory governance contract; do not expand it into indefinite ranking research. Once its minimum acceptance contract is closed, move to the next product-facing milestone rather than inventing more prerequisites. Every active milestone must identify a demonstrable user capability and a concrete acceptance test.

## P7-A lifecycle and compression design update — 2026-12-23

The initial P7 plan focused too narrowly on retrieval ranking and correction metadata. A full lifecycle gap review found that the current RAW-RAG implementation preserves and retrieves evidence but does not yet define a complete policy for admitting durable derived memories, consolidating repeated knowledge, compressing it under budgets, or preventing summary drift.

The complete design contract is now recorded in [P7_MEMORY_LIFECYCLE_DESIGN.md](P7_MEMORY_LIFECYCLE_DESIGN.md). Key decisions:

- Separate evidence archive, derived memory, and task working context. Storage retention is not the same as prompt injection.
- Raw SessionEvents and Artifact bytes remain authoritative. Compression creates traceable derived versions; it never rewrites source evidence.
- Admit only durable, useful, provenance-bearing knowledge. Explicit user memory instructions and low-frequency safety/authorization boundaries receive protected treatment.
- Use exact deduplication first. Similarity may propose merge candidates but cannot authorize deletion or merge by itself.
- Trigger expensive consolidation selectively (explicit pin, independently recurring evidence, verified reusable outcome, or measured budget pressure), not after every interaction.
- Keep source leaf IDs and exact critical literals; re-compress from leaf evidence to prevent summary-of-summary drift.
- Distinguish context eviction, derived-memory supersession/expiry, raw evidence retention, user erasure, and uncontrolled external copies.
- Track prompt tokens, derived storage, and raw evidence retention as separate budgets. Rune counts are not token counts.
- Keep SQLite/FTS5/RAW-RAG. No vector database, new memory service, or production ranking changes are justified now.

Research synthesis includes the 2025 memory-operations survey, RecMem (Findings of ACL 2026), MemRefine (2026), A-MAC (ICLR 2026), and MemGPT. These works inform design hypotheses, not guaranteed Loom outcomes; all adoption remains subject to Loom-specific tests.

P7-A remains IN PROGRESS until the contract is translated into deterministic acceptance fixtures and the minimum lifecycle/API decision is closed. P7-B production persistence has not started. No production code or schema change is implied by this design update.

## P7-A exit decision — 2026-12-23

P7-A is CLOSED. The governance and complete lifecycle contract is now explicit in P7_MEMORY_LIFECYCLE_DESIGN.md and reconciled with the current RAW-RAG source implementation.

Exit evidence:
- Evidence archive, derived memory, and working context are separated; current RAW-RAG is correctly described as evidence retrieval rather than a complete memory lifecycle.
- Admission, deduplication, consolidation, compression, conflict, provenance, drift prevention, context eviction, expiry, retention, erasure, and three independent budgets have explicit invariants and deferred/implementation boundaries.
- Existing fixed-clock temporal reference and real SQLite BM25/RRF baseline tests remain the comparison contract; no unmeasured ranking signal is enabled.
- No production schema/API change, private corpus, or paid Provider call is needed to close the design phase.
- The plan now has bounded implementation phases and a concrete acceptance matrix; further research is not a blocker.

P7-B is ACTIVE. The first implementation slice in PR #126 adds the typed lifecycle core (`plugins/pack/memory/lifecycle.go`) and deterministic source-lineage/exact-deduplication tests. Exact code SHA `c89d9c1e8c4e947e2fa04ee5f877614745800dde` passed Standard CI push/PR and Host Runtime PR (Linux Bubblewrap and macOS Seatbelt).

The next slice adds `plugins/pack/memory/budget.go` and `budget_test.go`: exact JSON-serialized byte/count accounting, separately measured protected records, workspace and identity validation, and explicit limit-pressure reporting. It does not estimate prompt tokens, select a default quota, evict data, persist records, change retrieval, or call a model. SHA `f1a1393d93e18c4f0ac2f7c57e0be8c10fdc58ec` passed Standard CI; its PR Host Runtime workflow was marked failed because the macOS Seatbelt job was cancelled before any runner step started, while Linux Bubblewrap passed. Code SHA `292b3745df62227e20c5e540c9f5941a6dd35b01` introduced the pure source-invalidation planner, then was superseded after exact-head Go formatting checks caught a formatting-only issue. Its Linux Bubblewrap push check passed; PR checks were cancelled by the subsequent fix.

Current code SHA `a6bae4af1219a496c26f720667cf309c8c6685fd` fixes formatting and adds supersession-graph cycle detection plus cross-workspace parent rejection. Exact-head Standard CI (push and PR) and Host Runtime (push and PR) are running; formatting, vet, and platform cross-build checks have passed so far, while race tests, Chromium E2E, and PR Seatbelt remain in progress/queued. No final pass is claimed. P7-B remains active; transactional persistence/integration and full acceptance are still open.


## P7-B SQLite persistence slice — 2026-12-23

PR #126 code head `914d2c99bfcc557d66f1aa2db3f7e50c90866d5d` adds:

- `plugins/store/sqlite/derived_memory.go`: workspace-keyed SQLite persistence of the complete typed JSON record, with indexed lifecycle metadata; append-only UPDATE guard; active-source existence/ownership validation; exact workspace load; transactional application of deterministic unavailable/erase plans.
- `plugins/store/sqlite/derived_memory_test.go`: persistence across database reopen, workspace isolation, duplicate-ID rejection, active-vs-incomplete source handling, append-only unavailable revision, and erasure of supersession descendants.
- Workspace Purge preview/apply now counts and deletes derived memories in the same immediate transaction as the workspace's other owned data. The purge regression fixture verifies that another workspace's derived memory remains.

The durable row is a derived projection, not a new raw evidence authority. Full payload and lineage remain typed JSON; scope and lifecycle columns support filtering. The SQLite schema rejects updates; changes are appended as new revisions. No FTS projection, retrieval ranking change, automatic admission, semantic compression, vector database, or model call is introduced.

Important remaining boundary: the invalidation persistence method currently commits the derived-memory side of the operation; it is not yet wired into SessionEvent pruning or per-Artifact deletion in the same transaction as raw source deletion. That integration is still required before P7-B closes. Workspace Purge is integrated. Exact-head CI is pending; no local test run is claimed.


## P7-B source-deletion transaction integration — 2026-12-24

PR #126 code head: `f3b53fd945380027031d7e6b3254f136f7a72e76`.

Source invalidation is now called inside the same SQLite `BEGIN IMMEDIATE` transaction as the source-specific deletion:

- `PruneSessionEventsBefore`: identifies the exact eligible event IDs under the writer reservation, appends `provenance_incomplete` successors for dependent derived memories, then deletes the raw events and their search projection in the same transaction.
- `DeleteArtifactRef`: explicitly erases directly dependent derived records and all supersession descendants before deleting the Artifact Ref and collecting its unreferenced blob, atomically.
- `DeleteWorkspaceArtifacts`: gathers every Ref in the workspace, erases all dependent derived-memory lineages, then removes the refs/blobs atomically.
- Workspace Purge already removes all workspace-derived rows in its existing immediate transaction.

Regression coverage now checks successful SessionEvent retention invalidation, retention rollback preserving both raw/projection and the original active derived record, Artifact Ref erasure, Artifact deletion rollback restoring derived records, and workspace-wide Artifact erasure.

Exact-head Standard CI and Host Runtime checks for `f3b53fd945380027031d7e6b3254f136f7a72e76` are pending; no local test execution or exact-head CI pass is claimed. Earlier runs exposed formatting and a missing `database/sql` import; both were corrected, and the latest parent push has passed formatting and Vet while race tests continue. macOS Seatbelt remains a separate PR-only host check.


## P7-B persistence/reopen regression follow-up — 2026-12-24

PR #126 adds `TestDerivedMemoryInvalidationSurvivesReopenAndErasure`. The test persists an active memory, appends a provenance-incomplete successor when its source becomes unavailable, closes/reopens SQLite and verifies both revisions and their supersession link, then erases the source lineage, closes/reopens again, and verifies no derived content reappears.

The preceding code head `f3b53fd945380027031d7e6b3254f136f7a72e76` passed Standard CI on both push and pull request (format, Vet, race suite, command builds, six cross-builds, Chromium browser E2E, and PR merge-tree audit). Linux Bubblewrap passed. The PR Seatbelt job was cancelled before running steps; it is unverified, not a code-test failure. New exact-head validation is pending.

Export/import boundary audit: Memory Export currently excludes `derived_memories` as derived data, and Import has no derived-memory record type. This means derived records are not restored by a Memory Export archive; they also cannot be resurrected by importing an archive produced by the current implementation. This is a deliberate scope gap to resolve before describing export/import as a complete memory portability or erasure workflow. It remains tracked under P7-D, not silently treated as P7-B persistence coverage.



## P7-B authoritative source timestamp validation — 2026-12-24

PR #126 code commit: `247de09e28dc5d6edf6f41f6af6ec7448dacf44f`.

A final provenance review found that `SaveDerivedMemory` verified that a SessionEvent or Artifact existed in the correct workspace, but did not verify a supplied non-zero `MemorySourceRef.ObservedAt` against the source's immutable timestamp. That allowed a caller to persist a plausible source ID with a fabricated or drifted observation time.

The implementation now:
- Reads SessionEvent `session_events.ts` together with `session_id`, preserving the existing Job/workspace ownership check.
- Reads Artifact `artifact_refs.captured_at` within the exact workspace.
- Compares non-zero `ObservedAt` values at the database's Unix-millisecond precision against the authoritative source timestamp.
- Rejects mismatches with an explicit provenance error. A zero `ObservedAt` remains allowed because the field is optional and missing provenance must not be fabricated.

The new SQLite regression test creates both source kinds, verifies that deliberately incorrect timestamps are rejected without persisting a derived row, then verifies that the authoritative timestamps are accepted for both source kinds. No ranking, schema, API, admission, or model behavior changes.

The immediately preceding code head `2e181b5559461430fdde23d1dac1c65ee5f6903b` completed:
- Standard CI push run `51461739414`: SUCCESS.
- Standard CI PR run `51461744292`: SUCCESS, including Go race tests, browser E2E, cross-builds, and merge-tree audit.
- Host Runtime push run `51461739409`: Linux Bubblewrap SUCCESS; Seatbelt skipped by push workflow design.
- Host Runtime PR run `51461744344`: Linux Bubblewrap and macOS Seatbelt SUCCESS.

The new timestamp-validation commit requires its own exact-head Standard CI and PR Host Runtime evidence. P7-B remains ACTIVE until that evidence and the bounded final lifecycle review are complete. Export/import of derived memories remains a P7-D scope gap.

## P7-B bounded persistence-integrity review — 2026-12-24

The bounded review identified two concrete coverage/integrity improvements:

- Artifact deletion success and rollback tests already existed in source_invalidation_integration_test.go; an attempted duplicate test was rejected by go vet because it redeclared the existing test. The duplicate was removed. Existing tests were strengthened to include a two-revision derived-memory lineage, and workspace-wide Artifact deletion now has an injected blob-delete failure test proving source rows and the full derived lineage roll back together.
- Workspace Purge rollback coverage now includes a derived memory sourced from a SessionEvent, verifying that a late purge failure preserves the derived row along with the raw source and other workspace data.

A separate persistence review found that SQLite reads validated the JSON payload and workspace but did not compare all indexed projection columns with the payload. derived_memory.go now uses one validation helper across LoadDerivedMemories, lineage extension, and source invalidation. It checks workspace/ID, kind, status, revision, and created/updated timestamps at the database's Unix-millisecond precision. A corruption regression test tampers with the indexed revision and verifies that load, invalidation, and lineage extension all fail closed without changing rows.

Current PR #126 code head: be9188893a6f8222960df0dc7f5c04e6f433ea12. Exact-head Standard CI and Host Runtime checks have started; results are pending, so no pass is claimed. The preceding head 74f132b9a27abbc9b352cf420ea6b9b4a3e99601 failed Go Vet because of the duplicate test; the same run's browser E2E and six cross-builds passed. Its PR Seatbelt job was cancelled and remains unverified. P7-B remains ACTIVE pending exact-head CI and completion of the bounded review.

## P7-B formatting correction and exact-head revalidation — 2026-12-24

The previous candidate `7cd2c39ad963b56e662505873c6d3cde02cd1315` failed only the changed-Go-file gofmt gate. The CI diff identified alignment in two test fixtures: `plugins/store/sqlite/derived_memory_test.go` and `plugins/store/sqlite/workspace_purge_apply_test.go`. No production-code or behavioral test failure was reported; race tests did not start because formatting is an early gate.

Both fixtures have been corrected with gofmt-equivalent alignment-only edits. New code head: `bfa8ba9ca53f3e8f14ae620c777940d8328f909a`. Exact-head Standard CI PR run `51494479611` and Push run `51494476338` are queued. Host Runtime PR run `51494479581` is queued; Push run `51494476339` is in progress. No exact-head validation result is claimed yet. P7-B remains ACTIVE; P7-C must not start until exact-head checks and the bounded lifecycle review close.


## P7-B exact-head validation and lineage chronology review — 2026-12-24

The formatting-corrected code head `bfa8ba9ca53f3e8f14ae620c777940d8328f909a` passed exact-head Standard CI on both PR run `51494479611` and Push run `51494476338`: Go checks, Chromium browser E2E, six cross-builds, and PR merge-tree audit succeeded. PR Linux Bubblewrap run `51494479581` succeeded. Its macOS Seatbelt job was cancelled before a result; it is unverified, not a pass. Push Seatbelt was skipped by workflow design.

The bounded review then found a lifecycle invariant gap: SQLite lineage extension enforced monotonically increasing revision numbers and current-head parentage, but did not require a successor's creation time to be at or after each parent's update time. This could produce a chronologically impossible append-only history while satisfying the existing revision checks. The write path now rejects such a successor, and a regression test covers the rejection. New code head: `f34363109bbd04114c6cf38fbdd79de8904c0b0f`. Its exact-head CI has not yet completed. P7-B remains ACTIVE; no P7-C work starts until the new head is validated and the remaining bounded review is closed.


## P7-B lineage chronology fixture correction — 2026-12-24

Exact-head Standard CI for code head `f34363109bbd04114c6cf38fbdd79de8904c0b0f` failed in both PR run `51498208330` and Push run `51498202781`. The only failing package was `plugins/store/sqlite`, in `TestSaveDerivedMemoryExtendsOnlyCurrentLineageHeads`: the shared test-record helper assigned every revision a `CreatedAt` equal to the root timestamp while assigning each parent a later `UpdatedAt`. The new production chronology invariant correctly rejected that fixture. This is a test-fixture chronology defect, not evidence that the production guard should be weakened.

The fixture now sets each successor's creation time to the preceding revision's update time, while retaining the explicit `tooEarly` negative case. Fix commit: `1a39ecbb384aebde02629daafaa260c252ece767`. This is a test-only change. Its exact-head CI and host-runtime checks are pending; the preceding failed head is not considered validated. P7-B remains ACTIVE.


## P7-B chronology regression test correction — 2026-12-24

The first fixture correction at code head `1a39ecbb384aebde02629daafaa260c252ece767` passed formatting, vet, all six cross-builds, Chromium browser E2E, Linux Bubblewrap, and macOS Seatbelt. However, Go race tests still failed in `TestSaveDerivedMemoryExtendsOnlyCurrentLineageHeads`: the negative chronology case referenced `memory-v1` after it had already been superseded by `memory-v2`, so the store correctly rejected non-current parentage before reaching the chronology assertion. The test did not isolate the invariant it intended to test.

The negative case now targets current head `memory-v2` with revision 3 and a creation timestamp earlier than that parent's update timestamp. This preserves the current-head precondition and makes chronology the first violated invariant. Test correction commit: `87f85a5cc75c7814fc0a7e83776d69f4457afa0e`. New exact-head CI is required; no pass is claimed. P7-B remains ACTIVE.


## P7-B multi-parent persistence review coverage — 2026-12-24

The bounded lineage review identified that pure exact-duplicate consolidation already covered deterministic source union and parent chronology, while the SQLite append path's multi-parent behavior lacked a direct integration regression test. Added `TestSaveDerivedMemorySupportsConsistentMultiParentMerge`: two independent roots, one advanced to revision 2, then a revision-3 record superseding both current heads; the test also verifies that attempting to branch again from one consumed parent is rejected and does not persist. Code commit: `ee80ac72f214a2c192873257bd7d949fc59259bc`. Exact-head validation has not yet been observed; P7-B remains ACTIVE.

The multi-parent integration test was then tightened to include a negative merge whose creation time is after the earlier parent but before the later parent. It must be rejected, proving chronology is checked against every parent rather than only one selected parent. Follow-up code commit: `fa40c1a6d08b0e9d52185d337c9f708bfdef061a`. Validation remains pending for the latest head.

## P7-B final lineage review follow-up — 2026-12-24

The exact-head checks for code head `fa40c1a6d08b0e9d52185d337c9f708bfdef061a` completed with one formatting-only failure in both PR Standard run `51514582807` and Push Standard run `51514577481`: `plugins/store/sqlite/derived_memory_test.go` contained one extra blank line before the multi-parent merge test. The logs identify no behavioral test failure. Chromium browser E2E and all six cross-builds passed on that head. PR Host Runtime run `51514582802` passed both Linux Bubblewrap and macOS Seatbelt; Push Host Runtime run `51514577398` passed Linux Bubblewrap, with Seatbelt skipped by workflow design.

The formatting defect was corrected in code commit `ecc3e53a2ed42922757bf77554db56533477c715`.

A further fail-closed review of source invalidation found that the pure planner rejected cross-workspace supersession links and cycles but silently tolerated a missing supersession parent. The SQLite caller normally supplies the complete workspace record set, and the write path prevents new dangling links; nevertheless, a missing parent in that snapshot indicates incomplete/corrupt lineage. Proceeding could under-compute the erase descendant closure. The planner now rejects missing parents, with regression coverage for both `unavailable` and `erase` modes. Code commits: `5b014a9bc412d5ceabd64c0d173b09db733ac4c1` (test) and `bd6ee42ff7c92db1ae3ecc57a25ae823e5e49f65` (fail-closed implementation).

Current PR #126 code head: `bd6ee42ff7c92db1ae3ecc57a25ae823e5e49f65`. Exact-head workflow runs for this head have not yet been returned by the GitHub Actions run lookup; no validation pass is claimed. P7-B remains ACTIVE pending exact-head Standard and Host Runtime validation and the final bounded review. P7-C has not started.

## P7-B closure and P7-C activation — 2026-12-24

P7-B is **CLOSED** at exact PR #126 code head `bd6ee42ff7c92db1ae3ecc57a25ae823e5e49f65`. The bounded exit review is recorded in `docs/reviews/P7_B_EXIT_REVIEW_2026-12-24.md`.

Exact-head validation:
- PR Standard `51516703199`: SUCCESS (Go checks/race tests, Chromium E2E, six cross-builds, merge-tree audit).
- Push Standard `51516697649`: SUCCESS (Go checks, Chromium E2E, six cross-builds; merge-tree audit skipped by design).
- PR Host Runtime `51516703180`: SUCCESS (Linux Bubblewrap and macOS Seatbelt).
- Push Host Runtime `51516697642`: Linux Bubblewrap SUCCESS; macOS Seatbelt skipped by design.

The final bounded review added fail-closed rejection of dangling supersession parents so source erasure cannot silently under-compute descendant closure. The latest exact-head CI passed all required checks.

**P7-C — Selective consolidation is now ACTIVE.** Its first deliverable is a deterministic, provider-independent candidate model and policy contract, not an immediate model call or semantic merge. Candidate generation, eligibility, decision, and application must be separate stages. Similarity may nominate candidates but must never authorize a merge or deletion. Preserve critical facts, exact numbers, URLs, source IDs, chronology, workspace scope, and correction lineage. Use deterministic fake/local judges in CI; real paid Provider calls remain separately gated by explicit approval.

P7-D correction/conflict and versioned export/import semantics, and P7-E labelled evaluation/calibration, remain future phases. No retrieval ranking change or arbitrary memory quota is introduced by activating P7-C.

## P7-C implementation update — 2026-12-24

PR #126 now contains the first deterministic nomination and review-eligibility slices, plus Unicode normalization and expanded input-byte accounting. These are provider-independent and do not write memory or alter retrieval. NFKC/full case-fold/whitespace normalization is applied only to comparison features; original memory content is preserved.

Code head: `d35e9f751945e359f00dcc814509cd526c837b6e`. The prior head's host-runtime PR checks passed Linux Bubblewrap and macOS Seatbelt. Its Standard Go formatting gate failed on import ordering; the formatting correction is present in `d35e9f7`, but exact-head Standard CI has not yet been observed. P7-C remains ACTIVE and these slices are not yet accepted.

The caller contract remains important: eligibility depends on a genuinely complete authoritative policy snapshot. A boolean flag cannot itself prove complete current-head, pin, unresolved-correction/conflict, or source-availability data. No paid Provider call has been made.

## P7-C proposal validation slice — 2026-12-24

PR #126 now adds a pure proposal validator after nomination and eligibility screening. It re-screens the candidate, checks append-only two-parent lineage and revision, enforces exact source-reference preservation, and rejects proposals that drop protected content literals. It performs no persistence or model invocation.

Code head: `5eb0915c9af481c2a28f40fd8cbf1c79bde3db4f`. Exact-head Standard and Host Runtime validation are pending. P7-C remains ACTIVE. The next apply layer must revalidate current-head and policy/source state inside the same SQLite immediate transaction that appends the successor; a previously valid proposal can become stale before application.


## P7-C claims and complete-content provenance follow-up — 2026-12-24

Current code head: `ed853582a256123e5624027542e52ea1bbe2747b`.

The pure proposal validator now requires every non-whitespace character in the final proposal content to be covered by one or more source-backed claims. This closes a gap where individually valid claim substrings could coexist with additional unsupported text elsewhere in the proposal. A regression test appends an unsupported assertion and verifies rejection.

The `DerivedMemoryClaim` contract provides traceability from content fragments to authoritative source references and timestamps. It does not prove semantic entailment; that remains a limitation to preserve explicitly rather than overstate the guarantee.

Exact-head validation status:
- PR and Push Standard CI: changed-Go-file formatting passed; all six cross-builds passed; PR merge-tree audit passed. Go checks/race tests and Chromium browser E2E are still running.
- Push Host Runtime: Linux Bubblewrap passed; Seatbelt is skipped by design.
- PR Host Runtime: Linux Bubblewrap passed; macOS Seatbelt remains queued.

P7-C remains ACTIVE and these changes are not accepted until exact-head PR Standard CI and PR Host Runtime checks finish. Next engineering gate: design and implement a minimal SQLite append-only apply path that performs the full authoritative revalidation inside the same immediate transaction as persistence. The protection/pin and unresolved correction/conflict state must be read from authoritative storage, not asserted by a caller-supplied completeness boolean. Do not introduce paid Provider calls, automatic eviction, retrieval ranking changes, or a new storage subsystem as part of this slice.

## P7-C transactional apply boundary review — 2026-12-24

A source-level review of the current SQLite persistence boundary found that the planned apply operation cannot yet perform every required authoritative check without inventing a new policy store:

- `SaveDerivedMemory` already uses an SQLite immediate transaction and rechecks source existence, source workspace ownership, source timestamps when supplied, parent existence, current lineage-head status, and revision/chronology before appending.
- The current `derived_memories` table stores immutable memory payloads and indexed lifecycle metadata. It does not persist authoritative pin/protection state or unresolved correction/conflict state.
- `ConsolidationEligibilityContext` currently receives `PolicySnapshotComplete`, `ProtectedMemoryIDs`, and `UnresolvedMemoryIDs` from its caller. The boolean is an assertion, not evidence that those sets are complete or authoritative.
- Reconstructing current heads from the complete workspace lineage and rechecking source rows can be done transactionally with the existing storage model. Pin and unresolved correction/conflict checks cannot be independently re-established from current authoritative storage.

**Decision:** do not add an apply API that treats caller-supplied policy completeness as authority, and do not introduce a speculative policy schema solely to unblock P7-C. Keep proposal validation pure and fail-closed. The transactionally persisted apply step is gated on P7-D defining authoritative correction/conflict and protection semantics and their storage/read boundary; then revalidate those states, current heads, and sources inside the same immediate transaction that appends the successor. This is a sequencing dependency, not a reason to broaden P7-C with an incomplete policy subsystem.

This review does not change the no-paid-Provider, no-automatic-eviction, and no-retrieval-ranking-change constraints.

## Exact-head verification completed — 2026-12-24

For PR #126 code head `ed853582a256123e5624027542e52ea1bbe2747b`:
- PR Standard CI run `51563945335`: SUCCESS (Go checks, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six platform cross-builds).
- Push Standard CI run `51563941596`: SUCCESS.
- PR Host Runtime run `51563945346`: SUCCESS (real Linux Bubblewrap and macOS Seatbelt).
- Push Host Runtime run `51563941536`: SUCCESS (Linux Bubblewrap; macOS is skipped by workflow design).

This supersedes the earlier pending/queued status notes for this exact SHA. P7-C remains ACTIVE; green CI validates this code slice, not the missing transactional apply or semantic correctness of generated claims. The apply path remains gated on P7-D's authoritative protection/correction/conflict boundary.

## P7-D authoritative policy source inventory — 2026-12-24

A focused source review was performed against PR #126 branch `integration/runtime-artifact-v1-stack` at code head `ed853582a256123e5624027542e52ea1bbe2747b`.

Confirmed implementation facts:

- `plugins/pack/memory/lifecycle.go` defines `DerivedMemory`, source provenance, `SupersedesIDs`, revisions, and active/retracted/provenance-incomplete statuses. It has no durable pin/protection state, correction actor/reason/type, or unresolved-conflict relation.
- `plugins/store/sqlite/derived_memory.go` persists immutable records in `derived_memories`, validates source existence/workspace and append-only current-head lineage, and applies source invalidation transactionally. Its schema contains no separate authoritative policy or correction/conflict records.
- `plugins/pack/memory/consolidation_eligibility.go` accepts `ProtectedMemoryIDs`, `UnresolvedMemoryIDs`, `CurrentHeadIDs`, and `AvailableSources` from its caller. `PolicySnapshotComplete` is also caller-supplied. These fields are useful inputs to a pure screening function, but are not themselves authoritative storage or proof that the snapshot is complete.
- `plugins/store/sqlite/artifact_memory_policy.go` stores per-Artifact indexing opt-in/default-off. That policy controls Artifact search projection eligibility; it is not a user pin on a derived memory and must not be reused as one.
- Existing `SupersedesIDs` expresses lineage only. It does not encode whether a successor was a user correction, an automated consolidation, a retraction, or a clarification, nor whether two current claims remain in unresolved conflict.

P7-D design gate:

1. Define the minimal durable semantics for explicit protection (pin/unpin), correction/retraction/clarification, and unresolved conflict/resolution before choosing tables or APIs.
2. Every state change must be attributable and timestamped; corrections/conflict resolution must reference exact workspace-scoped memory/claim identities and preserve prior history.
3. Define how a conflict attaches to claims or records, what makes it unresolved, and what explicit action resolves it. Do not infer resolution from similarity, revision order, or model confidence.
4. Define pin lifetime and scope, including behavior when a pinned record is superseded, retracted, source-invalidated, or erased. A pin must never override workspace authorization or an explicit erasure request.
5. Only after those semantics are testable should SQLite expose authoritative readers/writers. Transactional consolidation apply must read those records, source availability, and current lineage heads inside the same immediate transaction; caller booleans/sets cannot authorize it.
6. Keep source retention/erasure semantics distinct from correction and protection. Existing SessionEvent/Artifact invalidation paths remain authoritative for source lifecycle.

No production schema or code change is approved by this inventory alone. It confirms that P7-C apply must remain blocked until the P7-D authority contract exists. The review found no justification to add a generic policy framework, reuse Artifact indexing policy, or trust caller-asserted completeness. P7-C remains ACTIVE; P7-D design work may proceed only as the prerequisite needed to unblock its apply boundary. No Provider call or PR merge was performed.


## P7-D governance semantics proposal — 2026-12-24

The source inventory is complete enough to define a minimal behavioral contract. This section records the implementation decision before any production schema is added.

### 1. Protection is an explicit, version-scoped state

- A pin/unpin action targets one exact `(workspace_id, derived_memory_id)`, not a content hash or a mutable "current memory" alias.
- Pin and unpin are append-only, attributable actions. Current pin state is derived from the latest valid action for that exact target; missing or malformed history fails closed for consolidation.
- A pinned record is ineligible for consolidation. Pinning is not a claim that its content is true; it only protects that version from automated consolidation.
- Pin does not silently transfer to a successor. A successor is a new identity and requires an explicit pin if it should also be protected. This avoids surprising propagation across corrections or automated rewrites.
- Supersession does not erase the historical pin record. A retracted or superseded record is already ineligible for consolidation for its lifecycle status; the old pin remains audit history but does not authorize or protect a different successor.
- Explicit source erasure and workspace authorization always outrank pin state. Pin must never prevent a valid erasure request.

### 2. Correction, clarification, and retraction are distinct append-only relations

- A correction records that a specific prior memory or claim is being replaced because it was wrong or materially inaccurate. It must identify the exact prior target and the exact successor target, with an attributable actor, timestamp, reason, and supporting authoritative evidence where available.
- A clarification narrows or qualifies a prior statement without asserting that the entire earlier statement was false. It must preserve the relation to the prior target; it must not silently rewrite the old record.
- A retraction withdraws a prior memory/claim from current use without requiring a replacement. It is not equivalent to source erasure: the evidence archive remains governed by its own retention and erasure rules.
- These actions do not mutate DerivedMemory rows. They append governance facts and, where a new derived interpretation is needed, append a successor through the existing lineage mechanism.
- A correction/clarification is unresolved for consolidation purposes until its target relation is explicitly settled. A retracted target is not eligible regardless of whether a replacement exists.

### 3. Conflict is a first-class relation between exact claims

- A conflict identifies at least two exact workspace-scoped claim identities (memory ID + claim ID); record-level references are allowed only for legacy memories without claims.
- Opening a conflict is an append-only, attributable event. It does not select a winner and does not change either claim's content.
- A conflict remains unresolved until an explicit resolution event references that exact conflict identity. Similarity, revision order, source count, confidence score, or model output cannot resolve it implicitly.
- Resolution must state its disposition (for example: one claim supersedes another, both are contextually qualified, or the conflict is withdrawn as invalid) and include an attributable actor, timestamp, rationale, and evidence references where applicable.
- An automated Agent may prepare a resolution proposal, but it cannot make that proposal authoritative merely by writing a derived memory. The authority boundary must represent an explicit user-authorized action or a separately defined trusted policy action.
- Reopening a previously resolved conflict creates a new append-only conflict episode linked to the earlier one; it does not rewrite the old resolution.

### 4. Authority and transaction boundary

- Governance records are workspace-scoped and append-only. Every action has a stable ID, action kind, target identity, actor/principal, timestamp, and typed payload; correction/conflict actions additionally retain their exact relation and evidence references.
- The authoritative current state is reconstructed from validated governance records, not caller-provided booleans or ID sets. Invalid sequence, cross-workspace references, unknown action kinds, or missing required actor/target data fail closed.
- The SQLite write API validates target existence and workspace ownership inside an immediate transaction. No governance action may refer to a target in another workspace.
- Consolidation Apply reads the complete relevant governance history/state, source availability, and complete current lineage heads on the same SQLite connection and inside the same immediate transaction that appends the successor. It rejects either parent if pinned, subject to an unresolved correction/clarification, or involved in an unresolved conflict.
- The pure candidate/proposal functions may continue accepting explicit snapshots for deterministic tests, but a persistence API must not accept caller assertions as its authority source.

### 5. Minimal implementation shape and exclusions

The preferred first implementation is one narrowly scoped append-only SQLite governance-event ledger with typed Go constructors/validators and transaction-bound readers. Separate tables or indexes should be added only where query correctness or bounded reads require them; do not introduce a generic policy engine or a new service.

The ledger is not a replacement for immutable SessionEvent/Artifact evidence, DerivedMemory lineage, source retention, or source erasure. It must not store source content redundantly. Evidence references remain workspace-scoped and are revalidated against authoritative source storage when an operation requires live evidence.

Out of scope: automatic conflict resolution, model-authorized pin/unpin, silent pin inheritance, automatic eviction, retrieval ranking changes, paid Provider calls, and generalized multi-tenant authorization redesign.

This is the chosen behavioral contract for the next P7-D implementation slice. Before schema work, tests must cover pin lifecycle and erasure precedence, correction vs clarification vs retraction, exact claim-level conflict identity, explicit resolution/reopening, cross-workspace rejection, malformed history fail-closed behavior, and transaction races with consolidation Apply.


## P7-D typed governance event slice — 2026-12-24

PR #126 adds the first provider-independent Go contract in `plugins/pack/memory/governance.go` with focused tests in `governance_test.go`.

Implemented in this slice:
- Typed event kinds for pin/unpin, correction, clarification, retraction, conflict open/resolve/reopen.
- Required stable event/workspace identity, actor, timestamp, and auditable reason.
- Exact target/successor memory references for correction and clarification; claim-level relations must identify both sides.
- Explicit conflict episode IDs and a closed set of resolution dispositions; reopening must create a distinct episode linked to its predecessor.
- Evidence references are checked for supported source kind and workspace scope.
- A pure target validator checks referenced memory existence, workspace ownership, and exact claim membership against a supplied snapshot.

Deliberate limits:
- This is event-shape and snapshot validation only. It does not yet establish actor authorization, append ordering, pin state, correction/clarification settlement, conflict episode transitions, or authoritative completeness.
- No SQLite ledger, reducer, consolidation Apply integration, or schema change is included. Those remain subsequent slices; no caller-provided snapshot is treated as authority by a future persistence API.

Exact code head: `cf28c35ef296d9363f7e9b37fc2a1bd4d18be174`. Standard and Host Runtime workflows have been created for this exact PR head and are pending/queued at the time of this note. P7-C remains ACTIVE; P7-D contract implementation is in progress.


## P7-D reducer slice — 2026-12-24

This note supersedes the earlier typed-event progress status above for the current implementation.

PR #126 now includes:
- An explicit `relation_resolved` event that settles one exact prior correction/clarification event; a relation cannot be settled twice or settled before it exists.
- A pure append-order reducer for pin/unpin, retraction, correction/clarification settlement, and conflict episode transitions.
- Duplicate event IDs, mixed-workspace histories, duplicate conflict IDs, resolving absent/already-resolved conflicts, reopening unresolved/missing conflicts, and settling unknown relations fail closed.
- Reopened conflict episodes inherit the exact memory/claim pair from the resolved prior episode. Resolution does not mutate the earlier episode.
- Consolidation blocking reasons are projected for pinned/retracted memories and memories participating in unresolved correction/clarification or conflict relations.

The reducer intentionally follows ledger append order rather than sorting timestamps; timestamps can be affected by clock skew. It is a deterministic pure projection only, not an authority source by itself. The SQLite ledger must call it over the complete workspace history inside the same write transaction, after validating target ownership and actor authorization.

Not implemented yet: SQLite event persistence, transaction-bound authoritative reads, actor authorization, source-erasure precedence integration, malformed persisted-history handling at the storage boundary, and consolidation Apply integration. No ranking changes or Provider calls.

Current exact code head: `e3eedac82c617ab34836d625116d41c403e8b80f`. Exact-head CI/Host Runtime results must be checked before accepting this slice. P7-C remains ACTIVE.


## P7-D SQLite governance ledger slice — 2026-12-24

PR #126 now adds `plugins/store/sqlite/governance.go` and a workspace-scoped SQLite event ledger.

Implemented in this slice:
- `memory_governance_events` uses a durable autoincrement sequence as append order, a globally unique event ID, workspace/kind/actor/timestamp index columns, and a typed JSON payload. Updates are rejected by a SQLite trigger; workspace purge is the explicit authorized deletion boundary.
- Store initialization creates the ledger schema alongside derived-memory storage.
- `AppendGovernanceEvent` holds `BEGIN IMMEDIATE` while it loads and validates the complete workspace memory snapshot, checks exact memory/claim ownership, checks correction/clarification successors directly extend the referenced target, validates any supplied evidence against live SessionEvent/Artifact rows, reduces the existing append-ordered history plus the proposed event, and only then inserts.
- Persisted event payloads are checked against their indexed identity, kind, actor, workspace, and timestamp columns. Malformed rows and invalid transition history fail closed.
- Transaction-bound readers expose the complete ordered events and reduced workspace state.
- Workspace purge preview and apply now count and remove the workspace's governance events in the same purge transaction.
- Source erasure remains authoritative over pinning: the existing source-specific deletion transaction erases affected derived-memory lineage; the append-only governance history remains intact until an explicit workspace purge.

Limits still in force:
- `Actor` is currently a required attributable local-process label, not an authenticated principal. The SQLite store has no identity-provider or authorization boundary, so this slice does not claim actor authentication or permission enforcement.
- Governance history is intentionally retained when an individual source is erased; historical references do not resurrect erased memories. Current consolidation must always re-check the live memory rows and authoritative source availability.
- Consolidation proposal Apply has not yet been wired to read governance state, source availability, and current lineage heads in one immediate transaction. No automatic merge, eviction, ranking change, or Provider call is included.
- Transaction race tests and exact-head CI/Host Runtime acceptance remain pending for this slice.

Current code head: `5d7dd79071315b702b3042b6ad5da100b9b9ce75`. PR Host Runtime Acceptance run `51585774425` completed SUCCESS on this exact code head: real Linux Bubblewrap and macOS Seatbelt both passed. Standard CI run `51585774280` is still running; the slice is not accepted until the race suite, command builds, Chromium E2E, and all cross-build jobs complete. P7-D remains ACTIVE; P7-C remains open pending the transactional Apply boundary.


## P7-C / P7-D transactional consolidation apply — 2026-12-24

PR #126 now includes the first SQLite-backed `ApplyConsolidationProposal` path.

- The store accepts a candidate pair and proposal, but does not accept caller-supplied policy-completeness flags, current-head sets, source-availability lists, pin sets, or unresolved-relation sets as authority.
- Under one `BEGIN IMMEDIATE` transaction it loads and validates the workspace memory snapshot, reconstructs current lineage heads, regenerates the bounded deterministic candidate, reduces the complete append-ordered governance ledger, resolves only the proposal's required source identities against live SessionEvent / Artifact storage, screens eligibility, validates proposal lineage and source-backed Claims, and appends the successor.
- The candidate scan fails closed when active workspace memory records exceed the existing 64-record nomination bound. Source availability checks are restricted to the evidence referenced by the bounded active-memory snapshot.
- Concurrent Apply calls against the same parent heads are covered by a test requiring exactly one successful successor append.
- A workspace-scoped `derived_memory_id_reservations` table now reserves every memory identity at append time. Existing rows are backfilled from live derived-memory records and historical governance event targets. Source erasure deletes derived content but retains the reservation, preventing a new record from reusing an identity and inheriting old Pin / Retraction / Conflict state. Workspace Purge preview/apply includes the reservation rows and is the explicit identity-reset boundary.

Tests added in this slice cover ID reuse after source erasure, pin-blocked Apply, explicit Unpin, source and claim validation through the transactional Apply path, duplicate/stale Apply rejection, and concurrent Apply serialization.

Current code head: `2b446518ba7e4d26df494d21a3b211b5de29563e`. Exact-head formatting has passed. Standard CI is still running (Vet / race test / command build not yet complete); Linux Bubblewrap host acceptance passed, while Seatbelt was skipped on this run. Do not close P7-C or P7-D until exact-head validation completes and the storage/apply boundary receives a final review.

Remaining explicit limit: `Actor` is still a required local attribution label, not an authenticated principal. This slice does not claim actor authentication or permission enforcement.


## P7-C / P7-D exact-head verification refresh — 2026-12-24

The consolidation Apply implementation and its follow-up regression fixes are now validated on PR-triggered Standard CI for code commit `229cc38f430e6cfafcff7f6770d552c84b9e7c46`:

- Standard CI run `51610773959`: SUCCESS (changed-Go formatting, Vet, full race-enabled Go test suite, command builds, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds).
- The initial Race Detector failure was caused by two stale test expectations, not a production data race: the pin-blocked Apply test asserted a specific internal error string instead of the fail-closed behavior, and the Workspace Purge fixture omitted the newly introduced memory-ID reservation count. Test-only corrections are in commits `7a9c571517c41add4d1ee037c889b3dd21d08caf` and `229cc38f430e6cfafcff7f6770d552c84b9e7c46`.
- PR Host Runtime run `51610773933`: Linux Bubblewrap SUCCESS. The macOS Seatbelt job was cancelled once and has been explicitly re-queued; it is still pending and must pass before this exact candidate's full host-runtime gate is closed.
- Push Host Runtime run `51610768382`: Linux Bubblewrap SUCCESS; macOS Seatbelt skipped by workflow design, so it is not evidence of a Seatbelt pass.

The fixes change test expectations only; no production behavior changed in these two commits. P7-C and P7-D remain ACTIVE pending the Seatbelt rerun and final bounded review. The remaining known authorization limitation is unchanged: governance Actor is a local attribution label, not an authenticated principal. Claims provide provenance traceability, not semantic entailment proof. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D bounded storage and archive-boundary review — 2026-12-25

A further review found one concrete identity-reservation bypass in the source-invalidation path. `applyDerivedMemorySourceInvalidationConn` appended provenance-incomplete successors directly to `derived_memories`, instead of using the shared append helper that also reserves the workspace-scoped memory ID. This could leave an erased successor identity reusable even though ordinary saves and consolidation Apply reserve IDs.

The correction on PR #126:
- routes invalidation successors through `appendDerivedMemoryConn`, preserving the same transactional validation and identity-reservation behavior as ordinary append;
- adds a regression to `TestDerivedMemoryInvalidationIsAtomicAndAppendOnly`: after the source lineage is erased, attempting to reuse the invalidation successor ID as a new root must fail.

Exact code head: `52d2fdd519dee6c6a715ab23788147e792ddd8dd`.
- Push Standard CI run `51625740701`: changed-Go formatting, Vet, and all six cross-builds passed; the race-enabled Go suite and Chromium browser E2E were still running at the time of this note.
- Push Host Runtime run `51625740715`: Linux Bubblewrap passed; macOS Seatbelt was skipped by workflow design. No Seatbelt pass is claimed for this SHA. The earlier PR-triggered Seatbelt retry remained cancelled, so exact-head macOS acceptance is still outstanding.

### Export/import boundary finding

The source-level review of `memory_export.go`, `memory_import.go`, and `memory_import_validate.go` confirms that Memory Export V2/V3 contains only Jobs, DAG Steps, and raw SessionEvents. It does not export/import DerivedMemory records, governance events, or memory-ID reservations. Artifact V4 is a separate raw Artifact archive; its documented contract also does not transfer Artifact Memory indexing policy/projections. These formats are history/artifact archives, not a complete workspace backup or full memory-governance restore.

Decision for the current implementation:
- Keep V2/V3 backward-compatible and history-only; do not silently add derived records or governance state to an existing archive format.
- Do not import governance events as immediately authoritative policy. The current Actor field is only a local attribution label, not an authenticated principal; importing Pin, Retraction, Correction, or Conflict state as trusted authority would cross a trust boundary.
- A future derived-memory archive requires a separately versioned, explicit contract for workspace/source identity remapping, lineage and claim provenance, reservation collision handling, and the trust/disposition of imported governance history. This is not a reason to add a generic backup subsystem in P7.
- Existing export/import documentation must explicitly say that DerivedMemory, governance history, and reservations are excluded. External copies remain outside local purge/erasure control.

This is a confirmed P7-D scope gap, not a completed feature. P7-D cannot close until the user-visible archive contract clearly distinguishes history export from full memory backup and the derived-memory export/import disposition is explicit. No derived-memory archive or governance import is implemented by this review.

### Bounded storage observations

- Consolidation nomination is bounded to at most 64 active records and 64 KiB of candidate content/source metadata. However, authoritative current-head reconstruction currently reads and validates the workspace's full derived-memory history. This preserves fail-closed lineage validation but means historical-row read cost is not bounded by the 64-record nomination limit. No production optimization is justified without a representative growth benchmark; retain this as a measured-scaling follow-up.
- The governance reducer returns a value projection containing Go maps. Those maps are caller-mutable, but the projection is not persisted or accepted as authority by consolidation Apply; the store rebuilds it from the full ledger inside the write transaction. This is an API ergonomics/defensive-copy consideration, not a demonstrated authority bypass.
- Repeated Pin/Unpin actions remain distinct append-only audit events; Retraction is intentionally one-way in the current contract. Actor authentication/authorization remains absent and must not be implied.

P7-C and P7-D remain ACTIVE. P7-E has not started. The code head is now fully validated by exact-head PR Standard CI and Host Runtime acceptance (see the 2026-12-25 verification update below). The archive contract documentation remains an open P7-D completion item. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D exact-head acceptance — 2026-12-25

The source-invalidation ID-reservation correction is fully validated at PR #126 code SHA `52d2fdd519dee6c6a715ab23788147e792ddd8dd`:

- PR Standard CI run `51625750863`: SUCCESS. Go formatting, Vet, full race-enabled test suite, command builds, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds passed.
- PR Host Runtime run `51625750799`: SUCCESS. Real Linux Bubblewrap and real macOS Seatbelt runtime jobs both passed.
- The earlier push-triggered run `51625740701` also completed successfully, including Race Detector and Chromium E2E; the PR-triggered exact-head runs above are the authoritative final acceptance evidence.

The invalidation successor now uses the shared transactional append helper and reserves its ID; the regression confirms the erased successor identity cannot be reused. The archive contract was clarified in `docs/MEMORY_IMPORT.md` at code commit `073a04044a65230345e85223830e6f6e1f174cf9`: V2/V3 are history-only and exclude DerivedMemory, claims/lineage, governance events, and memory-ID reservations; Artifact V4 remains separate. A future portable derived-memory archive requires a separately versioned trust and identity-mapping contract and is not implemented.

This closes the exact-head CI/Host Runtime validation gate, not all of P7-D. The remaining P7-D work is to complete the archive-contract review and verify that user-facing documentation and tests consistently describe the exclusions. P7-C/D remain ACTIVE; P7-E has not started. Actor remains local attribution only, not authenticated authorization. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D archive disposition and exact-head verification — 2026-12-25

The archive-contract review now has an explicit product-scope disposition, recorded in PR #126 `docs/MEMORY_IMPORT.md` and `docs/MEMORY_RAW_RAG.md`:

- Memory Export V2/V3 remains a backward-compatible history-only archive (Jobs, DAG Steps, raw SessionEvents). DerivedMemory records, Claims/lineage, governance events, and ID reservations are explicitly excluded.
- Artifact V4 remains a separate raw Artifact archive. It does not transfer Artifact Memory indexing policy/projections or DerivedMemory governance state.
- Neither format is a full workspace backup, portable long-term-memory snapshot, or governance restore. Checksums are corruption detection, not authenticated authorship.
- A portable DerivedMemory archive and trusted governance-history import are explicitly deferred, not silently omitted from an existing format. Any future implementation requires a separately versioned identity/source-remapping, provenance, reservation-collision, and trust/disposition contract.
- External copies remain outside local purge/erasure control and require independent retention/access management.

**P7-D scope decision:** P7-D requires correct and unambiguous export/retention/erasure boundaries; it does not require implementing a portable DerivedMemory archive or importing governance history as trusted policy. The latter is a separate future portability feature and remains a documented non-goal for P7. This closes the ambiguity in the prior "confirmed gap" wording, but does not by itself close P7-D: the remaining code/test review and governance lifecycle acceptance still apply. No archive format was extended and no derived-memory export/import feature is claimed.

The RAW-RAG architecture document now points to `MEMORY_IMPORT.md` for the command/API contract and records the same boundary without duplicating its detailed format specification.

Exact-head verification for the latest PR #126 commit `073a04044a65230345e85223830e6f6e1f174cf9`:
- PR Standard CI run `51686681917`: SUCCESS.
- PR Executor Host Runtime run `51686682036`: SUCCESS, including real Linux Bubblewrap and macOS Seatbelt.
- This commit only clarifies documentation; the underlying code head `52d2fdd519dee6c6a715ab23788147e792ddd8dd` retains its previously recorded full code validation.

P7-C and P7-D remain ACTIVE pending the final bounded implementation review and exit decision. P7-E has not started. Actor remains a local attribution label, not an authenticated principal; Claims provide provenance traceability, not semantic entailment proof. The full-history current-head reconstruction cost remains a measurement follow-up, not a speculative optimization target. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D final bounded review update — 2026-12-25

The earlier progress notes above are retained as chronological history. The following is the current state and supersedes any earlier "pending" or "outstanding" validation statements.

### Exact-head validation

PR #126 code head `e90769d6f055e6377254f10252dde54a0572f7f3` completed:
- PR Standard CI run `51691130128`: SUCCESS — Go checks, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds.
- PR Executor Host Runtime run `51691130058`: SUCCESS — real Linux Bubblewrap and real macOS Seatbelt.
- Push Standard CI run `51691126585`: SUCCESS.

The final code head includes persisted SQLite conflict-episode lifecycle coverage (`TestGovernanceConflictEpisodesPersistResolveAndReopenInAppendOrder`) and exact claim-pair persistence coverage (`TestGovernanceClaimConflictPersistsExactClaimPair`). These tests verify append-order semantics, blocked participants, premature reopen rejection, explicit resolution, prior-episode linkage, and exact claim identity checks.

### Current P7-C disposition

Implemented and exact-head validated:
- bounded deterministic candidate nomination and eligibility screening;
- proposal validation for current candidate parents, revision, workspace/kind, exact source union, protected literals, and source-backed claim coverage;
- transactional SQLite Apply that derives current heads, governance state, and authoritative source availability inside one immediate transaction;
- durable memory-ID reservations and atomic source invalidation / workspace purge behavior;
- concurrent Apply serialization, stale candidate rejection, and pin/unpin gating.

The proposal-generation boundary remains intentionally caller-supplied: the memory package validates a proposed result, and SQLite transactionally revalidates and applies it. There is no production model-generation adapter or automatic model invocation in this slice. This is deliberate under the no-unapproved-Provider-call constraint; deterministic governance and acceptance do not require paid calls. Claims prove declared provenance coverage, not semantic entailment. Do not describe this as a semantic fact-verification system.

The bounded nomination limit is 64 active records / 64 KiB, while current-head reconstruction still reads historical derived-memory rows. Keep that as a measured scaling follow-up; do not optimize without a representative growth benchmark.

### Current P7-D disposition

Implemented and exact-head validated:
- append-only typed governance events and append-order reducer;
- workspace-scoped SQLite ledger with transaction-bound target/source validation;
- Pin/Unpin, Correction, Clarification, Retraction, exact claim-level Conflict open/resolve/reopen;
- source erasure precedence over pin, durable identity reservations, and Workspace Purge accounting;
- transactional Apply integration that reads governance, sources, and lineage heads atomically;
- export/import contract clearly stating V2/V3 history-only and Artifact V4 separate; no claim of full memory backup or governance restore.

Explicit limits remain: Actor is a local attribution label, not authenticated identity or authorization; no user identity/permission enforcement is claimed. Portable DerivedMemory archive and trusted governance-history import are deferred as a separately versioned portability feature, not a P7-D omission. External copies remain outside local purge control.

### Exit decision

P7-B is CLOSED. P7-C and P7-D implementation and exact-head automated validation are complete at the stated code head, subject to final bounded review of the contracts and documented limitations. P7-E remains NOT STARTED; no importance/decay ranking calibration or labelled private-corpus evaluation is claimed. The next work item is to complete that bounded review and decide whether any concrete correctness issue remains before opening P7-E. No paid Provider call, PR merge, or main-branch change has occurred. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## Authoritative P7 status refresh — 2026-12-26

This entry supersedes earlier status snapshots in this document that describe P7-E as NOT STARTED or P7-C/P7-D as awaiting final implementation review.

- P7-A, P7-B, P7-C, and P7-D are CLOSED for their agreed implementation scope, with exact-head automated validation recorded in the relevant sections and `docs/MASTER_PLAN.md`.
- P7-E is ACTIVE. E1 and E2 implementation/automation scope is complete. The evaluator now uses typed Evidence identities (`session_event` / `artifact`), validates authoritative source kind and synthetic workspace alias for labels and returned results, and reuses the existing metrics and privacy machinery.
- Exact code head `56590762a82e3450181e38e245af6c4f67aa3513` passed Push/PR Standard CI (`51891389274` / `51891393667`) and Push/PR Host Runtime (`51891389089` / `51891393893`). The P7-E plan records the typed-contract details.
- No approved private labelled corpus has been evaluated and the local private alias adapter is not implemented or validated. No real retrieval-quality baseline or miss categorization is claimed; synthetic smoke tests are not quality benchmarks. Production ranking is unchanged. E3/E4 remain not started.
- P7 as a whole is NOT COMPLETE. The next dependency is a user-approved local labelled corpus; only then should the private alias adapter be implemented/validated and E3/E4 reconsidered. No private IDs, mappings, or payloads belong in repository or CI.

PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged. The post-P7 P0–P7 Architecture Review & Readiness Assessment remains a later gate, not current work.

## Local RAW-RAG smoke checkpoint — 2026-12-27

The project-owned local corpus adapter is now implemented on PR #126 and has been exercised against a real local Loom SQLite database from the controlled Provider approval test. It creates an owner-only immutable snapshot, redacted worksheet, private source manifest, anonymous evaluator JSONL, and a snapshot-bound SessionEvent-only report without uploading source content or calling a Provider. Two data-contract defects found during this run were fixed: the converter accepts the manifest snapshot fingerprint, and bootstrap worksheets carry conservative `literal`/`development` review defaults.

This run produced one query and three candidates after assistant first-pass labels. It is chain-validation evidence only, not human ground truth or a representative retrieval-quality baseline. P7-E remains ACTIVE; human review, a larger corpus, and miss categorization are still required. Production ranking remains unchanged.
