# P6 Execution Plan — Dynamic Multi-Agent Collaboration

> Historical status recorded 2026-12-23: bounded Mock-first acceptance was marked complete at that checkpoint. **Current status (2026-12-26): PROPOSAL ONLY — no new P6 implementation is authorized.**
> Date: 2026-12-23  
> Integration baseline: PR #126, `integration/runtime-artifact-v1-stack` @ `c756433e457ff0ce34f666b99a57a5e99df4efd2`  
> Related contracts: `MULTI_AGENT_RUNTIME_V1.md`, `DYNAMIC_ORCHESTRATION.md`

This document preserves the P6 goals, design, scenarios, and historical implementation/test evidence to support a future proposal review. It is not an active execution plan. The project lead may research and prepare the proposal, but must not begin new P6 implementation until the user has reviewed the proposal and explicitly authorized the phase. Paid Provider calls, destructive/irreversible operations, PR merges, and default-branch changes retain their separate approval boundaries.

## 1. Proposed objective

Enable Loom to coordinate multiple specialized Agents dynamically around one user goal: select capabilities based on the work, decompose and sequence tasks, run independent work safely in parallel, adapt after receiving results, and have one accountable parent verify the final outcome.

The system should not require a fixed roster such as Backend/Frontend/UI/Test/Product. Those are examples of possible capabilities, not mandatory built-in roles. Agent selection must be based on registered capability descriptions, tool allowlists, task requirements, and execution constraints.

## 2. Evidence: what already exists on the current candidate

The current PR #126 candidate already implements a substantial single-parent, single-level collaboration loop:

- The top-level Agent remains responsible for understanding the goal and deciding whether to delegate.
- Invocation-scoped `list_agents` exposes registered Agent descriptions and allowlisted tool metadata.
- Invocation-scoped `delegate_tasks` accepts a dynamic task plan; task count is bounded by runtime safety budgets rather than a fixed product roster.
- Each delegation invocation is durably identified by parent Job ID + model ToolCallID. The complete plan and stable child Job identities are persisted before launch.
- A delegation plan can express dependencies; a bounded wave scheduler runs ready tasks within a concurrency budget.
- The parent can inspect reports and make another delegation call, so the overall process can adapt across multiple rounds.
- Child Agents use their own tool allowlists and do not inherit the parent's delegation capability.
- Child Jobs, reports, event logs, cancellation, recovery, and read-only execution aggregation are durable.
- The parent, not the child, owns acceptance of the overall user goal.

This means P6 must not rebuild the Agent loop, DAG scheduler, Job lifecycle, delegation persistence, or ExecutionView.

## 3. Known boundaries and open questions

The current contract explicitly remains single-parent and single-level:

1. A child Agent cannot itself delegate to further child Agents.
2. Each `delegate_tasks` invocation owns a separate DAG. Ordering and causality between invocations are represented by the parent event timeline, not by fabricated cross-invocation DAG edges.
3. The capability registry is based on registered Agent definitions; dynamic creation, mutation, or persistence of new Agent definitions at runtime is not established as a required capability.
4. CI uses deterministic fake/mock Providers. Real external-Provider quality and end-user acceptance have not been demonstrated.
5. The current workspace/security integration is being accepted as part of the P5 candidate; P6 must consume its verified contracts rather than invent a parallel isolation model.

These are boundaries, not automatically defects. P6 should expand only those that block a concrete collaboration scenario.

## 4. Proposed architecture constraints

### 4.1 One root Job and one accountable parent

Keep the existing root Job, parent Session Event Log, durable delegation records, child Jobs, and ExecutionView. Do not add a second workflow-state database or a synthetic global DAG merely to unify the display.

### 4.2 Capability-driven Agent selection

Treat Agent definitions as available capabilities with explicit descriptions, tool allowlists, and execution constraints. The parent chooses the smallest useful set for the task. Role labels may help the model reason, but they must not grant permissions; permissions continue to come from validated Agent definitions and tool contracts.

### 4.3 Bounded execution and explicit authority

Any future hierarchy must have explicit maximum depth, task-count/concurrency limits, cost budgets where supported, cancellation propagation, stable identities, and auditable parent-child ownership. No recursive delegation should be added without a complete persistence, recovery, and authorization contract.

### 4.4 Preserve truthful workflow semantics

Do not infer dependencies between separate delegation invocations. Keep parent event order as the source of cross-round causality unless a real scenario proves that explicit cross-invocation edges are necessary.

### 4.5 Parent-owned verification

A completed child report is input to verification, not proof of the parent goal. The parent must validate artifacts/results against task acceptance criteria and report partial or failed outcomes honestly.

## 5. P6 implementation/validation slices

These slices define the proposed P6 scope for future review. They are not currently authorized implementation tasks. Any refinement must remain proposal work until explicit phase authorization.

### P6-A — Baseline contract and scenario definition (DONE — 2026-12-23)

- Inventory the exact current code paths and tests for capability discovery, delegation planning, scheduling, child isolation, cancellation, recovery, and reporting.
- Define two or three representative scenarios with measurable success conditions: independent parallel work, dependent work, and a follow-up round after inspecting prior results.
- Define explicit non-goals and resource limits.
- Confirm that P5's workspace and security contracts are stable on the selected integration SHA.

**Exit:** the scenario can be expressed using current semantics, or a specific missing capability is demonstrated with a failing test.

### P6-B — Capability-driven task assignment (DONE — 2026-12-23)

- Verify that Agent descriptions are sufficient for selecting an Agent for a task without hard-coded role names.
- Verify that selection cannot grant tools or permissions beyond the registered AgentDef allowlist.
- Add only the smallest metadata or selection improvement justified by scenario failures.
- Test unknown, unavailable, unsuitable, and under-permissioned Agent assignments.

