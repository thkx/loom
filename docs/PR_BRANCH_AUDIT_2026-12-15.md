# Loom PR and Branch Dependency Audit

> Snapshot: 2026-12-15  
> Repository: `thkx/loom`  
> Scope: all open pull requests and repository branches returned by GitHub REST API.

## Executive summary

- **92 open PRs** were returned by the complete open-PR listing (one page of 100; no second page of PRs).
- **136 branches** were returned across two branch-list pages (100 + 36).
- The open PRs are not 92 independent changes. They form several long stacked chains, side branches, and standalone proposals.
- The largest runtime chain is rooted at PR **#54** and extends through many layers to #106, with side branches for tests and fixes.
- A separate memory/archive chain is rooted at PR **#10**, with downstream import and artifact work.
- There are two integration candidates based directly on `main`: #44 (reliability) and #54 (multi-agent runtime). #54 contains #44's commit history and is 147 commits ahead of it.
- The trace/EventLog branch chain leading to #106 is **not a clean fast-forward continuation** of #54: the compare reports 900 commits ahead and 21 behind from merge base `0d3a7dc74cae36f22169865cf7f809123284f276`. This was operationally reconciled by PR #116 through a semantic port of the 21 #54-only contracts (32/32 shared-path review), then carried forward through #118/#119/#120/#122 into current candidate #126. Do not replay the 21 commits literally.

## Repository anchors

| Ref | SHA | Meaning |
|---|---|---|
| `main` | `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` | Default branch |
| `integration/reliability-mainline-20261210` | `e611f645ac0cd33046d83de2dfd80afdf597de5b` | PR #44 head |
| `integration/multi-agent-runtime-20261210` | `158c74cd2254358f90f14c7b26f0dd72aef8ec6b` | PR #54 head |
| `feat/eventlog-trace-correlation` | `74d05b71c234452317ae533423a0d18894caba72` | PR #106 head |

## Integration comparisons

| Comparison | Ahead | Behind | Files changed | Merge base | Interpretation |
|---|---:|---:|---:|---|---|
| main → PR #44 | 30 | 0 | 23 | main | Reliability integration candidate |
| main → PR #54 | 177 | 0 | 55 | main | Multi-Agent integration candidate |
| PR #44 → PR #54 | 147 | 0 | 44 | PR #44 head | #54 contains #44 history and adds further work |
| main → PR #106 head | 1056 | 0 | 143 | main | Very large stacked integration history |
| PR #54 → PR #106 head | 900 | 21 | 127 | `0d3a7dc...` | Diverged histories; do not assume clean stacking |

The commit counts are Git compare results, not estimates of unique feature size. They must not be interpreted as 900 independent product changes.

## Main runtime / execution chain

The central ancestry inferred from each PR's base/head refs is:

`#54 → #56 → #59 → #60 → #63 → #65 → #70 → #71 → #72 → #73 → #74 → #75 → #76 → #77 → #78 → #79 → #80 → #81 → #82 → #83 → #84 → #87 → #89 → #90 → #91 → #92 → #93 → #94 → #95 → #96 → #97 → #98 → #99 → #100 → #101 → #103 → #104 → #106`

Not every PR in this area is on the single line. Side branches include:
- Capability/tool work: #55, #56, #58.
- Execution view variants: #61/#62, #64, #66/#67.
- Usage accounting and read model: #68/#69.
- Worker/recovery variants: #85, #86, #88.
- Diagnostics: #102.
- Trace privacy variant: #105.
- EventLog/SQLite/trace follow-ups: #107, #108, #109, #110, #111.
- This documentation plan: #112.

Some PRs share a base branch rather than depending on one another. The graph above is ancestry by PR base/head branch names; it is not a claim that every adjacent PR has been reviewed or accepted.

## Memory / archive / artifact chain

The main ancestry is:

`#10 → #12 → #13 → #14`

Related branches:
- Archive retention: #11.
- Memory import CLI variants: #23, #27.
- Artifact capture/read work: #28, #29, #30, #31.
- RAW artifact capture design: #9.
- Related standalone memory work: #24, #39, #40.
- Encryption research: #5, #6, #7.

These PRs require their own overlap and current-head review. In particular, multiple CLI/artifact branches based on the same historical memory-import point may contain duplicated or superseded changes.

## Other standalone or independent candidates

The open-PR snapshot also contains independent branches or integration candidates including:
- Integration candidates: #44 and #54.
- Baseline/progress documentation: #42.
- Independent validation: #26.
- CI stacked-PR handling: #25.
- Runtime/agent contracts and invocation tools: #46, #47, #51, #52, #53.
- Recovery and persistence fixes/tests: #32, #34, #35, #36, #38, #43.
- Interview edition: #41.

“Independent” here means the PR's base is not another currently open PR head in this snapshot. It does not mean the change is semantically independent or safe to merge without checking overlap.

## Preliminary classification

| Group | Preliminary assessment | Next action |
|---|---|---|
| #44 | Smaller reliability integration candidate | Compare its exact tree and tests with #54; do not merge yet |
| #54 and #56–#106 | Large stacked runtime/UI/observability line with side branches | Trace commit ancestry and identify the 21 commits absent from #106 |
| #10–#14 and #23/#27–#31 | Memory/archive/artifact stack with parallel variants | Compare patches and identify canonical heads |
| #5–#7 | Encryption research/POCs | Keep separate from product integration until security/operational need is proven |
| #9 | RAW artifact design | Compare against implemented artifact work |
| #25/#26 | CI and independent validation infrastructure | Review usefulness and overlap with current workflows |
| #41 | Interview edition | Keep isolated from product mainline |
| #42 | Existing baseline/progress docs | Reconcile with this master plan; avoid competing ledgers |
| #112 | Master plan documentation | Documentation-only; no code integration performed |

## Risks and decisions still open

1. **Selected candidate is not mainline integration.** PR #126 is verified as a cumulative candidate but remains Draft/unmerged; no merge is authorized.
2. **Broader inventory remains incomplete.** The 104 open PRs and 136 branches include historical/independent families not all reconciled.
3. **The #54/#106 graph divergence is explained operationally.** PR #116 records the semantic reconciliation of the 21 #54-only commits; do not replay them literally.
4. **Stacked PR status is not acceptance.** Exact-head CI is evidence for the tested SHA only; live external-provider and final user acceptance remain outstanding.
5. **No PR is merged or closed by this audit.** Preserve source branches and provenance until their content is accounted for.
6. **Potential duplicate branches must be compared before consolidation.** Execution-view variants and memory import/artifact variants remain part of the broader audit.

## Next audit steps

- [x] Fetch and classify the 21 commits in #54 not contained in #106; semantic reconciliation is recorded in PR #116 and the branch ledger.
- [x] Compare the #44 and #54 trees by changed paths and semantic overlap; #54 contains #44's history and all 23 #44 paths.
- [x] Establish and verify the selected candidate sequence through PR #126, with exact-head CI and host-runtime evidence.
- [ ] Review remaining historical and independent PR families in dependency order.
- [ ] Compare remaining sibling PR patches for duplicated/superseded work, especially execution-view and memory import/artifact variants.
- [ ] Produce a complete keep/fold/supersede disposition for the full 104-PR / 136-branch inventory; no branch cleanup or merge until provenance is preserved.


## Follow-up tree and content comparison

A second pass compared the actual Git trees for `main`, #54, and #106, rather than relying only on PR base/head labels.

| Tree comparison against main | #54 | #106 |
|---|---:|---:|
| Changed paths | 55 | 143 |
| Paths changed in both trees | `\-\-` | 53 |
| Paths changed only in #54 | 2 | — |

Among the 53 paths changed in both trees, **15 have identical blob contents and 38 differ**. The two paths changed by #54 but not by #106 are:
- `plugins/orchestrate/loop/app_resume_terminal_test.go`
- `plugins/orchestrate/loop/app_resume_workspace_test.go`

The missing test coverage is not necessarily lost: #106's `plugins/orchestrate/loop/app_resume_store_test.go` contains consolidated tests including `TestResumeRejectsForeignWorkspaceBeforeRecovery`, `TestResumeAuthorizesWorkspaceBeforeCallingRecovery`, `TestResumeRejectsQueuedJobBeforeRecovery`, and related cases. #106 also has a separate cross-process Resume test file.

