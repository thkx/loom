# P7-E — labelled retrieval evaluation and ranking calibration

**Status:** ACTIVE — E1 CLOSED; E2 local bootstrap, worksheet conversion, typed alias adapter, and evaluator CLI are implemented and exact-head validated on #126. The first measured baseline remains SessionEvent-only (`-retriever session_event`, default); combined SessionEvent + policy-enabled Artifact evaluation is an explicit opt-in (`-retriever combined`) and is not the first baseline. The only remaining E2 quality gate is a locally invoked, human-reviewed dataset and measured baseline. E3/E4 have not started. No production ranking change is authorized by this plan alone.

## Objective

Establish whether Loom's current workspace-scoped lexical retrieval is good enough for real task recall, and identify which ranking failures are actually caused by relevance ordering rather than missing capture or query formulation.

P7-E is evidence-led. It must not add ranking metadata, recency weighting, importance/confidence scores, embeddings, or a new storage service merely because those mechanisms are plausible.

## Current baseline

The current retriever is SQLite FTS5/BM25 with bounded query construction and a strict-first, pairwise-AND fallback. CJK queries use overlapping trigrams. Existing task-derived tests are regression smoke tests, not a labelled quality benchmark.

The current memory-ranking contract test contains a test-only temporal decay reference function. It verifies deterministic half-life behavior, neutral treatment for missing timestamps, and clamping of future timestamps. It is not connected to production retrieval and must remain so until labelled evaluation justifies a change.

Current known gaps include:
- no explicit recency/task-state weighting in production retrieval;
- no user-feedback relevance labels;
- no production importance/confidence ranking metadata;
- rune-count rather than model-token context budgeting;
- evidence that was never captured cannot be retrieved.

## Dataset boundary and privacy

The labelled corpus must remain local and outside the repository and CI. Do not commit private session logs, raw payloads, source mappings, or per-event excerpts. The project owns candidate discovery and worksheet generation; the user does not need to prepare or hand over a ready-labelled corpus. The only user-side gate is an explicit local invocation selecting the exact workspace/database snapshot and output location. No source content is uploaded or sent to a Provider.

Use the JSONL record contract in docs/MEMORY_RETRIEVAL_EVAL.md. A first useful sample is approximately 20–30 task-shaped queries over 50–100 sanitized events. Use synthetic workspace and event IDs; keep any source-ID mapping in a separate local-only file.

Queries should cover:
- direct literal lookup;
- paraphrase and vocabulary mismatch;
- short and underspecified queries;
- CJK queries;
- recency-sensitive decisions and procedures;
- stable preferences/constraints that should not decay like transient facts;
- superseded or corrected memories;
- plausible same-workspace hard negatives;
- evidence missing because the relevant Artifact or event was never captured.

Labels distinguish fully relevant, partially relevant, and hard-negative evidence. The held-out evaluation split must not be used to tune query or ranking rules.

## Metrics and hard invariants

Report macro-averaged per-query:
- Precision@1/3/5;
- Recall@1/3/5;
- MRR;
- empty-result rate;
- category-level breakdown and miss reasons.

Partially relevant results are reported separately and do not silently count as fully relevant. Workspace leakage is a hard failure across the entire returned page, not a score penalty. Label sets must be valid, unique, and mutually disjoint before evaluation.

Record the code SHA, dataset version, local corpus snapshot ID, index/policy version, cutoffs, and runtime version with each result. The report shared outside the local environment may contain only aggregate metrics, sanitized labels, and synthetic-ID diagnostics.

## Ranking experiments

Run experiments as isolated ablations against the same fixed corpus and query set:

1. **Baseline:** current lexical/BM25 retrieval, unchanged.
2. **Query construction:** evaluate only bounded query transformations already supported by the implementation; do not conflate query recall with ranking.
3. **Recency:** test candidate temporal decay using an injected clock and explicit half-life values. Missing timestamps remain neutral; future timestamps receive no bonus. Compare transient facts/procedures separately from stable preferences and constraints.
4. **Importance/confidence:** do not introduce these fields until there is a reproducible annotation rule and a measurable reason. If later introduced, they must be derived, provenance-bearing, rebuildable ranking metadata—not mutations to immutable SessionEvents or Artifact provenance.
5. **Combined candidate:** evaluate only combinations whose individual effect is understood.

Do not let source count, repeated paraphrases, model confidence, or recency alone imply truth. Current heads, correction/retraction state, and explicit user protection are lifecycle/governance concerns, not ranking bonuses. Ranking must never resurrect superseded, retracted, erased, or cross-workspace evidence.

## Work sequence

### P7-E1 — local labelled dataset and evaluator contract
- Validate JSONL shape, unique query IDs, workspace-scoped label resolution, and disjoint relevance sets.
- Implement deterministic metric calculation for multiple relevant events.
- Reject duplicate query IDs and mixed development/evaluation splits at both dataset and aggregate boundaries.
- Provide a callback-based runner that evaluates exactly one split, validates every label against its authoritative local workspace, and reports aggregate plus category-level metrics without exposing query payloads or source mappings.
- Keep source mappings and corpus content local.
- Add synthetic evaluator tests only; no private data in CI.

### P7-E2 — baseline measurement
- [x] Add a synthetic integration test wiring SQLite `SearchEvents` into `memoryeval.EvaluateDataset`, with authoritative workspace lookup for labels and returned evidence.
- [ ] Run current SessionEvent lexical retrieval against the locally approved labelled set.
- [ ] Keep the **first measured baseline** SessionEvent-only by deliberate scope: it uses SQLite `SearchEvents` and its redacted SessionEvent projection. The evaluator/JSONL contract now supports typed `session_event` and `artifact` Evidence references, and separate synthetic mixed-source `Store.Search` smoke coverage exists; neither fact makes the first quality baseline mixed-source. Expand the measured corpus to Artifacts only if a later evidence-backed evaluation requires it.
- Record aggregate and category-level metrics plus categorized misses.
- Separate query-construction misses, capture gaps, redaction gaps, and true ranking misses.
- Do not change production ranking during baseline collection.

### P7-E3 — bounded ranking experiments
- Compare recency-only and any later evidence-backed metadata as ablations.
- Use fixed clocks, explicit parameters, and reproducible result manifests.
- Reject changes that improve one category by materially harming another without an explicit product trade-off.

### P7-E4 — calibration and go/no-go
- Adopt a ranking change only when held-out results show repeatable improvement and all workspace/lifecycle invariants remain hard-passing.
- If baseline performance is adequate, keep BM25 and close P7-E without extra ranking machinery.
- If labels show a semantic recall gap, first assess query expansion/hybrid lexical options. Consider embeddings only when simpler approaches fail materially and the measured benefit justifies operational complexity.

## Explicit non-goals

- No production ranking changes before baseline evidence.
- No embeddings/vector database, graph database, Redis, or memory service by default.
- No automatic importance inference or score-based eviction.
- No per-turn consolidation or paid Provider evaluation.
- No use of private session history in repository fixtures or hosted CI.
- No claim that this small labelled set is statistically representative of all users or workspaces.

## Exit criteria

P7-E can close when:
1. the local labelled-data contract and deterministic multi-label evaluator are implemented and tested;
2. Loom's local bootstrap has generated a candidate worksheet from an explicitly selected read-only workspace snapshot, a human has reviewed the labels, and the resulting local dataset has a reproducible baseline; if the user declines to run the local command, record that as the remaining acceptance dependency;
3. retrieval misses are categorized into capture, query, redaction, ranking, and lifecycle causes;
4. any proposed ranking change has an ablation report and held-out evidence, or the documented decision is to retain the current BM25 baseline;
5. workspace isolation, source traceability, and lifecycle/governance invariants remain hard failures throughout.


## Status update — 2026-12-25

P7-E1 is CLOSED for its agreed implementation and automation scope. Code head `c95bb667c64368f41667f6073e6d230397092b49` passed Standard CI run `51701464617` (Go formatting, Vet, race tests, command builds, Chromium E2E, merge-tree audit, and six cross-builds) and Host Runtime run `51701464613` (real Linux Bubblewrap and macOS Seatbelt). PR #112 documentation head `90c6e1adc8407e4bfc096956ef84b6cbbe3e72b2` passed CI run `51701385909`.

P7-E2 is ACTIVE. A synthetic integration test now connects the production SQLite `SearchEvents` retriever to `memoryeval.EvaluateDataset`, and resolves both labels and returned event identities against the authoritative workspace relation. It deliberately keeps the evaluator independent of SQLite and adds no production ranking behavior. The test is committed on PR #126 as `9809f0cf99f76524d29a4d9ec9686d166f2eb14d`; exact-head CI/Host Runtime validation is still required. This synthetic fixture is contract/integration coverage only, not a retrieval-quality measurement.

No user-approved local labelled corpus is available in the repository or hosted CI. Therefore no real Precision/Recall/MRR baseline is claimed. The next E2 acceptance step is to validate the new integration test, then run the same callback runner against a local-only labelled dataset and publish only aggregate-safe metrics plus miss categories. Keep the corpus and source-ID mapping outside Git and CI. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## E2 scope clarification — 2026-12-25

The first baseline is deliberately **SessionEvent-only**. The integration test calls SQLite `SearchEvents`, whose FTS5/trigram index uses the redacted SessionEvent search projection and BM25 ordering. It does not call the combined `Store.Search` path and therefore does not claim Artifact retrieval coverage. At the time this scope note was written, the JSONL contract was event-only; the later typed Evidence evaluator revision below supersedes that schema limitation. The initial measured baseline nevertheless remains SessionEvent-only.

The synthetic integration test is committed at `b1bf7f9865a5aa0f203ba15178fe8b3782bd62f2` and passed exact-head Standard CI run `51702883646` plus Executor Host Runtime run `51702883625`. All Standard CI jobs passed, including Go formatting/Vet/race tests, command builds, Chromium E2E, merge-tree audit, and six cross-builds; both Linux Bubblewrap and macOS Seatbelt host jobs passed. The test validates a relevant event against a same-workspace hard negative and includes a same-query matching event in another workspace; any leaked result is rejected by authoritative workspace validation.