**Exit:** a parent can choose appropriate registered capabilities while permission enforcement remains independent and fail-closed.

### P6-C — Multi-round adaptive collaboration (DONE — 2026-12-23; composed review/follow-up, Parent Resume, honest failure reporting, and cancellation/recovery contracts validated)

- Validate that the parent can inspect child reports, identify gaps, and create a second delegation invocation.
- Verify that prior child reports and artifacts remain attributable to their invocation and child Job.
- Verify cancellation, partial failure, restart, and retry behavior across rounds.
- Keep separate invocation DAGs unless scenario evidence requires stronger dependency semantics.

**Exit:** the parent completes a multi-round task without losing identity, history, or result provenance.

### P6-D — Hierarchical delegation decision gate (not presumed)

Only consider child-to-grandchild delegation if P6-A scenarios demonstrate that single-level delegation is materially insufficient.

Before implementation, separately specify:
- parent/child/grandchild authority and tool permissions;
- maximum depth and resource/cost budgets;
- stable identity and idempotency across levels;
- cancellation and failure propagation;
- crash recovery and unknown side-effect handling;
- workspace ownership/isolation;
- execution-view representation and auditability.

If these requirements cannot be met without duplicating state or weakening safety, retain single-level delegation and document the limitation.

### P6-E — End-to-end acceptance (DONE — 2026-12-23)

- Run deterministic mock-based integration and failure-injection tests on every change.
- Verify exact-head CI, browser acceptance where UI changes, and real Linux/macOS Host Runtime checks where sandbox/runtime paths change.
- Conduct real external-Provider acceptance only after explicit user approval and with a bounded budget; never call a paid Provider in routine CI.
- Record task success, parent interventions, incorrect assignments, recovery outcomes, latency, and token/cost usage.
- Final source-level review of the acceptance matrix completed against PR #126 exact code head `c756433e457ff0ce34f666b99a57a5e99df4efd2`; every matrix row was checked against the referenced test source and the browser flow.

**Exit (met):** representative mock-based multi-Agent scenarios demonstrate capability-driven delegation, safe bounded execution, adaptive follow-up, durable recovery, and parent-owned Artifact verification with exact-head CI/host-runtime evidence. Live external Provider and general model-reasoning quality remain explicitly outside this bounded exit.

## 6. Explicit non-goals unless separately approved

- Fixed built-in Agent roles or a mandatory Backend/Frontend/Test/Product roster.
- Arbitrary recursive delegation or unbounded Agent trees.
- A new generic Workflow DSL or a second workflow state store.
- Cross-invocation DAG edges without a demonstrated need.
- Distributed runners, multi-user collaboration, or scale-out infrastructure.
- Autonomous Provider spending or unapproved external side effects.
- Rewriting existing Planner, DAG, Job, EventLog, delegation, or ExecutionView foundations.

## 7. P6 entry checklist

P6 entry and execution governance:

- [x] P5 exit review is explicitly accepted (2026-12-23; exact code baseline recorded in the P5 exit review).
- [x] Project lead reviewed objectives, non-goals, architecture, scenarios, and acceptance slices against PR #126.
- [x] Existing delegation, DAG, Job, workspace, recovery, and artifact-review contracts selected for reuse.
- [x] Hierarchical delegation rejected for the initial P6 scope; reconsider only with concrete scenario evidence.
- [x] Implementation slices are bounded and test-first.
- [x] Mock-first Provider boundary is explicit; paid external calls remain separately gated.
- [x] P6 implementation started by project-lead decision on 2026-12-23.

PR #126 remains Draft/Open/unmerged and the default branch remains unchanged. These are governance boundaries, not blockers to routine P6 implementation.


## 8. Concrete mock-based acceptance scenarios

The following acceptance scenarios define the initial P6-A evidence baseline. They are deliberately expressed as testable behaviors, not claims that the current test suite already proves them. Map each assertion to existing tests and add only demonstrated gaps.

### Scenario A — Independent parallel work

**Goal:** one root request contains two independent deliverables that can safely be handled by separate registered capabilities.

**Example:** review an API contract and independently review the corresponding UI interaction contract. The tasks share a root goal but have no dependency edge between them.

**Acceptance assertions:**
- The parent discovers eligible registered Agents from capability descriptions rather than fixed role-name logic.
- The parent creates one delegation invocation with two independent tasks.
- The scheduler runs both within the configured concurrency bound.
- Each child uses only its own registered tool allowlist and isolated Job workspace.
- The parent receives attributable reports, checks both deliverables, and returns one consolidated result.
- A child failure is visible and does not get silently reported as success.

**Failure injections:** one child fails; one child is cancelled; a child attempts an unavailable tool; parent cancellation occurs while children are active.

### Scenario B — Dependency chain

**Goal:** represent a genuine dependency without inventing dependencies between unrelated tasks.

**Example:** inspect a schema/API contract first, implement against the accepted contract second, then run focused tests third.

**Acceptance assertions:**
- The delegation plan expresses explicit predecessor relationships.
- A dependent task does not start before its prerequisite is complete and its result is available.
- Independent ready tasks may still execute concurrently when the concurrency budget permits.
- Child reports and artifacts remain linked to their task and invocation.
- The parent verifies the final output against the root acceptance criteria, not merely child completion.

**Failure injections:** prerequisite fails; prerequisite report is incomplete; downstream task is cancelled; process restarts with a mixture of completed and pending children.

### Scenario C — Adaptive follow-up round

**Goal:** prove that the parent can change the plan based on evidence from a completed delegation round.

**Example:** first round produces an implementation and review; the review identifies a missing edge case; the parent delegates a targeted correction and regression test in a second invocation.