The 21 commits unique to #54 since the common ancestor cover:
- Workspace authorization before recovery writes.
- DAG Steer/reset concurrency and persistence.
- Atomic Step generation increments and stale-generation protection.
- Terminal Job state handling during Resume.

The current #106 source tree contains corresponding implementations visible in:
- `plugins/orchestrate/loop/app.go`: Workspace authorization precedes `RecoverJob`; Resume checks lifecycle status.
- `plugins/orchestrate/dag/dag.go`: `ResetPersistently` and generation-aware Step reset.
- `plugins/store/sqlite/store.go`: transactional `ResetSteps` and generation-guarded writes.
- `plugins/orchestrate/loop/app_steer_test.go` and `app_resume_store_test.go`: related regression coverage.

**Conclusion:** The 21 commits are absent from #106's ancestry, but the principal behavior they introduced appears to have been reimplemented or carried forward in the #106 tree. This is not yet a complete semantic equivalence proof: 38 shared paths have different blob contents and require targeted diff review. Do not discard #54's 21 commits solely because similarly named functionality exists in #106.

### Integration-candidate assessment update

- **#44 is superseded at the commit-graph level by #54**: #54 is 147 commits ahead and 0 behind #44, and every path changed by #44 is also changed by #54. Keep #44 open for now; no PR was closed.
- **#54 is a broad candidate but not automatically the preferred baseline**: it contains the #44 reliability history and adds delegation/runtime capabilities.
- **#106 is a larger, later tree but not a proven strict superset**: it has more changed paths, overlapping but different blobs, and a different commit ancestry. Its current code appears to include key #54 follow-up behavior, but the 38 differing paths need review.
- CI evidence found for the recorded heads: #54 head `158c74c...` has a completed successful run (`48581704712`); #106 head `74d05b7...` has a completed successful run (`49273364772`). These are head-specific historical results and must be refreshed if either head changes.



## Targeted review: Steer/Resume divergence between #54 and #106

The tree comparison exposed a concrete behavioral and test-coverage difference; the two branches must not be treated as interchangeable.

### Steer reset safety

- #54 uses `DAG.ResetWith` with a `StepReset` snapshot containing the expected step definition and generation. SQLite updates are guarded by job, step ID, agent, input, dependencies, and expected generation.
- #106 uses `DAG.ResetPersistently`, which holds the DAG mutex and commits a transactional reset, but the SQLite `ResetSteps` update is keyed only by job and step ID. It increments and returns the generation but does not compare the expected generation or immutable step definition.
- #54 explicitly rejects resetting when an affected step is running (`TestSteerDAGRejectsResetWhenAffectedStepIsRunning`). #106's `ResetPersistently` does not contain an equivalent running-step guard, and that test is absent from its `app_steer_test.go`.
- #54 tests atomic persistence and rollback of in-memory and database state on failure (`TestSteerDAGPersistsResetAtomically`, `TestSteerDAGPersistenceFailureRollsBackMemoryAndDatabase`). Those tests are absent from #106's current Steer test file. The #106 implementation does defer memory mutation until after its SQLite transaction commits, but this failure behavior is not covered by an equivalent test in the inspected file.

**Assessment:** #106 has a stronger registry/replan transition barrier, but its reset contract is weaker in expected-state validation and omits the explicit running-step rejection. This is a potential correctness regression, not merely a commit-history difference. It should be fixed or explicitly justified before the #106 line is accepted as the canonical integration baseline.

### Resume terminal behavior

- #54 returns the persisted result when Resume is called for a completed Job, and rejects a cancelled Job without restarting it.
- #106 rejects terminal Job states rather than returning the completed result. It does fail closed and does not restart terminal work, but the user-visible behavior differs.
- #54 has dedicated tests for completed-result retrieval and cancelled-job rejection. #106's consolidated Resume tests cover workspace authorization, queued/terminal lifecycle checks, and cancellation boundaries, but do not preserve the exact completed-result retrieval behavior.

**Assessment:** This is a product/API behavior difference. Decide whether `Resume(done)` should be idempotently return the stored result or reject because the Job is terminal; document and test the chosen contract.

### Plan-generation test difference

- #54 includes `TestSavePlanPreservesGenerationAcrossChangedAndReintroducedIDs`.
- #106 replaces that coverage in the inspected `dag_plan_atomic_test.go` with `TestValidatePlanRejectsAllStepRowsMissing`.

**Assessment:** The latter is useful, but does not prove the former invariant. Retain or replace the generation-preservation test before declaring DAG persistence acceptance.

### Current conclusion

The #106 tree is broader, but it is **not yet proven behaviorally equivalent to #54**. At minimum, the following must be resolved:
1. Restore or justify running-step reset rejection.
2. Add a regression test proving failed durable reset leaves both memory and database unchanged.
3. Reintroduce expected-generation/step-definition guards, or prove the lock/transaction model makes them unnecessary.
4. Decide and test completed-Job Resume semantics.
5. Restore generation-preservation coverage for reintroduced step IDs.

These are P0 integration blockers feeding into P1 reliability acceptance. No code changes, merges, or PR closures were performed during this review.


## Targeted review: EventLog and Trace differences between #54 and #106

Reviewed the implementations at #54 head `158c74c...` and #106 head `74d05b7...` for `kernel/eventlog/logger.go` and `kernel/trace/trace.go`. These differences are material and should be preserved in the integration decision.

### EventLog logger

- #106 records the active TraceID and SpanID on each durable SessionEvent; #54 does not. This connects session history to execution traces without requiring callers to reconstruct the relationship later.
- #106's event ID generation uses `io.ReadFull` and a process-local atomic fallback sequence when the random source fails. #54 ignores the random-read error, which can yield repeated all-zero IDs and persistent primary-key collisions under RNG failure.
- #106 refreshes the session sequence from durable storage after an Append failure. This helps a Logger recover from a stale sequence when another Logger instance appends to the same SessionID. #54 leaves its in-memory sequence unchanged after failure.
- #106 adds model-call acceptance metadata (and whether tools were available), retaining a compatibility path for older event records. This makes the durable event record more expressive about whether a provider response was accepted by the execution loop.

**Assessment:** These are reliability/diagnostic improvements in #106, not reasons to accept the branch wholesale. Confirm the associated tests cover RNG failure, concurrent Logger instances/sequence conflicts, backward-compatible replay, and TraceID/SpanID persistence.

### Trace lifecycle

- #54's `Span.End` checks and writes `EndTime` without synchronization. #106 uses `sync.Once`, preventing concurrent or repeated End calls from racing to overwrite terminal span state or exporting more than once.
- #106 isolates exporter panics with `exportSafely`; #54 allows an exporter panic to propagate into the business execution path.
- #106 separates 128-bit TraceIDs from 64-bit SpanIDs, exposes `NewTraceID`, `TraceID(ctx)`, and `SpanID(ctx)`, and supports `StartWithTraceID` for resumed execution. The resumed process creates a new root span under the same durable trace identity rather than inventing continuity with an in-memory parent span that no longer exists.
- #106 uses fixed-width fallback identifiers with a process-local atomic sequence if cryptographic randomness fails; #54's fallback is based on the textual time representation and does not provide the same explicit width/sequence contract.

**Assessment:** #106's trace lifecycle is materially stronger and aligns with durable Job trace correlation. Preserve these semantics if integration work is based on #54 or another branch. Validate concurrent End behavior, exporter panic isolation, trace continuity across Resume, and fallback-ID uniqueness/format.

### Scope and confidence

This review is a source-level comparison of the named files, not a full proof of every event replay or trace privacy invariant. The full 38-file shared-path review remains open. Do not mark EventLog/Trace accepted until their tests and storage/replay call sites have been checked together.


## Memory, Archive, Artifact, and auxiliary PR topology review

The following relationships were confirmed with GitHub compare data. These are ancestry/path facts; semantic acceptance still requires code review and current-head CI.

### Memory archive/export/import chain