This remains synthetic integration evidence, not a quality benchmark. The local corpus, label mapping, and source snapshot are unavailable to hosted CI and are not committed. No real retrieval metric is claimed. The next useful action is a local-only run when a user-approved corpus and local runtime are available; adding a CLI or Artifact adapter before that input exists would add an unvalidated surface without improving the current acceptance evidence.

## Evaluation manifest ownership clarification — 2026-12-25

The evaluator core intentionally returns identity-safe metrics and category aggregates; it does not inspect Git state, local corpus files, index schema, or runtime build metadata. The required reproducibility manifest belongs to the eventual local evaluation harness/adapter, which has access to those facts. It must record code SHA, dataset version/hash, local corpus snapshot ID, index/policy version, cutoffs, split, and runtime version. Keep query payloads, source-ID mappings, and corpus contents local; any exported report remains aggregate-safe.

Do not add a speculative CLI or make the evaluator depend on Git/SQLite internals merely to populate this manifest. Implement the manifest at the same time as the first approved local-corpus execution path, then validate that a report can be reproduced from its recorded inputs. Until that dependency exists, the synthetic E2 integration test remains the only validated evidence and no quality baseline is claimed.



## E2 exact-head validation refresh — 2026-12-25

This update supersedes the earlier E2 notes that described Host Runtime validation as pending. PR #126 code head `081935e03edb9ca49f2af9ed9b38cf06b2339ced` passed exact-head Standard CI run `51724303220` and Executor Host Runtime run `51724303046`. The Host Runtime run completed successfully on both real Linux Bubblewrap and macOS Seatbelt jobs; the Seatbelt job was rerun after an infrastructure-side cancellation and then passed its actual isolation/cancellation test. PR #126 remains Draft/Open/unmerged.

The synthetic SQLite-to-evaluator integration contract is now validated at this exact head, including a same-workspace hard negative that is lexically retrievable (so the hard-negative metric assertion tests counting rather than mere absence), authoritative workspace checks, and cross-workspace leakage rejection. This closes the synthetic integration implementation/automation checkpoint only.

E2 remains ACTIVE because no user-approved local labelled SessionEvent corpus has been supplied or run. Consequently there is still no measured real-corpus Precision/Recall/MRR baseline and no categorized real retrieval-miss report. Do not treat synthetic fixtures as a substitute. Keep the corpus and source-ID mapping local; when an approved local corpus/runtime becomes available, run the baseline and create its reproducibility manifest in that local harness as already specified above. Until then, the local baseline is an explicit external acceptance dependency. No production ranking changes, paid Provider calls, or Artifact-evidence expansion were made.

## E2 authoritative retrieved-evidence workspace validation — 2026-12-25

The callback runner now independently verifies every returned search-evidence identity against the same authoritative local workspace lookup used for labels. A result is rejected when its event ID is absent from the local corpus, belongs to another workspace, or carries a workspace value forged by the adapter. Regression coverage exercises all three cases in `internal/memoryeval/runner_test.go`. This closes the adapter-trust gap at the evaluation boundary; it does not change production retrieval or ranking.

Exact code head `5f468dcd1126011f01c7bdaae930dbc67d418812` passed Standard CI run `51728083914` and PR Standard CI run `51728088772`. Host Runtime push run `51728083863` passed Linux Bubblewrap; PR Host Runtime run `51728089912` passed both Linux Bubblewrap and macOS Seatbelt. The Standard CI included Go formatting, Vet, race tests, command builds, Chromium E2E, and six platform cross-builds. The exact-head validation is complete for this change.

E2 remains ACTIVE: the local approved labelled corpus and real retrieval-quality baseline are still unavailable. Synthetic integration and adapter-boundary tests are not a substitute for measured Precision/Recall/MRR or real miss categorization. No production ranking change, paid Provider call, or Artifact-evidence expansion was made.


## E2 evaluation-boundary hardening — 2026-12-25

The evaluation runner now rejects a retriever adapter that returns more evidence identities than the requested result limit. It also rejects a configuration whose maximum metric cutoff exceeds that retrieval limit, before invoking the retriever. These checks prevent the evaluator from silently scoring an adapter response or a result window that violates the declared experiment configuration.

Every returned event identity is resolved through the same authoritative local workspace lookup used for ground-truth labels. Missing identities, foreign-workspace evidence, and adapter-supplied workspace values that disagree with the authoritative lookup fail closed.

Metric denominator semantics are explicit: Precision@k always divides fully relevant hits in the first k positions by k, even when the retriever returns fewer than k results; unreturned positions therefore contribute no relevant hits. Recall@k divides fully relevant hits in the first k positions by the total number of fully relevant labels. Partially relevant and hard-negative hits are reported separately and do not count as fully relevant precision/recall hits. The runner requires the configured retrieval limit to be at least the maximum cutoff, but it does not fabricate missing result rows when the retriever naturally returns fewer than that limit.

Code head `53c753d89aec5bfbeafe7b67e0b3cdb75955ab31` passed exact-head PR Standard CI run `51732058165` (all 9 jobs successful, including formatting, Vet, race tests, command builds, Chromium E2E, six cross-builds, and merge-tree audit) and Executor Host Runtime run `51732058106` (real Linux Bubblewrap and macOS Seatbelt both successful). Push Standard CI run `51732052403` and Host Runtime run `51732052354` also completed successfully; the push-only merge-tree and macOS Seatbelt jobs were skipped by workflow design. This validation applies to the exact code head above.

E2 remains ACTIVE because there is still no user-approved local labelled SessionEvent corpus. Synthetic integration tests and evaluator-boundary tests are not a measured retrieval-quality baseline. No production ranking change, paid Provider call, private corpus upload, or Artifact-evidence expansion was made.

## E2 SearchEvents context and deterministic fallback hardening — 2026-12-25

The SQLite SessionEvent search entry point now rejects a nil context and returns an already-canceled context error before issuing a query. This aligns its boundary behavior with the other search entry points and prevents a nil context from reaching `database/sql`. The short-query substring fallback now orders equal-timestamp matches by event ID (`e.ts DESC, e.id ASC`), making limit-window selection deterministic when timestamps tie.

Regression tests cover nil and canceled contexts and repeated short-query searches with equal timestamps. Exact code head `903cb29e5fd595dd0557b9487a17e78f018a09aa` passed PR Standard CI run `51733687344` (all 9 jobs successful, including Go checks, Chromium E2E, merge-tree audit, and six cross-builds) and PR Executor Host Runtime run `51733687329` (real Linux Bubblewrap and macOS Seatbelt both successful). Push Standard CI run `51733683573` also passed all applicable jobs; Push Host Runtime run `51733683614` passed Linux Bubblewrap, with macOS Seatbelt skipped by push-workflow design. The PR Host Runtime run supplies the required macOS Seatbelt validation for this exact head.

This is search-boundary robustness and deterministic ordering only. It does not change BM25 ranking policy or claim a retrieval-quality improvement. E2 remains ACTIVE until a user-approved local labelled SessionEvent corpus is run and its aggregate baseline/miss analysis is recorded. No private corpus was uploaded, no paid Provider was called, and no production ranking change was made.

## E2 oversized-query boundary and exact-head validation — 2026-12-25

The SessionEvent and Artifact memory-search entry points reject raw queries larger than 4 KiB before whitespace trimming and before token/trigram preprocessing. Oversized input returns an explicit error rather than being silently truncated or rewritten. Regression tests cover both entry points. This bounds preprocessing work for unusually large queries while preserving the caller's query semantics. It does not change retrieval ranking or the evaluator's SessionEvent-only baseline scope.

The first exact-head PR validation for code head `b2df8fccda1d1bff177f1bac726d3b168ecf68b0` failed the Go formatting gate because two new test files had excess blank lines. The tests were reformatted without changing behavior. Corrected exact code head `7bdcb62ed134bd2c033fca93d1a1af997881fabc` passed PR Standard CI run `51737331317`: Go checks (including formatting, Vet, and race tests), command builds, Chromium browser E2E, merge-tree audit, and all six cross-build targets succeeded. PR Executor Host Runtime run `51737331311` also passed real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks. This validation applies to the corrected exact head.

E2 remains ACTIVE. The 4 KiB cap is an input-resource boundary, not evidence of improved relevance. No user-approved local labelled SessionEvent corpus has been run; therefore no real-corpus Precision/Recall/MRR baseline or real miss categorization is claimed. No production ranking change, paid Provider call, private corpus upload, or Artifact-evidence expansion was made. PR #126 remains Draft/Open/unmerged; PR #112 remains the documentation branch; `main` is unchanged.


## E2 raw-query boundary completion — 2026-12-25

The 4 KiB raw-input guard now covers all three public SQLite retrieval entry points: `SearchEvents`, `SearchArtifactMemory`, and combined `Store.Search`. Each checks the original query byte length (`len(query) > 4096`) before whitespace trimming, tokenization, or trigram construction. Oversized input is rejected rather than truncated. Regression tests cover oversized ordinary content, oversized whitespace prefixes, and whitespace-only oversized input at the relevant entry points. This is a bounded-input/resource-safety contract; it does not change query semantics for accepted inputs or ranking policy.

The combined-search entry point was included after review found that trimming before delegation could otherwise bypass the raw-input cap. The final exact code head is `ee8e40731a74794204495cd5c63381f743221d22`. It passed PR Standard CI run `51742520101` with all 9 jobs successful (Go formatting, Vet, race tests, command builds, Chromium browser E2E, merge-tree audit, and six cross-builds). PR Host Runtime run `51742520108` passed both real Linux Bubblewrap and macOS Seatbelt isolation/cancellation jobs. Push Standard run `51742512087` passed all applicable jobs; Push Host Runtime run `51742512055` passed Linux Bubblewrap, with macOS Seatbelt skipped by push-workflow design. The PR Host Runtime run supplies the required macOS evidence for this exact head.

The previous paragraph's statement that the limit was applied after trimming is superseded: the enforced contract is a raw-byte check before trimming. This correction also applies to the combined `Store.Search` entry point, which was not covered by the earlier two-entry-point wording.

E2 remains ACTIVE. No user-approved local labelled SessionEvent corpus has been run, so no real-corpus Precision/Recall/MRR baseline or real miss categorization is claimed. Synthetic integration tests and input-boundary tests are not retrieval-quality measurements. No production ranking change, paid Provider call, private corpus upload, or Artifact-evidence expansion was made. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## E2 retrieval ordering audit — 2026-12-25