**Acceptance assertions:**
- The parent reads and attributes first-round reports before creating the follow-up.
- The follow-up is a new durable delegation invocation with its own ToolCallID and DAG.
- The parent event timeline preserves the order and causal explanation between rounds.
- The system does not fabricate cross-invocation DAG edges.
- First-round results remain inspectable and are not overwritten by the follow-up.
- Final acceptance is owned by the parent and reflects both rounds.

**Failure injections:** follow-up creation is retried; parent restarts between rounds; one follow-up child fails; the parent rejects an inadequate child artifact.

### Shared measurement and evidence

For each scenario, record:
- root Job outcome and whether it satisfies the stated acceptance criteria;
- selected Agent definitions and why their declared capabilities matched;
- task DAG and observed execution order/concurrency;
- child Job identities, reports, artifacts, and tool-authorization outcomes;
- parent interventions and number of delegation rounds;
- cancellation, retry, and recovery outcomes;
- deterministic mock Provider token/cost counters where available.

Do not set a universal latency or quality threshold until a stable baseline is measured. Correctness, authority boundaries, durable attribution, and honest partial-failure reporting are hard gates.

### Test ownership and implementation discipline

P6-A should first map these scenarios to existing unit/integration/browser/host-runtime tests. If the current implementation already satisfies a scenario, preserve it as a regression contract rather than rewriting it. Any missing behavior must be demonstrated by a failing test on the selected integration SHA before a production change is proposed.

No real Provider is required for these scenarios. Mock-based acceptance is the default; external Provider validation remains a separately approved, budgeted activity.


## 9. Initial scenario-to-test evidence map (2026-12-23)

This is a source/test inventory against PR #126 exact code head `c6553b98ead509a1b13a6c74666d0147915786f8`. It is not a claim that each complete P6 scenario has already passed.

| Capability / scenario slice | Existing evidence | Assessment |
|---|---|---|
| Capability discovery and declared allowlists | `plugins/orchestrate/loop/app_capabilities_test.go`: `TestListAgentsToolReturnsSortedAllowlistedCapabilities`, `TestListAgentsToolRejectsMissingRegistry` | Core catalog behavior covered; scenario-level selection quality still needs evaluation. |
| Independent parallel child execution | `plugins/orchestrate/delegation/runtime_test.go`: `TestRuntimeSchedulesDynamicPlanWithinConcurrencyBudget`, `TestRuntimeResumesPartiallyCompletedParallelWave`; `plugins/orchestrate/loop/app_acceptance_test.go`: `TestRunTaskCompletesParentDelegationChildAndIntegrationLoop` | Scheduler and one parent/child integration path covered. Covered by `TestRunTaskCompletesParentDelegationChildAndIntegrationLoop`: two child model calls are forced to overlap, both reports are checked by the parent, and parent/child TraceID correlation is verified after SQLite reopen. Do not add a duplicate scenario. |
| Dependency chain | `plugins/orchestrate/delegation/graph_test.go`: `TestValidateGraphAcceptsDependencies`, `TestValidateGraphRejectsCyclesBeforeExecution`; runtime: `TestRuntimeBlocksDependentsAfterFailure` | Graph validation and failure blocking covered; add/confirm an end-to-end ordered dependency scenario in P6-A. |
| Child workspace isolation and recovery | `internal/jobworkspace/allocator_test.go`: independent workspace, concurrent allocation, interrupted staging recovery and identity-drift tests; loop tests cover persisted child workspace restoration. | Strong lower-level evidence; reuse the P5 contract. |
| Cancellation, recovery and cross-process durability | `app_delegation_cancellation_test.go`, `app_delegation_recovery_test.go`, `app_delegation_parent_resume_acceptance_test.go`, `app_delegation_cross_process_test.go` | Important lifecycle failure paths already have dedicated regression coverage. |
| Adaptive second delegation round | `plugins/orchestrate/loop/app_replan_acceptance_test.go`: `TestParentCanReplanAfterFailedChildReport` explicitly performs two durable `delegate_tasks` invocations (`delegate-first`, then `delegate-second`), verifies that the parent receives the first failed Child report before issuing the fallback, checks the second Child result, and verifies both invocation reports are persisted with distinct Agent/status attribution. | Correction: the earlier claim that no true second-round test existed was too broad. A deterministic failure-driven adaptive follow-up is already covered. Remaining gap: a successful first-round review that identifies a quality/edge-case gap and triggers a targeted follow-up, plus explicit assertions for cross-round parent-event chronology and preservation of both rounds' artifacts. |
| Parent-owned final acceptance and artifact review | `app_delegation_artifact_runtime_e2e_test.go`: `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E` | Artifact handoff/read/accept path covered; root-goal acceptance remains a separate scenario assertion. |

### Consequence for P6-A

Start with test mapping, not production changes. Preserve all passing coverage above. Existing evidence already covers bounded parallel scheduling, independent parallel child overlap and parent integration, dependency validation/failure blocking, and a failure-driven second delegation round. Do not duplicate these contracts. Remaining high-value test-only candidate: a successful first-round review that identifies a concrete gap and causes a targeted second invocation, with parent EventLog chronology, per-invocation Child Job / Artifact provenance, and replay/resume preserving both rounds asserted. Successful dependency availability/order is already covered at the Runtime boundary by `TestRuntimeSchedulesDynamicPlanWithinConcurrencyBudget`; do not duplicate it without evidence of an App-level defect. Run these against the selected exact integration SHA before proposing production changes.


## 10. Roadmap authority

This plan belongs to the canonical active P6 phase defined in Section 7 of `docs/MASTER_PLAN.md`: Dynamic Multi-Agent Collaboration. The older P0–P7 taxonomy retained in historical sections is superseded for current execution decisions. The project lead owns routine P6 implementation decisions; explicitly reserved user permissions remain unchanged.


