# P7-A — Memory Governance Baseline Review

> Historical snapshot: this review records the initial 2026-12-23 baseline and its then-open P7-A decision. Its `IN_PROGRESS` exit-status wording below is superseded by the later P7-A closure recorded in `docs/MASTER_PLAN.md` and `docs/P7_MEMORY_GOVERNANCE_PLAN.md`. Do not use this document's original status snapshot as the current phase status. The source findings remain useful historical rationale unless superseded by a later implementation/review record.

Date: 2026-12-23

## Review scope and exact source baseline

- Code candidate: PR #126, `integration/runtime-artifact-v1-stack` at `c756433e457ff0ce34f666b99a57a5e99df4efd2`.
- Documentation candidate: PR #112, `docs/loom-master-plan`; P7-A plan and RAW-RAG policy reviewed at the branch head recorded with this review.
- This is a source-level review. It does not claim a private-history benchmark, live Provider validation, or production acceptance.

## Findings mapped to governance invariants

| Invariant | Existing implementation / evidence | Gap or disposition |
|---|---|---|
| Raw source immutability | `session_events` remains authoritative; the SessionEvent search projection is separately redacted and rebuildable. Artifact bytes remain in content-addressed Blob storage; Artifact text projection is separately derived and redacted. | Preserve this separation. Never store corrections by rewriting raw events or Blob bytes. |
| Provenance and identity | SessionEvent hits carry event/job/session/sequence/time identity. Artifact hits carry workspace, Ref, Blob SHA-256, source path/name, policy version and capture time. Mixed results use typed evidence kinds and stable source IDs. | Existing provenance is sufficient for current source kinds; do not synthesize SessionEvent IDs for Artifact evidence. |
| Workspace authorization | Both SessionEvent and Artifact queries apply workspace scope before results are returned. Mixed retrieval calls each source-scoped search independently. | Keep scope as a hard authorization filter, never a ranking feature or fallback. Existing tests cover cross-workspace leakage. |
| Lexical relevance | SessionEvent uses redacted FTS5/trigram projection, BM25, strict query then bounded fallback; Artifact uses its own opt-in redacted FTS5/trigram projection and BM25. | Current search is lexical, not semantic. Existing CJK, natural-language fallback and task-derived smoke tests are regression coverage, not a representative benchmark. |
| Mixed-source ranking | `Store.Search` merges independent source ranks with RRF (constant 60). BM25 scores are not compared across corpora. Ties use source time and stable source key. | No explicit importance, evidence confidence, or temporal decay. This is a confirmed ranking-model gap, not evidence that embeddings are needed. |
| Time semantics | SessionEvent BM25 ordering uses timestamp only as a secondary tie-breaker; Artifact lexical ordering uses BM25 then Ref ID. Mixed RRF ties may use source time. | No half-life/decay score. Event time and Artifact capture time remain source timestamps; do not mutate them when retrieval utility decays. |
| Importance | No importance field or independent importance assessment record is used by either source query or RRF. | Define bounded, provenance-bearing, neutral-default semantics before adding schema. Explicit user designation must remain distinguishable from derived assessment. |
| Confidence and conflict | Typed provenance exists, but no general evidence-confidence or claim-conflict model participates in retrieval. | Do not equate model certainty with evidence quality. Confidence signals need explainable origins and must not collapse contradictory sources. |
| Correction and supersession | Raw records are append-only in the reviewed source path; there is no generic append-only memory claim correction/supersession chain in the reviewed retrieval API. | P7-C needs a separate derived correction relation with exact target, actor, reason, time and correction type. Historical source remains inspectable. |
| Artifact indexing consent | Artifact body indexing is per-Ref opt-in, default-off; policy changes invalidate projection; eligibility is bounded and conservative; redaction is applied before indexing; Ref deletion cascades its policy. | Keep capture distinct from indexing. Continue testing cascade of projection/FTS state and workspace purge. |
| SessionEvent retention | Preview/prune is workspace-scoped, cutoff-based and protects live/resumable Jobs and unfinished steps. Delete triggers remove corresponding redacted projection/FTS entry. Jobs, steps, facts, usage and user-created exports are not deleted by this operation. | This is event retention, not whole-workspace deletion. CLI/operator messaging must preserve that distinction. |
| Workspace purge | Preview inventories attributable data classes; apply takes a fresh workspace Job-ID snapshot under writer reservation, deletes workspace Artifact refs/blobs and related Job/event data transactionally, and blocks on pending publication or immutable verification reconciliation. | A blocked purge is intentional. Purge cannot erase user-copied exports, external backups or snapshots outside Loom's control. Validate every newly introduced derived table's FK/cascade behavior in the purge regression suite. |
| Export and backup scope | Memory export creates a user-controlled file; FTS projections are rebuildable and not exported as authoritative records. | Workspace purge cannot claim to erase exported files or backups already copied outside Loom. Raw SQLite static encryption and key lifecycle remain deferred pending portability/recovery design. |
| Evaluation | Deterministic task-derived smoke tests exist for SessionEvent and mixed Event/Artifact retrieval; the documented local labelled protocol supports multiple relevant labels, partial relevance and hard negatives. | No approved real-history labelled dataset has been run. Do not commit private corpus or source-ID mappings. |