A read-only review of the current SQLite retrieval paths found deterministic tie-breakers at each ranking boundary:

- SessionEvent FTS5/BM25 orders by BM25 ascending, then event timestamp descending, then event ID ascending. The short-query substring fallback orders by event timestamp descending, then event ID ascending.
- Artifact FTS5/BM25 orders by BM25 ascending, then Artifact ref ID ascending.
- Combined SessionEvent/Artifact retrieval uses reciprocal-rank fusion (RRF) rather than comparing BM25 scores from independent indexes. The fused results order by RRF score descending, evidence time descending, then the stable kind-prefixed source identity ascending.

These keys make limit-window selection and equal-score ordering reproducible for a fixed corpus. They do not establish that the relevance policy is optimal. No evidence currently justifies changing BM25, the strict-first/pairwise fallback, RRF constant, or time-based tie-break. Keep production ranking unchanged until a user-approved local labelled corpus can expose actual ranking misses and held-out ablations can measure candidate improvements.

This audit is based on code at `ee8e40731a74794204495cd5c63381f743221d22`. It is a deterministic-ordering review, not a real-corpus quality evaluation. E2 remains ACTIVE; E3/E4 have not started.


## E2 evaluator cancellation correctness — 2026-12-25

The callback runner now checks the evaluation context immediately after each retriever callback returns, before considering the callback error or validating/scoring returned evidence. This prevents a retriever that ignores cancellation and returns plausible partial results from being counted as a successful query (including the final query in a dataset). Cancellation takes precedence over a simultaneous callback error, and the runner returns no partial DatasetResult.

Regression test: `TestEvaluateDatasetRejectsCancellationAfterSearchReturns` cancels the context inside the callback and deliberately returns otherwise-valid evidence with no callback error; the runner must return `context.Canceled`. Code/test exact head: `4ac8b5243e1e3cd003c6434841257879bc687172`. PR Standard CI run `51744863146` passed all 9 jobs, including Go checks/race tests, command builds, Chromium E2E, merge-tree audit, and six cross-builds. PR Host Runtime run `51744863135` passed real Linux Bubblewrap and macOS Seatbelt. The matching push runs `51744858742` (all applicable Standard jobs) and `51744858725` (Linux Bubblewrap; macOS skipped by push-workflow design) also completed successfully.

A read-only evaluator audit reconfirmed: fully relevant labels alone contribute to Precision/Recall/MRR; partial and hard-negative labels are separately counted; label sets are disjoint; per-query duplicate result IDs are rejected; aggregate query IDs are unique and splits cannot mix; precision uses fixed cutoff k while recall uses the count of fully relevant labels; empty-result rate is macro-averaged per query; category aggregates are independently macro-averaged. The runner rejects empty requested splits, oversized result pages, unverified or cross-workspace evidence, and a cutoff larger than the requested retrieval limit. No additional metric change was justified by this review.

The P7-E1/E2 evaluator implementation and synthetic integration/boundary automation are validated. E2 nevertheless remains ACTIVE because the approved local labelled SessionEvent corpus, real Precision/Recall/MRR baseline, and categorized real miss report are still absent. Synthetic tests are not quality evidence. E3/E4 have not started; production ranking remains unchanged; no paid Provider call or private corpus upload occurred.


## DerivedMemory retrieval boundary — architecture review note (2026-12-25)

A source-path audit confirms that the current public SQLite `Store.Search` combines two evidence sources only: workspace-scoped redacted SessionEvent projections and explicitly enabled, policy-version/current-provenance-checked Artifact projections. It does not query `derived_memories`, and `api.MemoryHit` is currently populated from those two source paths. P7 derived-memory persistence, lineage, correction/conflict governance, and consolidation therefore must not be described as already integrated into ordinary Agent retrieval.

This is an explicit scope boundary, not an E2 regression: the P7-E first labelled baseline is intentionally SessionEvent-only, and Artifact evidence is explicitly excluded from that dataset contract. Do not silently expand the E2 evaluator or alter production search to include DerivedMemory. During the post-P7 architecture review, decide whether DerivedMemory should become a first-class retrieval source, what typed identity/provenance and authoritative workspace/lifecycle filters it requires, and whether the user-facing working-context path needs it at all. Any implementation must prevent superseded, retracted, erased, pinned/blocked, unresolved-conflict, or cross-workspace records from being surfaced incorrectly, while preserving source traceability. No ranking change or new retrieval source is authorized by this note.


### DerivedMemory read-path safety note

The SQLite persistence API `LoadDerivedMemories(workspaceID)` returns the workspace's persisted records in deterministic creation order and validates payload/index identity, but it is a history-loading API: it does not itself filter superseded lineage nodes or apply the separate append-only governance ledger. That separation is consistent with preserving evidence/history, but it means callers must not treat its output as a ready-to-inject working-memory set. A future retrieval adapter must construct a validated current-head projection and apply governance/source-availability rules before exposing candidates. Keep raw/history loading distinct from eligible retrieval; do not change the persistence API to silently hide history. This is a post-P7 architecture review item, not an E2 implementation change.


### Session lifecycle and working-context boundary review

The current memory tool is an on-demand tool call, not an automatic prompt-context assembler. `plugins/pack/memory.Pack` exposes `memory_search`; it calls the configured `MemorySearcher.Search` for the task's explicit workspace and expands SessionEvent hits with at most one adjacent event on either side from the authoritative session log. Artifact hits remain separate and are not synthesized into session events. This path currently receives only SessionEvent and Artifact hits, not DerivedMemory.

The Session control registry (`kernel/session.Registry`) is process-local: active sessions, cancellation functions, pause gates, and inboxes live in memory. The append-only SessionLog separately persists event history; `eventlog.Replay` reconstructs message history and fails closed for unresolved tool attempts. These are complementary but not equivalent capabilities: durable event replay does not by itself persist a complete session lifecycle record (created/paused/resumed/ended state), nor does the in-memory Registry survive process restart. Treat durable lifecycle management and restart reattachment as explicit post-P7 architecture-review questions; do not infer them from event append/load/replay alone.

The current evidence path is therefore bounded and explicit: Agent tool selection invokes workspace-scoped lexical retrieval; it is not implicit memory injection. Adjacent context expansion uses the hit's session identity and authoritative log read. Keep this behavior unchanged during P7-E; any future automatic Working Context assembly or DerivedMemory retrieval must separately define eligibility, governance filtering, source erasure handling, and evaluation coverage.


### Job / DAG / Session recovery call-chain review

The ordinary DAG resume path is explicitly layered:

1. The caller acquires the canonical per-Job execution lock and authorizes the Job's Workspace.
2. `App.Resume` invokes `RecoverJob` for that one Job; recovery changes interrupted live Job state and running Steps in one transaction, and marks in-flight delegation verifications unknown.
3. The persisted DAG plan and Step rows are validated and loaded.
4. `dag.Executor.runOne` reads the generation-specific SessionEvent history. A complete final answer is committed as the Step output without another Agent call; partial history is replayed into `RunHistory`; malformed history or unresolved tool attempts fail closed.
5. Step transitions are generation-fenced and persisted; an unknown external tool outcome blocks ordinary replanning until explicit reconciliation.

This is stronger than simply resetting running Steps to pending: the SessionEvent replay layer prevents a Step reset from automatically repeating a tool call whose external outcome is uncertain. Generation-specific session IDs also prevent a Steer/replan generation from inheriting an older generation's final answer or event history.

Important scope boundaries remain:
- The legacy database-wide `Recover()` API is explicitly deprecated and documented as unsafe when another Loom process may be executing Jobs. The supported path is per-Job recovery after acquiring the canonical execution lock.
- `dag.Executor.EventLog` is optional at the generic DAG layer. In the application path, an Agent that declares tools is refused construction when the durable event log is unavailable; however, a tool-free Agent can still run without replay history. This distinction should remain explicit in deployment validation.
- Reviewed/refine Agent execution is intentionally excluded from the ordinary Session Replay integration because its generator-verifier loop has a different state machine. Its crash/resume semantics require a separate review; do not assume ordinary DAG Session Replay covers it.
- Session replay protects known tool-attempt uncertainty; it does not make arbitrary external systems transactional or provide exactly-once side effects. A started call without a durable completed result remains unknown and requires reconciliation.
- Job recovery and Session replay reconstruct execution progress, not a durable user-facing Session lifecycle state machine or process-independent live Inbox/PauseGate.

No production behavior or ranking was changed by this review. The remaining items are explicit post-P7 architecture review boundaries, not reasons to expand P7-E's retrieval implementation.

## Verification update — 2026-12-25

The E2 synthetic SQLite-to-evaluator integration is present in PR #126 cumulative code head `9ee4d75e9a6ee5225c90753863cecfe5419fd3dd`. Exact-head Standard CI run `51788353789` passed. The exact-head Executor Host Runtime retry `51788353762` passed both real Linux Bubblewrap and macOS Seatbelt jobs; the first macOS attempt was cancelled and was rerun successfully. The current PR #112 plan/documentation update at `50a07318cc2024735393896f1ef49e01bbd87be7` passed Documentation CI run `51790953599`.

This closes the automated synthetic-integration verification only. It does not provide a real-corpus retrieval-quality baseline. E2's local labelled corpus, snapshot manifest, and miss categorization remain outstanding external acceptance work; E3 ranking experiments and E4 calibration remain not started. Production retrieval/ranking is unchanged.


## Local alias adapter contract — 2026-12-25

The JSONL dataset uses synthetic workspace and event aliases. Those aliases are evaluator identities, not necessarily identifiers stored in a local Loom database. A local SQLite adapter must translate the query's workspace alias to the approved local workspace ID before calling `Store.SearchEvents`, then translate each returned source Event ID back to its dataset alias before returning `memoryeval.Evidence`. The authoritative lookup supplied to `EvaluateDataset` must resolve each dataset event alias to the corresponding local source event and return that source event's authoritative workspace under the dataset's workspace-alias namespace. The mapping remains in a separate local-only file.