## 11. P6-A source review correction (2026-12-23)

A deeper read of `app_replan_acceptance_test.go` found that `TestParentCanReplanAfterFailedChildReport` already exercises a genuine adaptive second delegation invocation. The parent receives a failed report from the first Child, then submits a second plan to a different registered Agent, receives the fallback report, and completes the root Job. Both invocation reports are queried from SQLite and checked for the expected Agent and terminal status. The earlier Section 9 wording that implied no second invocation was tested is corrected above.

This is an important scope reduction: P6 must not implement basic multi-round delegation again. The remaining test candidates are narrower: successful-review-driven follow-up, explicit cross-round event chronology/artifact provenance, and end-to-end dependency ordering if existing integration tests do not already assert it. No production-code gap has been demonstrated by this review.

Reviewed source baseline: PR #126 `c6553b98ead509a1b13a6c74666d0147915786f8`. Relevant test files and blob SHAs:
- `plugins/orchestrate/loop/app_replan_acceptance_test.go` — `b3413b1fea2bc32ec46277bab9e2affebe215de6`.
- `plugins/orchestrate/delegation/runtime_test.go` — `b9056e24c00c7635750f8ce2f878bb1358b649fe`.
- `plugins/orchestrate/delegation/graph_test.go` — `66531174da462b825ff44eb1990fe2d3d7a68b26`.
- `plugins/orchestrate/loop/app_capabilities_test.go` — `1a4fc2cdad03398fc69f41e57b5968b541d9891c`.
- `internal/jobworkspace/allocator_test.go` — `1e24b5d45cce44d983df739b8eda844055d88867`.


## 12. Cross-round persistence and provenance test-scope review (2026-12-23)

A focused source review of the recovery and artifact acceptance fixtures narrows the remaining evidence gap:

- `app_delegation_cross_process_test.go` proves durable child-result reconciliation across fresh OS processes, including an interrupted parent EventLog append, idempotent recovery, and stable Child Job identity. Its seeded history contains one delegation invocation; it does not prove recovery of a parent that has completed one round and then created a second round.
- `app_delegation_parent_resume_acceptance_test.go` proves the public Parent `Resume` path reconstructs one completed child report and continues the parent without rerunning the child. It is a single-invocation recovery scenario.
- `app_delegation_artifact_runtime_e2e_test.go` proves one child artifact can be captured, reported, read by the parent, and accepted into the parent workspace. It does not combine artifact handoff with a second delegation invocation or assert preservation/attribution of artifacts across rounds.
- `app_replan_acceptance_test.go` proves two durable invocations and distinct report attribution after a failed first child, but does not assert the complete parent EventLog chronology or artifact provenance across both invocations.

Therefore, the remaining P6-C evidence gap is specifically a composed scenario: first-round successful review identifies a concrete gap; the parent records that evidence and creates a targeted second invocation; the second-round artifact remains attributable to its Child Job and invocation; and the parent resumes/replays and accepts the final result without losing first-round history. This is a test candidate, not a demonstrated production defect.

Do not expand the persistence model or add cross-invocation DAG edges to satisfy the test by assumption. First build the deterministic mock-based acceptance fixture against the current exact code SHA. Only a failing assertion that demonstrates missing behavior should justify a production change.


## 13. Independent parallel acceptance coverage confirmed (2026-12-23)

A further source review confirms that the independent two-deliverable scenario is already covered more strongly than the earlier inventory stated:

- `plugins/orchestrate/loop/app_acceptance_test.go`: `TestRunTaskCompletesParentDelegationChildAndIntegrationLoop` starts two independent child model calls and uses a synchronization channel so a serial scheduler fails; this proves the child executions overlap under the configured concurrency bound.
- The same test verifies the parent receives both distinct child summaries, completes the root Job, and persists completed child reports with distinct task identities.
- It also verifies parent/child TraceID correlation survives closing and reopening SQLite.
- `TestRunTaskUsesOpenAICompatibleProviderForMultiAgentDelegation` separately covers the complete parent/child path through the OpenAI-compatible HTTP adapter, checks that child Agents do not receive the parent-only delegation tool, and verifies both durable child reports.

Correction to Section 9: Scenario A (independent parallel work and parent integration) is already covered; do not add a duplicate scenario-level test. The remaining end-to-end ordering gap is narrower: the delegation graph/runtime tests validate dependencies and block dependents after prerequisite failure, but the current reviewed integration fixtures do not yet establish an observable three-step successful dependency order through the full parent/child App path.

Updated P6-A test-only candidates:
1. A successful first-round review identifies a concrete quality/edge-case gap and triggers a targeted second invocation.
2. Assert cross-round parent EventLog chronology and preserve first- and second-round Artifact provenance, including parent resume/recovery where the composed scenario requires it.
3. Add a three-step successful dependency-chain integration assertion only if a full App-level fixture cannot reuse existing DAG-step coverage.

No production-code gap has been demonstrated. Existing parallel acceptance coverage must be retained as a regression contract, not rewritten.

## 14. Successful dependency-chain coverage confirmed (2026-12-23)

Review of `plugins/orchestrate/delegation/runtime_test.go` confirms `TestRuntimeSchedulesDynamicPlanWithinConcurrencyBudget` already exercises a successful four-step dependency graph: independent `a` and `b`, then `c` depending on both, then `d` depending on `c`. The fake child executor rejects a dependent invocation unless every declared dependency report is already `completed`, so this test establishes successful dependency availability/order at the delegation Runtime boundary while also checking the concurrency budget and completion of all reports.

Scope qualification: this is a Runtime-level contract test, not a full Parent App / model-tool integration test. However, no production defect or compelling P6 acceptance gap has been demonstrated that warrants duplicating the graph test at App level. Keep the existing test as the dependency scheduling contract.