| PR | Branch | Base | Compare evidence | Current assessment |
|---|---|---|---|---|
| #10 | `feature/archive-job-execution-mode` | `main` | +25 / -0 | Root archive execution-mode change; review as a prerequisite candidate. |
| #11 | `feature/archive-aware-event-retention` | #10 branch | +17 / -2 | Diverged from #10 by two commits; separate retention sibling, not a strict descendant. |
| #12 | `feature/memory-export-v3-execution-mode` | #10 branch | +26 / -0 | Strict descendant of #10; export-v3 branch. |
| #13 | `feature/memory-import-validation` | #12 branch | +13 / -0 | Strict descendant of #12; validation layer. |
| #14 | `feature/memory-import-apply` | #13 branch | +181 / -0 | Current major import/apply continuation, with broad additional integration and tests. |
| #23 | `feature/memory-import-cli-final-stack-v4` | #14 branch | Diverged from its base by 152 commits; only two commits ahead of its merge base | Stale CLI stack; do not treat as a clean current continuation. |
| #27 | `feature/memory-import-cli-pr14-sync-20261206` | #14 branch | +4 / -0 | Clean four-commit continuation from #14; compare against #23 before choosing CLI implementation. |

**Assessment:** #10 → #12 → #13 → #14 is a strict ancestry chain. #11 is a sibling retention branch that needs deliberate integration. #27 is the cleaner current CLI follow-up candidate by ancestry, while #23 is heavily stale/diverged. No PR was closed and no branch was merged.

### Artifact store and read APIs

| PR | Branch | Base | Compare evidence | Current assessment |
|---|---|---|---|---|
| #28 | `feature/artifact-store-capture-20261208` | #14 branch | +1 / -0 | Small independent SQLite Blob/Ref capture increment. |
| #29 | `feature/raw-artifact-store-v1` | #14 branch | +205 / -0 | Broad workspace-scoped artifact store and related archive/security work. |
| #30 | `feature/artifact-read-api` | #29 branch | +16 / -99 against #29 | Diverged read API line. |
| #31 | `feature/artifact-read-api-v2` | #29 branch | +9 / -38 against #29 | Separate diverged read API v2 line. |

Direct #30-to-#31 compare is also divergent: #31 is 70 commits ahead and 16 behind #30's merge base, with overlapping changes in artifact read/search, memory index, security, self-heal, docs, and CI. This is not a simple linear v1→v2 replacement. Review the actual read/search contracts and tests before selecting one or cherry-picking behavior.

### Independent / auxiliary PRs

- #39 task-derived memory retrieval evaluation and #40 relaxed lexical fallback are independent branches from `main`; neither is part of the archive/import stack by ancestry. They should be evaluated against the eventual canonical memory API, not blindly stacked now.
- #25 stacked-PR CI helper and #26 independent local validation runner are separate `main` branches. The recorded head-specific workflow runs are failed (#25 run `47321405164`; #26 run `47647507905`). These historical results are not current-head verification if the branch heads have changed.
- #41 Interview Edition is an independent release branch from `main`, with two recorded successful workflow runs (`48333295597`, `48333295356`). Keep it isolated from the general product integration line; it can be reviewed as a separate deliverable.

### Recommended integration order (proposal only)

1. Establish and accept one Runtime/reliability baseline after resolving the #54/#106 Steer, Resume, and generation-contract gaps while retaining #106's stronger EventLog/Trace semantics.
2. Review #10/#12/#13/#14 as one memory archive/import chain; review #11 retention as a sibling change and integrate only after checking data-retention semantics against the import contract.
3. Compare #23 and #27 CLI behavior; prefer the clean #27 continuation unless source review finds a unique required behavior in #23.
4. Review #29 artifact storage as a coherent unit; decide whether #28's one-commit capture increment is already included or needs a small cherry-pick (verify tree content before acting).
5. Select either #30 or #31 read/search implementation after contract-level comparison; do not combine both branches wholesale.
6. Evaluate #39/#40 against the accepted memory retrieval interface; keep #41 Interview Edition separate; revisit #25/#26 only if their validation capabilities remain needed and can be repaired.

This order is not an authorization to merge, close, or rewrite branches. It is a review/integration proposal grounded in the current ancestry graph.


## Artifact capture/read implementation comparison

Additional source review shows the artifact branches represent a design evolution, not simple additive PRs.

### #28 capture prototype vs #29 workspace artifact store

- #28 adds `artifact_store.go` with a `CaptureArtifact(...)` API that opens a path relative to `os.Root`, auto-generates a Ref ID, validates Job/Step/Event ownership, stores Blob+Ref transactionally, and includes explicit Blob/Ref deletion behavior.
- #29 does not inherit #28's one commit (compare is divergent by one commit). It instead introduces `artifact.go` with an `ArtifactCapture` input contract, caller-supplied Ref ID, bounded Reader, optional explicit capture time, workspace-root identity validation, and shared capture path for already-open readers and workspace-relative file capture.
- #29's schema adds media type and uses a workspace-composite Ref primary key. It validates event ownership through the canonical `eventlog.JobIDFromSessionID` helper and retains opaque provenance for pruned events.
- The two implementations overlap in purpose but differ in API, schema, and lifecycle contract. #29 appears to be the more developed design, but #28's exact deletion and referential-integrity semantics must be checked against #29's artifact deletion/purge paths before discarding it.

**Assessment:** Treat #28 as a prototype/design predecessor candidate, not a commit to cherry-pick automatically. Verify that #29 preserves required delete/GC and FK behavior, and that its capture API is used consistently by callers.

### #30 vs #31 read/search

- The inspected `artifact_read.go` implementations are byte-for-byte identical at the source level: both require a workspace/ref, a positive maxBytes bound, a read-only transaction, size consistency, and SHA-256 verification before returning bytes.
- `artifact_search.go` differs: #30 lowercases the query with Go's Unicode-aware `strings.ToLower`, while SQLite's built-in `lower()` only folds ASCII by default. #31 uses an `asciiLower` helper and documents the actual matching contract, avoiding a mismatch between query normalization and SQLite's stored-field normalization.
- #31's search implementation is therefore the more internally consistent contract for the current SQLite query, though its tests and surrounding branch changes still need review.

**Assessment:** Prefer the #31 search normalization behavior if it survives test review; the ReadArtifact implementation itself does not justify selecting one branch over the other. Continue comparing the complete branch diffs before choosing a read/search PR.

## Latest documentation CI status

After updating the audit and roadmap, PR #112 head advanced to `26e2d5bdb1cf5faf4650f80117631e5c7154c67c`. Its new workflow run `49419041126` is in progress; at the latest poll, Go checks, Chromium E2E, and several cross-builds were still running, one Windows ARM64 job was cancelled, and Darwin ARM64 had succeeded. The earlier 8/8 success applies to the previous head `4a67344...`, not this latest head. Refresh the current run before treating the updated documentation PR as CI-verified.


## Complete review of the 21 #54-only ancestry commits