Never pass a synthetic alias directly to the production store and assume it identifies a real row. Never return raw source IDs or workspace IDs in an exported evaluator report. The checked-in SQLite integration fixture uses self-contained synthetic database rows and therefore does not implement or validate the private-corpus alias mapping adapter. Validate that adapter only against a user-approved local corpus; do not add private mappings to tests, CI, or this repository.



## Mixed-source retrieval evaluation boundary — 2026-12-26

A read-only review of the current Artifact and combined retrieval paths confirms that production `Store.Search` retrieves two source kinds: redacted SessionEvent projections and explicitly opted-in Artifact projections. Artifact indexing is default-off, workspace-scoped, bounded to an extension allowlist and size limit, rechecks the current policy version and Artifact provenance at search time, and verifies the blob digest before building its disposable redacted projection. Combined retrieval uses reciprocal-rank fusion over the independent indexes rather than comparing their BM25 scores.

The existing mixed-source task-derived test exercises both kinds through `Store.Search`, checks stable typed ordering and workspace isolation, and is explicitly a deterministic smoke test. It is not a labelled evaluation and its perfect task-derived score must not be reported as a retrieval-quality baseline.

At the time of this review, the evaluator API was event-specific. That gap has since been closed by the typed Evidence evaluator contract recorded below: JSONL labels now use typed `EvidenceRef` values, and the runner validates authoritative source kind and workspace for both labels and retrieved results. The private alias-to-source adapter is still intentionally unimplemented because no user-approved local corpus is available.

Decision: keep the first measured E2 baseline SessionEvent-only as scoped. The typed contract can represent Artifact evidence for a future mixed-source evaluation without a second evaluator framework, but this does not expand the first baseline or establish Artifact adapter correctness. Only build and validate the local adapter when an approved corpus exists. Until then, E2's real-corpus baseline and miss categorization remain outstanding; do not start E3/E4 or alter RRF/BM25 based on synthetic scores. This is an evaluation-input dependency, not a production retrieval defect.


## Memory context assembly provenance revalidation — 2026-12-26

A read-only review of the memory search-to-Agent-context path identified a second ownership boundary beyond the retriever's workspace filtering: adjacent SessionEvents are loaded from the authoritative session log after a search hit is selected. Context assembly now independently validates that the hit has a non-empty Job identity, that the hit SessionID belongs to that Job, and that every loaded adjacent event belongs to the requested SessionID and the same Job. Any mismatch fails closed. This prevents an inconsistent or incorrectly associated log result from being added to the Agent's context even when the original search hit passed its own scope checks.

The same context boundary now validates evidence identity before formatting it for the Agent: unknown non-empty evidence kinds are rejected; Artifact evidence requires complete provenance, workspace/ref identity, matching context workspace, and the canonical `artifact:<workspace>:<ref>` source identity; SessionEvent SourceID and EventID must agree when both are present. Historical evidence remains explicitly untrusted content, not executable instructions, current state, or authorization.

Regression tests cover mismatched hit Job/Session ownership, a loaded event from another Session, unknown evidence kind, incomplete or foreign Artifact provenance, and inconsistent SessionEvent identity. Exact code head `7def59faa2a17666f0bcf957dac58204fc015b51` passed Standard CI run `51823842567` and Host Runtime run `51823842534`; both runs report this exact head SHA and completed successfully. PR #126 remains Draft/Open/unmerged.

This closes the automated validation for this context-provenance hardening only. It does not establish complete prompt-injection immunity, replace authoritative retrieval filtering, or prove real-provider behavior. No private corpus, paid Provider call, or production ranking change was involved.

## Post-P7 architecture review decision route — planned gate

After P7 closes, conduct a bounded P0–P7 Architecture Review & Readiness Assessment before authorizing P8. Freeze the review baseline first (exact code/documentation SHAs, PR state, CI evidence, and accepted milestones), then review in this order: (1) system/module boundaries and dependency direction; (2) end-to-end autonomous execution loop from goal through plan, execution, observation, verification, repair, and delivery; (3) Session lifecycle, live input arbitration, interruption/pause/resume, replay, and recovery; (4) workspace/security boundaries, persistence, Artifact provenance, and Memory governance; (5) delegation/Multi-Agent ownership, concurrency, and productization constraints.

Every finding must be evidence-backed and classified as Keep, Fix, Refactor, Defer, or Remove, with impact, risk, migration/compatibility implications, and an acceptance test. Distinguish current defects from architecture debt and future product requirements. Review does not authorize speculative refactoring: fix only demonstrated defects or boundary inconsistencies; defer complexity without a measured need. The output is one consolidated decision report and a P8 go/no-go decision, not an open-ended new implementation phase. P8 must not start until blocking findings, required validation, and scope are explicitly decided. This is a planned post-P7 gate; it does not change the active P7-E scope or status.


## Typed Evidence evaluator contract implementation — validated (2026-12-26)

The #126 implementation now replaces event-only label fields with typed synthetic EvidenceRef values (session_event or artifact) across the JSONL dataset, metric identity, duplicate detection, and evaluator result contract. The authoritative lookup returns both source kind and workspace alias; the local adapter must first verify the actual source workspace against its private mapping, then return the dataset's synthetic workspace alias (never the real local workspace ID) together with the authoritative kind. The runner verifies both for every label and every retrieved result before scoring. The search callback likewise translates the dataset workspace alias to the approved local workspace before retrieval, then maps typed source IDs back to synthetic evidence aliases. Metrics, split/category aggregation, cancellation handling, and privacy boundaries are reused rather than duplicated.

Regression coverage now includes a mixed-source dataset containing both source kinds, same alias text under distinct kinds, authoritative-kind mismatch, workspace mismatch, missing identities, unsupported kinds, and the existing evaluator safety/metric cases. The checked-in SQLite E2 integration remains SessionEvent-only by design; the separate task-derived Store.Search smoke test continues to cover actual combined SessionEvent/Artifact retrieval. Together these test the typed evaluator contract and the production mixed-source search path without claiming a real labelled mixed-source quality benchmark.

Code head at the time of this record: 7bfe7a11900bb7aaec028d9761e65afea3f818fa. Standard CI and Host Runtime checks were still queued/in progress when this note was written; this is an implementation-in-progress record, not an acceptance claim. Update this section with the final exact validated head and run IDs only after all applicable push and PR checks pass.

The JSONL schema is now relevant_evidence, partially_relevant_evidence, and hard_negative_evidence, each containing typed {kind, id} references. This is a deliberate evaluator contract revision; old event-only JSONL files need a mechanical conversion to kind=session_event before use. The private alias-to-real-source adapter remains unimplemented because no user-approved private corpus is available. Do not place real IDs, mappings, payloads, or customer data in CI/repository; do not start E3/E4 or change production ranking based on synthetic tests.


## Typed Evidence evaluator contract validation — 2026-12-26

The typed Evidence evaluator contract described above is now validated at exact PR #126 code head `56590762a82e3450181e38e245af6c4f67aa3513`.

- Push Standard CI: run `51891389274` — SUCCESS, including changed-Go formatting, Vet, full race-detector tests, command builds, Chromium browser E2E, and all six cross-build targets.
- PR Standard CI: run `51891393667` — SUCCESS, including the same Go/browser/build matrix and the read-only PR merge-tree audit.
- Push Host Runtime: run `51891389089` — SUCCESS.
- PR Host Runtime: run `51891393893` — SUCCESS.

This closes automated code validation for the typed evaluator contract at this exact head. It does not validate a private alias adapter or a real labelled retrieval-quality baseline: no user-approved private corpus was evaluated, synthetic mixed-source smoke tests are not quality benchmarks, production ranking is unchanged, and E3/E4 remain not started. Implement and validate the private adapter only after explicit approval of a local corpus; keep all real IDs, mappings, and payloads local.


## Duplicate JSON object-key rejection — exact-head validated (2026-12-26)

The bounded JSONL decoder now performs a token-level validation pass before typed decoding and rejects duplicate object keys at every nesting level. This is necessary because Go's standard `encoding/json` decoder otherwise accepts repeated keys and silently retains the later value, which could make a labelled evaluation record ambiguous. Tests cover top-level duplicates, nested EvidenceRef duplicates, and escaped-equivalent keys (`id` versus `\u0069d`). The existing unknown-field, trailing-value, UTF-8, size, and record-count checks remain in place.

Exact PR #126 code head: `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2`.

- Push Standard CI run `51893635285`: SUCCESS.
- PR Standard CI run `51893639207`: SUCCESS, including the read-only merge-tree audit.
- Push Host Runtime run `51893635278`: SUCCESS.
- PR Host Runtime run `51893639213`: SUCCESS; real Linux Bubblewrap and macOS Seatbelt both passed.

This closes automated validation for this parser-integrity correction only. It does not create a private corpus, validate a private alias adapter, establish retrieval-quality metrics, or authorize ranking changes. E3/E4 remain not started. The next evidence gate is still an explicitly user-approved local labelled corpus; all real workspace/source IDs, alias mappings, and payloads must remain local and outside the repository/CI.


## Exact-head integration refresh — 2026-12-26

The evaluator/parser work remains validated within its stated synthetic and boundary-test scope. PR #126 cumulative code head `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2` passed exact-head Standard CI run `51893639207` and Executor Host Runtime run `51893639213`. The immediately preceding token-budget formatting attempt at `6ea121a770adc41515b1909fc551db2270490439` failed the changed-Go-file formatting gate and did not run Vet or the race suite; the later `4a5e778` green result supersedes that intermediate failure for the cumulative candidate.

No local labelled corpus was supplied or executed. Therefore E2 still has no real-corpus quality baseline or real miss categorization; E3/E4 remain not started. Keep ranking unchanged and keep private corpus/source-ID mappings outside Git and hosted CI. This checkpoint adds no P7-E scope and does not authorize paid Provider evaluation.


## Local corpus adapter preflight — 2026-12-26

The generic `internal/memoryeval` package is implemented; the private corpus adapter is intentionally **not** implemented or checked in. It is the only remaining technical bridge between an approved local corpus and the evaluator. Do not add a generic storage abstraction, CLI, fixture corpus, or CI secret path before the corpus and its local source format are approved.

When a local corpus is explicitly approved, implement the smallest private/local-only adapter with these responsibilities:

1. **Alias manifest:** maintain a local-only mapping from typed synthetic alias `(kind, id)` to the real source locator. Reject duplicate typed aliases, missing targets, and aliases resolving to more than one source. The same text alias may exist under different kinds; never collapse the kind dimension.
2. **Workspace translation:** map each synthetic dataset workspace alias to exactly one approved local workspace. The `EvidenceLookup` must resolve the real source and return its authoritative kind plus the synthetic workspace alias only after checking the source's actual workspace. The `SearchFunc` must translate the synthetic workspace alias back to the approved local workspace before calling the production retriever.
3. **Identity-only boundary:** return only `EvidenceIdentity` / `Evidence` metadata to `memoryeval`; never pass source payloads, real IDs, customer/project names, or alias mappings into evaluator results, logs, CI artifacts, or committed files.
4. **Typed source resolution:** support SessionEvent and Artifact independently. Verify that a real locator resolves to the declared kind; fail closed for deleted, inaccessible, ambiguous, or cross-workspace sources.
5. **Read-only operation:** the adapter may read the approved snapshot and invoke the production search path; it must not mutate the source corpus, rewrite indexes, or change production ranking/configuration as part of evaluation.
6. **Reproducibility metadata:** record locally the corpus snapshot identifier, dataset version, code SHA, retrieval/index policy version, runtime version, cutoffs, and adapter version. Share only sanitized metadata and aggregate metrics.

Preflight acceptance before the first run:
- The corpus owner has explicitly approved the exact local snapshot and its permitted use.
- Secrets and personal/business-sensitive content have been removed or appropriately minimized before annotation.
- Every query's workspace alias resolves to one local workspace; every labelled typed alias resolves to one source of the same kind and workspace.
- Relevant, partially relevant, and hard-negative sets are disjoint; labels were assigned from source/task context rather than current retrieval output.
- At least one negative test proves that a forged workspace, wrong kind, missing source, duplicate alias, and cross-workspace mapping each fail closed.
- A dry run confirms that stdout/stderr and result artifacts contain no real source IDs, paths, workspace names, or payload excerpts.

Until those conditions are met, E2 has no real-corpus quality baseline; E3/E4 remain not started. No synthetic fixture may be presented as a substitute for the approved corpus. This checklist does not authorize corpus access, paid Provider calls, or production ranking changes.

## Project-owned local corpus bootstrap — decision (2026-12-26)

The previous wording treated a user-supplied, already-labelled corpus as a prerequisite. That is not the project workflow: Loom owns the bootstrap, candidate discovery, alias generation, local adapter, manifest, and evaluation command. The user is not expected to manually assemble dozens of query/evidence records.

The first implementation slice is a local-only annotation-worksheet generator, not an automatic labeller and not a benchmark fixture:

- Input is one explicit workspace selection and one local SQLite database/snapshot. The command must fail closed on an empty/ambiguous workspace selection; it must never mean “all workspaces”.
- It creates or consumes a consistent read-only snapshot. Normal `sqlite.Open` is unsuitable because it initializes schema/indexes and performs migrations; the bootstrap path must not write to the source DB. Use the existing `Store.SearchEvents` implementation only through a read-only DB handle/snapshot.
- Candidate Jobs are terminal `done`, live-execution Jobs in the selected workspace. Archive-imported Jobs, failed/cancelled Jobs, foreign-workspace Jobs, and Jobs without SessionEvents are excluded. Event-to-Job association must use the same session-ID prefix rule as production `SearchEvents`; do not infer ownership from task text.
- Query seeds come from bounded Job task descriptions. Candidate evidence consists of bounded redacted SessionEvent excerpts from the originating Job and plausible same-workspace evidence from other Jobs. This is only a review worksheet: no candidate is automatically labelled relevant, partially relevant, or hard negative.
- The worksheet schema is separate from evaluator JSONL because the evaluator correctly requires at least one reviewed relevant label. A conversion/validation step produces the existing typed `memoryeval` dataset only after human annotation.
- Synthetic aliases are generated for workspace and typed evidence identities. Real workspace IDs, Job IDs, Event IDs, paths, and alias mappings stay in a separate local-only manifest. The evaluation callback resolves aliases to real identities locally, checks authoritative kind/workspace, invokes production `SearchEvents`, then maps results back to synthetic aliases.
- Output goes only to a private local directory (directory mode 0700, files mode 0600 where supported); existing output is not overwritten by default. Logs contain counts and generic status only. No Provider calls, network upload, CI secret, repository fixture, or production ranking change is permitted.
- Human review is mandatory for text minimization, query wording, and relevance labels. This is a quality-control step, not a request for the user to prepare the corpus manually.

Implementation order:
1. Add a read-only snapshot/opening primitive and prove source DB/schema/WAL bytes are not changed.
2. Add bounded candidate discovery and annotation-worksheet output with synthetic aliases/private manifest.
3. Add worksheet-to-typed-JSONL validation and the local alias adapter for SessionEvents.
4. Run a local dry-run first; inspect only aggregate counts and privacy checks. The user explicitly invokes the actual local command against the chosen workspace; the assistant does not remotely access the local DB.
5. After annotation, run the first SessionEvent-only baseline and classify misses. Artifact quality evaluation remains a separate later expansion; the existing typed evaluator contract does not imply Artifact baseline coverage.

Acceptance must include tests for exact workspace scoping, Job/session association, `done`/live filtering, archive exclusion, bounded excerpt sizes, redaction, alias uniqueness, missing/wrong-kind/foreign-workspace mappings, output permissions/no-overwrite, read-only source preservation, and absence of source identifiers or payloads in logs/reports. Until the local command is explicitly run and labels are reviewed, no real retrieval-quality baseline exists and E3/E4 remain NOT STARTED.

## Implementation checkpoint — 2026-12-26

The first local bootstrap slice is now implemented on PR #126 code branch `integration/runtime-artifact-v1-stack` (review head at checkpoint: `f8b2bbb3c6fb0b5c73215ae00e9f16c9b4c8f1a3`). This is implementation evidence, not a claim that a real corpus or retrieval-quality baseline exists.

Implemented in this slice:
- `sqlite.OpenReadOnly` opens an existing file using SQLite read-only mode and `query_only`, without running schema setup or migrations.
- The existing online `BackupTo` primitive is reused to create a consistent private snapshot from the read-only source connection. The bootstrap reads from that snapshot rather than copying live database/WAL files.
- `BuildMemoryCorpusWorksheet` selects only terminal `done`, live Jobs in the exact workspace that have SessionEvents; archive Jobs, foreign-workspace Jobs, and Jobs without events are excluded. Event ownership uses the same session-ID prefix rule as `SearchEvents`.
- Query seeds and bounded redacted SessionEvent excerpts are written as an annotation worksheet. Originating-Job and same-workspace-other-Job relations are provenance hints only, not relevance labels.
- Workspace/query/evidence aliases are synthetic. Real workspace, Job, Event, and Session IDs are kept in a separate private source manifest.
- `loom memory corpus-bootstrap` requires an explicit workspace and a new output directory; it creates owner-only directory/file permissions, does not overwrite existing output, makes no Provider calls, and reports counts/paths rather than source content.
- Tests cover workspace isolation, live/archive filtering, Job/session association, redaction, alias uniqueness, bounded excerpts, read-only access, and backup from a read-only source.

At the time of this checkpoint, formatting, `go vet`, and all six cross-build targets had passed; race tests and browser E2E were still running. The full CI result must be checked against the final PR #126 head before this slice is called validated.

Still outstanding: worksheet review/label schema validation; conversion to the typed `memoryeval` JSONL contract; a local alias resolver that invokes the production retriever and maps results back to synthetic IDs; dry-run/privacy validation; and an explicitly invoked local run. No real labelled baseline exists yet. E3/E4 remain NOT STARTED, Artifact retrieval evaluation remains separate, and production ranking remains unchanged.

## 2026-12-26 worksheet conversion and metric aggregation checkpoint

PR #126 candidate code head `ed12e88cff63acb94ea4e6c4069056551db4f6b7` adds:

- Macro-average aggregation for `PartialHits@k` and `HardNegativeHits@k`; aggregation now rejects missing or negative diagnostic values.
- A strict local worksheet converter that validates worksheet aliases and evidence kinds against the private source manifest, accepts `relevant`, `partially_relevant`, `hard_negative`, and `ignore`, and emits evaluator JSONL using a synthetic workspace identity.
- `loom memory corpus-convert`, which reads the private manifest locally and writes a new mode-0600 evaluator file without overwriting existing files.
- Tests for label conversion, alias/kind mismatch, duplicate JSON keys, source-ID/excerpt non-disclosure, and no partial output on validation failure.

Exact-head verification at this checkpoint: changed-Go formatting and `go vet` passed; all six cross-builds and the PR #54/#106 merge-tree audit passed; Linux Bubblewrap and macOS Seatbelt host-runtime acceptance passed. The full race test suite and Chromium browser E2E were still running when this checkpoint was recorded. Do not treat this as full CI success until those jobs and command builds complete.

Scope boundary: this closes a missing worksheet-to-evaluator data-contract seam; it does not create relevance labels or a real retrieval-quality baseline. The local worksheet still requires human review. `P7-E3/E4` real labelled baseline and evaluation remain NOT STARTED; production ranking remains unchanged; no paid Provider is used. PR #126 remains Draft/Open/unmerged and `main` is unchanged.

## 2026-12-26 production-search evaluation adapter checkpoint

PR #126 code checkpoint: `df95df70ea0bac073a18529e051ae1b82455356c`.

- Added `loom memory corpus-evaluate`: local read-only SQLite evaluation through the production combined `Store.Search` path (SessionEvent plus explicitly policy-enabled Artifact), with source provenance and workspace checks before scoring.
- Candidate bootstrap now includes only Artifacts already present in the valid, explicitly enabled redacted search projection; default-off, revoked, stale-policy, and stale-source projections are excluded by the same policy/source checks used by retrieval.
- The source manifest records Artifact aliases separately from SessionEvent identities. Repeated evidence across query cases reuses one synthetic alias; worksheet conversion permits that cross-query reuse while still rejecting duplicate candidates within a query.
- The evaluator output is a private mode-0600 metrics report. It contains synthetic query aliases and aggregate/per-query metrics, not source IDs, query text, excerpts, or retrieved payloads.
- The macro partial-hit / hard-negative test fixture was corrected to include those labels in the ranked top-3 results. This was a test expectation/fixture mismatch, not a production metric calculation defect.