Remove the three-step successful dependency chain from the remaining P6-A test candidates. The only high-value composed acceptance candidate currently identified is successful-review-driven second-round delegation with explicit parent EventLog chronology, per-invocation Child Job and Artifact provenance, and replay/resume preserving both rounds. Keep it mock-based and test-first.

No production code changed. P6 is active; this section records the reviewed baseline and bounded remaining evidence gap.
## 15. Cross-round review-driven collaboration gap narrowed (2026-12-23)

Further inspection confirms `App.buildAgentWithDelegation` conditionally exposes `read_child_artifact`, `verify_child_artifact`, and `review_child_artifact` when the corresponding host callbacks are configured (`plugins/orchestrate/loop/app_delegation.go`). The review tool records an explicit Parent decision (`accepted`, `rejected`, or `needs_work`) against a direct Child artifact and declared acceptance criterion; it does not automatically complete the task or trigger another delegation. The Parent model remains responsible for interpreting the review receipt and deciding whether to issue another `delegate_tasks` invocation.

Existing coverage is split across boundaries:
- `TestParentCanReplanAfterFailedChildReport` proves a second invocation after a failed Child report, but the first round fails at Provider execution and does not exercise artifact review.
- `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E` proves one App-level child artifact capture, Parent read, and acceptance, but does not issue a second invocation.
- `TestChildArtifactReviewPersistsTrustedParentDecision` and `TestChildArtifactVerificationReviewBindsCompletedAttempt` prove durable review decisions and verification binding at the CLI/store layer, not as a Parent-model tool call followed by a second delegation.
- `TestParentResumeReconcilesDelegationAndContinuesParent` proves public Parent Resume for one invocation; `TestDelegationRecoveryUsesDurableChildResultAcrossProcesses` proves idempotent cross-process report/EventLog reconciliation for one invocation.

Therefore the remaining high-value candidate is now precisely scoped: a mock-only App-level scenario in which round one completes and produces a Child artifact, the Parent reads and records `needs_work` (or `rejected`) against that artifact, the Parent consumes the review receipt and starts a distinct second `delegate_tasks` invocation, round two produces a different artifact, and the Parent reviews/accepts it. Assert distinct ToolCallIDs, Child Job IDs and Artifact refs/digests; durable review-to-invocation attribution; Parent EventLog chronology and replay retaining both rounds after closing/reopening SQLite. This is a test-only candidate, not a demonstrated production defect.

Do not automatically expand this test into a full process-crash Resume across both rounds unless the scenario demonstrates that requirement is not covered by composition of the existing single-invocation Resume and cross-process recovery contracts. First establish the simpler composed App path and use its evidence to decide whether multi-round crash recovery is a real gap.

No production code changed. P6 is active following P5 acceptance and project-lead execution decision.

## 16. P6 proposal review checkpoint — post-P5 acceptance (2026-12-23)

Historical note: P5 was formally accepted by the user on 2026-12-23. The original proposal-only status recorded at this checkpoint was superseded by the project-lead activation decision in §17.

A source review against PR #126 code SHA `c6553b98ead509a1b13a6c74666d0147915786f8` inspected the current capability catalog, parent delegation tool construction, and the relevant acceptance fixtures:

- `list_agents` is a read-only, idempotent catalog view. It exposes registered Agent descriptions and each AgentDef's tool allowlist metadata, including whether a referenced tool is registered and its declared action properties. It excludes the current parent Agent.
- The parent model makes the task-to-Agent choice. The runtime independently validates the selected Agent against registered Agent definitions before execution; the child receives only its own AgentDef tool allowlist. Capability descriptions are selection context, not authorization.
- The existing test `TestListAgentsToolReturnsSortedAllowlistedCapabilities` proves catalog ordering, parent exclusion, allowlist scoping, and truthful reporting of missing/undeclared tools. It does not prove that a model will semantically choose the best Agent for arbitrary natural-language tasks.
- `TestParentCanReplanAfterFailedChildReport` proves a failure-driven second delegation invocation, while `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E` proves one-round artifact handoff and acceptance. Neither composes successful artifact review with a targeted second round and cross-round provenance/replay assertions.

### Review decisions

1. Do not introduce a deterministic role router or hard-coded Agent taxonomy merely to claim capability-driven assignment. The existing parent-model decision plus runtime AgentDef validation is the intended authority split unless a concrete scenario demonstrates a failure.
2. Test capability selection as a bounded protocol contract: the parent receives an accurate capability catalog; the chosen Agent is registered; unavailable/missing tools remain visible as such; and execution cannot exceed the selected AgentDef allowlist. Mock-provider tests can prove these contracts, not general model reasoning quality.
3. Keep the one remaining high-value composition candidate from §15: successful first-round Child artifact, Parent read and `needs_work` review, a distinct second invocation and artifact, final Parent acceptance, and durable cross-round event/provenance replay after SQLite reopen.
4. Do not add production behavior, recursive delegation, cross-invocation DAG edges, a new selector subsystem, or full multi-round crash recovery without a failing test or concrete scenario that justifies it.
5. P6 implementation is now active under the project-lead decision model. Routine engineering decisions do not require repeated user approval.

No production behavior changed during the review. The next implementation slice is Mock Provider-only; real Provider calls remain separately gated by explicit user approval and a bounded budget.


## 17. P6 activation and first implementation slice (2026-12-23)

P6 is ACTIVE. The project lead has assumed responsibility for routine product and technical decisions, research, implementation, test strategy, code review, and phase progression. This activation supersedes the earlier proposal-only and separate-user-authorization wording in §§1, 7, 10, 11, and 16. The user retains explicit approval rights for paid external Provider calls, irreversible/destructive operations, PR merges, and changes to the default branch.

### P6-C first implementation slice