The reverse compare (#106 head → #54 head) confirms exactly 21 commits reachable from #54 but not #106. They are not 21 unrelated feature increments; they cluster into several important safety contracts:

1. **Workspace-safe Resume/recovery**
   - `e4405ce` verify workspace before job recovery
   - `ef3c3a2` protect foreign jobs from Resume recovery

2. **Steer reset and in-flight execution safety**
   - `fc156a7` preserve steered resets during active scheduling
   - `ec3199b` reject unsafe reset of running DAG steps
   - `3a5415b` test Steer reset during active child step
   - `451f33f` test atomic reset and step claiming
   - `23682df` persist Steer resets before changing memory
   - `1d0d3fb` require durable persistence for DAG Steer
   - `be27059` atomically persist DAG step resets
   - `9a5baa1` verify Steer reset survives persistence
   - `14ac58f` verify failed Steer persistence rolls back atomically

3. **Generation-scoped event/replay correctness**
   - `40c912b` isolate event history across Steer resets
   - `5d264d4` preserve event generations across replans
   - `955156f` verify persisted plan generation is applied
   - `4fa7fac` reconcile tool attempts in current step generation

4. **Terminal Job lifecycle**
   - `dfe23c8` preserve terminal Job state
   - `158c74c` respect terminal state during Resume

5. **Formatting-only commits**
   - `5b41286`, `9d65409`, `4153b43`, `242529a` are formatting/style follow-ups, not independent behavioral requirements.

**Assessment:** This ancestry list confirms the earlier source-level gaps are not speculative. #54 explicitly introduced tests and fixes for running-step reset rejection, durable reset rollback, generation-aware replay, and terminal Resume behavior. #106 has since introduced a different DAG transition-registry/replan barrier and broader worker/lease/recovery machinery, so the correct action is not to replay all 21 commits. Instead, preserve #106's newer concurrency architecture while checking each behavioral contract against these #54 regressions.

**P0 blocker list refined:**
- Verify foreign-workspace recovery protection is equivalent in #106's current Resume/recovery path.
- Restore/justify affected-running-step reset rejection under #106's transition registry.
- Verify durable reset failure leaves memory and DB unchanged.
- Verify event history and tool-attempt reconciliation are generation-scoped after Steer/replan.
- Verify persisted generation survives changed/reintroduced step IDs.
- Decide whether terminal Resume should return a stored result or reject; preserve the chosen API contract explicitly.

No code was changed, no PR was merged, and no PR was closed.


## Correction: #106 already has generation-fenced Steer regression coverage

A deeper read of the #106 head tests changes the earlier preliminary assessment. The prior note that #106 lacked equivalent protection/tests was incomplete.

### Confirmed #106 protections and tests

- `dag.DAG.StartStep` captures the execution generation; `TransitionAtGeneration` fences writes by that generation under the DAG mutex.
- `ResetPersistently` holds the same DAG mutex while committing the durable reset, and `FinishIfDone` shares that transition barrier.
- `TestGenerationTransitionRejectsStaleExecutionAfterReset` proves an old generation cannot persist a late result.
- `TestLateSuccessfulExecutionCannotOverwriteSteeredGeneration` proves a late success blocks the new generation for side-effect reconciliation instead of silently allowing replay.
- `TestLateUnknownExecutionBlocksSteeredGeneration` proves unknown external outcomes block the new generation.
- `TestSteerResetAndCompletionAreMutuallyExclusive` covers the Steer/finish race.
- `TestFailedPersistentResetLeavesMemoryUnchanged` covers in-memory rollback on persistence failure.
- SQLite `TestResetStepsIsAtomicWhenAnyStepIsMissing` proves a multi-row reset rolls back if one requested Step is missing; `TestStepGenerationCASRejectsStaleExecutionAfterReset` and `TestStepGenerationCASDoesNotResurrectDeletedStep` cover stale writer fencing.
- Workspace recovery is covered by `TestResumeRejectsForeignWorkspaceBeforeRecovery`, `TestUnscopedResumeRejectsWorkspaceJobBeforeRecovery`, `TestResumeDoesNotRecoverWhenWorkspaceLookupFails`, and `TestResumeAuthorizesWorkspaceBeforeCallingRecovery`.

**Revised assessment:** #106 does not simply omit #54's running-step safety. It implements a different, generation-fenced policy: allow Steer to advance the generation while old work is in flight, reject the old result, and block automatic replay if success or an explicitly unknown outcome indicates possible side effects. This may be safer and more usable than refusing all Steer requests during execution, provided every ambiguous completion path is classified correctly.

### Remaining narrow questions

1. `runOne.fail` only upgrades a stale generation to recovery-blocked when the returned error is tagged `ErrRecoveryBlocked`. A generic AgentRunner error arriving after Steer is ignored as stale and leaves the new generation Pending. Verify that every error which can follow an externally visible partial side effect is reliably tagged/recoverable through EventLog; otherwise a generic late error could permit duplicate execution.
2. `ResetSteps(job, ids)` does not accept expected generations or Step definitions, unlike #54's stronger expected-state update. Its safety currently relies on the in-memory DAG mutex, App replan registry, Job execution lock discipline, and generation-guarded result writes. Decide whether that serialization contract is sufficiently explicit for all store callers or whether expected-state arguments should be restored.
3. #106 deliberately rejects Resume for terminal Jobs; #54's older behavior returned the durable completed result for a done Job. This is an API contract change, not necessarily a reliability defect. Confirm CLI/UI callers have a separate way to retrieve completed results and document the intended contract.

These are now the focused P0 questions. The broad earlier claim that #106 lacked atomic-reset and stale-success tests is superseded by this evidence.


## Confirmed residual defect: late generic Agent error can reopen side-effecting work

Source tracing found a concrete gap in the otherwise strong #106 generation-fenced Steer policy.

1. `kernel/session/loop.go` can return a raw provider/model-call error after one or more tool calls have already completed and been durably logged. The tool calls themselves are correctly logged with durable attempt-start/result events, but a later `a.Call(ctx, req)` error at the next model turn is returned without `ErrToolOutcomeUnknown`.
2. `dag.Executor.runOne` then enters its `fail` closure. If Steer has advanced the Step generation while the Agent was in flight, the generation-guarded transition is rejected.
3. The stale-failure branch only blocks the current generation when `errMsg` is tagged `ErrRecoveryBlocked`. A raw provider error is not tagged, so the new generation remains Pending.
4. `Executor.Run` waits for the old batch and then schedules Pending work again. The new generation has a different session ID, so its replay does not automatically reuse the old generation's completed tool results. The already-completed external tool side effect may therefore be repeated.

This is a real safety gap in the current code path, not merely missing test coverage. Existing tests cover late success and explicitly unknown tool outcomes, but not a late generic Agent error after a completed side effect.

### Required fix direction

- Before allowing a stale failed generation to leave the new generation Pending, inspect the prior generation's durable EventLog.
- If the old generation contains any completed tool execution, an unresolved attempt, malformed/unreadable history, or otherwise ambiguous side-effect evidence, mark the current generation `recovery-blocked` and require the existing operator reconciliation path.
- Only permit automatic retry when durable history proves no side-effecting tool was executed (or when all attempts were explicitly reconciled as not executed).
- Add a regression test where an Agent completes and logs a side-effecting tool, then the subsequent model call returns a generic provider error after Steer has advanced the generation. Assert the new generation is blocked and the Agent is not invoked again.
- Add negative coverage proving a stale failure before any tool attempt can still be safely retried, if that is the chosen policy.

**Integration status:** #106 remains the preferred architectural candidate, but this issue is a P0 reliability blocker. Do not accept its Steer/retry contract until fixed and tested.


## Follow-up implementation: PR #113

A focused patch has been opened against the #106 candidate branch:

- PR: [#113 — fix: block stale Agent failures after Steer](https://github.com/thkx/loom/pull/113)
- Branch: `fix/stale-steer-failure-fencing`
- Base: `feat/eventlog-trace-correlation` at `74d05b71...`
- Head: `edafa640e05d6be20e03c6f81a9f6d54cc04e195`
- Scope: 2 files, DAG stale-failure fencing plus regression coverage.
- Behavior: any late error from a prior generation after Steer now marks the current generation recovery-blocked, not only errors already tagged `ErrRecoveryBlocked`. This is deliberately conservative: the runtime cannot infer from an arbitrary AgentRunner error that no earlier external side effect occurred.
- Regression: simulate one completed side effect followed by a generic provider error; assert the new generation is blocked and the executor does not invoke it again.
- PR is Draft, open, unmerged. GitHub reports mergeable true.
- CI run `49419703117` is in progress at the time of this audit update.

The fix intentionally favors safety over automatic retry. The existing `ResolveStaleExecution` operator workflow can inspect the prior generation's EventLog and require an explicit `completed` or `safe_to_retry` decision.


## 2026-12-15 follow-up: #113 CI and terminal result retrieval

### PR #113 validation refresh

- [x] Refresh CI for exact head `edafa640e05d6be20e03c6f81a9f6d54cc04e195`.
- [x] Workflow run `49419790440` completed with conclusion `success`.
- [x] All 8/8 jobs passed: Chromium browser E2E, Go checks (format, vet, race tests, command build), and six platform cross-builds (Linux/macOS/Windows × amd64/arm64).
- [x] Confirm PR #113 remains Draft/open/mergeable and unmerged.
- [ ] Complete the wider P0 semantic review and decide the candidate integration stack; CI success alone is not merge authorization.

### Terminal Job result contract

The earlier question about whether completed results can be retrieved without Resume is now answered for the Web UI:

- `sqlite.Store.ExecutionJob` reads the persisted `jobs.result` field and bounds the report to 64 KiB.
- `App.ExecutionView` exposes the persisted Job view.
- The authenticated read-only `GET /ui/execution?job=<id>` route renders `Parent.Report` in a **Final result** section, including for terminal Jobs. It does not invoke Resume or re-execute work.
- Therefore, rejecting Resume for terminal Jobs is compatible with a separate result-retrieval path in the current control UI.
- The CLI still has no clearly established dedicated `result` subcommand in this audit. Treat CLI result retrieval as a usability gap, not a reason to weaken terminal Resume semantics.
- Existing execution-page and execution-view tests should remain part of the acceptance baseline; a focused terminal-job report test is still worth confirming before declaring this contract fully closed.

### P0 status adjustment

- [x] Late generic Agent errors after Steer are now conservatively fenced by #113 and its regression test; exact-head CI is green.
- [x] Completed Job report retrieval exists through the read-only execution UI.
- [ ] Verify the complete stale reconciliation test matrix and all failure/partial-write cases.
- [ ] Decide whether `ResetSteps` needs expected-generation preconditions beyond the current Job lock, DAG mutex, and generation-CAS discipline.
- [ ] Finish the remaining Worker lease/recovery and cross-process lifecycle review.


## 2026-12-15 follow-up: Worker lease and Step reset contract

### Worker lease lifecycle review

Reviewed `plugins/orchestrate/worker/worker.go`, `plugins/orchestrate/worker/worker_test.go`, and `kernel/coord/lock.go`.

Confirmed:
- Worker acquires a per-Job lease before the durable queue claim and holds it through runner completion.
- Recovery candidates are treated as hints: after acquiring the lease, Worker re-reads Job status and Workspace identity/path before calling Resume.
- Queue claim loss/error releases the lease; execution cleanup releases it after runner completion.
- Lease release failure is fail-stop: intake stops, Worker returns the release error, and it does not continue claiming more Jobs.
- Error callbacks are not allowed to hold the lease or block the Worker's fail-stop path.
- FileLock is derived from the canonical SQLite database path, uses OS file locks, and is released by the kernel on process exit. Its documented guarantee is local processes sharing the same local DB; network filesystems and hard-link aliases are explicitly outside scope.
- Existing tests cover real subprocess crash/recovery after claim and during a running model call, workspace mismatch rejection, locked-candidate scan fairness, failed recovery no-hot-retry, release failure fail-stop, and blocked OnError callbacks.

### Shutdown semantics

Worker intentionally uses `context.WithoutCancel(ctx)` for already-dispatched work: cancellation stops intake, then waits for active Jobs to finish. This is graceful-drain behavior, not immediate cancellation. `JobTimeout` is the only per-Job upper bound when configured; if it is zero and a runner never returns, shutdown can wait indefinitely. This is a documented operational tradeoff to preserve active work, not currently classified as a correctness bug. Operations guidance should make the timeout choice explicit.

### ResetSteps / generation review

- SQLite `ResetSteps` runs all requested Step updates in one transaction, increments generation, resets status/output/error, and checks every row exists before commit. A missing row or SQL error rolls the whole transaction back.
- Execution writes use `SaveStepAtGeneration` update-only CAS; stale generations cannot overwrite or resurrect a Step.
- Runtime Steer targets the in-memory running DAG under `App.dagMu`; it serializes against in-process replanning and calls `DAG.ResetPersistently`, which holds the DAG mutex across the durable transaction and only then updates memory.
- The Store reset method itself does not accept expected prior generations. That is currently protected by the single in-process DAG registry / replan critical section for supported runtime Steer paths, while execution result writes are independently generation-fenced.
- Remaining limitation to track before multi-process shared-Job Steer: the current running-DAG registry is process-local. A different process cannot safely steer an active DAG by merely calling this API; it has no shared DAG object and must not mutate Step rows directly. Cross-process Steer requires a future explicit coordination/command protocol, not just adding a generation predicate.
- The ResetPersistently interface assumes a conforming resetter returns a generation for every requested ID. SQLite satisfies this; a custom implementation violating the contract could commit durable changes before the DAG detects an incomplete result map. Keep this contract explicit for future Store implementations.

### Updated P0 judgment

- [x] Worker lease acquisition / release / fail-stop paths reviewed against code and tests.
- [x] SQLite reset transaction and generation-CAS behavior reviewed.
- [x] Confirmed graceful shutdown drains active jobs and can wait indefinitely when JobTimeout is disabled.
- [ ] Before P0 closure, complete the remaining cross-process lifecycle boundary review and add/confirm a focused terminal-result rendering test.
- [ ] Multi-process Steer remains out of scope for current local Worker reliability baseline; do not imply distributed Steer support.


## 2026-12-15 closeout evidence: terminal UI and lifecycle semantics

### PR #114 exact-head validation

- Added focused tests in `plugins/frontend/ctl/execution_terminal_view_test.go`:
  - Failed Job diagnostic details are not rendered into the execution page.
  - Oversized durable reports are bounded and display the truncation marker; content after the bound is not rendered.
  - Blocked child status/identity remains visible while its private report summary is not rendered.
- PR #114 head `f8156d87127a12e1151c099a4e87520921a64bbc`; CI run `49423106686` completed successfully, all 8/8 jobs passed.
- PR #114 remains Draft/open/mergeable/unmerged.

### Lifecycle contract confirmation

Reviewed `plugins/store/sqlite/store.go` and `plugins/store/sqlite/job_lifecycle_test.go`.

- `JobEnd` accepts only `done`, `failed`, or `cancelled`, and updates only Jobs currently `running` or `failed`.
- The update and consistency checks share a transaction. Completing as `done` requires no running Steps, no planned/running delegation tasks, and no non-terminal delegated child Jobs.
- Failed/cancelled completion resets interrupted running Steps to pending in the same transaction.
- Existing tests prove unsupported statuses do not mutate state, queued/claimed Jobs cannot be finalized, terminal snapshots cannot be overwritten, failed Jobs can be finalized after Resume, and partial Step reset failures roll back the Job transition.
- Therefore “terminal immutability” must be stated precisely: `done` and `cancelled` are not ordinarily reopened; `failed` is an intentionally resumable state. The API must not be described as making every terminal status immutable.
- Worker uses the per-Job lease and `RecoverJob` lifecycle path; the older unscoped `Recover()` is deprecated/unsafe and not the normal Worker recovery route.

## 2026-12-15 closeout evidence: stacked integration topology

The reviewed trace/runtime line is a dependency stack:

`#100` → `#101` → `#103` → `#104` → `#106`.

- #100: base `docs/agent-observability-foundation-v1`, head `fix/trace-file-permissions`; no workflow run was returned for the exact head.
- #101: base #100's head; exact-head CI run `48804087423` passed.
- #103: base #101's head; exact-head CI run `48909591626` passed.
- #104: base #103's head; exact-head CI run `49066211500` passed.
- #106: base #104's head; exact-head CI run `49273364772` passed.
- #102 is a sibling of #103 on #101's base; exact-head CI run `48805829720` passed.
- #105 is a sibling of #106 on #104's base; exact-head CI run `48919034898` passed. Its export-boundary telemetry privacy scope must be compared with #108's privacy-boundary work before selecting both.
- #112 documentation PR exact head `1cfc24fac45859af543183e4804e0aa14acc4d2c`; CI run `49421004524` passed 8/8.
- #113 stale-Steer generic-error fence exact head `edafa640e05d6be20e03c6f81a9f6d54cc04e195`; CI run `49419790440` passed 8/8.
- #114 terminal UI tests exact head `f8156d87127a12e1151c099a4e87520921a64bbc`; CI run `49423106686` passed 8/8.

The chain root is not yet established: #100 targets `docs/agent-observability-foundation-v1`. The branch owning that root and the remaining privacy/trace patches must be checked before publishing a final integration sequence. All listed PRs remain open/unmerged.

**Updated P0 judgment:** runtime-reliability mechanics and focused UI/lifecycle checks are now reviewed with green exact-head CI. P0 remains open only for the bounded integration-baseline work: identify the intended root, reconcile #105/#108 privacy scope, account for #107–#111, and publish the exact dependency-preserving integration sequence. No code PR was merged or closed.


## 2026-12-15 correction: upstream root is #54, but #54/#106 heads diverge

The trace/runtime branch chain was followed upstream beyond #100:

`main` → #54 → #56 → #59 → #60 → #63 → #65 → #70 → #71 → #72 → #73 → #74 → #75 → #76 → #77 → #78 → #79 → #80 → #81 → #82 → #83 → #84 → #87 → #89 → #90 → #91 → #92 → #93 → #94 → #95 → #96 → #97 → #98 → #99 → #100 → #101 → #103 → #104 → #106.

This list records the direct base/head ownership chain found by resolving each PR's base branch to the PR that owns that branch; skipped PR numbers are not implied to be dependencies.

### Current-head comparison

- #54 base: `main`; head: `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`.
- #54 is 177 commits ahead of `main`, 0 behind.
- #106 head: `74d05b71c234452317ae533423a0d18894caba72`.
- Comparing current #54 branch → #106: **diverged**, #106 ahead by 900 and behind by 21; merge base `0d3a7dc74cae36f22169865cf7f809123284f276`.
- This matches the previously recorded 21 #54-only ancestry commits. The branch chain originated from an earlier #54 base; #54 subsequently advanced, so the current heads are not fast-forward compatible.

### Semantic reconciliation status

The 21 #54-only commits were reviewed by behavior group:
- workspace-safe Resume/recovery;
- Steer/reset serialization, durable atomicity, and generation-aware event replay;
- terminal Job lifecycle;
- formatting-only changes.

#106 has a newer generation-fenced DAG transition architecture and tests covering the principal reset/replay/workspace contracts. The remaining concrete generic-error-after-side-effect gap was addressed in #113; its exact-head CI passed 8/8. PR #114 adds terminal UI privacy/bounds tests and its exact-head CI passed 8/8.

This does **not** make #106 a commit-level descendant or a proven behavioral superset of current #54. The correct integration approach is to reconcile the 21 contracts against the newer implementation, then validate the combined result. Do not blindly cherry-pick all 21 historical commits, and do not merge the current #106 head directly into #54/main without a controlled integration strategy.

**Updated P0 exit gate:** root identified (#54 on main); reliability contracts reviewed; #113/#114 exact-head CI green. Still required: document and validate the #54↔#106 reconciliation method, decide #105/#108 privacy overlap, and account for #107–#111 and #112–#114 in the final stack. No merge or close action performed.


## 2026-12-15 privacy patch comparison: #105 vs #108

Compared:
- #105 head `460c14a3179d4369a73c7773a119ebf23a9b0662`, base `feat/persist-job-trace-identity`.
- #108 head `6e8fc9fe37acf67b9a2f53302a5ed7ec4cc210df`, base `feat/eventlog-trace-correlation`.

Both modify `kernel/trace/trace.go` and `kernel/trace/trace_test.go`. Their common privacy functions are equivalent:
- `safeAttribute`: reject payload/sensitive keys and non-scalars, redact string values, cap strings at 256 bytes.
- `safeErrorClass`: persist stable error categories, not arbitrary error messages.
- `sanitizeAttributes`: sanitize the final map again at End to cover direct exported-map mutation.
- #108 includes the same privacy regression test set as #105.

#108 additionally includes:
- `SpanID(ctx)` accessor;
- panic isolation around exporter invocation (`exportSafely`);
- fallback ID generation with monotonic uniqueness if the system RNG fails;
- regression tests for exporter panic, SpanID, and fallback IDs.

The #105 branch also changes one privacy statement in `docs/AGENT_OBSERVABILITY.md`. That documentation contract was not present in #108's base. It has now been ported to #108's branch in commit `3e433c384abae95106f248d1815c580f40d7f1ee`, explicitly documenting attribute filtering, redaction, 256-byte bounds, and safe error classes.

**Assessment:** #108 is the preferred implementation candidate; #105's core code/tests are behaviorally redundant once #108 is selected. Preserve the #105 documentation change in #108. The new #108 head requires its own exact-head CI run. Leave #105 open until its useful change accounting is complete; no PR has been merged or closed.


## 2026-12-15 candidate-line patch accounting and exact-head CI

The following PR heads were refreshed:

| PR | Base relationship | Changed behavior | Exact-head CI |
|---|---|---|---|
| #107 | child of #106 | SQLite legacy session-event migration retry tests | `49280527118` success |
| #108 | child of #106 | Trace privacy filtering, safe error classes, exporter panic isolation, SpanID/fallback IDs; #105 docs ported | `49424202277` success 8/8 |
| #109 | child of #106 | Duplicate tool replay-attempt guard | `49320000824` success |
| #110 | child of #106 | Concurrent JobEnd regression tests | `49303617533` success |
| #111 | child of #109 | Tool Call ID integrity checks | `49326092786` success |
| #113 | child of #106 | Fence stale generic Agent errors after Steer | `49419790440` success 8/8 |
| #114 | child of #106 | Terminal execution UI privacy/bounds tests | `49423106686` success 8/8 |

#111 must remain stacked on #109; it adds two commits to the duplicate-attempt guard branch and modifies only `kernel/eventlog/replay.go` and its tests.

### Sibling #102 not present in #106

PR #102 (`fix/tool-error-diagnostic-output`) is a sibling on the #101 base, not an ancestor of #106. It changes `kernel/session/loop.go` and `kernel/session/tool_attempt_test.go`.

Its behavior is specific and useful: if a tool returns partial output and an error, preserve the output as diagnostics in the model-facing response and durable event, while recording `executed=true` and `completed=false`. The tool outcome therefore remains unknown and is not eligible for automatic retry.

Inspection of #106's current `execToolWithValidator` confirms it retains unknown-outcome fencing but drops the returned partial output in the tool-error branch. #102's exact-head CI run `48805829720` passed.

**Disposition:** retain #102 as a P1 observability/debuggability follow-up. It is not required to close the P0 duplicate-side-effect safety issue, and should be ported against #106's current session implementation if prioritized; do not merge the stale sibling branch wholesale.

### Root/ancestor CI nuance

- #54 exact head `158c74cd2254358f90f14c7b26f0dd72aef8ec6b` passed CI run `48581704712` (7/7 jobs).
- #100 exact head has no workflow run/check-run recorded.
- #101's PR base SHA is exactly #100's head `c88f5692d1d53df4350ae6ef213d45e77b41fe18`; #101 exact-head CI run `48804087423` passed 8/8, so the combined #100+#101 tree was tested in that PR workflow even though #100 itself has no standalone CI run.
- #103 exact-head CI run `48909591626` passed.
- #104 exact-head CI run `49066211500` passed.
- #106 exact-head CI run `49273364772` passed.

Do not misreport #100 as independently CI-verified; the evidence is a passing combined-tree run on #101.


## 2026-12-15 artifact lifecycle and read/search branch follow-up

Refreshed exact PR heads:
- #28 capture prototype: 0846b905de0398a5f440dc24e867bdb63361bb1e
- #29 workspace artifact/archive implementation: 2da24671b818fb6233dd7136aa3a950c5065b9fe
- #30 read/search candidate: 6502d54ee77dfeb384a288e8546793d73c989717
- #31 read/search candidate: 1c25ad8fcb22d0a560cded742a0949f8ccf1ae4f

### #29 deletion, GC, and purge behavior

Verified directly in #29's source and tests:

- DeleteArtifactRef removes one workspace-scoped Ref and deletes its Blob only when no same-workspace Ref still references that digest; both writes are transactional.
- DeleteWorkspaceArtifacts explicitly deletes all Refs and Blobs for one workspace without deleting Jobs, Steps, or Session history.
- TestDeleteArtifactRefCollectsOnlyLastWorkspaceReference, TestDeleteWorkspaceArtifactsErasesOnlySelectedWorkspace, and TestArtifactCaptureAndGCConcurrentConnectionsPreserveBlobClosure cover last-reference GC, workspace isolation, and concurrent capture/GC closure.
- ApplyWorkspacePurge takes a fresh writer-locked Job ownership snapshot, counts targets, deletes artifact Refs and Blobs before Jobs, and commits the entire purge atomically. Tests cover workspace isolation, idempotency, artifact-only workspaces, and rollback when a delete fails.
- Raw Session Event pruning preserves event_id as opaque provenance; TestArtifactArchivePreservesOpaqueEventProvenanceAfterRawEventPruning covers export after pruning.

### #28 vs #29 referential-integrity contract

- #28's prototype schema uses restrictive foreign keys from artifact Refs to Jobs and Steps, and TestArtifactRefsRestrictJobAndStepDeletion proves direct Job/Step deletion is rejected while a Ref exists.
- #29 keeps the Blob foreign key but does not define Job/Step foreign keys. It validates Job/Step ownership at capture time and its supported workspace purge deletes Refs before Jobs.
- #29's archive exporter expects referenced Jobs/Steps to still exist when those provenance fields are present; it rejects a Ref with missing Job/Step provenance rather than silently dropping it.
- No individual Job deletion API was found in the inspected #29 store surface; workspace purge is the supported destructive lifecycle and cleans artifact rows first. Therefore this is not currently a demonstrated user-path failure, but it is a weaker DB-level invariant than #28 and should remain an explicit integration decision. Do not add foreign keys or triggers without first reconciling future Job/Step pruning and archive semantics.

### #31 is not a strict continuation of #29

A direct tree comparison shows the core artifact capture/export/import/store files are byte-identical between #29 and #31, but their SQLite module file sets differ:

- #29-only: immediate_tx.go, immediate_tx_test.go, workspace_purge_apply.go, workspace_purge_apply_test.go, workspace_purge_preview.go, workspace_purge_preview_test.go.
- #31-only: artifact_read.go, artifact_read_test.go, artifact_search.go, artifact_search_test.go.

The #31 head is graph-diverged from #29 (9 commits ahead and 38 behind in the direct compare), and its tree omits #29's workspace purge and immediate-transaction implementation. The common artifact.go, archive export/import, and store.go blobs are identical, but this does not make the branches interchangeable.

**Disposition:** preserve #29's capture/archive/purge implementation as the candidate foundation. The four #31 Read/Search files have now been ported to exact #29 head in [PR #123](https://github.com/thkx/loom/pull/123), then extended it with lifecycle guards and purge-order regression coverage. Current candidate head `7e78000b48281e024f99e83a89a9a0cfd2a64bd1` is nine commits ahead / zero behind #29 and changes eight file paths; exact-head CI run `49477470505` passed all 8 jobs. PR #123 remains Draft/unmerged. PR #31 is superseded as an integration source; do not merge it wholesale. #30's read implementation is byte-identical to #31's; #31's ASCII-compatible search normalization is retained for SQLite's built-in lower() contract.


### Additional integration boundary: artifact Step provenance vs DAG generations

The current #29 artifact Ref contract stores optional JobID, StepID, and EventID, but no Step generation. The #106 candidate's SQLite DAG contract now has generation-aware Step identity:

- ResetSteps / ResetStepsWithDefinitions increment a Step's generation in place.
- SavePlan can change a Step definition and increment its generation, or remove the Step row while preserving a generation high-water mark in dag_step_generations.
- The Artifact V4 exporter joins a Ref's StepID to the current steps row and rejects a missing referenced Step. It does not record or validate a generation.

This creates a design question before combining the branches: is artifact StepID provenance intended to mean the stable logical Step slot, or the exact execution generation that produced the artifact? If exact execution provenance is required, StepID alone is insufficient after Steer/replan. If it is only logical provenance, that weaker meaning must be explicit and the optional EventID remains the finer-grained event pointer when available.

**Contract decision for the current Artifact V4 slice:** StepID denotes the stable logical DAG step slot, not a particular execution generation. This matches the current persisted key (JobID, StepID), avoids pretending that the mutable Step row is an immutable execution record, and keeps the existing V4 archive contract unchanged. EventID, when present, remains an opaque finer-grained event pointer; it may survive raw-event pruning and is not proof that a trace/span or generation snapshot remains available.

Consequences and limits:
- A Ref with StepID is associated with the logical step slot across Steer/Replan generations. Consumers must not interpret StepID as "the generation that produced these bytes", use it as an execution-attempt identifier, or use it to authorize replay.
- Exact generation attribution is not supported by this slice. If a real capture caller needs it, add an explicit generation field end-to-end (capture API, SQLite schema, read/search projection, archive validation/export/import) and version the archive contract deliberately; do not overload StepID or infer generation from the current Step row.
- V4 export still requires the referenced logical Step row to exist. A future individual Step deletion/pruning path must delete or otherwise preserve/resolve dependent artifact provenance before removing that row. Workspace purge already removes artifact Refs before Jobs.
- No production CaptureArtifact caller exists in the inspected #29 tree, so this decision documents the current API's honest semantics rather than claiming generation-level provenance.

This resolves the current integration gate without a speculative schema/archive change. It does not make historical generation attribution available.


### PR #123 exact-candidate review

- The initial Read/Search candidate was a strict child of #29's exact head and added only `artifact_read.go`, `artifact_read_test.go`, `artifact_search.go`, and `artifact_search_test.go`. PR #123 was then extended with Job/Step delete guards and purge-order changes; its current eight-file exact-head CI run is tracked in the ledger.
- Read checks the stored size and SQLite BLOB byte length before loading payload bytes, enforces the caller's positive limit, and verifies SHA-256 after loading.
- Search is workspace-scoped and metadata-only; it returns bounded hits and never reads Blob payloads. Its limit bounds results, not total rows scanned.
- Initial Read/Search-only exact-head CI run `49476359472` passed 8/8, including race tests, native macOS tests, and six cross-builds.
- The candidate now adds SQLite BEFORE DELETE guards for Job/Step provenance owners and reorders workspace purge to remove refs/blobs first. The eight-file lifecycle candidate initially hit a gofmt-only failure in run `49477220009`; the extra blank line was corrected. Current nine-commit head `7e78000b48281e024f99e83a89a9a0cfd2a64bd1` passed exact-head CI run `49477470505` (8/8).
- A follow-up integration check against #106 must prove SavePlan fails closed when a replan would delete a Step still referenced by an Artifact Ref.
- This does not authorize integration/merge.


## 2026-12-15 artifact foundation vs runtime baseline convergence

A direct ancestry/tree comparison was run before attempting to integrate the Artifact V1 candidate into the runtime candidate:

- Common ancestor: `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`.
- Runtime PR #106 head `74d05b71c234452317ae533423a0d18894caba72`: 1,056 commits ahead of the common ancestor.
- Artifact PR #29 head `2da24671b818fb6233dd7136aa3a950c5065b9fe`: 450 commits ahead of the common ancestor. The current PR #123 candidate is 459 commits ahead because it adds the nine candidate commits.
- The two source trees are not a simple stack. A path-level comparison of each side against the common ancestor finds 14 overlapping changed paths:
  `.github/workflows/ci.yml`, `README.md`, `cmd/loom/main.go`, `cmd/loom/main_test.go`, `plugins/orchestrate/dag/dag.go`, `plugins/orchestrate/dag/dag_test.go`, `plugins/orchestrate/loop/app.go`, `plugins/orchestrate/loop/app_resume_store_test.go`, `plugins/store/sqlite/memory_index.go`, `plugins/store/sqlite/memory_index_test.go`, `plugins/store/sqlite/session_events.go`, `plugins/store/sqlite/session_events_test.go`, `plugins/store/sqlite/step_resume_test.go`, and `plugins/store/sqlite/store.go`.

**Integration decision:** do not merge or cherry-pick PR #29/#123 wholesale onto #106 or the cumulative runtime candidate. The artifact branch contains a large memory-import/archive stack as well as the Artifact Store; the runtime branch independently changed shared SQLite, DAG, app, CLI, and workflow files. Port the required artifact/memory slices by behavior and path, then reconcile the 14 overlapping files explicitly. In particular, merge `store.go`, `memory_index.go`, DAG persistence, app wiring, and CLI changes semantically, not by selecting one branch's file wholesale.

This is a separate P0 integration boundary; PR #123's 8/8 CI verifies its own exact #29-based candidate only and is not evidence that it works on the runtime candidate.


## 2026-12-15 Runtime Memory index semantic convergence

The overlapping plugins/store/sqlite/memory_index.go changes were not mutually exclusive:

- #106 adds a writer reservation before reading session_events, preventing another Store connection from committing an append between source snapshot and projection replacement; this avoids a stale projection and SQLITE_BUSY_SNAPSHOT.
- #29 changes projection rebuild to bounded 256-row batches and rebuilds FTS without firing projection maintenance triggers, avoiding full-history buffering and FTS5 external-content delete errors.

Draft PR #124 combines both on exact #106 head 74d05b71c234452317ae533423a0d18894caba72:
- Acquire the writer reservation before any source read.
- Rebuild projection in 256-row batches.
- Rebuild FTS postings, update the index version, and restore projection triggers in the same SQLite transaction.
- If rebuild fails, rollback restores the previous projection/index and triggers; no trigger-disabled intermediate state is committed.
- Tests retain #106's concurrent append/rebuild coverage and add missing-FTS recovery, injected-failure rollback/trigger recovery, and a 600-event batched rebuild.

Exact candidate head 44828b3ae567484735251836a19d26b00169548b passed CI run 49480323792 8/8 (Go vet/race/build, Chromium browser E2E, six platform cross-builds). PR #124 remains Draft/unmerged.

This is one focused overlap-path convergence, not full branch convergence. Artifact V1 schema/capture/archive/purge still needs to be ported onto the Runtime tree and reconciled with #106's SavePlan Step deletion behavior.


## Refresh addendum — 2026-12-15 (PR #126 ancestry and inventory)

The original snapshot above is retained as historical evidence. A fresh paginated listing now returns **104 open PRs** (100 + 4) and **136 branches** (100 + 36). The earlier 92/120 counts are superseded.

The main candidate lineage has advanced beyond the original #54/#106 divergence review:

`#54` source semantics → **#116** (semantic reconciliation onto #106) → **#118** (bounded tool diagnostics) → **#119** (MCP duplicate-name cleanup) → **#120** (executor process-tree cancellation) → **#122** (real Linux/macOS host-sandbox acceptance) → **#126** (Runtime + Memory + Artifact V1).

Exact anchors:
- #116: `a77629644ed4eca5273c67d6b02a62012ea19471`; ledger records the 21 #54-only source commits as semantically reconciled and 32/32 shared-path review complete; exact CI 8/8.
- #118: `a83b322202c55e9ea53143e819474881f09a8a77`; exact CI `49464698932`, 8/8.
- #119: `92cc393dfc86addc94d8600726071c6ba1106539`; isolated MCP duplicate-name cleanup carried by #120.
- #120: `fffaae3e1fa18fb969cc5529b90f97ad62e4f9a3`; exact CI `49467593328`, 8/8.
- #122: `215a6a81b756ef2eee27f81589f26ef141c21499`; #118→#122 compare is 23 commits ahead / 0 behind; real Seatbelt and bubblewrap acceptance passed 2/2.
- #126: `fcc67b21468270b5ee759d1040fb58d0204b6647`; #122→#126 is 35 commits ahead / 0 behind; standard CI 8/8 plus host-runtime acceptance 2/2.

The #54→#126 compare still reports graph divergence (963 ahead / 21 behind) because #54's unique commits were semantically ported/reconciled rather than preserved as literal ancestry. Do not cherry-pick those 21 commits again. The candidate lineage is accounted for by #116's recorded review and downstream ancestry.

**Updated disposition:** PR #126 is the current cumulative verified candidate, still Draft/unmerged. The broader P0 audit remains IN_PROGRESS because the other historical and independent PRs/branches in the 104/136 inventory are not all reconciled. No PR was merged or closed and `main` was not changed.


## Memory archive/import family reconciliation update (2026-12-15)

The PR #10–#14/#24/#27 family has now been semantically reconciled into the cumulative candidate PR #126 (current code head at time of update: 6ac641fe3af030abc575153f9ced5209320fcb7c). The integration is path-level and behavior-level, not a wholesale merge of the source branches:

- #10: archive execution_mode migration, live-only recovery, and App Resume mode check under the Job lock. A further audit extended live-only enforcement to queue scans, claims, starts, recovery scans, and worker finalizers so queued/claimed historical archive statuses cannot be executed.
- #11: archive-aware raw-event retention was already present and is retained.
- #12: Memory Export V3 execution_mode provenance is integrated; optional event trace_id/span_id are preserved additively.
- #13: streaming V2/V3 preflight validator is already present in the candidate and matches the final #14 validator blob.
- #14: bounded private spool, same-spool preflight/replay, transaction-only history apply, bounded collision checks, redacted projection writes, count verification, cancellation, rollback, identity validation, dependency-format compatibility, and regression tests are integrated.
- #24: atomic no-replace Memory Export publication is integrated.
- #27: explicit-existing-destination `loom memory import` CLI and Ctrl-C cancellation are integrated.
- #23 is an older CLI-only branch based on #14; it is superseded by the more complete #27 CLI (duplicate-import checks and Ctrl-C cancellation) and must not be merged independently.

All source PRs remain open for provenance; no source PR was closed or merged. PR #126 remains Draft and its latest exact-head CI/host-runtime runs must pass before the candidate is marked verified. The Artifact V4 archive is a separate format and is not conflated with Memory Export V2/V3. The Artifact Store API still lacks a complete user-facing capture/read workflow.


Follow-up cross-module audit: shared Memory/Artifact archive Job-ID collision checks now include existing Artifact provenance refs (`artifact_refs.job_id`), with a rollback test. This prevents a newly imported Job from silently inheriting an orphaned Artifact reference. The same shared guard is used by both V2/V3 Memory and V4 Artifact import.


## Exact-head verification update — PR #126 (2026-12-15)

Direct GitHub verification confirms the cumulative candidate at `5b3f8baf178f1dcd66314c425fdda2e7befd5ceb` is 101 commits ahead / 0 behind PR #122 base `215a6a81b756ef2eee27f81589f26ef141c21499`, with 58 changed files.

- Standard CI run `49497211081`: completed successfully, 8/8 jobs.
- Host-runtime run `49497211390`: completed successfully, 2/2 jobs (Linux Bubblewrap and macOS Seatbelt).
- Focused review checked shared import collision detection including orphan Artifact refs, Artifact V4 transaction usage of the shared guard, workspace purge ordering under a fresh writer-reserved ownership snapshot, and SQLite foreign-key connection/migration setup. No new blocker was found in these paths.
- The branch ledger now records PR #126 as `VERIFIED_CANDIDATE`; PR #126 remains Draft/unmerged. No source PR was merged or closed; `main` was not changed.

This does not close the broader inventory audit (104 open PRs / 136 branches), and does not substitute for live external Provider/multi-Agent acceptance or final user acceptance. Artifact V4 still lacks a complete user-facing capture/read workflow.


## Trace / replay safety family reconciliation — PRs #107–#111 (2026-12-15)

PR #126 now carries the following source behavior and regression tests:
- #108 Trace privacy boundary: payload-like and non-scalar attributes are dropped, scalar strings are redacted and bounded, direct attribute-map mutations are sanitized before export, and errors are recorded by stable class only.
- #109/#111 replay integrity: empty/duplicate tool-call IDs and duplicate/reused attempt/result/reconciliation identities fail closed.
- #107 migration retry coverage: repeated legacy session-event Open and explicit repair/retry are tested without migration silently choosing ambiguous records.
- #110 concurrent terminal-write coverage: exactly one concurrent JobEnd call may win.

These were semantically ported into candidate SHA `c649ce1c678d71b443bdae34d81e2d2cca044147`. Exact-head CI `49499622548` passed 8/8 and host-runtime `49499622516` passed 2/2. The branch ledger records the source PRs as accounted for in this verified candidate; their original PRs remain open/unmerged for provenance.

PR #126 remains Draft/unmerged; `main` is unchanged. Live external Provider/multi-Agent acceptance, final user acceptance, and the broader repository inventory audit remain outstanding.