Validation status for this exact code head: CI is queued/in progress; no complete passing result is recorded yet. Earlier code-head runs had formatting failures in the new evaluator/test files, subsequently corrected. Do not report these additions as fully validated until the latest head's race tests, command builds, browser E2E, cross-builds, and host-runtime checks complete.

Real relevance labels and a real baseline are still outstanding. The candidate worksheet remains a human-review artifact; no labels are inferred from provenance. No paid Provider or external data upload is involved. Production ranking is unchanged. P7-E3/E4 remain NOT STARTED pending a locally reviewed labelled corpus and successful validation of this adapter.

## 2026-12-26 combined retrieval evaluator integration checkpoint

PR #126 code head `6cbac9cad377002264631e1173b5fe9d54700035` adds a deterministic integration test that sends production combined `Store.Search` results (SessionEvent plus explicitly opted-in Artifact) through the offline evaluator. The test checks typed provenance, verifies that mixed-source result positions are not silently dropped, and asserts full/partial/hard-negative metrics at the requested cutoff. It is a contract/integration smoke test only; it does not establish semantic retrieval quality over real user histories.

Exact-head validation:
- Parent code head `513b89dd9fddfeabf68bd1711f95b6561eab232c` completed CI run `51909113489` SUCCESS and Executor Host Runtime acceptance run `51909113466` SUCCESS (the matching push runs also succeeded).
- New code head `6cbac9cad377002264631e1173b5fe9d54700035` initial exact-head runs exposed a formatting-only issue in the new test fixture; that alignment was corrected in `68daeaa`. For `68daeaa`, push/PR CI and Host Runtime workflows are queued/in progress at this checkpoint. No result is claimed for the new test until those exact-head runs finish.
- PR #126 remains Draft/Open/unmerged; `main` is unchanged.

The combined production-search adapter and Artifact candidate bootstrap are implemented, but real human relevance labels, a locally executed corpus, and a real retrieval-quality baseline remain outstanding. E3/E4 are NOT STARTED; production ranking is unchanged; no paid Provider or external data upload is involved. P7-E remains active and P8 remains gated.



## Exact-head validation correction — 2026-12-26

The first exact-head validation for code commit `6cbac9cad377002264631e1173b5fe9d54700035` did not pass Standard CI: `gofmt` identified one field-alignment mismatch in `plugins/store/sqlite/memoryeval_integration_test.go`; Vet, race tests, and command builds were skipped. The same head's Executor Host Runtime acceptance passed both Linux Bubblewrap and macOS Seatbelt. Documentation CI for this plan passed.

Corrected the single formatting issue in code commit `f92ecade10fd7ee90b3ac8c74266de4fcd91e918`. This is a formatting-only correction; no production behavior changed. Exact-head Standard CI and Host Runtime checks for `f92ecade` are pending and must be evaluated independently. No prior-head result is carried forward.


## Retrieval source-identity hardening — 2026-12-26

A code review of `loom memory corpus-evaluate` found that Artifact hits were checked for typed Artifact/workspace provenance but their `SourceID` was not required to match `artifact:<workspace>:<ref_id>`. A malformed hit could therefore be mapped as an unlabelled retrieved result rather than rejected as inconsistent provenance. The same invariant is now enforced for both sources: SessionEvent `SourceID` must equal `EventID`, and Artifact `SourceID` must equal `artifact:<workspace>:<ref_id>`. Added table-driven regression coverage for valid identities, mismatches, and foreign Artifact workspace identity.

Code head: `952044d6ae3fe13cee105e7f50403f13d732ea20`. Exact-head CI and host-runtime validation are pending. The preceding formatting-only head `f92ecade10fd7ee90b3ac8c74266de4fcd91e918` passed gofmt, Vet, and six cross-builds; race tests and browser E2E were still running when it was superseded, so it is not recorded as a complete CI pass.

Reproducibility review remains open: the report currently lacks the dataset/manifest fingerprints and build/runtime metadata called for by `docs/MEMORY_RETRIEVAL_EVAL.md`, and evaluation reads the live DB rather than an immutable per-run snapshot. These are now explicit follow-up items before claiming a reproducible labelled baseline. No real labels or baseline exist; production ranking remains unchanged.


## Private manifest strict-decoding hardening — 2026-12-26

The evaluator's private source-manifest decoder previously rejected unknown fields and trailing values but did not reject duplicate JSON object keys. This could allow ambiguous source identity fields to be silently overwritten by `encoding/json`. It now reuses the evaluator's bounded strict JSON decoder, including UTF-8 validation, duplicate-key rejection at all nesting levels, unknown-field rejection, and trailing-value rejection. Added top-level and nested duplicate-key regression tests.

Current #126 code head: `3f5e0442a94e3a0b0c931657495e5a795e8055f0`. Exact-head CI/host-runtime validation is pending. Reproducibility metadata and immutable evaluation snapshot remain open before a real labelled baseline.


## Reproducible evaluation-run metadata and snapshot — 2026-12-26

`loom memory corpus-evaluate` now reads bounded private inputs, fingerprints the exact manifest and anonymous dataset bytes, creates a private temporary SQLite online-backup snapshot, and runs all production `Store.Search` queries against that immutable snapshot. The temporary snapshot is removed after evaluation. The report records the snapshot SHA-256, manifest/dataset SHA-256 fingerprints, corpus generation time, build VCS revision/modified flag, Go version, GOOS/GOARCH, and a named retriever protocol version. Added bounded-input and SHA-256 regression coverage. This identifies the exact DB snapshot used for the run; it does not claim the evaluation snapshot is byte-identical to the earlier bootstrap snapshot.

Current code head: `81bf7d4f3ae4697c4770e5c77760d31a7544038c`. Exact-head CI and host-runtime validation are pending. No real corpus labels or baseline exist yet.


## Formatting correction for reproducibility controls — 2026-12-26

The first metadata/snapshot implementation head `81bf7d4f3ae4697c4770e5c77760d31a7544038c` failed only the changed-Go-file `gofmt` gate in `cmd/loom/main_test.go` and `cmd/loom/memory_corpus_eval.go`; Vet, race tests, and command builds were skipped. The formatting correction is code commit `00f634405e1796c2c8f2161c55cadad88ed677b7`. Its exact-head Standard CI and Host Runtime checks are pending. The previous #112 Documentation CI run passed; this new documentation checkpoint will be validated independently.


## Metadata formatting correction — 2026-12-26

Exact-head CI on `00f634405e1796c2c8f2161c55cadad88ed677b7` passed formatting for `cmd/loom/main_test.go` but failed formatting in `cmd/loom/memory_corpus_eval.go` due field/constant alignment in the new report metadata. Vet, race tests, and command builds were skipped. Corrected the alignment in code commit `f222bdfe3298abc00b637980d6325b433132a851`; exact-head CI and Host Runtime checks are pending. The docs workflow for the prior docs head passed.


## Local evaluator command integration coverage — 2026-12-26

Added a CLI-level integration test that builds a temporary Loom SQLite database, writes a private source manifest and anonymous labelled JSONL, invokes `loom memory corpus-evaluate`, and verifies that evaluation succeeds through a private per-run DB snapshot. It checks that the report includes manifest/dataset/snapshot fingerprints and build/runtime/retriever metadata, excludes the workspace/Job/Event IDs and query text, and is mode 0600. Code head `54aa08cf14e8bbe0e54cd5e6088ff6f2939b2cec`; exact-head CI and Host Runtime validation are pending. This is a synthetic CLI contract test, not a real-history baseline.


## Final gofmt alignment correction for CLI integration test — 2026-12-26

The `54aa08c` CLI integration-test head failed the changed-Go-file gofmt gate: one extra blank line in `cmd/loom/main_test.go` and one constant alignment in `cmd/loom/memory_corpus_eval.go`. No downstream Go checks ran on that head. Both formatting issues are corrected in code head `8de6fa91885cf26c3eb0b0582f790a103e57c1e7`; exact-head CI and Host Runtime validation are pending.


## Exact-head validation result — 2026-12-26

The latest CLI integration-test code head `8de6fa91885cf26c3eb0b0582f790a103e57c1e7` has completed all exact-head checks successfully:

- CI run `51912513271`: Go checks, Chromium browser E2E, PR54/PR106 merge-tree audit, and six cross-builds (darwin/linux/windows × amd64/arm64) all passed.
- Host runtime run `51912513305`: real Bubblewrap (Linux) and Seatbelt (macOS) both passed.
- Documentation CI for the preceding docs head passed; this update receives its own docs run.

This validates the current code head, including the local `memory corpus-evaluate` CLI integration test. It does not create a real-labelled retrieval baseline. P7-E remains in progress pending an approved, privacy-safe real corpus and human relevance labels; production ranking is unchanged. PR #126 remains Draft/Open/unmerged; main unchanged.


## E2 local adapter and retriever-scope reconciliation — exact-head validated (2026-12-26)

The local adapter work described as future work in the earlier preflight section is now implemented on #126: `loom memory corpus-bootstrap` creates a private annotation worksheet and source manifest from an explicitly selected workspace; `loom memory corpus-convert` validates reviewed labels and emits synthetic typed JSONL; `loom memory corpus-evaluate` validates the private alias manifest against an immutable local SQLite snapshot and invokes the production retriever without exporting source IDs, query text, or payloads. The CLI-level synthetic integration test verifies the report fingerprints/runtime metadata, no private source/query leakage, and mode-0600 output.

The first quality baseline scope remains SessionEvent-only as originally decided. `-retriever session_event` is the default and calls production `Store.SearchEvents`; it rejects Artifact labels in the selected split rather than silently scoring them as misses. `-retriever combined` is an explicit separate path for the production `Store.Search` fusion of SessionEvent and policy-enabled Artifact evidence. The combined path has synthetic mixed-source integration coverage, but it is not the first measured baseline and does not authorize production ranking changes. This corrects the previous implementation/documentation ambiguity where the local adapter always invoked combined `Store.Search` despite the SessionEvent-only first-baseline decision.