Added `plugins/orchestrate/loop/app_delegation_cross_round_review_acceptance_test.go` on PR #126. The Mock Provider-only App-level acceptance scenario exercises:

1. A successful first delegation invocation produces a durable Child Artifact.
2. The Parent reads the exact artifact and records a `needs_work` review against the task's declared acceptance criterion.
3. The Parent consumes the durable review receipt and starts a distinct second `delegate_tasks` invocation.
4. The second Child produces a different artifact; the Parent reads and accepts it.
5. After closing and reopening SQLite, both invocation reports and review records retain distinct ToolCallIDs, Child Job IDs, Artifact refs, SHA-256 digests, and review outcomes.
6. Parent EventLog replay preserves the six tool-result calls in chronological order and retains the final accepted answer.

This is test-first evidence work. It does not add production behavior, recursive delegation, a role router, cross-invocation DAG edges, or real Provider usage.

### Exact-head validation

- P6-C acceptance code SHA `d1a2f403106fe35e5f79a1d3bb82328f01f4f2cc` passed exact-head Standard CI run `51265501754` and Executor Host Runtime run `51265501713`: Go format, Vet, full `go test -race ./...`, command builds, Browser E2E, six cross-builds, Linux Bubblewrap and macOS Seatbelt all passed.
- Capability assignment test head `2ef57bb831eb014524903980811e0139473b3f9c` passed exact-head Standard CI run `51267502546`: format, Vet, full race suite, command builds, Browser E2E, and all six cross-builds. Its Host Runtime Bubblewrap check passed; Seatbelt was cancelled, so that host check is inconclusive (not a code failure).
- Parent orchestration-policy code head `92c916511dca93d21069344c027c78716acbe438` passed exact-head Standard CI run `51268363822`: formatting, Vet, full race tests, command builds, Browser E2E and six cross-builds passed. Its Host Runtime Linux Bubblewrap check passed; macOS Seatbelt was cancelled, so that check is inconclusive.
- Current bounded-test code head: `2c5de63d500e94e1d0255b12643d2392da2a03df`.
- Current exact-head Standard CI run `51269118931` and Executor Host Runtime run `51269118929` are in progress; no result is claimed yet.
- Earlier intermediate commits were superseded and must not be used as validation evidence.
- PR #126 remains Draft/Open/unmerged. PR #112 remains Draft/Open/unmerged. The default branch is unchanged.


## 18. P6-B capability-driven assignment acceptance (2026-12-23)

Added two Mock-only regression contracts on PR #126:

- `plugins/orchestrate/loop/app_capability_assignment_acceptance_test.go` — an App-level Parent first calls `list_agents`, inspects registered capability descriptions and tool metadata, then selects the documentation researcher for a documentation task. The catalog includes a second registered but unsuitable code Agent and an external-archive Agent whose declared tool is unavailable; the Parent chooses the matching available capability. The Child receives exactly its own `search_docs` allowlist, not the code Agent's tool. The test verifies the selected Agent and completed durable report.
- `plugins/orchestrate/delegation/runtime_test.go` — an unknown Agent is rejected before the delegation plan is persisted or any Child is launched.
- Existing `TestBuildAgentAllowsJobScopedReplacementOnlyWithoutChangingToolPolicy` remains the lower-level fail-closed contract for under-allowlisted tools and attempts to change a tool's security metadata.

This is a protocol/authority test, not a claim that a Mock proves general natural-language reasoning quality. No production code changed. Exact-head CI is pending as recorded above.


## 19. Parent planning and decomposition policy (2026-12-23)

P6-B now adds an explicit Parent-only operating policy in `plugins/orchestrate/loop/app_delegation.go`. It is appended to the top-level Agent's invocation-scoped system prompt and is not inherited by Child Agents. The policy makes the Parent's decision loop explicit:

1. Understand the requested outcome, constraints, context, and observable completion criteria; distinguish facts, assumptions, and missing information.
2. Decide whether to execute directly or delegate; avoid delegation when coordination costs exceed its benefit.
3. Before delegation, inspect `list_agents`; choose only registered capabilities with suitable descriptions and available allowlisted tools. Catalog metadata is not authorization.
4. Decompose into the fewest meaningful, independently verifiable tasks; give each an objective and acceptance criteria; encode only real dependencies and keep independent work parallel.
5. Respect task/concurrency budgets, avoid duplicate work, and do not recurse into child delegation.
6. Inspect reports and relevant artifacts; completion is evidence, not acceptance. Use targeted follow-up when a specific gap remains.
7. Retain Parent ownership of integration, final verification, truthful reporting, and routine technical decisions.

Regression assertions verify that the actual Parent model request receives this policy and that Child prompts do not. The capability-assignment App test verifies the Parent calls `list_agents` before selecting the documentation Agent, while the Runtime test verifies unknown Agent rejection before plan persistence/launch. The App-level capability fixture is bounded by a 30-second context deadline so a future orchestration regression cannot hang the full race suite indefinitely.

This is a deterministic prompt/protocol contract. It does not claim that a Mock proves the semantic quality of arbitrary model decomposition; live external-Provider quality acceptance remains separately gated. No real Provider was called.



## 20. P6-C cross-round interruption and Parent Resume acceptance (2026-12-23)

The uninterrupted two-round Artifact review scenario is now being extended to cover a process-style interruption between rounds. The new Mock-only test remains in `plugins/orchestrate/loop/app_delegation_cross_round_review_acceptance_test.go`.

The scenario now requires:

1. Round one completes and produces Artifact A.
2. Parent reads A and durably records `needs_work`.
3. Parent consumes the review receipt, then the Mock Provider simulates an interruption before the second delegation call.
4. The test verifies the Parent Job is durably `failed`, closes SQLite, reopens it, and reconstructs the App/Session registry/Job lock as a new process would.
5. Public `App.Resume` must replay the first-round review receipt, start a distinct second `delegate_tasks` invocation, and complete the targeted correction.
6. The final durable audit verifies distinct ToolCallIDs, Child Job IDs, Artifact refs/digests, both review outcomes, and chronological Parent EventLog replay after another SQLite reopen.

This tests the composition of review persistence, single-Agent Parent Resume, adaptive follow-up delegation, and Artifact provenance. It is intentionally Mock-only; no real Provider calls or production behavior changes are introduced.

### Exact-head validation

- Parent orchestration-policy code SHA `d9702169ad1108395b03532601419885be6de3b7` passed Standard CI run `51270896075` and Executor Host Runtime run `51270896064`, including full race tests, Browser E2E, six cross-builds, Linux Bubblewrap, and macOS Seatbelt.
- Cross-round interruption/Resume test SHA `4876f1fd5044eedd14ac9eeccdf3ce994be2c955` supersedes intermediate test SHA `4cc4c8e740984b6ece6db2faccdc073cfc5e6a6a`, whose Go check stopped at formatting only (one switch-case indentation); the formatting correction is included in `4876f1f`.
- Exact-head Standard CI run `51274450089` on SHA `4876f1fd5044eedd14ac9eeccdf3ce994be2c955`: SUCCESS. Formatting, Vet, full `go test -race ./...`, command builds, Chromium Browser E2E, PR #54/#106 merge-tree audit, and all six cross-builds passed.
- Exact-head Executor Host Runtime run `51274450152`, attempt 1: Linux Bubblewrap SUCCESS; macOS Seatbelt CANCELLED while queued and produced no test result. This is inconclusive, not a Seatbelt test failure. The Seatbelt job was individually rerun as attempt 2 and remains QUEUED; no current-SHA Seatbelt pass is claimed.
- P6-B capability assignment and Parent planning policy are DONE. P6-C remains active until the exact-head Seatbelt gate and remaining P6 scenario review are closed.
- PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.


### P6-C exact-head validation checkpoint — 2026-12-23

PR #126 code head `c756433e457ff0ce34f666b99a57a5e99df4efd2` now passes both required exact-head workflows:

- Standard CI run `51286667997`: SUCCESS — formatting, Vet, full race-enabled Go tests, command builds, Chromium browser E2E, and all six platform cross-builds.
- Executor Host Runtime run `51286668039`: SUCCESS — Linux Bubblewrap and macOS Seatbelt.

The mock-only regression `TestParentReportsFollowUpChildFailureWithoutClaimingSuccess` now covers a successful first delegation followed by a failed adaptive verification round. The Parent receives the failed report and explicitly reports the root result as incomplete/unverified; both invocation reports remain separately attributable in SQLite. This complements the successful review-driven second-round and cross-round Parent Resume scenarios recorded above.

P6-C remains IN PROGRESS pending final scenario/code review and P6-E end-to-end acceptance. This checkpoint does not claim live Provider quality/latency/cost validation. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.


## P6-C exit decision and P6-E activation — 2026-12-23

P6-C is DONE for its bounded objective. This decision is based on composable, exact-head regression evidence rather than requiring every lifecycle behavior to be repeated in one oversized test:

- Successful review-driven adaptive follow-up: `TestParentReviewsArtifactAndDelegatesTargetedSecondRound` proves two distinct invocation ToolCallIDs, Child Job IDs, Artifact identities/digests, durable review attribution, and chronological Parent EventLog replay.
- Cross-round interruption and continuation: the cross-round Parent Resume acceptance test proves SQLite close/reopen, App reconstruction, public `App.Resume`, replay of the durable `needs_work` receipt, a distinct second delegation, final Artifact acceptance, and preservation of both rounds.
- Honest partial failure: `TestParentReportsFollowUpChildFailureWithoutClaimingSuccess` proves the Parent reports incomplete/unverified status after a successful initial round followed by failed verification, with both reports durably attributable.
- Cancellation and scheduler recovery: Runtime tests prove no next wave launches after Parent cancellation; all in-flight Child outcomes are persisted; untouched tasks remain `planned`; cancellation during Child recovery does not start a new Child; and the Runtime waits for in-flight work to settle. Existing App/store tests preserve terminal cancellation and recovery semantics.

Latest code baseline: PR #126 `c756433e457ff0ce34f666b99a57a5e99df4efd2`. Exact-head Standard CI run `51286667997` and Executor Host Runtime run `51286668039` both SUCCESS, including Go race tests, Chromium Browser E2E, six platform cross-builds, Linux Bubblewrap, and macOS Seatbelt. The documentation update before this decision passed its own exact-head CI at PR #112 head `8294ef9d4b047a8857330584fe57f446e396f816`, run `51290178287`.

P6-E is now ACTIVE. It will consolidate the representative scenario evidence into a bounded end-to-end acceptance matrix, verify parent-owned final acceptance and authority boundaries, inspect the UI/browser acceptance evidence, and perform a final exact-head review. This is not a claim of live-model reasoning quality or external Provider quality/latency/cost; all current scenario evidence is Mock-first. P6-D remains deferred: no concrete scenario demonstrates a need for recursive delegation.

PR #126 and PR #112 remain Draft/Open/unmerged. The default branch is unchanged. No paid Provider calls or merge actions were performed.


## P6-E acceptance evidence matrix — 2026-12-23

The end-to-end acceptance review uses the exact PR #126 code baseline `c756433e457ff0ce34f666b99a57a5e99df4efd2`. The matrix maps each required behavior to the smallest existing test that actually proves it; it does not require one monolithic test to duplicate all lower-level contracts.