## Exact current ranking behavior

1. SessionEvent search obtains up to the requested limit from BM25 ordering, with event timestamp as a secondary key. When the trigram query cannot be formed, the bounded workspace-scoped substring path orders by event timestamp.
2. Artifact search obtains up to the requested limit from its own BM25 ordering, with Ref ID as a deterministic secondary key.
3. Mixed search merges the two already-ranked lists using reciprocal-rank fusion with (k=60), then uses source timestamp and stable typed source key for deterministic tie ordering.
4. The final score currently has no explicit importance, confidence, task-state or temporal-decay component. The timestamp is not a decay function.
5. Retrieval trace currently reports query/scope/strategy/count/truncation information; the future ranking trace must expose independently calculated components rather than one opaque composite value.

## Deterministic evaluation baseline

- Existing automated tests: `memory_retrieval_eval_test.go`, `memory_mixed_retrieval_eval_test.go`, `memory_mixed_search_test.go`, and the source-specific index tests.
- Existing metrics include task-derived Precision@k, Recall@k, MRR and empty-result diagnostics; the mixed test checks deterministic repeated order and workspace isolation.
- Existing tests do not establish general semantic quality and do not provide a fixed-clock decay contract because decay is not implemented.
- P7-A should add a pure ranking-function fixture with an injected clock before production ranking changes. Include missing/zero/future timestamps, half-life boundaries, neutral legacy importance/confidence, deterministic ties, and proof that ranking never mutates source timestamps or payloads.
- The real local labelled dataset remains opt-in and outside Git/CI. Run it only after explicit approval of a sanitized sample.

## P7-A decisions

1. No new authoritative memory table is justified yet. The existing raw sources and typed provenance should remain authoritative.
2. Do not add importance/confidence/decay fields to raw SessionEvents or immutable Artifact provenance.
3. If P7-B proceeds, represent ranking metadata as rebuildable/derived data with explicit provenance and neutral legacy defaults; decide whether one compact sidecar table or an extended search projection is smaller only after the pure scoring contract is tested.
4. Keep FTS5 + SQLite + RRF as the comparison baseline. No vector DB, embedding provider, graph DB, Redis, or memory service.
5. Keep retention, workspace purge, export cleanup and external backup deletion as separate scopes with honest operator output.
6. No paid Provider calls are needed or authorized for this review.

## Exit status

The source-level baseline mapping is complete. P7-A remains IN_PROGRESS until the fixed-clock synthetic ranking/evaluation fixture and a final schema/API decision are recorded. P7-B is not yet authorized by evidence.


## Neutral legacy semantics and P7-A decision — 2026-12-23

The P7-A test work now pins two separate contracts on PR #126 code SHA `82407b8702b91f5dcb8441fa47d872640e520657`: a pure fixed-clock temporal-decay reference function, and the actual SQLite mixed-source RRF score for rank-1 SessionEvent and Artifact evidence (`1/(60+1)`). These tests do not combine the signals or change production ranking.

Final metadata/API decision for P7-A:

1. No production schema or API change is justified now. Existing typed source provenance supports the current BM25 + RRF behavior; no labelled dataset demonstrates a ranking improvement from new metadata.
2. Missing/legacy importance and confidence metadata means **no adjustment**, not an invented numeric value. Until importance/confidence have approved, provenance-bearing definitions, they are not ranking inputs.
3. With no approved derived ranking metadata, the current per-source BM25 + RRF result and ordering remain unchanged. Missing source timestamps are neutral only in the test-only decay reference contract; no production half-life is approved.
4. The 30-day half-life is a test vector, not a production default. The temporal-decay helper remains test-only and is not wired into retrieval.
5. P7-B remains conditional. Any future metadata must be derived/rebuildable, carry its own provenance, and define migration/rebuild and neutral legacy behavior before implementation.

P7-A remains IN_PROGRESS because the current test suite pins the temporal reference and RRF baseline separately, but does not define an approved composite score or establish measured retrieval benefit. Next review is limited to actual deterministic tie ordering and whether retrieval traces can explain the existing score without schema changes. No private corpus, paid Provider call, production ranking change, or API change is involved.

## Exact-head CI refresh — 2026-12-23

- Code SHA `82407b8702b91f5dcb8441fa47d872640e520657`: Standard CI push `51301598373` and PR `51301609032` SUCCESS; Linux Bubblewrap passed. Fresh Seatbelt retries are queued: push job `158553317287`, PR job `158553325026`.
- Documentation SHA `35a1bfb122118d113af043556b35fa87367a94b8`: Standard CI `51304664785` SUCCESS (Go checks, Chromium E2E, six cross-builds).