Exact code head before this scope correction: `8de6fa91885cf26c3eb0b0582f790a103e57c1e7`, with all CI, browser E2E, six cross-builds, Linux Bubblewrap, macOS Seatbelt, and docs CI passing. The retriever-scope correction is code commit `2ba0b16a4fe7261ea6e927055e87f82cb9612fe8`; exact-head validation is pending. The docs checkpoint will be validated separately.

Remaining E2 acceptance dependency: a local invocation against the explicitly selected approved workspace/database, human review of query wording and relevance labels, and a measured SessionEvent-only baseline plus miss categorization. No local corpus was accessed by hosted automation; no private data was uploaded; no paid Provider was called. E3/E4 remain NOT STARTED; production ranking is unchanged.


## SessionEvent-only first-baseline selector — formatting correction (2026-12-26)

The retriever-scope change adds `-retriever session_event` as the default first-baseline path, backed by production `Store.SearchEvents`, and keeps combined `Store.Search` behind explicit `-retriever combined`. The selected split rejects Artifact labels in SessionEvent-only mode. The initial code head `2ba0b16a4fe7261ea6e927055e87f82cb9612fe8` failed only gofmt (test struct alignment and extra blank line); correction `3dae7cc1d1e2d250f693267a25bea0a0a646f544` fixed the test but still failed gofmt in the evaluator file (struct field alignment and one extra blank line). Both are corrected in code head `ed0b522be76675ffe53e3b5343e45a22d30c9ae8`. Exact-head CI/Host Runtime checks are pending; no previous-head results are reused.


## SessionEvent-only first-baseline selector — exact-head validation passed (2026-12-26)

The retriever-scope correction is validated on exact PR #126 code head `ed0b522be76675ffe53e3b5343e45a22d30c9ae8`:

- Standard CI run `51914129203`: Go formatting, Vet, full race suite, command builds, Chromium browser E2E, PR54/PR106 three-way merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds passed.
- Host Runtime run `51914129187`: real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks both passed.
- Default `session_event` evaluation uses production `Store.SearchEvents`; Artifact labels in the selected split are rejected. `combined` remains explicit opt-in and uses production `Store.Search`.

This closes the exact-head automation gate for the selector implementation. It does not create human-reviewed relevance labels or a real quality baseline. E2 remains active pending local approved-workspace invocation, human review/labeling, and a measured SessionEvent-only baseline. E3/E4 remain NOT STARTED; production ranking is unchanged. PR #126 remains Draft/Open/unmerged; main unchanged.


## Annotation worksheet quality review — required before the first real baseline

The bootstrap worksheet is a candidate-discovery aid, not a pre-labelled benchmark and not a random sample of the retriever's result distribution. It currently draws query seeds from completed live Job task text; SessionEvent candidates include events from the originating Job and bounded recent events from other completed live Jobs in the same workspace; explicitly policy-enabled Artifact candidates are drawn from a bounded workspace list and can recur across queries. Therefore:

- `candidate_relation` (`originating_job`, `same_workspace_other_job`, `same_workspace_artifact`) is provenance/context only. It must never be converted automatically into relevance.
- A candidate from the originating Job is not necessarily relevant; another Job's event may be the actual answer. Read the excerpt and, where needed, its local source context before labeling.
- Rewrite `query` into a natural task-shaped retrieval request without copying source wording where practical. If the wording intentionally mirrors the source, mark the category `literal`; use `paraphrase`, `short`, `CJK`, or `redaction-sensitive` only when that property is genuinely present. The bootstrap `query_seed` is a starting point, not a final query.
- Add required `category` and `split` fields during local annotation. `split` must be `development` or `evaluation`; keep queries that share the same evidence/source family in one split to avoid development/evaluation contamination. Do not tune against held-out evaluation queries.
- Label `relevant` only when the evidence directly helps answer the query; `partially_relevant` for useful but insufficient context; `hard_negative` for plausible same-workspace evidence that does not answer it; `ignore` or blank means unlabelled and is excluded from ground truth. Every query must retain at least one fully relevant item after conversion.
- Remove candidates that cannot be judged safely or confidently; do not force labels to fill the worksheet. The converter rejects duplicate candidates within one query, alias/kind mismatches, invalid labels, and queries without a fully relevant item, and emits no partial JSONL on validation failure.
- Review query wording and labels before conversion. Keep the worksheet and `source-manifest.private.json` local and private; the manifest contains real workspace/Job/Event/Session/Artifact identifiers. The converted JSONL contains synthetic aliases, but queries and labels are still potentially sensitive and must remain outside the repository/CI unless separately sanitized and explicitly approved.

A first baseline should report query count by category/split, candidate count and label distribution, and the number of shared evidence aliases across queries/splits before interpreting Recall/Precision/MRR. The converter enforces source-family isolation across Development/Evaluation splits for query Jobs, SessionEvent owning Jobs, and Artifact identities. `loom memory corpus-report` now performs this aggregate preflight after running the canonical converter validation; it emits only numeric counts and controlled category/kind/split/label values, never query text, excerpts, workspace IDs, or source IDs. The bootstrap's bounded/repeated candidate construction also means the first measured set is a controlled diagnostic sample, not a statistically representative estimate of all user memory queries.



## Local-only execution sequence

Run these commands from the Loom repository root on the machine that owns the SQLite database. Replace the paths with the exact local database, workspace, and a new private output location.

```sh
go build -o ./loom ./cmd/loom

./loom memory corpus-bootstrap \
  -db /path/to/loom.db \
  -workdir /path/to/workspace \
  -out /path/to/private-memory-corpus

# Review annotation-worksheet.json locally:
# - rewrite query_seed into a natural task-shaped query
# - add category and split (development/evaluation)
# - label candidates as relevant, partially_relevant, hard_negative, or ignore
# Keep source-manifest.private.json private and separate.

./loom memory corpus-report \
  -worksheet /path/to/private-memory-corpus/annotation-worksheet.json \
  -manifest /path/to/private-memory-corpus/source-manifest.private.json \
  -out /path/to/private-memory-corpus/annotation-report.json

./loom memory corpus-convert \
  -worksheet /path/to/private-memory-corpus/annotation-worksheet.json \
  -manifest /path/to/private-memory-corpus/source-manifest.private.json \
  -out /path/to/private-memory-corpus/evaluation.jsonl

./loom memory corpus-evaluate \
  -snapshot /path/to/private-memory-corpus/source-snapshot.sqlite \
  -manifest /path/to/private-memory-corpus/source-manifest.private.json \
  -dataset /path/to/private-memory-corpus/evaluation.jsonl \
  -split evaluation \
  -retriever session_event \
  -out /path/to/private-memory-corpus/evaluation-report.json
```

The category field is a controlled enum, not free text: `literal`, `paraphrase`, `short`, `CJK`, `redaction-sensitive`, `recency-sensitive`, `stable-preference`, `superseded-corrected`, `mixed-source`, `integration`, or `literal-technical`. The final two retain existing integration-fixture classifications; they remain controlled values, not free text.

All corpus, worksheet, manifest, JSONL, and evaluation files stay local. The commands make no Provider calls and do not upload data. The first measured baseline must use `-retriever session_event`; do not select `combined` for the initial baseline. The report is a validation/diagnostic tool, not an automated relevance judge: human review supplies semantic labels.


## Retriever protocol metadata correction — exact-head validation in progress (2026-12-26)

A review of the reproducibility report found that the previous `retriever_version` value did not distinguish the default SessionEvent-only `Store.SearchEvents` path from explicit combined `Store.Search`, and the CLI summary always described the combined path. Code commits `4cbea6d59d8c45b82272e4356581edb615d52359`, `0e56ef8d46285f74e8dd5eba0ef92ddf4eab724f`, `b3a016a81f6beaea5caffabea52376328edfed9f`, `f6d11815fd6811c8c35cb3ba4365aeea1706f1dd`, and formatting correction `68f664bb250e4e163363bad28075f8d3a5dcac15` now assign distinct protocol identifiers (`sqlite-search-events-v1` / `sqlite-search-combined-v1`), print the actual selected retriever path, and test both mappings plus the default report metadata. The first CI attempt on `f6d1181` caught only gofmt alignment in the constants; corrected in `68f664b`.

For exact code head `68f664bb250e4e163363bad28075f8d3a5dcac15`, formatting, Vet, PR54/PR106 merge-tree audit, and all six cross-builds have passed; real Linux Bubblewrap and macOS Seatbelt checks have passed. Full race tests, command build, and Chromium browser E2E are still running; no complete CI pass is claimed yet. The retriever metadata correction does not change production retrieval or ranking.


## Default retriever metadata assertion correction (2026-12-26)

The first complete CI attempt for `68f664b` exposed a test-only assertion defect: the test searched for backslash-escaped quote characters inside a raw Go string, while the JSON report correctly contains ordinary JSON quotes. The report itself showed `retriever_version: sqlite-search-events-v1` and the CLI summary correctly identified `SessionEvent Store.SearchEvents`. The assertion was corrected in code commit `9d105d0fa066ce28ef57eb2d4107235e04642e56`; this is a test fix, not a production behavior change.

For exact code head `9d105d0fa066ce28ef57eb2d4107235e04642e56`, formatting and Vet have passed, PR54/PR106 merge-tree audit passed, all six cross-builds passed, and real Linux Bubblewrap/macOS Seatbelt checks passed. Full race tests, command builds, and Chromium browser E2E are still in progress; no full CI pass is claimed yet.

## Evaluator metadata assertion and source-family split isolation — exact-head validation passed (2026-12-26)

The previous exact-head CI failure at `9d105d0` was confined to `TestMemoryCorpusEvaluateUsesPrivateSnapshotAndReportsFingerprints`: the test expected compact JSON, while the report encoder emits indented JSON. The report itself contained the correct `sqlite-search-events-v1` metadata. The assertion was corrected in `d0c5254`; no evaluator runtime behavior changed.

The worksheet converter now enforces source-family isolation between `development` and `evaluation` splits (`9eb4a1c`). It tracks query Job identity, SessionEvent owning Job identity, and Artifact identity; the same family may recur across queries within one split, but cannot cross the split boundary. Regression tests cover all three family types (`2df1d6c`). The existing same-split shared-evidence test remains valid.