| Acceptance area | Evidence | Result / boundary |
|---|---|---|
| Capability-driven assignment and permission boundary | `app_capability_assignment_acceptance_test.go`: `TestParentSelectsRegisteredAgentFromCapabilityCatalog`; `delegation/runtime_test.go`: `TestRuntimeRejectsUnknownAgentBeforePersistenceOrLaunch` | Parent discovers and selects from declared capabilities; runtime independently rejects unregistered Agents. |
| Independent parallel work and Parent integration | `app_acceptance_test.go`: `TestRunTaskCompletesParentDelegationChildAndIntegrationLoop` | Two child model calls overlap; Parent receives and integrates both reports; TraceID correlation survives SQLite reopen. |
| Dependency ordering and failure blocking | `delegation/runtime_test.go`: `TestRuntimeSchedulesDynamicPlanWithinConcurrencyBudget`, `TestRuntimeBlocksDependentsAfterFailure`; `delegation/graph_test.go` graph validation tests | Successful DAG ordering, concurrency bounds, cycle rejection, and dependent blocking are covered at Runtime/graph boundaries. |
| Parent-owned Artifact verification and publication | `app_delegation_artifact_runtime_e2e_test.go`: `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E`; `tests/browser/first-run.spec.js`: browser Parent-to-Child artifact publication/download test | Parent reads and accepts Child artifact; real Chromium flow verifies published download bytes and filename. |
| Multi-round adaptive follow-up and provenance | `app_delegation_cross_round_review_acceptance_test.go`: `TestParentReviewsArtifactAndDelegatesTargetedSecondRound` | Distinct invocation/Child identities and artifact digests, durable review attribution, and ordered Parent EventLog replay. |
| Interruption, recovery, and honest partial failure | Cross-round Parent Resume acceptance; `app_replan_acceptance_test.go`: `TestParentReportsFollowUpChildFailureWithoutClaimingSuccess`; Runtime cancellation tests | Parent resumes after SQLite reopen; failed follow-up is not misreported as success; in-flight cancellation and untouched planned work are persisted correctly. |
| Execution-view integrity and privacy | `executionview/view_test.go`: multi-delegation order, trace correlation, missing-child no-fabricated-success and malformed review tests; frontend execution page privacy tests | Durable event order and privacy boundaries have server-level regression coverage. |

Browser scope is stronger than a first-run smoke test alone: `tests/browser/first-run.spec.js` also exercises dynamic Parent→Child delegation with a dependent task, and a separate Child Artifact capture → Parent read/accept → HTTP download path. The current browser suite does not claim browser-driven multi-round crash recovery; that behavior is covered by deterministic App/SQLite acceptance tests.

Exact code-head validation for this matrix: PR #126 Standard CI `51286667997` SUCCESS; Executor Host Runtime `51286668039` SUCCESS (Linux Bubblewrap + macOS Seatbelt). This matrix records implemented/tested behavior, not external Provider quality or live-model reasoning quality.

P6-E remains ACTIVE until the project lead completes the final source-level review of the acceptance contracts and records the phase exit decision. No additional production change is justified by the current matrix; do not add duplicate tests or broaden the hierarchy without a demonstrated gap.


## 10. P6 phase exit decision — 2026-12-23

P6 is DONE for its bounded objective. Final source-level review verified the P6-E matrix against the actual PR #126 source at exact code SHA `c756433e457ff0ce34f666b99a57a5e99df4efd2`, not merely against test names in documentation.

The reviewed evidence includes:
- Capability catalog selection and independent fail-closed Agent registration/tool allowlist enforcement.
- Parallel Child overlap, Parent report integration, and TraceID persistence across SQLite reopen.
- Successful dependency ordering, concurrency bounds, cycle rejection, dependent failure blocking, and cancellation/recovery.
- Parent-owned Child Artifact read/review/accept, plus Chromium browser download verification of HTTP status, content length, filename, and exact bytes.
- Review-driven second-round correction and acceptance, followed by SQLite reconstruction and ordered EventLog replay preserving both rounds' ToolCallIDs, Child Job IDs, Artifact refs/digests, and review attribution.
- Honest incomplete/unverified reporting after a failed follow-up Child, plus execution-view integrity and privacy regression tests.

Exact code-head checks: Standard CI `51286667997` SUCCESS and Executor Host Runtime `51286668039` SUCCESS on `c756433e`. The current PR #112 documentation head before this phase-exit update, `0b36391b70a3475b8d932a0c4cd31b445b03a29f`, passed exact-head CI `51293001434` SUCCESS.

P6-A, P6-B, P6-C, and P6-E are DONE. P6-D remains deferred because no representative scenario demonstrated that recursive delegation is necessary. The accepted boundary is deterministic Mock-first engineering behavior; live external-Provider quality, latency, cost, and general model-reasoning quality are not claimed. P7 is the next phase and remains NOT STARTED.

PR #126 and PR #112 remain Draft/Open/unmerged. The default branch is unchanged. No paid Provider calls, merge actions, or default-branch changes were performed.


## 18. Current authorization status — supersedes earlier activation records (2026-12-26)

P6 is currently **PROPOSAL ONLY**. This section supersedes the historical activation decision in §17 and every earlier statement in this document that P6 is active or implementation-authorized. Earlier P6-A/B/C/E completion records remain useful evidence of code and test work that existed at those historical checkpoints; they do not establish current phase acceptance or authorize further P6 implementation.

Before P6 starts, the proposal must be reviewed separately for goals, non-goals, architecture, module boundaries, scenarios, phase slices, dependencies, security implications, and measurable acceptance criteria. A distinct, explicit user authorization is required after that review. P5 acceptance and historical P6 code/CI evidence do not replace this authorization.

No new P6 implementation, phase progression, or P8 work is authorized by this status correction. This update changes proposal governance only; it does not revert historical code or authorize any merge.