Exact PR #126 head `2df1d6c4f9dcdb75eef0ec0f28de214d69897965` passed Standard CI run `51923448799`: Go checks (including the race suite and command builds), Chromium browser E2E, PR54/PR106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds. Host Runtime run `51923448823` passed real Linux Bubblewrap and macOS Seatbelt checks. A second overlapping run was not used as the source of the green claim.

This closes the automation gate for the converter's split-family isolation and the evaluator metadata assertion. It does not provide human-reviewed labels or a measured retrieval-quality baseline. E2 remains active; E3/E4 remain NOT STARTED; production ranking is unchanged. PR #126 remains Draft/Open/unmerged; main unchanged.


## E2 annotation report and exact-head validation — 2026-12-26

The local annotation-quality report is now implemented as `loom memory corpus-report -worksheet <path> -manifest <path> -out <new-path>`. It reuses the canonical worksheet converter/validator before reporting, so invalid labels, missing provenance, and cross-split source-family contamination cannot be reported as a passing worksheet. The report contains aggregate query/candidate counts, split/category/kind/label distributions, repeated evidence-alias statistics, and split-isolation status only; it excludes query text, excerpts, workspace IDs, and source IDs. Output is owner-only (`0600`), refuses overwrite, and cannot target the worksheet or private manifest path.

A final CI run on the preceding code head `366aab57284e75288d037bb4ab0da5951af08c74` caught one invalid synthetic test fixture: query q2 had no fully relevant candidate, contrary to the evaluator's required per-query ground-truth contract. The fixture—not the validator—was corrected in `b46fd7480db9b80bcc8ea5c2813e727b8a9b2204` by assigning its Artifact candidate the `relevant` label and updating aggregate expectations. No validation rule was relaxed and no production retrieval/ranking behavior changed.

Exact-head validation for PR #126 code head `b46fd7480db9b80bcc8ea5c2813e727b8a9b2204`:
- Standard CI run [51935462714](https://github.com/thkx/loom/actions/runs/51935462714): **SUCCESS** — Go formatting, Vet, full race tests, command builds, Chromium browser E2E, and six platform cross-builds passed. The PR54/PR106 merge-tree audit was skipped by workflow conditions and is not counted as a pass in this run.
- Executor Host Runtime run [51935462690](https://github.com/thkx/loom/actions/runs/51935462690): **SUCCESS** — real Linux Bubblewrap passed; macOS Seatbelt was skipped by workflow conditions and is not counted as a pass in this run.

This closes the current code/automation validation checkpoint for the local annotation report and evaluator test fixture. It does not close E2: no local human-reviewed dataset has been run, and no real Precision/Recall/MRR baseline or miss-category report is claimed. The first measured baseline remains SessionEvent-only; combined Artifact evaluation is opt-in. E3/E4 remain NOT STARTED, production ranking is unchanged, and P7 acceptance remains gated. PR #126 and #112 remain Draft/Open/unmerged; main unchanged.

The report command supersedes the earlier preflight notes above that said query/category/split counts, candidate counts, and label distribution were manual-only. The report is still diagnostic, not a relevance judge: labels must be supplied by a human reviewer, and the report does not infer semantic relevance.


## Bootstrap snapshot identity binding — exact-head validation passed (2026-12-26)

The evaluator now uses the exact private SQLite snapshot that generated the annotation worksheet, rather than taking a fresh snapshot of the mutable working database at evaluation time. `corpus-bootstrap` retains `source-snapshot.sqlite` in the new private output directory, sets mode 0600, and records its SHA-256 in `source-manifest.private.json`. `corpus-evaluate` requires `-snapshot`, verifies the file digest against the manifest, and opens that exact file read-only. A mismatch fails closed before retrieval or report publication. This snapshot contains the whole selected Loom database, not only the sampled workspace; keep the directory local and private. The prior `-db` evaluator invocation is superseded.

Code head `2146196270c18f8d1c31dc861632c959cac720b8` includes the snapshot binding and a regression test that tampers with the snapshot and verifies evaluation is rejected without producing a report. Exact-head Standard CI run `51942242656` and Executor Host Runtime run `51942242704` both completed successfully. Standard CI passed formatting, Vet, race tests, command builds, Chromium browser E2E, and six cross-builds; Host Runtime passed real Linux Bubblewrap and macOS Seatbelt checks.


Bootstrap regression coverage now also exercises the command end-to-end: it verifies the retained snapshot exists, has mode 0600, matches the manifest SHA-256, and contains the source Job in the expected workspace. This coverage is included in code head `2146196270c18f8d1c31dc861632c959cac720b8`; exact-head Standard CI and Host Runtime validation passed as recorded above.


The CLI usage text has also been updated to show the required `-snapshot` input and the SessionEvent-only default baseline; combined retrieval is described as explicit opt-in. This correction is included in code head `2146196270c18f8d1c31dc861632c959cac720b8`.


## Snapshot-bound bootstrap and evaluator — verified command sequence (2026-12-26)

The local command sequence passes the original database with `corpus-bootstrap -db`; bootstrap creates and retains `source-snapshot.sqlite` in the new private output directory. The evaluator then consumes that retained file with `corpus-evaluate -snapshot`. These are distinct inputs: the first is the source database, the second is the immutable evaluation snapshot.

Exact code head `2146196270c18f8d1c31dc861632c959cac720b8` passed Standard CI run [51942242656](https://github.com/thkx/loom/actions/runs/51942242656) and Executor Host Runtime run [51942242704](https://github.com/thkx/loom/actions/runs/51942242704). Both Linux Bubblewrap and macOS Seatbelt passed. P7-E2 remains ACTIVE until a local human-reviewed dataset is run and a real retrieval baseline plus miss-category report are recorded. No production ranking change is made.


## Offline annotation tool — exact-head validation passed (2026-12-26)

The local-only HTML annotation page is implemented as `loom memory corpus-annotate`. It consumes the private worksheet and source manifest, validates bounded inputs and workspace alias agreement, and writes a self-contained offline HTML file with owner-only permissions (`0600`) without overwriting an existing path. The manifest's private source identifiers are not embedded in the page. Candidate excerpts are rendered as text; worksheet JSON is HTML-escaped; the page has no external network dependencies. Reviewers can mark candidates `relevant`, `partially_relevant`, `hard_negative`, or `ignore`, then export a labelled worksheet for the existing canonical `corpus-report` / `corpus-convert` validation path. Labels remain in the page's current browser session until explicitly exported; the page does not silently persist or upload them.

Exact PR #126 code head `1030f22d5f767825be83c510967af768ca31f121` passed:
- Standard CI run [51944724757](https://github.com/thkx/loom/actions/runs/51944724757): **SUCCESS**, including Go formatting, Vet, full race suite, command builds, Chromium browser E2E, PR54/#106 three-way merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds.
- Executor Host Runtime run [51944724644](https://github.com/thkx/loom/actions/runs/51944724644): **SUCCESS**, including real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks.

This closes the implementation and exact-head automation checkpoint for the offline annotation page. It does not mean any human labels have been created, and it does not close P7-E2: the local human-reviewed SessionEvent dataset, measured Precision/Recall/MRR baseline, and categorized real retrieval misses remain outstanding. E3/E4 remain NOT STARTED; production ranking is unchanged. No private corpus was uploaded and no paid Provider was called. PR #126 and #112 remain Draft/Open/unmerged; `main` is unchanged.


## Operator workflow — use the offline annotation page (2026-12-26)

The original local-only sequence above describes manual worksheet editing. The preferred workflow is now the offline page, which reduces accidental JSON editing and keeps relevance decisions explicit. Build from the verified PR #126 code branch/head (do not build from the docs-only PR #112 branch):

```sh
git fetch origin integration/runtime-artifact-v1-stack
git switch integration/runtime-artifact-v1-stack
git pull --ff-only origin integration/runtime-artifact-v1-stack
go build -o ./loom ./cmd/loom

CORPUS_DIR="/path/to/new-private-memory-corpus"

./loom memory corpus-bootstrap \
  -db "/path/to/loom.db" \
  -workdir "/path/to/workspace" \
  -out "$CORPUS_DIR"

./loom memory corpus-annotate \
  -worksheet "$CORPUS_DIR/annotation-worksheet.json" \
  -manifest "$CORPUS_DIR/source-manifest.private.json" \
  -out "$CORPUS_DIR/annotate.html"

open "$CORPUS_DIR/annotate.html"
```

In the page, label each candidate and click **导出标注 JSON**. Keep the downloaded `annotation-worksheet-labeled.json` inside the private corpus directory (move it there if the browser saved it elsewhere). The page keeps labels only in its current browser session until export; export periodically as a progress checkpoint. If the page is closed, reopen the exported labelled JSON as the worksheet input to continue:

```sh
./loom memory corpus-annotate \
  -worksheet "$CORPUS_DIR/annotation-worksheet-labeled.json" \
  -manifest "$CORPUS_DIR/source-manifest.private.json" \
  -out "$CORPUS_DIR/annotate-resume.html"
```

After labelling, use the exported worksheet—not the original unlabelled worksheet—for validation, conversion, and evaluation:

```sh
./loom memory corpus-report \
  -worksheet "$CORPUS_DIR/annotation-worksheet-labeled.json" \
  -manifest "$CORPUS_DIR/source-manifest.private.json" \
  -out "$CORPUS_DIR/annotation-report.json"

./loom memory corpus-convert \
  -worksheet "$CORPUS_DIR/annotation-worksheet-labeled.json" \
  -manifest "$CORPUS_DIR/source-manifest.private.json" \
  -out "$CORPUS_DIR/evaluation.jsonl"

./loom memory corpus-evaluate \
  -snapshot "$CORPUS_DIR/source-snapshot.sqlite" \
  -manifest "$CORPUS_DIR/source-manifest.private.json" \
  -dataset "$CORPUS_DIR/evaluation.jsonl" \
  -split evaluation \
  -retriever session_event \
  -out "$CORPUS_DIR/evaluation-report.json"
```

The annotation page and all corpus artifacts are local-only. The snapshot is a copy of the entire selected Loom SQLite database, not merely the sampled workspace; keep the whole directory private and do not commit, upload, or attach it. No Provider call is needed. If the worksheet has too few valid evaluation queries or a source-family split leak, the validator must reject it; do not weaken validation to force a report. Keep the initial measured baseline on `session_event`; `combined` is a separate opt-in experiment.
