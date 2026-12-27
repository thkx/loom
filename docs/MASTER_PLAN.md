# Loom Master Development Plan

> Status: Active baseline (current summary below; detailed legacy sections are historical)
> Plan version: 1.0  
> Last updated: 2026-12-27
> Repository: `thkx/loom`  
> Current cumulative candidate: `integration/runtime-artifact-v1-stack` @ `d9b43902006bc0b553cc4766ba3d3ce27aca1270` (PR #126; exact-head Standard CI run `52083045240` SUCCESS; Executor Host Runtime run `52083045233` SUCCESS; PR remains Draft/Open/unmerged). PR #112 documentation branch was verified at `480267376b96050af7e1a4713a9df584610b0f66` (PR CI run `52083134920` SUCCESS); this checkpoint corrects the stale status and product wording. Documentation CI is being updated to validate pull requests as well as pushes.

This document is the durable engineering roadmap for Loom. It is updated as work is verified. A checked item means its stated evidence and acceptance conditions have been met; implementation, passing CI, review, and product acceptance are tracked separately.

## Current authoritative checkpoint

The current delivery decision is: Runtime, Workspace, Artifact, dynamic delegation, and the exercised real-Provider paths are implemented and validated to their recorded boundaries. Controlled approval-gated writes and local external-side-effect interruption/recovery have passed; production external-system reconciliation remains separate. The remaining work is Artifact concurrent-write/filesystem fault injection, RAW-RAG human-reviewed corpus and measured retrieval baseline, Observability fact-chain completion, and team/deployment/plugin productization. The exact evidence and environment limits are maintained in [docs/CURRENT_STATUS_AUDIT.md](CURRENT_STATUS_AUDIT.md); the actionable checklist is [TODO.md](../TODO.md).

The automated SQLite portion of the Artifact lifecycle review passed on 2026-12-27
(`go test ./plugins/store/sqlite -count=1`), including purge rollback, retention provenance, import/export
rollback, cross-workspace isolation, and completed Child Artifact acceptance cleanup. Concurrent-write and
real filesystem fault injection remain open.

Execution is grouped into three workstreams: safety closure, observability/retrieval evidence closure,
and productization. A cross-process recovery test attempted during this checkpoint was blocked by the
restricted macOS environment refusing an `httptest` loopback listener; it requires a loopback-enabled
rerun and is not treated as a code result.

That rerun has now completed in an allowed environment: the current PR 126 code passes `go test -race ./...`.

The controlled real-provider safety acceptance also completed: approval-gated `write_file` succeeded only
after approval, and an interrupted real `run_command` retained its marker while Resume rejected the unknown
outcome instead of retrying it. Production external-system reconciliation remains a separate acceptance scope.

All dated sections below, including the legacy P0–P7 taxonomy, are retained as historical evidence. They
may contain statuses that were true at the time but are no longer current. Do not append another current
status block to the end of this file; update this checkpoint instead.

## 1. Product objective

Loom is an **Autonomous Engineering Workspace**. A user delegates an engineering goal; Loom understands the project and relevant context, plans the work, coordinates one or more Agents and tools, manages isolated workspaces and durable execution state, handles interruption and recovery, validates the result, and delivers inspectable, traceable artifacts.

The independent AI Agent Harness / Runtime is Loom's core technical foundation, not the product definition. Memory, orchestration, delegation, Artifact, Workspace, permissions, and observability exist to make the end-to-end engineering workflow autonomous, reliable, recoverable, and verifiable. Loom may support adjacent workflows when they directly enable engineering work; this roadmap does not redefine it as a general-purpose personal assistant.

## 2. Engineering principles

1. Reuse working code and proven capabilities before adding abstractions.
2. Let user problems and observed evidence determine priorities.
3. Keep the personal/single-user path lightweight; defer multi-user infrastructure until justified.
4. Preserve provenance: distinguish user-stated facts, observed facts, and model inferences.
5. Make execution observable, recoverable, permissioned, and safe around unknown side effects.
6. Do not equate implementation or green CI with acceptance.
7. Do not create a long-lived PR for every small fix; group work by coherent review boundary.
8. Never merge a PR without explicit user authorization.
9. Update this plan and relevant module docs when work changes status.
10. Re-plan when evidence justifies it; record the reason and impact instead of silently changing direction.

## 3. Status vocabulary

- [ ] TODO — not started.
- [~] IN_PROGRESS — actively being investigated or implemented.
- [R] REVIEW — implementation exists; review or integration remains.
- [V] VERIFY — awaiting required automated or real-environment verification.
- [x] DONE — acceptance criteria are met with recorded evidence.
- [!] BLOCKED — cannot proceed; blocker is recorded.
- [-] DROPPED — intentionally removed from scope with rationale.

A phase is not DONE merely because its PRs are green. Each item must have evidence. Evidence can include commit/PR links, CI runs, test commands and results, manual acceptance notes, or product scenario results.

## 4. Roadmap at a glance

| Phase | Objective | Current status |
|---|---|---|
| P0 | Repository and integration foundation | IMPLEMENTED BASELINE — bounded historical review remains; no broad re-audit unless evidence requires it |
| P1 | Core Agent Runtime and model-call reliability | IMPLEMENTED BASELINE — bounded historical review remains |
| P2 | Tools, task execution, durable Job lifecycle and recovery | IMPLEMENTED BASELINE — bounded historical review remains |
| P3 | Workspace isolation, execution safety and host sandbox contract | IMPLEMENTED BASELINE — host acceptance evidence recorded; bounded historical review remains |
| P4 | Reliable execution core, lifecycle, observability and recovery integration | IMPLEMENTED BASELINE — bounded historical review remains |
| P5 | Autonomous Engineering Workspace | DONE — user-accepted |
| P6 | Dynamic Multi-Agent Collaboration | PROPOSAL ONLY — implementation not authorized; separate review and explicit authorization required |
| P7 | Long-term Memory Governance | ACTIVE — P7-A–D and E1 closed; E2 bootstrap, annotation report, snapshot-bound evaluator, and exact-head CI/host validation implemented; local human-labelled corpus, measured baseline, and miss analysis remain acceptance dependencies |
| P8 | Multi-user and productization | NOT STARTED — scope must be driven by demonstrated product requirements |

The current delivery track above is authoritative for phase status. Older detailed P0–P7 capability notes below are retained as implementation history and evidence, not as a competing roadmap.

### Phase feedback and review gate

Each major phase follows a feedback loop rather than a one-time pass/fail ceremony:

1. Complete the phase against its observable functional and engineering outcomes.
2. Review the implementation against its original design and the actual system boundaries now visible in code.
3. Fix correctness, security, data-integrity, and downstream-blocking issues immediately. Make bounded improvements when their benefit is clear; defer questions that need a later phase's real usage to judge.
4. Feed review findings back into the next phase's scope, architecture, implementation order, and acceptance criteria.
5. Record unresolved risks and the reason for deferral. Do not pursue perfection, speculative abstraction, or broad rewrites without evidence.

The review covers cross-module coupling, duplicated behavior, unnecessary abstractions, concurrency and failure paths, data/provenance integrity, security boundaries, test effectiveness, operational behavior, and documentation drift. A later phase may justify revisiting an earlier local decision; any such change needs evidence and a migration path. Review must improve the next phase's starting point without becoming an indefinite development freeze.

Dependencies: P0–P4 provide the implemented runtime and execution baseline. P5 (Autonomous Engineering Workspace) is user-accepted. P6 remains proposal-only: historical Mock-first implementation notes and test evidence do not constitute current authorization to implement or advance that phase. P7 governs long-term memory. P8 follows only after P7 review and is driven by actual product and tenancy requirements.

---

## 5. Historical detailed execution plan — legacy phase taxonomy

> The P0–P7 numbering and objectives in this retained section are an earlier planning taxonomy. They are historical context, not the current roadmap and not authoritative phase status. Use the current roadmap in §4 for P0–P8 status: current P7 is Long-term Memory Governance, P6 is proposal-only, and P8 is not started. Do not interpret the legacy “P7 — Multi-user, ecosystem, and scale-out” below as current P7.

### P0 — Repository audit and integration convergence

**Objective:** Establish what code and capabilities actually exist, where they live, and what is safe to integrate.

#### P0.1 Repository and branch inventory
- [x] Refresh the repository inventory: 104 open PRs and 136 branches returned on 2026-12-15.
- [~] Build the PR base/head dependency graph. The selected reliability/runtime/artifact candidate chain is now traced through #126; unrelated and older PR families remain to be reconciled.
- [x] Identify common ancestors and actual branch diffs for the principal integration candidates (#54/#106) and the trace/runtime stack.
- [~] Classify the candidate PR family as stacked, sibling, duplicate, or superseded; preserve unrelated historical branches until their useful changes are accounted for.
- [x] Compare `main`, #54, and the #106 candidate line at the commit-graph level.
- [x] Identify useful work outside #106, including #102's partial tool-diagnostic preservation.
- [~] Record exact-head CI for the selected candidate stack; #100 has no standalone run, while #101's passing combined-tree CI includes #100 as its base.

#### P0.2 Capability and code audit
- [~] Audit the principal runtime path across Kernel/Session, Orchestration/DAG, Delegation, Worker, SQLite Store, EventLog, Trace, and Web UI. Memory and Plugin/MCP branches remain tracked separately.
- [x] Map the reviewed reliability claims to source paths and regression tests.
- [x] Separate implemented, tested, exact-head CI-passing, reviewed, and end-to-end accepted states.
- [x] Identify the principal duplicate/superseded implementation: #108 contains #105's trace privacy behavior plus additional safeguards; #105's documentation contract has been ported.
- [x] Record the reviewed concurrency, recovery, side-effect, lifecycle, privacy, and cross-process boundaries.

#### P0.3 Integration plan
- [x] Select a dependency-preserving candidate sequence: #54 semantics → #116 → #118 → #119 → #120 → #122 → #126; #116 semantically reconciles #54 onto #106, and downstream ancestry is verified.
- [x] Define coherent patch boundaries; #111 remains stacked on #109, and #108 is preferred over independently integrating #105.
- [x] Complete semantic reconciliation of the 21 #54-only commits against #106's newer implementation through PR #116; 32/32 shared-path review and exact candidate CI are recorded.
- [x] Account for useful sibling work: #102 is deferred to P1; #107–#111 and #113–#114 are classified; #105's privacy code is represented by #108.
- [x] Publish the current audit, risk register, and next-work queue in this plan and [PR_BRANCH_AUDIT_2026-12-15.md](PR_BRANCH_AUDIT_2026-12-15.md).

**Deliverables:** Principal PR/branch graph, capability and test evidence, integration candidate sequence, risk register, updated TODO and audit docs.

**Exit criteria:** The current #54/#106 divergence is reconciled in a controlled integration candidate; selected sibling patches are accounted for; the combined candidate passes required CI; the exact safe path to main is documented. Individual PR CI success alone does not satisfy this gate.

### P1 — Agent Runtime reliability

**Objective:** Make task execution observable, recoverable, permissioned, and safe under failure.

#### P1.1 Job and Worker lifecycle
- [ ] Verify job creation, queueing, claiming, execution, completion, failure, cancellation, and resume transitions.
- [ ] Verify single-winner claiming and completion under concurrency.
- [ ] Verify graceful shutdown and stale-worker recovery.
- [ ] Verify terminal jobs cannot be mutated incorrectly.
- [ ] Verify resume preserves workspace and permission boundaries.
- [ ] Verify parent/child job lifecycle consistency.

#### P1.2 EventLog and Replay
- [ ] Verify tool-attempt start/outcome correlation and duplicate detection.
- [ ] Verify empty or ambiguous tool-call IDs fail closed.
- [ ] Verify orphan starts and unknown side effects cannot be automatically replayed.
- [ ] Verify legacy event logs remain compatible.
- [ ] Verify reconciliation and resolved-state handling.
- [ ] Preserve bounded partial tool diagnostics when a tool returns output together with an error, while keeping the durable outcome incomplete/unknown and preventing automatic retry; add privacy and size-limit coverage.
- [ ] Verify replay across multiple model-call rounds and tool-call IDs.
- [ ] Verify restart recovery against durable events.

#### P1.3 SQLite and persistence
- [ ] Verify migration idempotency and retry after partial failure.
- [ ] Verify transaction rollback and concurrent terminal transitions.
- [ ] Verify DAG/step/job snapshots remain consistent.
- [ ] Verify multi-connection locking and busy-timeout behavior.
- [ ] Measure growth and cleanup behavior for long-lived local use.

#### P1.4 Trace and privacy
- [ ] Verify trace correlation across Job, Session, Agent, and tool calls.
- [ ] Audit redaction implementation and all persistence/export boundaries.
- [ ] Test nested JSON, mixed formats, unusual whitespace, truncation, and direct attribute mutation.
- [ ] Ensure raw error messages and secrets are not persisted or exported.
- [ ] Verify exporter failures and panics do not break task execution.

#### P1.5 Multi-agent execution
- [x] Verify delegation creation, result propagation, cancellation, and failure handling through App, Runtime, and child lifecycle tests.
- [x] Verify parallel child tasks respect task-count and concurrency budgets.
- [x] Verify recovery does not repeat completed side effects; unknown child tool outcomes remain blocked until operator reconciliation.
- [x] Verify parent plans and durable execution records remain consistent across SQLite reopen and process-level recovery.
- [x] Verify dependent tasks are blocked from durable child reports and Job lifecycle state, not merely claimed completion.
- [ ] Run a live external-provider multi-agent acceptance scenario when a controlled provider credential/environment is available.

**Required verification:** formatting, `go vet ./...`, `go test -race ./...`, supported builds/cross-builds, browser E2E, focused failure/concurrency tests, and real-provider end-to-end checks where credentials and environment are available.

**Exit criteria:** A complex task can be submitted, executed, delegated, observed, cancelled, safely recovered, and delivered. Unknown side effects fail closed. The event history explains what actually happened.

### P2 — User context and durable memory

**Objective:** Move from understanding an isolated task to understanding relevant user context across tasks.

#### P2.1 User context model
- [ ] Inspect existing identity, workspace, profile, and memory representations before designing new tables/types.
- [ ] Define the minimum context categories: identity, preferences, goals, routines, constraints, resources, and relevant history.
- [ ] Record provenance, confidence, timestamps, scope, and expiry/validity.
- [ ] Distinguish explicit user statements, observed facts, and model inferences.
- [ ] Define correction, confirmation, deletion, and conflict-resolution behavior.

#### P2.2 RAW-RAG integration
- [ ] Audit existing RAW-RAG implementation and export/import lifecycle.
- [ ] Preserve raw evidence and derive user-context projections from it; do not create a competing memory store.
- [ ] Evaluate FTS5 retrieval quality on representative personal and engineering tasks.
- [ ] Verify workspace isolation and sensitive-data handling.
- [ ] Add provenance links from context projections to source events.
- [ ] Add correction, expiry, decay, compaction, and deletion behavior.
- [ ] Benchmark growth and retrieval before considering vector search.

**Exit criteria:** Relevant context is reused across tasks; irrelevant context is excluded; facts and inferences are distinguishable; corrections supersede stale assumptions; derived context is traceable to evidence.

### P3 — Capability discovery and resource coordination

**Objective:** Make Loom aware of available capabilities and able to choose and combine them safely.

- [ ] Inventory existing tools, Plugins, MCP servers, models, and agent capabilities.
- [ ] Define a minimal capability description: purpose, input/output, constraints, permissions, risk, availability, timeout, and failure modes.
- [ ] Reuse current registration and permission systems where possible.
- [ ] Enable task-driven capability discovery and selection.
- [ ] Support composition across tools, services, and agents.
- [ ] Make authorization, revocation, and approval requirements explicit.
- [ ] Add observability for capability selection, cost, failure, and fallback.
- [ ] Add external integrations only when a real scenario requires them.

**Exit criteria:** Given a goal, Loom can identify useful capabilities, explain why it selected them, request necessary authorization, combine them, and handle failures safely.

### P4 — User-goal-driven autonomous planning

**Objective:** Connect user intent, context, capabilities, execution, and feedback into one adaptive loop.

- [ ] Define a goal/intent representation with constraints and success conditions.
- [ ] Retrieve relevant user context and identify missing information.
- [ ] Discover available capabilities and constraints.
- [ ] Choose the lightest sufficient execution strategy: direct response, single-agent tool use, delegation, or DAG.
- [ ] Persist plans only when task complexity or duration warrants it.
- [ ] Track planned, running, completed, failed, and verified outcomes distinctly.
- [ ] Replan when evidence or external conditions change.
- [ ] Ask the user only for information or approval that materially affects the result.
- [ ] Produce a concise result with evidence, unresolved items, and next actions.

**Exit criteria:** Loom can take a multi-step goal from understanding through planning, execution, adaptation, verification, and delivery without requiring the user to prescribe every step.

### P5 — User-centered assistant experience

**Objective:** Make Loom usable without exposing internal Agent/Job/DAG concepts as the primary interaction model.

- [ ] Audit current Workspace UI and preserve useful execution/diagnostic views.
- [ ] Design a goal-centered entry point.
- [ ] Present active work, decisions needed, completed outcomes, and relevant reminders.
- [ ] Support user correction, steering, pause, resume, and cancellation.
- [ ] Explain important decisions and provide inspectable execution history.
- [ ] Expose connected capabilities and permission controls.
- [ ] Design proactive behavior to be useful, contextual, rate-limited, and non-intrusive.
- [ ] Keep developer/diagnostic workflows available without making them the default mental model.

**Exit criteria:** A user who does not know what an Agent, Plugin, or DAG is can still use Loom to complete a multi-step task and understand what happened.

### P6 — End-to-end product validation

**Objective:** Validate the system through real user outcomes, not feature demos.

Initial candidate scenario: personal outing/day planning. This is a validation workload, not a decision to turn Loom into a hiking or travel app.

- [ ] Define a real scenario with user goal, preferences, constraints, and success criteria.
- [ ] Use current external information where required (for example weather, routes, transport, schedules).
- [ ] Produce one recommended plan and meaningful alternatives.
- [ ] Adapt to user feedback and changing conditions.
- [ ] Execute permitted actions and request approval for consequential actions.
- [ ] Record outcome quality, user interventions, corrections, tool failures, latency, and cost.
- [ ] Repeat with research/work and software-engineering scenarios to test generality.

**Exit criteria:** At least one complete real-world workflow demonstrates reduced user coordination effort, with measurable results and documented failure cases.

### P7 — Multi-user, ecosystem, and scale-out evolution

**Objective:** Expand only when real usage justifies the additional complexity.

- [ ] Define user/team/workspace isolation and authorization requirements.
- [ ] Evaluate PostgreSQL based on multi-user concurrency and deployment needs.
- [ ] Evaluate multi-instance Worker coordination based on actual load.
- [ ] Harden Plugin lifecycle, isolation, and third-party integration boundaries.
- [ ] Evaluate browser/computer-use capabilities with explicit permissions.
- [ ] Support reusable agent roles and team collaboration where useful.
- [ ] Add deployment, upgrade, backup, recovery, and operational monitoring.

**Exit criteria:** Personal mode remains lightweight while multi-user/team deployments have verified isolation, reliability, and operational procedures.

---

## 6. Current verified status (baseline snapshot: 2026-12-15)

This snapshot is intentionally conservative. It records evidence known at plan creation and does not claim that open PRs are integrated or accepted.

| Area | Known evidence | Status |
|---|---|---|
| Existing runtime | Kernel, ReAct, Planner/DAG, Delegation, Plugin/MCP, SQLite, RAW-RAG and Workspace UI are present in repository/design history | Implemented foundation; full audit pending |
| PR #106 | Integration branch; CI run #1914 passed on recorded head | REVIEW; not merged |
| PR #107 | Legacy SQLite migration tests; CI run #1916 passed on recorded head | REVIEW; not merged |
| PR #108 | Trace privacy-boundary fix; CI run #1924 passed (8/8) on recorded head | REVIEW; deeper redaction audit pending |
| PR #109 | Replay duplicate-attempt guard; CI run #1932 passed (8/8) on recorded head | REVIEW; compatibility/reconciliation audit pending |
| PR #110 | Concurrent JobEnd test; CI run #1930 passed on recorded head | REVIEW; concurrency stability review pending |
| PR #111 | Tool Call ID integrity checks; CI run #1933 passed (8/8) on recorded head | REVIEW; should be assessed as part of #109 |
| P0 complete audit | Full PR inventory and dependency graph not yet reconciled | IN_PROGRESS |
| P1 acceptance | Several implementation and test increments exist; system-level acceptance incomplete | PARTIAL |
| P2–P6 | Foundations or design exist, but roadmap acceptance has not been demonstrated | TODO / PARTIAL as above |
| P7 | No current need established | DEFERRED |

PR/CI statuses must be refreshed against current head SHAs before any integration decision. A historical green run is not evidence for a later changed head.

## 6.1 P0 audit progress (2026-12-15)

- [x] Enumerate all open PRs: **104** returned across two pages (100 + 4).
- [x] Enumerate repository branches: **136** returned across two pages (100 + 36).
- [x] Record the major PR ancestry groups and integration anchors in [PR_BRANCH_AUDIT_2026-12-15.md](PR_BRANCH_AUDIT_2026-12-15.md).
- [x] Compare `main`, #44, #54, and #106 at the commit-graph level.
- [x] Explain the #54/#106 divergence: the 21 #54-only commits were classified and semantically reconciled in PR #116; literal ancestry remains divergent by design.
- [x] Compare #44 and #54 changed trees: #54 is a strict descendant of #44 and contains all 23 paths changed by #44.
- [ ] Inspect all sibling PR patches for duplicates, superseded variants, and unaccounted changes.
- [x] Refresh exact-head CI for the selected candidate sequence through PR #126; live external-provider acceptance remains a separate gate.

**Finding:** #54 is a strict descendant of #44 (147 commits ahead, 0 behind), but #106 is not a clean fast-forward descendant of #54. Therefore the integration baseline remains **unresolved**. No PR has been merged or closed as part of this audit.

## 6.2 Integration comparison progress (2026-12-15)

- [x] Confirm #44 is a strict ancestor of #54: #54 is 147 commits ahead and 0 behind; all 23 paths changed by #44 are also changed by #54.
- [x] Identify the 21 commits present on #54 after the common ancestor with #106.
- [x] Compare actual trees: #54 changes 55 paths; #106 changes 143 paths; 53 paths are changed in both; 15 of those have identical blobs and 38 have different blobs.
- [x] Identify the two #54-only test paths and locate consolidated equivalent workspace/terminal Resume tests in #106.
- [~] Review semantic equivalence for the 38 differing shared files, especially Workspace authorization, DAG Steer generation/persistence, Resume lifecycle, and SQLite transaction behavior.
- [ ] Decide whether #106 is a valid canonical integration candidate or whether #54's branch should be the base for a controlled integration/rebase.
- [ ] Review sibling branches and duplicate memory/artifact variants.

**Updated assessment:** #44 is superseded by #54 at the commit-graph and changed-path level, but no PR has been closed. #106 has broader changed-path coverage than #54, and the principal behavior from #54's 21 non-ancestor commits appears in #106's source and tests. However, 38 shared files differ at blob level, so #106 is not yet proven to be a strict semantic superset. Integration baseline remains unresolved.

## 6.3 Targeted branch regression findings (2026-12-15)

- [x] Compare #54 and #106 Resume and Steer implementations.
- [!] #106 Steer reset currently lacks #54's explicit affected-running-step rejection.
- [!] #106 SQLite reset contract is keyed by Job/Step IDs and does not compare the expected Step definition/generation as #54 does.
- [ ] Add equivalent atomic rollback tests for #106's persistent Steer path.
- [ ] Restore or replace generation-preservation coverage for changed/reintroduced Step IDs.
- [ ] Decide whether Resume on a completed Job returns its persisted result or rejects terminal state; align tests and docs.
- [ ] Resolve these differences before accepting #106 as canonical baseline.

These findings are recorded in [PR_BRANCH_AUDIT_2026-12-15.md](PR_BRANCH_AUDIT_2026-12-15.md). They are integration blockers, not permission to blindly transplant #54 code: the #106 branch also contains a DAG registry/replan transition barrier, so the final fix must preserve that protection while restoring the missing safety guarantees.

## 7. Immediate execution queue (refreshed 2026-12-15)

1. **P0 artifact convergence:** preserve #29's workspace-scoped capture, Artifact V4 archive, and transactional workspace purge; rebase/port #31's four Read/Search files onto that exact foundation. #31's isolated CI is green, but its branch is diverged and omits six #29 SQLite paths.
2. **P0 artifact lifecycle decision:** resolve the #28 vs #29 Job/Step referential-integrity difference. #29's supported workspace purge removes Refs/Blobs before Jobs, but its schema does not enforce Job/Step foreign keys; do not silently lose that contract.
3. **P0 memory/archive convergence:** finish retention/import/archive interactions and verify the exact candidate tree, not just sibling PR CI. PR #29/#123 and #106 share ancestor `e3239da` but are heavily diverged (450 vs 1,056 commits ahead) with 14 overlapping changed paths; do not merge either branch wholesale. Reconcile shared SQLite/DAG/App/CLI/workflow paths semantically.
4. **P0 canonical integration sequence:** account for every selected source PR by SHA and changed paths; publish keep/fold/supersede recommendations with exact target branches. No merge or close action without explicit authorization.
5. **P1 live-provider acceptance:** run the already automated queue/Worker/App and Multi-Agent lifecycle scenarios against a controlled real provider when credentials and a safe environment are available. CI uses deterministic providers and does not claim live compatibility.
6. **Mainline readiness review:** only after the above, produce one consolidated readiness report for the user to review.

## 8. Progress update protocol

At each meaningful engineering milestone:
- Update the relevant checklist and phase status in this document.
- Record commit/PR references and current head SHA.
- Record test commands and exact outcomes.
- Update `TODO.md` for actionable implementation items.
- Update the relevant module documentation and `README.md` when user-visible behavior changes.
- Record decisions, rejected alternatives, risks, and plan changes.
- Never mark DONE without evidence for the stated acceptance criteria.

The roadmap is a stable baseline, not a substitute for engineering judgment. New evidence may change priorities or design; such changes must be explained and recorded here.


## 6.4 EventLog and Trace branch review (2026-12-15)

- [x] Compare #54/#106 EventLog Logger and Trace lifecycle implementations.
- [x] Record #106's durable TraceID/SpanID event correlation, event-ID fallback, append-sequence refresh, model-call acceptance metadata, synchronized span termination, exporter panic isolation, and resume trace continuity.
- [ ] Verify associated tests and call sites for each behavior, including backward-compatible replay and trace privacy.
- [ ] Continue review of the remaining differing shared paths and the 21 #54-only ancestry commits.

**CI update:** PR #112 head `4a6734483bde07317f4b85525d76184b548e19ae`, run `49332554485`, completed successfully with 8/8 jobs passing (Go checks, Chromium browser E2E, and six platform cross-builds). PR #112 remains open, Draft, and unmerged.

**Integration implication:** #106 has meaningful reliability improvements in EventLog/Trace, while the previously recorded Steer/Resume differences remain unresolved. The canonical integration decision must preserve the former and close the latter; neither branch should be accepted solely on size, commit count, or CI status.


## 6.5 Memory/Artifact PR topology (2026-12-15)

- [x] Map #10–#14 ancestry: #10 → #12 → #13 → #14 is strict; #11 is a diverged retention sibling.
- [x] Compare CLI continuations: #23 is heavily diverged/stale relative to #14; #27 is a clean four-commit continuation from #14.
- [x] Map artifact branches: #29 is a broad strict continuation from #14; #30/#31 are divergent read/search implementations, not a linear v1/v2 chain.
- [x] Record auxiliary PR status: #39/#40 independent memory branches; #25/#26 historical head CI failures; #41 isolated Interview Edition with recorded successful CI.
- [ ] Perform contract-level review of retention/import interactions, artifact read/search semantics, and CLI behavior before selecting candidates.
- [ ] Refresh CI for the exact heads selected for integration.

**P0 outcome so far:** PR/branch topology is now sufficiently mapped to avoid treating all open PRs as independent tasks. The next work is semantic comparison and integration-candidate selection, not opening more feature branches. Detailed evidence and the proposed order are in [PR_BRANCH_AUDIT_2026-12-15.md](PR_BRANCH_AUDIT_2026-12-15.md).


## 6.6 Artifact contract review (2026-12-15)

- [x] Compare #28 capture API/schema with #29's workspace-scoped capture design.
- [x] Compare #30/#31 bounded read implementations and search normalization.
- [!] #28 and #29 overlap but are not ancestry-compatible; verify deletion/GC and referential-integrity guarantees before choosing the #29 design as replacement.
- [x] Identify #31's ASCII query normalization as consistent with SQLite built-in `lower()`; #30's Go Unicode lowercasing does not match SQLite's default behavior.
- [ ] Review artifact deletion, workspace purge, read/search tests, and external call sites before selecting #29/#31 integration candidates.

**PR #112 CI:** The previous head `4a67344...` passed 8/8 jobs. The updated head `26e2d5b...` has run `49419041126` in progress; the latest poll showed one cancelled Windows ARM64 job and other jobs still running. Do not reuse the prior head's green result as evidence for the new head.


## 6.7 #54-only commit review (2026-12-15)

- [x] Fetch reverse compare and enumerate all 21 commits reachable from #54 but not #106.
- [x] Classify them into workspace-safe recovery, Steer reset atomicity, generation-scoped replay, terminal Job lifecycle, and formatting-only changes.
- [!] The #54-only history confirms that the previously identified Steer/Resume differences were deliberate safety fixes with dedicated regression tests.
- [ ] Validate each behavioral contract against #106's newer transition-registry, lease, and recovery architecture; port behavior, not old implementation wholesale.

**P0 integration blocker:** #106 cannot be accepted as a strict behavioral superset until these contracts are explicitly checked. The full commit classification is in [PR_BRANCH_AUDIT_2026-12-15.md](PR_BRANCH_AUDIT_2026-12-15.md).


## 6.8 Revised #106 Steer/Resume reliability assessment (2026-12-15)

- [x] Verify #106 has generation-captured execution and generation-fenced state transitions.
- [x] Verify late-success and unknown-outcome tests block the new generation rather than allowing unsafe replay.
- [x] Verify Steer/finish mutual exclusion, in-memory persistence rollback, SQLite multi-row reset atomicity, stale-writer CAS, and workspace-before-recovery tests.
- [!] The earlier preliminary finding that #106 lacked equivalent running-step safety/atomic reset coverage is superseded. #106 implements a different generation-fenced policy and has targeted tests.
- [ ] Trace generic AgentRunner errors after Steer through Tool/Session/EventLog to ensure partial external side effects cannot be mistaken for safe retry.
- [ ] Decide whether ResetSteps needs expected-generation/definition preconditions beyond current in-process locks and job lease discipline.
- [ ] Confirm terminal Resume rejection is the intended public contract and completed-result retrieval is available elsewhere.

**PR #112 CI:** Head remains `4ac7bbc9bb4b77737e1042466d4663048b1fbac1`; run `49419255792` is in progress. At latest poll, 7/8 jobs succeeded (including Chromium E2E and six platform builds); Go checks remained in progress. Do not mark CI complete yet.


## 6.9 P0 blocker: late generic failure after side effects

- [x] Trace the Session Agent model-call error path after successful tool execution.
- [x] Confirm model/provider errors can be returned without `ErrToolOutcomeUnknown` even though earlier tool calls in the same generation completed.
- [x] Trace the stale `runOne.fail` path: untagged error is ignored after generation mismatch, leaving the new generation Pending for automatic execution.
- [!] Confirmed P0 safety defect: a new generation can repeat an external side effect completed by the prior generation.
- [ ] Fix stale-failure handling using durable prior-generation EventLog evidence.
- [ ] Add positive and negative regression tests (side effect present => blocked; proven no side effect => retry policy).
- [ ] Run targeted race tests, full Go tests, and relevant integration CI on the candidate branch.

**Acceptance gate:** no automatic re-execution of a steered generation while the prior generation's side-effect outcome is unresolved or known to have completed.


## 6.10 P0 reliability fix opened as PR #113

- [x] Implement conservative fencing for every stale-generation Agent error after Steer.
- [x] Add regression coverage simulating a completed external side effect followed by a generic provider error.
- [x] Verify the test asserts the steered generation remains blocked and is not re-executed.
- [x] Open focused Draft PR #113 against the #106 candidate branch; no merge performed.
- [ ] Wait for PR #113 CI and review all checks.
- [ ] If green, include PR #113 in the proposed integration stack; do not merge without explicit authorization.

PR #113: [fix: block stale Agent failures after Steer](https://github.com/thkx/loom/pull/113). Head `edafa640...`; CI run `49419703117` is in progress.


## 6.11 P0 follow-up validation (2026-12-15)

- [x] PR #113 exact head `edafa640e05d6be20e03c6f81a9f6d54cc04e195` CI run `49419790440`: **8/8 jobs passed** (Chromium E2E, Go checks/race tests, and six platform cross-builds).
- [x] Confirm #113 remains Draft/open/unmerged; no integration action taken.
- [x] Confirm completed Job reports are retrievable without Resume through the read-only `/ui/execution?job=<id>` page; `ExecutionJob` loads persisted report data and the page renders a Final result section.
- [ ] Confirm terminal-result retrieval test coverage and whether CLI needs a dedicated result command.
- [ ] Finish stale-reconciliation edge-case review, ResetSteps serialization contract review, and Worker lease/cross-process recovery review.

**P0 judgment:** The concrete late-generic-error-after-Steer duplicate-side-effect blocker is fixed on the candidate branch and exact-head CI is green. P0 is not yet closed: integration semantics and remaining Worker/reconciliation contracts still need review. No PR has been merged or closed.


## 6.12 Worker and Step-reset audit (2026-12-15)

- [x] Worker acquires Job lease before queue claim and retains it through execution.
- [x] Recovery revalidates Job lifecycle and Workspace identity after lease acquisition.
- [x] Release failure is fail-stop; callbacks cannot delay lease cleanup/intake shutdown.
- [x] Cross-process subprocess tests cover Worker claim/run crash recovery.
- [x] SQLite ResetSteps is transactional; SaveStepAtGeneration is update-only CAS.
- [x] Record operational shutdown behavior: dispatched work drains on service cancellation; configure JobTimeout if bounded shutdown is required.
- [ ] Do not claim cross-process DAG Steer support: runningDAGs is process-local. A future shared-Job Steer command needs explicit coordination and durable intent.
- [ ] Confirm focused terminal-result UI rendering test, then close P0 review.

**Boundary decision:** Local multi-process Worker execution/recovery is protected by the DB-derived FileLock. DAG Steer is currently a process-local operation against the live in-memory DAG and is not a distributed coordination API. Preserve this distinction in product and architecture claims.


## 6.13 Terminal execution view and P0 reliability closeout evidence (2026-12-15)

### Focused terminal-result UI coverage

- [x] Added PR #114 tests for failed Job diagnostic privacy, oversized persisted report truncation, and blocked child status/report privacy.
- [x] PR #114 exact head: `f8156d87127a12e1151c099a4e87520921a64bbc`.
- [x] CI run `49423106686` completed successfully: all 8/8 jobs passed (Go checks including formatting/vet/race tests, Chromium browser E2E, and six platform cross-builds).
- [x] Confirm PR #114 remains Draft/open/mergeable and unmerged.
- [x] Existing SQLite lifecycle tests cover rejection of unsupported transitions, no overwrite of terminal snapshots, failed-Job finalization after Resume, transactional rollback, and parent/child completion constraints.

### Lifecycle semantics clarified

- `done` and `cancelled` Jobs are not reopened by ordinary recovery/finalization paths.
- `failed` is intentionally resumable; it is not an immutable terminal state. An authorized Resume can return it to execution and later finalize it as `done`.
- `JobEnd` performs its state update and Step/Delegation consistency checks in one transaction. Failed checks roll back the Job transition.
- `RecoverJob` is the supported per-Job recovery path after Worker acquires the Job lease and revalidates workspace identity. The older unscoped `Recover()` path is deprecated/unsafe and is not the normal Worker path.
- This is an intentional lifecycle contract; do not simplify it into “all terminal statuses are immutable.”

### Candidate integration topology and CI evidence

The currently reviewed trace/runtime chain is stacked, not a single flat branch:

`#100` (private trace-file permissions) → `#101` (bounded local command output) → `#103` (bounded JSONL trace storage) → `#104` (persist Job trace identity) → `#106` (EventLog/trace correlation).

- Exact-head CI is green for #101, #103, #104, and #106.
- #100 has no workflow run recorded for its exact head; it must not be described as CI-verified.
- #105 is a sibling to #106 on #104's base and adds export-boundary telemetry privacy; its recorded exact-head CI is green. It needs semantic ordering/review against #108's separate privacy-boundary work before final integration sequencing.
- #102 is a sibling to #103 on #101's base; its exact-head CI is green and it retains diagnostics for incomplete tool calls.
- #107–#111, #113, and #114 are separate children/patches against the #106 candidate line; each must be treated as an independent patch until its behavior is explicitly included in a proposed stack.
- #112 is documentation-only against #106. Its exact head `1cfc24fac45859af543183e4804e0aa14acc4d2c` has CI run `49421004524` completed successfully (8/8 jobs).

No PR in this topology has been merged or closed by this audit. A green CI result is attached to the exact head only and does not itself establish semantic compatibility or integration approval.

### P0 closeout judgment

- [x] Candidate #106 exact-head CI verified.
- [x] Stale-generation generic-error fence #113 exact-head CI verified.
- [x] Terminal execution view privacy/bounds tests #114 exact-head CI verified.
- [x] Worker lease, local multi-process recovery, Step reset transaction, generation CAS, shutdown semantics, and process-local Steer boundary reviewed.
- [x] Terminal Job lifecycle semantics and durable result retrieval path reviewed.
- [ ] Complete the upstream ancestry audit before #100 (its base is `docs/agent-observability-foundation-v1`) and determine the intended root/integration target.
- [ ] Finish the bounded comparison of #105 and #108 privacy responsibilities and account for #107–#111 patches in the candidate stack.
- [ ] Publish one explicit integration sequence from the intended root to the candidate baseline, with every required patch and its exact-head CI evidence.
- [ ] Refresh the master plan and audit after that sequence is reviewed.

**Decision:** The focused P0 runtime-reliability review is substantially complete, but P0 as a repository/integration-baseline phase remains IN_PROGRESS. The remaining blockers are branch ancestry and patch composition, not the terminal UI test or the already-reviewed Worker/Steer mechanics. Do not start broad P1 implementation against an unresolved root stack, and do not merge any PR without explicit authorization.


## 6.14 Upstream root and #54/#106 divergence re-confirmed (2026-12-15)

The ancestry lookup now reaches the repository mainline:

`main` → #54 (`integration/multi-agent-runtime-20261210`) → #56 and subsequent feature stack → #98 → #99 → #100 → #101 → #103 → #104 → #106.

This is the ancestry of the branch chain, not proof that the current heads are fast-forward compatible.

Current graph evidence:
- #54 targets `main`; its head is `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`, 177 commits ahead of `main` and 0 behind.
- #56's base is the #54 integration branch. The later feature stack builds on that historical base.
- Current #106 head is `74d05b71c234452317ae533423a0d18894caba72`; comparing current #54 branch to #106 reports **diverged**, with #106 900 commits ahead and 21 commits behind from merge base `0d3a7dc74cae36f22169865cf7f809123284f276`.
- The 21 commits unique to current #54 were individually classified in the audit: workspace-safe recovery, Steer/reset atomicity and generation-aware replay, terminal Job lifecycle, plus formatting-only commits.
- Source-level review found #106 has newer equivalents for the main safety contracts; the uncovered late generic Agent error after Steer was fixed by #113 and verified by exact-head CI. This is a semantic comparison, not a clean ancestry/fast-forward relationship.

**Integration decision:** #54 remains the root integration candidate on `main`. #106 is a later, heavily stacked candidate that must be reconciled with the current #54 head while preserving the reviewed 21-commit behavioral contracts. Do not merge #106 directly into #54 or main based only on its current green CI. The final integration plan must choose a controlled rebase/merge/port strategy and prove the resulting combined head with full CI.

The ancestry root is therefore known; the remaining P0 work is no longer “find the root.” It is to complete the bounded semantic reconciliation of #54 and #106, then account for sibling patches (#105 and #107–#114) in a dependency-preserving sequence. P0 remains IN_PROGRESS until that sequence is explicit and verifiable.


## 6.15 Privacy patch deduplication: #105 vs #108 (2026-12-15)

- [x] Compare the #105 and #108 changed-file sets and inspect both `kernel/trace/trace.go` implementations and tests.
- [x] Confirm their core privacy behavior is equivalent: sensitive/payload-like attribute keys are dropped, scalar strings are redacted and capped, non-scalar values are rejected, and error spans retain stable error classes rather than raw error text.
- [x] Confirm #108 additionally protects exporter panics, exposes active SpanID, and has fallback ID uniqueness/width coverage.
- [x] Port #105's missing observability-documentation statement into the #108 branch, commit `3e433c384abae95106f248d1815c580f40d7f1ee`.
- [ ] Re-run exact-head CI for the updated #108 branch before accepting the combined patch.
- [ ] Keep #105 open pending final accounting; do not merge both implementations or close either PR automatically.

**Candidate selection:** Prefer #108 as the privacy implementation because it contains the same core privacy filtering plus additional exporter/ID safety. Preserve #105's documentation contract in #108. This is a candidate integration decision, not merge authorization.


## 6.16 Candidate-line patch accounting (2026-12-15)

The focused patches directly based on #106, plus the #109→#111 replay chain, have current exact-head CI evidence:

| PR | Scope | Exact-head CI |
|---|---|---|
| #107 | Legacy SQLite session-event migration retry tests | Run `49280527118`, success |
| #108 | Trace privacy boundary; now includes #105's documentation contract | Run `49424202277`, success, 8/8 |
| #109 | Duplicate tool replay-attempt guard | Run `49320000824`, success |
| #110 | Concurrent Job completion regression coverage | Run `49303617533`, success |
| #111 | Tool Call ID integrity, stacked on #109 | Run `49326092786`, success |
| #113 | Stale generic Agent failure after Steer fence | Run `49419790440`, success, 8/8 |
| #114 | Terminal execution view privacy and report bounds | Run `49423106686`, success, 8/8 |

#111 is a child of #109, not an independent patch against #106. Keep that dependency when building the integration stack.

### Sibling #102: preserve tool diagnostics on unknown outcomes

- #102 is stacked on #101, not included in the #103→#104→#106 trace/runtime chain.
- It changes `kernel/session/loop.go` and `kernel/session/tool_attempt_test.go`.
- When a tool function returns partial stdout/stderr together with an error, #102 preserves that diagnostic output in the returned model-facing text and durable tool event while keeping `completed=false`; the outcome remains unknown and must not be automatically retried.
- #106's current `execToolWithValidator` path retains the unknown-outcome safety classification but does not preserve the tool's partial output in the same way.
- #102 exact-head CI run `48805829720` passed.
- This is a useful observability/debuggability capability, but not a correctness prerequisite for P0's current duplicate-side-effect safety gate. Track it as a P1 observability follow-up; port it deliberately against #106's current implementation rather than merging the old sibling branch wholesale.

**P0 patch-accounting status:** #107–#111 and #113–#114 are now individually classified with exact-head CI. #105's privacy behavior is represented by the selected #108 candidate. #102 remains a documented useful follow-up, not silently discarded.



## 6.17 Latest verification refresh and integration execution boundary (2026-12-15)

### Exact-head CI refresh

- [x] PR #112 current head `a125842f08b2fb27eb6721657aa266e3532811da`: run `49428140008` completed successfully; all 8/8 jobs passed (Go checks, Chromium browser E2E, and six platform cross-builds).
- [x] PR #54 head `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`: exact-head run `48581704712` passed.
- [x] PR #106 head `74d05b71c234452317ae533423a0d18894caba72`: exact-head run `49273364772` passed.
- [x] PR #113 head `edafa640e05d6be20e03c6f81a9f6d54cc04e195`: exact-head run `49419790440` passed, 8/8.
- [x] PR #114 head `f8156d87127a12e1151c099a4e87520921a64bbc`: exact-head run `49423106686` passed, 8/8.
- [x] PR #108 updated head `3e433c384abae95106f248d1815c580f40d7f1ee`: exact-head run `49424202277` passed, 8/8.
- [x] Refresh confirms #54, #106, #112, #113, and #114 remain open, Draft, and unmerged. No merge or close operation was performed.

### Integration boundary

- [x] Reconfirm current #54/#106 comparison: diverged; #106 is 900 commits ahead and 21 behind #54 from merge base `0d3a7dc74cae36f22169865cf7f809123284f276`.
- [x] Reconfirm the 21 #54-only commits touch 12 paths: DAG transitions/replay, App Resume/Steer/reconciliation, and SQLite atomicity/terminal-result coverage.
- [ ] Produce a real Git three-way integration candidate rooted at the current #54 head, preserving the reviewed #54-only behavior while applying the selected #106 feature line and focused patches.
- [ ] Resolve conflicts and review every overlapping runtime contract in the resulting working tree; do not treat GitHub's mergeability flag or a synthetic merge commit as semantic validation.
- [ ] Run the full required CI against the exact combined candidate head and publish its commit, test evidence, and remaining risks.

**Execution decision:** Keep #54 as the root candidate and #106 as the feature line to reconcile. The GitHub connector can inspect refs, diffs, trees, and CI, but it does not provide a safe local three-way merge/test workspace in this workflow. Do not fabricate a merge tree from file-level API data, retarget the existing PR, or merge any PR merely to force convergence. The next implementation step requires a real Git workspace capable of checkout, merge/rebase, conflict resolution, and full local validation; until that is available, continue bounded source/contract review and keep P0 IN_PROGRESS.



### #54-only commit inventory from the merge base

The 21 commits unique to #54 were fetched directly from GitHub's compare endpoint. They are not 21 unrelated feature requests; they form a small number of reliability contracts:

| Contract | #54-only commits | Integration treatment |
|---|---|---|
| Workspace-scoped recovery and terminal Resume | `e4405ce`, `ef3c3a2`, `dfe23c8`, `158c74c` | Preserve foreign-workspace rejection before recovery mutation; completed/terminal Job Resume must return durable result without rerunning. |
| Steer/reset atomicity under active scheduling | `fc156a7`, `ec3199b`, `3a5415b`, `23682df`, `1d0d3fb`, `be27059`, `9a5baa1`, `14ac58f` | Preserve rejection of unsafe running-step resets and durable-before-memory mutation; SQLite reset and DAG state must remain all-or-nothing. |
| Generation-aware event replay and tool reconciliation | `40c912b`, `5d264d4`, `955156f`, `4fa7fac` | Preserve generation isolation for event history, plan replans, and tool-attempt reconciliation. Validate against #106's generation-aware execution path rather than transplanting older code mechanically. |
| Terminal-state persistence | `dfe23c8`, `158c74c` | Ensure late completion cannot overwrite a terminal snapshot and Resume does not restart terminal work. |
| Regression-only coverage | `ef3c3a2`, `3a5415b`, `451f33f`, `9a5baa1`, `14ac58f`, `955156f` | Retain or replace equivalent tests on the combined tree; test names/commit ancestry are not the acceptance criterion. |
| Formatting-only commits | `5b41286`, `9d65409`, `4153b43`, `242529a` | No standalone semantic requirement; allow final formatter to own formatting. |

**Important overlap:** the #54-only changes touch the same core files as #106's DAG generation, Resume/Steer, and SQLite lifecycle implementation. In particular, `dag.go`, `app.go`, `app_reconcile.go`, and `store.go` must be reconciled as behavior, not resolved by choosing one side wholesale. The #54 changes also include terminal-result/workspace tests that may not be represented by an equivalent #106 test merely because both branches pass their own CI.

### Current document-head CI caveat

- The current #112 head at the time of this refresh is `a125842f08b2fb27eb6721657aa266e3532811da`; exact-head run `49428140008` completed successfully with 8/8 jobs. The result applies only to that SHA.


### Direct PR patch-overlap inventory

A direct patch inventory of PR #54 and PR #106 shows **32 shared paths** (not merely the four files with the most obvious generation/Steer interactions). This matters because a file-level conflict count understates semantic overlap: tests and persistence contracts are also modified on both sides.

Highest-risk shared runtime files:
- `plugins/orchestrate/dag/dag.go` (#54 patch 13.6 KB; #106 patch 27.1 KB)
- `plugins/orchestrate/loop/app.go` (16.2 KB; 18.3 KB)
- `plugins/store/sqlite/store.go` (15.9 KB; 11.9 KB)
- `kernel/session/loop.go` (6.8 KB; 10.0 KB)
- `kernel/eventlog/replay.go` (10.8 KB; 3.7 KB)
- `plugins/orchestrate/loop/app_reconcile.go` (9.0 KB; 4.5 KB)
- `plugins/orchestrate/delegation/runtime.go` (11.5 KB; 5.3 KB)
- `plugins/orchestrate/loop/app_delegation.go` (19.9 KB; 4.3 KB)

Shared regression-test files requiring explicit preservation/replacement review:
- `kernel/coord/lock_test.go`, `kernel/eventlog/replay_test.go`, `kernel/eventlog/replay_unknown_test.go`, `kernel/session/tool_attempt_test.go`
- `plugins/orchestrate/dag/dag_test.go`, `plugins/orchestrate/dag/unknown_tool_recovery_test.go`
- `plugins/orchestrate/delegation/runtime_test.go`
- `plugins/orchestrate/loop/app_agent_tools_test.go`, `app_delegation_completed_child_recovery_test.go`, `app_delegation_recovery_test.go`, `app_delegation_unpersisted_recovery_test.go`, `app_joblock_test.go`, `app_recovery_blocked_test.go`, `app_replan_acceptance_test.go`, `app_steer_test.go`, `app_tool_reconcile_test.go`
- `plugins/store/sqlite/dag_plan_atomic_test.go`, `job_result_test.go`, `store_recovery_test.go`

Other shared paths: `cmd/loom/main.go`, `docs/SESSION_LOG.md`, `kernel/api/types.go`, `kernel/coord/lock.go`, `kernel/eventlog/logger.go`, `plugins/orchestrate/delegation/runtime.go`, and the remaining paths listed above. (The list is intentionally grouped by review responsibility, not treated as a complete Git conflict list.)

**Integration review rule:** For each shared path, compare the merge-base version, #54 version, and #106 version. Preserve behavior contracts and tests, not one branch's patch wholesale. In particular, do not infer that #106 subsumes #54 simply because #106's patch is larger or its own CI is green.


### Core semantic review: Steer while a Step is running (P0 integration blocker)

A three-ref source read (merge-base `0d3a7dc...`, #54 head `158c74c...`, #106 head `74d05b7...`) confirms the central Steer difference:

- #54 `DAG.ResetWith` snapshots each affected Step's ID, Agent, Input, DependsOn and Generation while holding the DAG mutex. It explicitly rejects the reset if **any affected Step is Running**. SQLite `ResetSteps` then updates each row only if its persisted definition and generation still match the snapshot; all rows are reset in one transaction. Memory is changed only after durable persistence succeeds.
- #106 `DAG.ResetPersistently` holds the DAG mutex and calls `GenerationStepResetter.ResetSteps(job, ids)`; the SQLite implementation increments generations and resets status/output/error transactionally, returning the new generations. However, neither this DAG method nor this SQLite method checks that affected in-memory/persisted Steps are not Running, and the SQLite update is keyed only by Job+Step IDs.
- #106's executor fences old writes with `TransitionAtGeneration` / `SaveStepAtGeneration`, and explicitly turns a late successful or unknown-outcome old generation into a recovery-blocked current generation. This prevents stale output from silently overwriting the new generation, but **generation fencing alone does not prove that a new generation cannot begin side effects while the old Agent call is still in flight**. `StartStep` only checks Pending/dependencies; it does not visibly account for an older in-flight generation.

Therefore #106's generation fencing is valuable and should be retained, but the #54 running-Step rejection is a safety contract that must not be silently dropped. Before accepting concurrent Steer, the integrated design must prove one of:
1. Steer rejects any affected in-flight Step (the simpler conservative behavior); or
2. the scheduler durably/atomically prevents the new generation from starting until every prior-generation execution has returned or been explicitly reconciled.

Current source review does not establish option 2. Treat this as a **P0 unresolved concurrency hazard**, not as a confirmed defect in production. Add a deterministic test with a blocked Agent call: Steer an affected running Step, release the Agent only after observing whether the new generation starts, and assert that no overlapping external execution occurs. Cover downstream affected Steps as well.

Related differences:
- #54 `Resume` returns durable results for done Jobs and refuses cancelled Jobs; #106's `resumeLocked` instead rejects every terminal lifecycle state before recovery. Preserve the user-visible terminal result path through the ExecutionView/CLI contract rather than assuming these are interchangeable.
- #106 adds explicit lifecycle/lease checks, trace propagation, generation-aware writes and stronger JobEnd transaction checks. These should be preserved; the integration is not a rollback to #54.
- #54's `eventlog/replay.go` final blob is identical to the merge-base blob despite intermediate commits being classified as generation-aware replay work. #106 is the branch that changes the final file. Review the final tree, not commit-message ancestry, when assigning behavior ownership.


The regression-test inventory corroborates the contract gap: #54 contains `TestSteerDAGRejectsResetWhenAffectedStepIsRunning`, `TestSteerDAGPersistsResetAtomically`, and `TestSteerDAGPersistenceFailureRollsBackMemoryAndDatabase`; the final #106 `app_steer_test.go` does not contain those three tests. #106 adds replan-publication race tests instead. The integrated suite must retain both the replan-race coverage and a deterministic no-overlapping-execution/atomic-failure contract.


### Generation-scoped EventLog and stale-execution reconciliation review

The #106 final tree establishes a useful separation that must survive integration:

- DAG Step sessions are generation-scoped: `stepSessionID(job, step, generation)` is used by both execution and replay. A Steer therefore starts a distinct append-only EventLog stream instead of appending new-generation work to the old generation's history.
- `eventlog.Replay` requires contiguous sequence numbers from zero, rejects unsupported event kinds, and fails closed when attempt-start events remain unresolved. It also distinguishes provider responses observed after cancellation from accepted conversation turns.
- `ResolveToolAttempt` reads the generation encoded by the blocked Step's recovery metadata. For a stale generation, resolving individual unknown tool calls deliberately does **not** reopen the current Step; whole-execution reconciliation is required.
- `ResolveStaleExecution` requires a strictly older generation, validates the prior generation's EventLog, rejects unresolved tool attempts, requires a durable final answer for the `completed` decision, appends an auditable decision to the prior-generation stream, and then uses `SaveStepAtGeneration` to update only the current generation. Its retry path handles a crash after audit append but before the guarded Step write.

**Review caveat:** `recoveryEventGeneration` currently extracts the prior generation from the human-readable Step error prefix (`previous generation N`). This makes error text part of the recovery protocol. Keep the exact prefix stable and covered by tests; if this metadata is later made structured, migrate existing persisted errors compatibly rather than silently falling back to the current generation's EventLog.

**Required integration tests:** retain generation-specific session identity; prove old and new generations cannot replay each other's events; cover missing sequence numbers and unsupported event kinds; cover unknown tool attempts in an old generation; and preserve the audit-append / Step-CAS crash-recovery behavior. These contracts complement (and do not replace) the still-open running-Step Steer concurrency hazard recorded above.


## 6.18 Job lifecycle, durable delegation, and Worker lease review (2026-12-15)

### Parent Job completion gate

Direct review of #106 head `74d05b71c234452317ae533423a0d18894caba72` confirms `sqlite.Store.JobEnd` performs the terminal transition and its consistency checks in one SQLite transaction:

- A Job can transition only from `running` or `failed` to `done`, `failed`, or `cancelled`; queued/claimed/unstarted and already-terminal Jobs cannot be overwritten.
- A `done` transition is rejected while any Step is `running`, any delegation task is `planned`/`running`, or any materialized delegated child Job is not terminal (`done`/`failed`/`cancelled`). Any failed check rolls back the Job status/result update.
- A failed/cancelled transition returns interrupted running Steps to pending in the same transaction. It does not silently convert unresolved delegation tasks into terminal reports.

This is a useful invariant: the parent Agent's return value alone cannot mark the parent Job done while child work remains active. A terminal child failure/cancellation may still be incorporated into a successful parent result, but the parent must first have durable terminal child/report state.

### Delegation persistence and recovery

The #106 implementation has several complementary safeguards:

- `CreateDelegationPlan` stores the immutable plan and all stable child Job IDs in one transaction. Repeating the same parent/tool-call pair returns the original identities; changing the plan under the same tool-call ID is rejected.
- `EnsureDelegatedJob` creates the child Job row and advances the delegation task from planned to running atomically. It checks the task objective and inherited workspace identity on reuse, and refuses to recreate a missing child after the delegation record has left planned state.
- The runtime acquires the child Job lock **before** materializing/exposing the child Job row. This closes the gap in which a direct Resume could otherwise claim a just-created child before the delegated runner owns it.
- Child Job completion and delegation-report persistence are separate durable writes by design. If the process stops after JobEnd but before the report write, `RecoverChild` reconstructs the report from the terminal JobResult; if the Job is still running, the same stable child Job is resumed rather than replaced.
- Terminal delegation reports are validated against the original task and made immutable. The runtime validates persisted execution/report consistency before scheduling and cross-checks a terminal report against a still-present child Job row; missing/compacted child rows leave the persisted report authoritative.
- Dependency failures propagate to dependent tasks as blocked reports before another scheduling wave is selected. The runtime waits for the complete parallel wave before returning an infrastructure/persistence error, allowing successful siblings' durable reports to remain available for a later resume.

### Worker ownership and shutdown

The #106 Worker source review confirms:

- A Worker obtains a Job lease before the durable queue claim and passes that same lease into the reserved execution path. The App starts the claimed Job only while the caller still owns that lease.
- Recovery candidates are hints, not authority. After acquiring the lease, Worker re-reads Job status and workspace identity/path before calling Resume.
- Shutdown stops intake and drains already-claimed work using a context detached from the service shutdown cancellation. A configured per-Job timeout still applies.
- Lease-release failure signals fail-stop independently of a potentially blocking user error callback; intake stops and the Worker waits for in-flight work to drain before returning the release error.

### Test evidence and remaining boundary

Source-level test inventory includes SQLite Job lifecycle/parent-completion tests, delegation plan idempotency and terminal-report immutability tests, child Job creation/reuse/recovery tests, runtime partial-parallel-wave recovery and dependency-blocking tests, plus Worker lease/claim, cross-worker atomic-claim, concurrency, shutdown-drain, panic, workspace-scope, and release-failure tests.

The exact #106 head CI run `49273364772` is green; the exact #112 documentation head `a125842f08b2fb27eb6721657aa266e3532811da` now has run `49428140008` green across all 8 jobs, including Go checks with race detector, browser E2E, and platform cross-builds.

**Review result:** no new P0 defect was established in the reviewed JobEnd/delegation/Worker contracts. These safeguards should be retained in the integration candidate. This is a source-and-CI review, not a substitute for running tests on the combined #54/#106 tree.

**Historical status note (superseded by §6.19):** at the time of this review the combined #54/#106 tree had not yet been tested. The isolated integration acceptance and current remaining work are recorded below.


## 6.19 PR54 into PR106 isolated integration acceptance (2026-12-15)

### Exact candidate and CI evidence

- Integration branch: `integration/validate-pr54-into-pr106`.
- PR106 base: `74d05b71c234452317ae533423a0d18894caba72`.
- Latest integration workflow commit: `54bc56367eb5be3b9b1194d740443dff37ca7e80`.
- Successful workflow run: [#29](https://github.com/thkx/loom/actions/runs/49438600774), run ID `49438600774`.
- All workflow steps passed: checkout, Go setup, merge/apply targeted Steer safety patch, gofmt, `go vet ./...`, `go test -race ./...`, `go build ./cmd/loom ./cmd/plugin-demo`, package integrated source, and upload diagnostics/artifact.
- Artifact `pr54-into-pr106-integration` was uploaded (artifact ID `16832617088`, SHA-256 `a224db4e52bcc24ca9592dac728cdf34d34e6a9cf6e2087229e4af035432020d`, expires 2026-12-22).

### What this proves—and does not prove

This is the first successful full CI acceptance of the isolated merged candidate. The deterministic blocked-Agent Steer test passed under the race detector, together with the full package test suite and command builds. The candidate retains #106 generation fencing/lifecycle/lease work while restoring the #54 running-Step reset prohibition and persisted Step-definition checks.

The integration branch contains the reproducible workflow and patch script; the merged source is assembled inside the workflow from the exact PR106 base and fetched PR54 head. The successful run therefore validates that generated candidate, not a committed permanent merge of PR54 into PR106. The original PRs and `main` remain unchanged.

### Remaining pre-mainline gates

- Review the complete integrated artifact/diff for semantic omissions and API/CLI contract compatibility, especially terminal Resume behavior and stale-execution reconciliation.
- Confirm the added Steer guard and persistence definition checks have adequate failure-atomicity coverage, not only the blocked-Agent scenario.
- Produce a clean integration branch/PR candidate only after this review; keep original PRs open and do not merge to `main` without explicit authorization.

**P0 integration CI: PASS. Mainline return: NOT YET APPROVED; final semantic review remains.**


## 6.20 Integrated artifact semantic review (2026-12-15)

### Artifact inspection

The successful run #29 artifact was downloaded and unpacked for direct source review. Its diagnostics identify the generated tree as:

- PR106 integration workflow base: `54bc56367eb5be3b9b1194d740443dff37ca7e80`.
- PR54 head: `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`.
- Generated integrated commit: `5abfa52cc44fd7dae6c3fee9ffa4e19f310f1382`.
- Conflict policy: PR106 wins overlapping files; non-conflicting PR54 changes are retained; a targeted Steer guard is then applied.

### Contracts directly verified in the generated source

- [x] Terminal Resume: completed Jobs read and return the durable JobResult without entering recovery; cancelled Jobs are rejected without changing terminal state. Regression coverage exists in `app_resume_terminal_test.go`.
- [x] Steer running-Step barrier: `DAG.ResetPersistently` rejects a running target or downstream Step before persistence; SQLite's definition-checked reset rechecks persisted definitions and running status in one transaction.
- [x] Steer failure atomicity: `app_steer_test.go` verifies a persisted definition mismatch leaves both database rows and in-memory DAG state unchanged.
- [x] Steer persistence success: the test verifies target and downstream generations advance together and stale outputs/errors are cleared.
- [x] In-flight Agent scenario: `TestSteerRejectsWhileAgentCallIsInFlight` blocks the Agent call, attempts Steer, confirms no generation/state change, then releases and verifies the original execution completes.
- [x] Stale-execution reconciliation: generated source includes tests for verified prior final answers, explicit safe retry, unresolved unknown tool attempts, idempotency, audit-append/Step-CAS crash recovery, and refusing to reapply a decision after the Step advances.
- [x] Exact PR112 documentation head `8d64c95c88440cb33877a0b134d5f855422489a1` has CI run `49439085025` green across all 8 jobs, including browser E2E, Go race tests, and platform cross-builds.

### Remaining integration caveat

The artifact passes the full integration workflow, and the reviewed contracts above are present. However, the generator uses a broad `-X ours` conflict policy for overlapping paths. Passing tests plus a targeted patch do not prove that every behavior from all 32 shared paths in PR54 was semantically carried into the PR106 tree. The remaining review must compare the shared-path contracts and test intent, not simply accept the conflict policy. In particular, the permanent integration candidate still needs a clean, inspectable committed tree before P0 can exit.

A redundant duplicate running-Step guard in the generated DAG source was identified and removed from the integration patch script. Follow-up workflow run [#30](https://github.com/thkx/loom/actions/runs/49439553262) passed all steps, including formatting, `go vet ./...`, `go test -race ./...`, command builds, and artifact packaging. The refreshed artifact (ID `16831319399`, SHA-256 `5061b69d01a386813a93cdefd90ced30afb6e026fa75cc03fbc31d902a9485f2`) was downloaded and inspected; generated commit `57ff46fa8382cc8040ade293d5bec437895b1a6e` contains exactly one running-Step guard.

**Review status:** terminal Resume, Steered reset atomicity, in-flight Agent rejection, and stale-execution reconciliation are verified in the generated artifact. **P0 remains IN_PROGRESS** until the remaining shared-path semantic comparison and a permanent reviewable integration candidate are complete.


### Shared-path semantic comparison progress (2026-12-15, follow-up)

The generated run-30 source was compared against both PR patches and inspected directly. The following shared paths have now had their overlapping responsibilities checked:

- [x] `kernel/session/loop.go`: PR54's durable tool-attempt start, tool-call identity context, outcome-unknown handling, and irreversible-tool serialization coexist with PR106's cancellation checkpoint, accepted-response marker, panic containment, and bounded batch execution. The generated source contains both sets of behavior.
- [x] `kernel/eventlog/logger.go` and `kernel/eventlog/replay.go`: durable start/result/reconciliation events coexist with PR106's cancellation acceptance and tool-availability markers. Replay retains legacy-event compatibility, enforces contiguous sequence history, and fails closed on unknown event kinds or unresolved attempts.
- [x] `plugins/orchestrate/dag/dag.go`: PR106 generation-aware transitions and Steer/finish barrier remain; the integration patch restores PR54's running-target/downstream rejection and persisted-plan identity check. SQLite definition-checked reset is the runtime implementation.
- [x] `plugins/orchestrate/loop/app.go` and `app_delegation.go`: parent Agent delegation capability, trusted JobID/ToolCallID context, stable child execution, shared JobLock, and PR106's leased worker/trace lifecycle are present. Terminal Resume behavior is covered by the integration patch and PR54 terminal Resume tests.
- [x] `plugins/orchestrate/delegation/runtime.go`: PR54's stable child identity, dependency-wave execution, and lock-before-exposure remain; PR106's terminal report validation, persisted execution-state validation, cancellation rechecks, and terminal child lifecycle cross-check are present.
- [x] `plugins/orchestrate/loop/app_reconcile.go` and `app_stale_reconcile.go`: tool-attempt reconciliation and stale-generation reconciliation use JobLock, workspace/lifecycle checks, durable audit events, generation-guarded writes, and fail-closed history inspection.
- [x] `plugins/store/sqlite/store.go` and `delegations.go`: PR54's DAG plan/high-water generation ledger and delegation tables/transactions coexist with PR106's trace/session-event migrations, unique session sequence index, terminal Job transition guards, and generation-aware Step CAS. The targeted integration reset additionally checks persisted Step definitions and running status in one transaction.
- [x] `kernel/coord/lock.go`: FileLock canonicalizes the SQLite path, scopes locks by Job ID, checks holder identity, and releases OS locks on process exit; the documented guarantee remains local filesystem only, not network filesystems or hard-link aliases.

No contradictory behavior was found in these reviewed paths. This is a source-level semantic comparison, not a substitute for the still-pending review of the remaining shared test/CLI/API files.

**Shared-path review count:** 9 of 32 reviewed (including paired source files above); 23 remain. P0 remains IN_PROGRESS.


Additional review items:

- [x] `cmd/loom/main.go`: PR54's `reconcile` command and PR106's lease-aware worker entry points both survive in the generated tree. The CLI requires explicit confirmation for `not-executed`, joins multi-word verification detail, and delegates mutation to the JobLock-protected App method.
- [x] `kernel/coord/lock_test.go`: subprocess exclusion, process-exit release, wrong-holder rejection, symlink canonicalization, and lease release retry are covered. These tests align with the documented local-filesystem scope.

**Updated shared-path review count:** 11 of 32 review groups checked; 21 remain. The replay/session/SQLite test suites were also inspected for regressions covering sequence gaps, partial parallel tool rounds, panic/error outcomes, cancellation during approval, and atomic plan/reset behavior. P0 remains IN_PROGRESS.


### Shared-path semantic comparison progress (2026-12-15, Worker and persistence follow-up)

The generated run-30 source was reviewed for queue ownership, abandoned-Job recovery, SQLite session-event migration, and RAW-RAG index reconstruction.

- [x] `plugins/orchestrate/worker/worker.go`, `plugins/store/sqlite/task_queue.go`, and Worker lifecycle tests: Worker requires a JobLock; it acquires the lease before the durable queue claim and passes the same lease into execution. Recovery candidates are treated as hints; after acquiring the lease, Worker re-reads Job status and workspace identity/path before Resume. Queue and recovery scans use bounded FIFO cursors so locked/contended older candidates do not permanently pin later work. Shutdown stops intake and drains already-claimed work; optional JobTimeout remains cooperative.
- [x] `plugins/store/sqlite/store.go`, `session_events.go`, `memory_index.go`, and migration/search tests: legacy trace columns are added idempotently; duplicate legacy (session_id, seq) history causes an actionable startup error without deleting source rows; the unique index prevents future ambiguity. The redacted search projection is rebuilt transactionally from raw events, while the FTS index is rebuilt from that projection. Projection maintenance triggers are installed after rebuild, and raw session_events remain the replay source of truth.
- [x] `kernel/api/types.go` SessionEvent/SessionLog and JobID/ToolCallID context contracts were checked against the SQLite eventlog adapter: API event fields include trace/span correlation and sequence ordering; the store adapter preserves event payload and correlation metadata. This is a contract comparison, not a complete audit of every public API type.

**Review result:** no new P0 defect was established in these Worker and persistence paths. The lease-before-claim order and post-lease recovery recheck are the key cross-process safety properties. The migration deliberately fails closed on ambiguous legacy sequence history rather than attempting an unsafe automatic repair.

**Verification boundary:** the exact generated run-30 artifact had already passed full CI including `go vet ./...`, `go test -race ./...`, and command builds. A fresh local focused race-test attempt in this review environment could not start because Go 1.27.3 was not cached and outbound toolchain download was unavailable; no local test pass is claimed. This does not invalidate the recorded run-30 CI result, but a later artifact change would require a new workflow run.

**Updated review count:** 13 of 32 shared-path review groups checked; 19 remain. P0 remains IN_PROGRESS.

### Shared-path semantic comparison progress (2026-12-15, API, DAG replan, and CLI follow-up)

The generated run-30 source and regression tests were checked for API event contracts, generation-preserving DAG publication, replanning races, and operator reconciliation CLI behavior.

- [x] `kernel/api/types.go` and API context/session-event tests: JobID and ToolCallID use distinct context keys; SessionEvent carries SessionID, TraceID, SpanID, sequence, kind, timestamp, and raw payload; the SQLite adapter stores and reloads the trace/span fields. The current SessionEventKind distinctness test enumerates only the original four kinds, not the three newer reconciliation/attempt kinds. This is a test-maintenance gap, not evidence of a runtime collision; add all constants when the API test suite is next changed.
- [x] `plugins/store/sqlite/store.go:SavePlan` and atomic-plan tests: the transaction seeds a per-(job,step) generation high-water ledger before changing rows; changed definitions advance generation and clear stale output/error; removed nonterminal rows are deleted while their generation ledger survives; completed rows cannot be dropped or rewritten; the plan completeness marker commits in the same transaction. Failure injection proves rollback leaves old rows and marker unchanged.
- [x] DAG replan and Steer transition tests: replan snapshots the failed Step's status/generation/error before setting the transition marker; if Steer wins first, stale failure snapshots are rejected and the loop retries the reset generation; Steer is fenced while a replacement plan is being prepared and published. The SQLite generation ledger protects reused Step IDs after deletion/reintroduction.
- [x] `cmd/loom` reconcile path: list is read-only; completed/not-executed resolutions require a verification detail; not-executed additionally requires explicit `-confirm-no-side-effect`; mutation is delegated to the JobLock/workspace/lifecycle-protected App method. The CLI warning correctly describes the external side-effect risk.

**Review result:** no new P0 defect established in these API, DAG, and CLI paths. One small test completeness gap is recorded: SessionEventKind uniqueness coverage should include all seven constants. This is not being expanded into a separate PR now; it belongs with the next coherent API/eventlog test update.

**Updated review count:** 16 of 32 shared-path review groups checked; 16 remain. P0 remains IN_PROGRESS.

### Shared-path semantic comparison progress (2026-12-15, control plane and plugin transports)

The generated run-30 artifact was reviewed across the local control/submission HTTP surface, MCP client/manager, and process-plugin transport/lifecycle.

- [x] `plugins/frontend/ctl`: the control listener rejects non-loopback binding; request Host validation blocks DNS-rebinding hostnames; mutating browser requests reject cross-site/same-site Fetch Metadata and mismatched Origin. The authenticated control server enforces Basic authentication when an IdentityProvider is configured, and approval additionally checks CanApprove. The separate personal-profile submission/settings server remains loopback-only and uses the same request guard. Job submission is bounded, rejects unknown/trailing JSON and duplicate form fields, persists workspace identity before returning 202, and history queries are workspace-scoped and bounded. Settings pages/responses do not echo API keys; settings writes are same-origin guarded.
- [x] `plugins/mcp/client.go`, `http_transport.go`, `transport.go`, and `watch.go`: tool calls are context-bound; HTTP response bodies and SSE streams are closed on return; MCP server-initiated requests are handled separately from response dispatch; stdio child environments are restricted to PATH/HOME/LANG plus explicit values; Watch cleanly distinguishes unsupported notification streams from transport errors. Third-party MCP tools default to Confirm in the pack adapter.
- [x] `plugins/pluginproc/transport.go` and `pack.go`: process-plugin RPC calls are correlated by request ID, bounded by per-tool timeout, and return on context cancellation or child exit. stderr is bounded; child environments do not inherit the host's full environment; Teardown attempts protocol cleanup and then closes the process. The transport is deliberately separate from MCP because its protocol is one-way host-request/child-response.
- [x] Control-plane and plugin tests were inspected for loopback binding, CSRF/DNS-rebinding defenses, authentication/approval, workspace-scoped history, bounded submission payloads, settings-secret non-disclosure, MCP tool-name routing, and process-plugin RPC behavior.

**Finding (P2, not a P0 integration blocker):** `mcp.Manager.Connect` currently overwrites an existing client/tool cache when a second server uses the same name, without closing the previous transport. The CLI accepts repeated `-mcp` flags but does not reject duplicate names, so this is reachable as a configuration mistake and can leave an orphaned MCP subprocess/connection. The next cohesive MCP lifecycle fix should reject duplicate names (and serialize concurrent Connect attempts) before replacing any live client. No patch was applied during this semantic audit.

**Review result:** no P0 control-plane authorization, workspace-scope, or plugin execution defect was established in the inspected paths. This review is source-level; it does not extend run-30 CI evidence to any subsequent changes.

**Updated review count:** 19 of 32 shared-path review groups checked; 13 remain. P0 remains IN_PROGRESS.


### Shared-path semantic comparison progress (2026-12-15, replay and delegation contract tests)

A further pass checked the shared replay/DAG/delegation test intent and the #54-only contract/intent files that must survive integration.

- [x] `kernel/eventlog/replay_test.go` and `replay_unknown_test.go`: coverage includes cancellation-rejected model responses, tool-free final answers, tool-call/result pairing, denied calls, parallel tool-result reordering, partial tool rounds, orphan results/attempt starts, sequence gaps, malformed payloads, and unresolved side effects. The replay model preserves original tool-call order even when results arrive out of order.
- [x] `kernel/eventlog/replay_reconciliation_test.go`: operator-confirmed completed and not-executed outcomes are reconstructed into history; reconciliation without a corresponding durable attempt-start is rejected.
- [x] `plugins/orchestrate/dag/dag_test.go`, `unknown_tool_recovery_test.go`, and `resume_replay_test.go`: DAG dependency readiness and transitive downstream behavior are covered; reset rejects running affected Steps atomically; resume uses generation-specific sessions; malformed history, unknown outcomes, and failure to persist a replayed final answer all fail closed.
- [x] #54-only delegation contract/graph files (`contract.go`, `graph.go`, and tests): the V1 boundary rejects invalid versions, missing/duplicate IDs, missing agent/objective, unsupported per-task budgets/context refs, invalid dependencies, and cycles before child materialization. Child reports are bound to the assigned task/agent and constrained to recognized terminal states.
- [x] #54-only intent classifier: rule-first classification and bounded model fallback preserve cancellation behavior and retain successful fallback request/response data for usage accounting. Unrecognized output safely falls back to Tier1 rather than silently selecting the direct-answer path.
- [x] #54-only acceptance, plan-mode, cancellation, JobEnd, terminal Resume, workspace Resume, and SQLite delegation tests are present in the generated artifact; these are retained as regression evidence rather than treated as separate production features.

**Review result:** no new P0 defect established in replay, DAG resume, delegation contract, or intent classification. The reviewed #54-only paths are present in the generated run-30 artifact. This remains a source/test-intent review; no new CI run was performed.

**Updated review count:** 23 of 32 shared-path review groups checked; 9 remain. P0 remains IN_PROGRESS.


### Shared-path semantic comparison progress (2026-12-15, terminal lifecycle and permission-mode regressions)

The remaining #54-only loop regression tests and the shared terminal/workspace boundaries were inspected in the generated run-30 tree.

- [x] `app_job_end_test.go`: cancellation, wrapped cancellation, user cancellation, and interruption map to `cancelled`; deadline expiry and ordinary provider errors remain `failed`. Execution errors and terminal-persistence errors remain independently discoverable by the caller.
- [x] `app_delegation_cancellation_test.go`: a cancelled child Job is persisted with a cancelled report and recovered as cancelled, rather than being restarted or rewritten as failed.
- [x] `app_planmode_test.go`: the integration test exercises the full Agent-build/Gate wiring; declared read-only tools remain allowed in Plan Mode while tools without the ReadOnly capability are denied.
- [x] `app_resume_terminal_test.go` and `app_resume_workspace_test.go`: completed Jobs return the durable final result without re-execution; cancelled Jobs remain terminal; a foreign-workspace Resume is rejected before recovery mutates the Job.
- [x] The reviewed test cases are present in the generated artifact and align with the intended runtime contracts; no new production behavior was inferred solely from test names.

**Review result:** no P0 defect established in terminal status mapping, cancelled-child recovery, Plan Mode capability enforcement, or workspace-scoped Resume. No code or workflow script changed, so run-30 remains the applicable integration CI evidence for the exact generated artifact.

**Updated review count:** 27 of 32 shared-path review groups checked; 5 remain. P0 remains IN_PROGRESS.


### Shared-path semantic comparison progress (2026-12-15, persistence failure and delegation-store tests)

The generated artifact's remaining persistence-failure and durable delegation-store regression suites were checked alongside invocation-scoped Agent capability tests.

- [x] `plugins/orchestrate/dag/save_error_test.go`: a successful Agent result is not left as in-memory Done when SaveStep fails; the executor attempts to persist the downgraded Failed state, reports persistence errors, and returns `ErrPersistenceBlocked` rather than allowing the Job to complete with divergent memory/database state.
- [x] `plugins/store/sqlite/delegations_test.go`: durable plans preserve task order and stable child IDs; retries are idempotent for the same parent/tool-call pair; conflicting plans/child identities roll back; terminal reports are validated, owner-bound, immutable, and survive reopen; child Job creation/reuse respects parent existence and terminal state; cycles are rejected before persistence.
- [x] `plugins/orchestrate/loop/app_agent_tools_test.go`: delegation capability is invocation-scoped, requires durable EventLog support, is restored only for parent Jobs, and is not inherited by child Agents. End-to-end test paths demonstrate the parent can choose delegation for a complex task and can handle a simple task directly.
- [x] The #54-only acceptance suite includes deterministic provider/tool execution, DAG persistence and SessionLog, pending-step Resume, and parent/child integration-loop scenarios; these are present in the generated artifact and align with the already-reviewed durable lifecycle contracts.

**Review result:** no P0 persistence-divergence or delegation-store consistency defect established in these test families. Their coverage is stronger than simple happy-path checks: rollback, idempotency, immutable terminal reports, and restart persistence are exercised. No code or workflow script changed; run-30 remains the only full combined-tree CI evidence.

**Updated review count:** 30 of 32 shared-path review groups checked; 2 remain. P0 remains IN_PROGRESS.


### Shared-path semantic comparison progress (2026-12-15, recovery blocking and durable Job snapshots)

The final outstanding shared test groups were reviewed against the generated run-30 implementation.

- [x] `plugins/orchestrate/loop/app_recovery_blocked_test.go`: both unknown external side effects and failed durable Step persistence prevent automatic Planner replan. A blocked Step also prevents replanning around an ordinary failed sibling in a parallel DAG.
- [x] `plugins/store/sqlite/job_result_test.go`: durable Job snapshots round-trip success/failure state, reject missing Jobs and invalid persisted JSON, reject unencodable terminal results without ending the Job, preserve Agent identity, prohibit overwriting terminal state, and allow a failed Job to complete after a valid Resume.
- [x] `plugins/store/sqlite/store_recovery_test.go`: targeted recovery changes only the requested interrupted Job, leaves unrelated running and legacy terminal Jobs untouched, and recovers a claimed reservation into a failed state.
- [x] `docs/SESSION_LOG.md` was checked against the current implementation boundary: it documents the event-log source-of-truth rationale, replay/fail-closed behavior, operator reconciliation, and explicit exclusions; historical design notes are not being mistaken for proof of unimplemented Fork or long-term memory features.

**Review result:** no P0 defect established in blocked-recovery/replan boundaries or durable Job snapshot/recovery tests. All 32 shared paths between PR54 and PR106 have now been assigned a semantic review pass in the generated artifact. This is a source-and-test-intent conclusion, not a claim that every possible runtime scenario has been formally proven.

**P0 status:** shared-path semantic comparison COMPLETE (32/32). P0 is still IN_PROGRESS because the clean permanent integration candidate and final exact-head CI/branch review have not been completed. The original PRs and `main` remain untouched.


### P0 candidate publication automation (2026-12-15)

The integration workflow has been extended so a successful combined-tree validation produces a clean, reviewable branch rather than only a short-lived artifact.

- [x] Verify PR54 head remains `158c74cd2254358f90f14c7b26f0dd72aef8ec6b` and PR106 base/head remains `74d05b71c234452317ae533423a0d18894caba72`; both source PRs remain open and unmerged.
- [x] Add a freshness guard: the integration harness refuses to publish if its base is no longer an ancestor of the current PR106 base.
- [x] After formatting, vet, race tests, and command builds succeed, create a single-parent candidate commit whose parent is the exact PR106 base; exclude the temporary integration workflow and patch script from the candidate tree.
- [x] Candidate branch names are run-specific to avoid overwriting prior evidence. The candidate branch is pushed only after all validation steps pass.
- [V] Run #31 (`49463273788`) is executing this updated workflow. Merge/patch, gofmt, and vet have passed; `go test -race ./...` is currently running. Candidate publication has not yet occurred.
- [ ] After run #31 succeeds, open a Draft PR from the generated candidate branch into `feat/eventlog-trace-correlation`, then require the repository's normal PR CI and a final diff review.
- [ ] Do not merge PR54, PR106, the candidate PR, or any changes into `main` without explicit user authorization.

**P0 status:** 32/32 shared-path semantic review complete. Permanent candidate publication and exact-head CI remain pending run #31.


### Candidate-tree staging audit correction (2026-12-15)

A post-publication review caught an important discrepancy in candidate run #31:

- The validation workflow executed the patch script in the working tree, so tests and builds exercised the patched `app_reconcile.go`.
- The subsequent commit staged only a fixed list of files and omitted some files edited by the patch script. Consequently, the published candidate commit did not exactly match the source tree that had been tested; in particular, it retained two legacy `dag.StepSessionID` references that are not exported by the PR106 DAG package.
- Run #31's green test result therefore applies to its validated working tree, **not** to the published candidate commit. Candidate branch `integration/pr54-pr106-review-candidate-31` and draft PR #115 are superseded and must not be merged.
- Corrective change: stage the complete generated tree with `git add -A` after running the patch script and gofmt. Run #32 (`49463589737`) is validating this corrected workflow. Only its newly generated candidate will be considered for review.
- This is why the candidate is kept as a Draft PR and why the original PRs and `main` remain untouched.

**P0 remains IN_PROGRESS.** A successful run must be followed by a direct comparison between the candidate commit tree and the tested generated source, plus normal PR CI. A green workflow alone is not sufficient if the published tree differs from the tested tree.


### Corrected candidate published (2026-12-15)

- [x] Run #32 (`49463589737`) passed all steps: merge/patch, gofmt across every changed Go file, `go vet ./...`, `go test -race ./...`, command builds, clean candidate publication, and artifact packaging.
- [x] Corrected candidate branch: `integration/pr54-pr106-review-candidate-32`.
- [x] Candidate commit: `a77629644ed4eca5273c67d6b02a62012ea19471`; verified parent is exactly PR106 base `74d05b71c234452317ae533423a0d18894caba72`.
- [x] Direct candidate-tree inspection confirms the patch-script changes are now committed, including `app_reconcile.go`'s use of the exported `dag.SessionIDForStep`, terminal Resume behavior in `app.go`, and the stale-recovery test/fixture updates.
- [x] Draft PR #115 (the incomplete staged candidate from run #31) was closed and marked superseded.
- [x] Corrected Draft PR [#116](https://github.com/thkx/loom/pull/116) opened against `feat/eventlog-trace-correlation`; it contains 12 changed paths, 635 additions, and 28 deletions.
- [V] Normal PR CI for #116 is running (8 jobs including race tests, browser E2E, and platform cross-builds). Final diff review and CI completion remain required.

**P0 status:** the corrected candidate exists and its isolated full validation passed. P0 remains IN_PROGRESS pending normal PR CI and final review. No source PR or `main` was merged or modified.


### P0 integration candidate verification completed (2026-12-15)

- [x] Normal PR CI for corrected candidate #116 completed successfully: all 8/8 jobs passed. This includes changed-Go formatting, `go vet ./...`, `go test -race ./...`, command builds, Chromium real-browser onboarding E2E, and six OS/architecture cross-builds (Linux/macOS/Windows × amd64/arm64).
- [x] Final candidate comparison: `a77629644ed4eca5273c67d6b02a62012ea19471` is exactly one commit ahead of `74d05b71c234452317ae533423a0d18894caba72`, zero commits behind; the merge base is the exact PR106 base. The compare endpoint reports exactly the same 12 changed paths as the PR.
- [x] Reviewed all 12 changed paths and the full patch. The durable reset checks persisted Step definitions and rejects persisted Running steps inside the SQLite transaction; in-memory DAG reset occurs only after persistence succeeds. The terminal Resume path returns the durable completed result and refuses to restart cancelled Jobs. Generation-specific recovery session IDs are used.
- [x] Candidate tree has no stale `dag.StepSessionID` references; the earlier incomplete run-31 candidate remains superseded and closed as PR #115.
- [x] PR #116 remains Draft and unmerged. Source PR #54 and PR #106 remain Draft/open/unmerged. `main` remains untouched.
- [x] The outstanding MCP duplicate-server-name lifecycle issue remains a separate P2 follow-up; it is not silently included in this integration candidate.

**P0 status: READY FOR USER REVIEW / MERGE AUTHORIZATION.** The corrected integration candidate is validated and reviewed. Do not merge PR #116 or either source PR without explicit user authorization. Real-model end-to-end acceptance for the Multi-Agent runtime remains a separate later acceptance gate; this CI result does not claim real-model acceptance.

**Next mainline task:** move to P1 product/runtime acceptance planning against the now-stable integration candidate. First reconcile the remaining open stacked PRs and identify the smallest coherent next integration slice; do not start a broad branch cleanup or create speculative infrastructure. Keep the MCP duplicate-name P2 item on the defect ledger.


### P1.2 bounded tool-diagnostic preservation — integration slice started (2026-12-15)

The verified #116 candidate is now the base for the next reliability slice. The existing stacked PR #102 was inspected rather than merged as-is:

- [x] Confirm PR #102's original head CI passed (run `48805829720`).
- [x] Confirm #102 is stacked on #101, which is itself stacked on #100; its four-commit head is 19 commits ahead of #100's head and contains only the two-file diagnostic-preservation delta relative to its immediate parent.
- [x] Verify the safety contract in the patch: when a tool returns output and an error, the output is retained for diagnosis, but the durable event remains `executed=true, completed=false`; the call remains outcome-unknown and does not become replay-safe.
- [x] Reapply the minimal two-file change directly on top of the verified #116 candidate rather than carrying the unrelated historical stack.
- [x] Publish Draft PR [#117](https://github.com/thkx/loom/pull/117), based on `integration/pr54-pr106-review-candidate-32`. Its diff is exactly two files: `kernel/session/loop.go` and `kernel/session/tool_attempt_test.go`.
- [ ] Run exact-head CI for #117 and review its final diff.
- [ ] After #117 passes, decide whether to integrate it into the P0 candidate; do not merge automatically.

**P1.2 status:** IN_PROGRESS. The change is isolated and its original stacked implementation passed CI, but the new exact-head candidate still needs its own CI and review. This work does not alter #116, #54, #106, or `main`.


### P1.2 candidate CI correction and superseding PR (2026-12-15)

- The first PR #117 exact-head CI attempt (run `49464646772`) caught one formatting-only issue: an extra blank line before the new regression test. The Go checks stopped at gofmt; no test/vet failure was observed because those steps were correctly skipped.
- Corrected the test file and verified the branch diff still contains only the intended P1.2 change on top of the #116 candidate.
- The PR base was normalized to `feat/eventlog-trace-correlation` so the repository's existing PR CI branch filter runs the combined candidate.
- Opened Draft PR [#118](https://github.com/thkx/loom/pull/118) as the superseding 14-file candidate (12 P0 integration paths + 2 P1.2 paths). PR #117 was closed unmerged and marked superseded.
- Exact-head CI run `49464698932` is now running on #118. Do not mark P1.2 verified until all 8 jobs pass and the final patch is reviewed.


### P1.2 bounded tool-diagnostic preservation — verified (2026-12-15)

- [x] Superseding PR #118 exact-head CI run `49464698932`: all 8/8 jobs passed.
- [x] Go checks passed, including gofmt, vet, and the repository test suite with race detection.
- [x] Chromium browser E2E passed.
- [x] All six cross-build targets passed: Linux/macOS/Windows on amd64/arm64.
- [x] Final PR diff is the expected 14-file candidate: the 12 validated P0 integration paths plus only `kernel/session/loop.go` and `kernel/session/tool_attempt_test.go` for P1.2.
- [x] Reviewed the P1.2 control flow: a tool that returns output plus an error retains that output for the model/operator and durable EventToolCall diagnostic; `executed=true` but `completed=false`, and `ErrToolOutcomeUnknown` remains intact. This is diagnostic retention, not proof of success and not permission to retry.
- [x] PR #118 remains Draft and unmerged. It is a candidate for explicit review/authorization, not merged mainline code.

**P1.2 status: VERIFIED / READY FOR USER REVIEW.**

### P1.1 worker lifecycle integration reconnaissance (2026-12-15)

Reviewed the existing stacked PRs #80, #81, #85, #91, #87, and #89. They are not a single clean stack: they span distinct bases and contain dependencies across workspace-scoped queue claims, claim-to-execution handoff, lifecycle cancellation, graceful shutdown, and job timeout. Do not cherry-pick these PRs independently or combine them by title alone.

Contracts that must be validated together in the next slice:
- claim is a reservation (`claimed`), not proof execution started;
- worker must acquire the same JobLock before transitioning claimed -> running;
- shutdown stops new claims and drains in-flight Jobs without masquerading as explicit cancellation;
- explicit Job cancellation is distinct from runner failure;
- JobTimeout is cooperative; deadline must be persisted as timeout/failure even if a runner normalizes cancellation or returns nil;
- resume/recovery must not mutate a Job owned by another worker/process or bypass workspace authorization;
- workspace-scoped atomic claims must remain enforced at the database boundary.

**P1.1 status: IN_RECONNAISSANCE.** Next step is to establish a single exact base and dependency graph, then build one minimal integration candidate and run full CI. No worker PRs have been merged.


### P1.1 worker lifecycle / queue ownership — candidate coverage verified (2026-12-15)

The previous reconnaissance found that the worker PRs #81–#91 are not a clean independent stack to replay. Further inspection established that their resulting implementation is already present in the PR #106 base branch used by candidate #118; no duplicate cherry-pick or parallel PR is needed.

Verified in the exact PR #118 candidate tree:
- [x] Workspace-scoped atomic queue claims transition `queued -> claimed`, rather than falsely recording execution as started.
- [x] Worker acquires the Job lease before claiming and holds it through execution; the App's reserved-task-with-lease path avoids reacquiring the same lock.
- [x] Resume checks Job workspace and lifecycle state before recovery writes; queued Jobs remain under queue control.
- [x] Cross-process Resume/Worker ownership regression tests are present in the candidate tree.
- [x] Worker shutdown stops intake and drains in-flight Jobs without translating service shutdown into Job cancellation.
- [x] Explicit cancellation is distinct from ordinary failure; terminal Job states are protected.
- [x] Cooperative JobTimeout is documented and tested, including the runner-returned-nil-after-deadline case.
- [x] Candidate #118 exact-head CI run `49464698932` passed all 8/8 jobs, including race-enabled Go tests, Chromium E2E, and six platform cross-builds.

**P1.1 status: IMPLEMENTATION + CI VERIFIED IN THE #118 CANDIDATE.** This is not a claim that #118 has been merged or that every external side effect is forcibly cancellable. Timeout remains cooperative; an uncooperative runner can delay shutdown. The source PRs remain unmerged and no duplicate integration PR was created.

### P1 next acceptance gate

Proceed to product/runtime acceptance rather than replaying already-present worker PRs:
1. Inspect real command/tool timeout and cancellation boundaries, especially side effects whose completion may be unknown.
2. Validate the queue + Worker + App path end-to-end with a real local runtime and deterministic fake providers.
3. Keep real external-model / multi-agent acceptance separate from CI and unit-level proof.
4. Retain the MCP duplicate-server-name lifecycle issue as P2.


### P2 MCP Manager duplicate-name lifecycle fix — implementation published (2026-12-15)

- [x] Confirmed duplicate `Manager.Connect` calls could overwrite a live client and its tool cache without closing the old transport.
- [x] Added a guarded registration step: duplicate server names are rejected; the newly-created duplicate transport is closed; the original client and exposed tools remain unchanged.
- [x] Blank server names are rejected before starting a transport.
- [x] Added tests for duplicate registration cleanup and concurrent duplicate registration (exactly one winner).
- [x] Opened Draft PR [#119](https://github.com/thkx/loom/pull/119), based on the verified P0/P1.2 candidate. The only additional source paths are `plugins/mcp/manager.go` and `plugins/mcp/manager_test.go`.
- [x] First CI attempt caught gofmt-only whitespace issues in the test file; these were corrected. No vet/test failure was reached in those formatting-gated attempts.
- [ ] Fresh exact-head CI for commit `92cc393dfc86addc94d8600726071c6ba1106539` (run `49465459412`) is pending; do not mark P2 complete until all 8 jobs pass and the final patch is reviewed.

**P2 MCP status: IMPLEMENTED / CI PENDING.** PR #119 remains Draft and unmerged.


## 6.21 SHA-based branch integration ledger (2026-12-15)

A durable branch ledger now records source PR heads, exact candidate SHAs, migration/disposition type, verification evidence, superseded candidates, and merge status:

- [Branch integration ledger](integration/BRANCH_LEDGER.yaml)
- The ledger is the source of truth for whether a source change was literally copied, semantically reconciled, already present in a base branch, minimally reapplied, superseded, or integrated.
- Branch names alone are never treated as identity; source and candidate commit SHAs define the reviewed scope.
- An open source PR is not automatically considered unprocessed. Before any new cherry-pick or reimplementation, compare its current head and commit range with the ledger and candidate ancestry/tree; process only new or uncovered changes.
- `VERIFIED_CANDIDATE` means exact-head checks and the stated review evidence passed. It does not mean merged or product-accepted.
- PR #115 is superseded by #116; PR #117 is superseded by #118. Neither superseded candidate may be reused.
- Worker lifecycle PR family #80/#81/#85/#87/#89/#91 is accounted for as implementation already present in the PR #106 base/candidate; do not replay those branches without new uncovered changes.
- PR #119 exact-head CI run `49465459412` completed successfully: all 8/8 jobs passed, including Go checks, Chromium E2E, and six cross-builds. PR #119 remains Draft and unmerged.

**Mandatory rescan procedure:** read this ledger first; refresh current PR head SHAs and candidate refs; compare against recorded SHAs and dispositions; verify whether the recorded candidate still contains the expected paths/commits; then investigate only new commits, changed heads, uncovered paths, or stale evidence. Update the ledger in the same work unit whenever migration status changes.

This ledger supplements, rather than replaces, the phase checklist and detailed review notes above. No merge authorization is implied.


### P1 runtime acceptance — executor process-tree cancellation (2026-12-15)

- [x] Re-inspected Local, Docker, bwrap, and macOS Seatbelt executor cancellation paths in the exact PR #119 candidate tree.
- [x] Confirmed Local already installs a process-group cancellation callback and has a Unix descendant-process regression test.
- [x] Confirmed Docker attempts to stop the named container on cancellation rather than only killing the Docker CLI process.
- [x] Found a gap in bwrap and Seatbelt: both set a process group and killed it on deadline, but ordinary caller cancellation used `exec.CommandContext`'s default direct-process termination. Descendant commands could outlive the canceled call.
- [x] Added process-group cancellation callbacks to both executors and Unix regression tests with fake wrappers that assert a delayed descendant cannot complete a side-effect marker after cancellation.
- [x] Published Draft PR [#120](https://github.com/thkx/loom/pull/120), based on verified PR #119 head `92cc393dfc86addc94d8600726071c6ba1106539`; the incremental scope is four executor paths.
- [x] First exact-head CI run `49467210200` exposed a contract mismatch in the new tests: process-group termination worked, but the executor surfaced `signal: killed` rather than normalizing caller cancellation to `context.Canceled`.
- [x] Corrected both executors to preserve captured output, terminate the process group, and return a cancellation error matching `context.Canceled`.
- [x] Fresh exact-head CI run `49467593328` passed all 8 jobs; exact candidate head and cumulative diff were rechecked. PR #120 remains Draft/unmerged.
- [ ] After CI, keep actual host-runtime acceptance separate: run bwrap on a supported Linux host and Seatbelt on macOS. The fake-wrapper regression proves process-group cleanup wiring, not the host sandbox's full isolation behavior.
- [ ] Windows process-tree termination remains a known limitation: current platform helper kills only the direct child; do not imply full descendant cleanup on Windows.

**P1 executor cancellation status: IMPLEMENTED / CI VERIFIED; HOST-RUNTIME ACCEPTANCE PENDING.** This closes a concrete unknown-side-effect boundary on Unix for bwrap and Seatbelt. It does not prove arbitrary external side effects are reversible or that uncooperative processes on every platform can be forcibly stopped.


### P1 runtime acceptance — durable queue through Worker and App (2026-12-15)

- [x] Confirmed PR #120 exact head `fffaae3e1fa18fb969cc5529b90f97ad62e4f9a3` passed all 8 CI jobs in run `49467593328`: Go checks (including race-enabled tests), Chromium E2E, and six platform cross-builds.
- [x] Updated the SHA-based branch ledger: PR #120 is now `VERIFIED_CANDIDATE`, not merely staged. Host-runtime acceptance on real Linux bwrap and macOS Seatbelt remains separate from fake-wrapper regression coverage.
- [x] Added Draft PR [#121](https://github.com/thkx/loom/pull/121), stacked on PR #120. It adds one deterministic end-to-end test covering SQLite reservation, Worker lease/claim, App `RunReservedTaskWithLease`, model invocation, persisted Job result/session events, and clean Worker shutdown.
- [x] PR #121 first CI run `49468165352` caught only gofmt import ordering in the new test; corrected in commit `292f5216e8c9b2c36f828c29f342c803eb361460`.
- [x] Fresh exact-head CI run `49468284269` passed all 8 jobs; final review confirms the PR adds exactly one acceptance test file and is based on the exact PR #120 candidate head. PR #121 remains Draft/unmerged.
- [x] Reviewed the existing failure/timeout/restart/reconciliation suites before adding more tests: Worker timeout and panic finalization, queued/claimed/running crash recovery, cross-process lease ownership, unknown tool-attempt replay, operator reconciliation, stale-generation decisions, and idempotent recovery-after-audit-write are already covered. No duplicate test PR opened.
- [ ] Live external-provider and real multi-agent acceptance remain separate gates; the new test uses a deterministic in-process model provider.

**Queue runtime acceptance status: END-TO-END TEST ADDED / CI VERIFIED.** This closes the gap between isolated SQLite/Worker/App tests and a single real-component queue-to-result path, but does not yet prove cross-process crash recovery under a live provider.


### P1 acceptance review — failure, timeout, restart, and unknown side effects (2026-12-15)

- [x] Reviewed the exact PR #121 candidate's surrounding test suites rather than assuming the new happy-path test covered failure modes.
- [x] Confirmed Worker tests cover runner error, panic, graceful shutdown, configured JobTimeout (including a runner returning nil after deadline), no claim after canceled startup, and lease release before error callbacks.
- [x] Confirmed queue/SQLite tests cover atomic one-shot claims, workspace scope, claimed/running finalization, terminal-state immutability, rollback on partial finalization failure, and bounded recovery scans.
- [x] Confirmed cross-process tests cover Worker claim/running ownership and recovery only after the owning process exits.
- [x] Confirmed EventLog/DAG/App tests cover unknown tool outcome fail-closed behavior, no replan around blocked steps, operator-only reconciliation with verification detail, multiple unresolved calls, prior-generation reconciliation, and restart-safe idempotent audit application.
- [x] Decision: do not add another overlapping test-only PR. The current missing evidence is host-runtime execution of bwrap/Seatbelt and real external-provider / multi-agent acceptance, not another copy of existing unit coverage.

**P1 recovery semantics status: EXISTING AUTOMATED COVERAGE REVIEWED / NO NEW DEFECT FOUND.** This is a source/test review conclusion, not a claim that every real provider or external side effect has been exercised.


### P1 host-runtime acceptance — bwrap and Seatbelt (2026-12-15)

- [x] Added Draft PR [#122](https://github.com/thkx/loom/pull/122), stacked directly on PR #120, with Linux-only real bubblewrap and macOS-only real `sandbox-exec` cancellation tests plus a dedicated host-runtime workflow.
- [x] Tests invoke each real sandbox's isolation self-check, cancel a command with a delayed descendant write, assert `context.Canceled`, and verify the delayed side effect never appears.
- [x] First host run `49473023898` exposed a workflow-probe typo (the probe invoked `true` without a PATH inside bubblewrap); it did not reach the Go test. The probe was corrected to invoke `/usr/bin/true`.
- [x] Ubuntu 24.04 runner's AppArmor unprivileged-user-namespace restriction is disabled only on the ephemeral CI runner before the real bwrap probe.
- [x] Latest host workflow `49473562554` passed both real-runtime jobs on exact PR #122 head `215a6a81b756ef2eee27f81589f26ef141c21499`: Ubuntu bubblewrap and macOS 15 Seatbelt.
- [x] Standard CI run `49473562664` passed all 8 jobs, including Go checks/race tests, Chromium E2E, and six platform cross-builds.
- [ ] Do not mark host-runtime acceptance complete until both actual host jobs pass. A successful cross-build or fake-wrapper test is not a substitute.

**Host-runtime status: REAL LINUX + MACOS EXECUTION VERIFIED / STANDARD CI 8 OF 8 PASSED.**


### P1 executor cancellation — final acceptance disposition (2026-12-15)

- [x] PR #120 process-group cancellation changes passed 8/8 CI.
- [x] PR #122 real bubblewrap and Seatbelt host-runtime jobs passed 2/2.
- [x] PR #122 standard CI passed 8/8 at exact head `215a6a81b756ef2eee27f81589f26ef141c21499`.
- [x] SHA ledger now records PR #120 and PR #122 as `VERIFIED_CANDIDATE`.
- [ ] Windows descendant-process termination remains a known direct-child-only limitation; no claim of cross-platform process-tree parity.
- [ ] The three PRs remain Draft/unmerged pending explicit review/approval. No merge to `main`.

**P1 executor cancellation status: VERIFIED ON LINUX + MACOS / WINDOWS LIMITATION DOCUMENTED.**


### P1.5 Multi-Agent execution — automated acceptance review (2026-12-15)

- [x] Reviewed the delegation Runtime scheduler and App child executor in the exact verified candidate tree.
- [x] Delegation plan creation is persisted before child launch; task and concurrency budgets are enforced before persistence/launch.
- [x] Terminal child reports are validated against durable child Job status; contradictory status/report combinations fail closed.
- [x] Parent/child result propagation has an App-level integration test; SQLite tests cover stable child identities, immutable terminal reports, and transaction rollback on identity conflict.
- [x] Cancellation tests cover no new scheduling wave after parent cancellation, persistence of in-flight cancellations, and waiting for active children to settle.
- [x] Recovery tests cover completed child result recovery after report/parent EventLog persistence failures, including fresh-process recovery and idempotent replay.
- [x] Unknown child tool outcomes remain blocked across processes; the child is not replaced or rerun until its EventLog outcome is reconciled.
- [x] Exact-head CI run `49473562664` passed all 8 jobs, including race-enabled Go tests, browser E2E, and six platform cross-builds. This is automated proof, not a live external-provider test.
- [ ] Live external-provider multi-agent acceptance remains outstanding; no external credentials were injected into this CI run.

**P1.5 status: AUTOMATED LIFECYCLE / CONCURRENCY / RECOVERY COVERAGE VERIFIED; LIVE PROVIDER ACCEPTANCE PENDING.**


### P0 artifact capture/read convergence — branch decision (2026-12-15)

- [x] Refreshed #28–#31 exact head SHAs and exact-head CI evidence. #29 and #31 each passed 8/8 on their own trees.
- [x] Verified #29's last-reference Blob GC, workspace artifact deletion, workspace purge ordering, rollback, concurrency, and opaque event provenance tests.
- [x] Verified #31's bounded read path checks size before loading the BLOB and verifies SHA-256; Search is workspace-scoped, metadata-only, result-bounded, and uses ASCII folding consistent with SQLite lower().
- [x] Confirmed #30's ReadArtifact implementation is byte-identical to #31; #31's search normalization is the consistent choice.
- [x] Confirmed #31 is not a strict continuation of #29: 9 commits ahead / 38 behind; its tree lacks #29's immediate transaction and workspace purge files.
- [x] Recorded #28–#31 dispositions in the SHA ledger: #28 accounted, #29 verified candidate, #30 superseded, #31 blocked pending port/rebase.
- [x] Ported the four #31 Read/Search files onto #29's exact head in Draft PR #123, then extended the candidate with Job/Step delete guards and purge-order regression coverage; current candidate is nine commits ahead / zero behind #29 and changes eight file paths.
- [x] Exact-head GitHub Actions run `49476359472` passed all 8 jobs: Go checks/race tests, native macOS tests, and six platform cross-builds.
- [x] Job/Step referential lifecycle policy chosen: keep the Artifact V1 schema free of Job/Step foreign keys, but install SQLite BEFORE DELETE guards on Jobs and Steps while refs exist. This preserves explicit artifact ownership without forcing a schema rebuild.
- [x] Workspace purge now deletes Artifact Refs/Blobs before Step/Job owner rows; regression coverage exercises a Step-linked artifact through purge.
- [x] Direct Job/Step deletion is rejected while refs exist; deleting the Artifact Ref releases the owner rows for deletion.
- [ ] Combined #29 + #106 integration must verify that SavePlan's removal of superseded pending/failed Steps fails closed when an Artifact Ref points to that Step; no dangling provenance may be allowed. Completed Steps are protected from SavePlan removal/rewrite; ResetSteps advances generation in place.
- [x] First lifecycle CI run `49477220009` stopped at the formatting gate only (one extra blank line); corrected the file. Latest exact-head CI run `49477470505` passed all 8 jobs (Go checks/race tests, native macOS, six platform cross-builds).

**P0 artifact status: READ/SEARCH + OWNER DELETE GUARDS VERIFIED ON #29 / EXACT-HEAD CI 8 OF 8 PASSED / #106 REPLAN INTERACTION CHECK OPEN.**


- [x] Artifact Step provenance contract decided for the current V4 slice: StepID means the stable logical DAG step slot, not a particular execution generation. EventID remains the optional finer-grained opaque event pointer. Consumers must not infer generation-level attribution from StepID or use it as an execution-attempt/replay identity.
- [ ] Exact Step-generation provenance is not supported. If a real capture caller requires it, add an explicit generation field through capture API, SQLite schema, read/search, and archive validation/export/import, with a deliberate archive version change. Do not infer it from the mutable current Step row.
- [ ] V4 export still requires a referenced logical Step row to exist. #106 SavePlan can delete superseded pending/failed Step rows; the new delete trigger makes that operation fail closed while a Ref exists. Verify this behavior in the eventual combined #29 + #106 candidate, including transaction rollback.

**Integration decision:** no speculative schema/archive change is needed to port Read/Search now. The current contract is intentionally logical-slot provenance, not exact-generation provenance.


### P0 Memory search-index convergence — Runtime-based candidate (2026-12-15)

- [x] Compared the two competing memory_index.go implementations: #106's writer reservation prevents concurrent append/rebuild races and stale snapshots; #29's bounded batches avoid loading the full event history into memory.
- [x] Combined both behaviors on an exact child of #106, without copying #29's divergent store.go, DAG, or App files.
- [x] Made projection replacement, FTS5 rebuild, metadata version update, and trigger restoration atomic in one SQLite writer transaction. On failure, the previous projection/index and maintenance triggers are restored by rollback.
- [x] Added regression tests for multi-Store concurrent appends/rebuilds, missing FTS entries, injected rebuild failure/trigger restoration, and 600-event batched rebuild.
- [x] Draft PR [#124](https://github.com/thkx/loom/pull/124) exact-head CI run [49480323792](https://github.com/thkx/loom/actions/runs/49480323792) passed 8/8: Go vet/race tests/build, Chromium browser E2E, and six platform cross-builds.
- [ ] Next: port the Artifact V1 schema and lifecycle into a Runtime-based candidate, then prove #106 SavePlan fails closed when a still-referenced Step would be removed. Do not merge #29/#123 wholesale.
- [ ] Reconcile remaining overlapping paths (store.go, DAG, App, CLI, CI) semantically; the Memory-index slice alone does not establish full branch convergence.

**P0 Memory index status: LOCKED + BATCHED + ATOMIC FTS REBUILD VERIFIED ON RUNTIME TREE / ARTIFACT INTEGRATION STILL OPEN.**


### P0 Runtime + Memory + Artifact convergence — verified candidate (2026-12-15)

- [x] Rebased the integration target conceptually onto PR #122's exact Runtime/host-runtime tree (`215a6a81b756ef2eee27f81589f26ef141c21499`), not the older PR #106-only base.
- [x] Semantically ported the Artifact V1 and Memory-index slices into Draft PR [#126](https://github.com/thkx/loom/pull/126), preserving Runtime generation fencing and trace-correlation behavior.
- [x] Reconciled `SavePlan` with Artifact's stable logical-Step provenance: changed definitions retain the StepID row and advance its generation; removing an Artifact-referenced Step fails closed and rolls back the transaction.
- [x] New DAG dependency writes use versioned JSON arrays across SaveStep, SaveStepAtGeneration, SavePlan, and definition-checked reset; legacy CSV rows remain readable.
- [x] Added regression coverage for Artifact provenance surviving a Step generation change and structured dependency IDs surviving definition-checked reset.
- [x] Exact PR #126 head `fcc67b21468270b5ee759d1040fb58d0204b6647`: standard CI run [49487109110](https://github.com/thkx/loom/actions/runs/49487109110) passed all 8 jobs (Go checks/race, Chromium E2E, six platform cross-builds).
- [x] Exact PR #126 head: real host-runtime run [49487109115](https://github.com/thkx/loom/actions/runs/49487109115) passed both Linux bubblewrap and macOS Seatbelt acceptance jobs.
- [x] SHA ledger refreshed: PR #125 is retained as a verified but superseded #106-based candidate; PR #126 is the current verified cumulative candidate (35 commits ahead / 0 behind its PR #122 base).
- [x] Scope review: Artifact V1 is currently a Store-level contract; App and CLI expose no Artifact capture/read workflow. Do not add speculative UI/CLI surfaces to the storage convergence PR. Track a deliberate user-facing capture/read workflow as a later product/API phase.
- [x] Broad automated cross-module regression matrix: exact-head Go vet + full race-enabled package test suite + CLI builds, Chromium browser E2E, six OS/architecture cross-builds, and real Linux/macOS sandbox host acceptance all passed. The Go job exercised the `loop`, `worker`, `dag`, `sqlite`, MCP, model, and execution packages.
- [ ] Remaining before mainline integration: complete live external-provider multi-agent acceptance with an explicitly configured provider/account, then perform final human acceptance. No external credentials are assumed by CI.
- [ ] Review the complete final diff and migration compatibility once more before any merge decision. All candidates remain Draft/unmerged pending explicit approval.

**P0 Runtime + Memory + Artifact status: CUMULATIVE CANDIDATE VERIFIED — 8/8 STANDARD CI + 2/2 REAL HOST SANDBOX ACCEPTANCE PASSED; AUTOMATED CROSS-MODULE MATRIX COMPLETE; LIVE EXTERNAL-PROVIDER ACCEPTANCE STILL OPEN.**


## 6.18 Current integration ancestry and repository inventory refresh (2026-12-15)

The latest ancestry check resolves an important question: PR #126 is not an isolated Artifact patch that bypasses the earlier PR #54 reliability reconciliation. Its base PR #122 is a strict descendant of the verified cumulative reliability candidate chain.

| Layer | Candidate | Exact head | Relationship / evidence |
|---|---|---|---|
| PR #54 reliability semantics reconciled onto #106 | #116 | `a77629644ed4eca5273c67d6b02a62012ea19471` | 21 source-only #54 commits were semantically reviewed; 32/32 shared-path review recorded; exact CI 8/8 |
| Bounded tool diagnostics | #118 | `a83b322202c55e9ea53143e819474881f09a8a77` | Descendant of #116; exact CI run `49464698932`, 8/8 |
| MCP duplicate-name lifecycle | #119 | `92cc393dfc86addc94d8600726071c6ba1106539` | Carries #118 plus isolated MCP cleanup; verified in the subsequent #120 lineage |
| Executor process-tree cancellation | #120 | `fffaae3e1fa18fb969cc5529b90f97ad62e4f9a3` | Based on #119; exact CI run `49467593328`, 8/8 |
| Real host sandbox acceptance | #122 | `215a6a81b756ef2eee27f81589f26ef141c21499` | Descendant of #118 by 23 commits / 0 behind; includes #119/#120 lineage; host CI run `49487109115`, 2/2 |
| Runtime + Memory + Artifact cumulative candidate | #126 | `fcc67b21468270b5ee759d1040fb58d0204b6647` | 35 commits ahead / 0 behind #122; standard CI 8/8 and real host-runtime 2/2 |

The direct #54-to-#126 graph remains divergent by commit ancestry (the candidate does not literally contain the 21 source commits). This is expected for the documented semantic-port strategy, not evidence by itself that the safety behavior is absent. The semantic reconciliation record for #116 explicitly accounts for the 21 #54-only commits and records the 32/32 shared-path review. The current #122 ancestry then carries that candidate forward. Do not replay the 21 commits wholesale.

Current repository inventory was refreshed directly from paginated GitHub listings:
- Open PRs: **104** (100 on page 1, 4 on page 2).
- Branches: **136** (100 on page 1, 36 on page 2).
- `main` remains at `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`.
- PR #126 remains Draft and unmerged. No merge or branch cleanup was performed.

**Decision:** continue treating PR #126 as the cumulative verified candidate. P0 is not globally complete: the full 104-PR / 136-branch inventory still contains historical and independent work not all semantically reconciled. The immediate candidate lineage is accounted for; remaining P0 work is the bounded classification of other potentially relevant open PRs, not a replay of the #54-only commits. Live external-provider acceptance and final user acceptance remain separate P1 gates.


## 6.19 Late generic Agent failure after Steer — safety gap found and patched (2026-12-15)

A final source-to-candidate check found that PR #113's stale-generation failure fence was not present in the PR #126 predecessor. The prior code fenced a steered generation only when the old Agent returned `ErrRecoveryBlocked`. A generic model/provider error can arrive after an earlier tool call in that same Agent run has already completed an external side effect; leaving the new generation Pending would permit automatic duplicate execution.

The relevant diff was checked directly:
- PR #113 changes `plugins/orchestrate/dag/dag.go` and adds `TestLateGenericErrorBlocksSteeredGeneration` in `dag_test.go`.
- The PR #126 predecessor still had the narrower `IsRecoveryBlockedError(errMsg)` condition and did not contain the regression test.
- The PR #113 fix was semantically ported (not cherry-picked wholesale) to the current cumulative candidate:
  - `dag.go`: every late error from an older generation after Steer fences the current Pending generation as recovery-blocked; the original error detail is retained safely.
  - `dag_test.go`: regression simulates one completed side effect followed by a generic provider error, then asserts the steered generation cannot execute again.

Current PR #126 head: `1c5f201b996ed89bd3e298094d9a77e36e5696f2` (37 commits ahead / 0 behind PR #122 base; 35 changed paths). Exact-head CI was triggered:
- Standard CI: run `49489659699` — pending at this update.
- Real host-runtime acceptance: run `49489659705` — pending at this update.

The predecessor head `fcc67b21468270b5ee759d1040fb58d0204b6647` had passed 8/8 standard CI plus 2/2 host-runtime jobs, but that evidence does **not** certify the new head. PR #126 remains Draft/unmerged and its ledger status is downgraded to STAGED until both new exact-head runs complete successfully. No merge to `main`.


## 6.20 Regression-test correction after CI feedback (2026-12-15)

The first PR #113 semantic-port test did not respect the current DAG's explicit Steer contract: `ResetPersistently` rejects a reset while the affected Step is Running. Exact-head standard CI exposed this immediately:
- Run `49489659699`: 7/8 jobs succeeded; Go race suite failed only at `TestLateGenericErrorBlocksSteeredGeneration`, because the test attempted to Steer a still-Running Step.
- The same head's real host-runtime acceptance run `49489659705` passed 2/2.
- Failure logs confirmed the issue is in the new test setup, not a production compile/vet failure.

Corrected the regression to model the supported sequence used by the existing late-completion tests: first persist a terminal result for the old generation, then Steer/reset to generation 1, then deliver the late generic provider error from the old in-flight execution. The production fence remains unchanged.

Corrected head: `9f8b98f524f65e76163992ace8fc6325ff897051`. The PR #126 API snapshot reflects this head; the connector had not yet returned a new pull_request workflow run at the time of this note. The prior failing run is not reusable evidence. Candidate remains STAGED pending fresh exact-head standard CI and host-runtime acceptance. Do not merge.


## 6.21 Memory import and Artifact product-surface boundary (2026-12-15)

The open-PR inventory identified a separate history-import stack. Its V2/V3 contracts have now been semantically ported into PR #126 alongside the Artifact V1 storage candidate:

- PR #10–#14 establish archive execution-mode isolation, archive-aware retention, Memory Export V3 provenance, streaming preflight validation, and transactional read-only history import.
- PR #27 adds the user-facing `loom memory import` CLI on top of PR #14; it requires an explicit existing destination workspace and delegates to the bounded spool/preflight/atomic apply path.
- PR #23 is an older divergent CLI candidate; its own PR notes say it is behind the current PR #14 importer and must not be merged independently.
- PR #24 separately hardens atomic export publication.
- PR #126 now contains the V2/V3 Store import, explicit-destination CLI, atomic V2/V3 export publication, archive-aware retention/recovery, and the Artifact V1/V4 storage contract. Artifact V4 remains a separate archive format; the current candidate still has no user-facing Artifact capture/read workflow.

**Decision:** retain V2/V3 as the explicit legacy Memory-history format and Artifact V4 as a distinct Artifact archive contract. The two formats share safety principles (bounded spool, complete preflight, same-spool replay, transactional apply) but are not conflated. PR #10–#14/#27/#24 source PRs remain open as provenance; no wholesale branch merge or source PR closure is performed.


## 6.22 Memory import integration and archive recovery safety (2026-12-15)

Semantically ported the PR #10–#14/#24/#27 history-import contracts into the current Runtime + Memory + Artifact cumulative candidate:
- Store.ImportWorkspace: bounded 512 MiB private spool, streaming preflight, same-spool replay/revalidation, explicit empty destination, global ID/orphan collision checks in bounded batches, transaction-scoped raw event + redacted projection writes, count verification, rollback on failure, and cancellation checks.
- loom memory import: requires explicit existing destination directory and archive path; Ctrl-C cancels the operation.
- Memory Export is now V3 and includes source execution_mode provenance. Imported jobs are always forced to archive, regardless of source mode/status.
- V2/V3 export preserves legacy dependency representation only when conversion from structured JSON dependency arrays is lossless; comma-containing dependency IDs fail closed.
- Memory Export file publication now uses a private synced temporary file and atomic no-replace publication.
- Archive-aware retention was already present; a new audit found crash recovery still mutated archive-mode Jobs. Both RecoverJob and database-wide Recover now filter to execution_mode='live'; regression tests assert archive history remains unchanged and live recovery still works.
- DAG construction rejects empty/whitespace/NUL Job and Step IDs and Job IDs containing the reserved colon delimiter. Import ownership lookup indexes for usage/decisions are present.

Current PR #126 head: fb5c983534307f906f6229c893a457711e6420e3, 55 commits ahead / 0 behind PR #122 base, 43 changed paths. Exact-head CI was automatically triggered:
- Standard CI: run 49491890391 — in progress at this update.
- Real host-runtime acceptance: run 49491890462 — queued at this update.

The previous corrected candidate head 9f8b98f524f65e76163992ace8fc6325ff897051 passed 8/8 standard CI and 2/2 host-runtime jobs. That evidence does not certify the current head. Current candidate remains STAGED until exact-head CI and host-runtime acceptance both pass. Draft/unmerged; no mainline merge.


## 6.23 Archive execution boundary closure (2026-12-15)

A cross-layer review found that Store import forced imported Jobs to execution_mode=archive, but the existing Worker queue path still selected Jobs by status alone. A crafted or historical archive retaining queued/claimed/running status could therefore have been scheduled or recovered. This is now closed across the full execution boundary:
- App.Resume/ResumeWithLease checks JobExecutionMode after the Job lock/lease is held; archive and unknown modes fail closed before loading Steps or writing recovery state.
- Queue listing, paged queue listing, legacy recovery listing, paged recovery listing, ClaimQueuedJob, StartClaimedJob, and Worker failure/cancellation finalizers all require execution_mode='live'.
- Per-Job and database-wide crash recovery are transactional and require execution_mode='live'.
- Added regression coverage for archive import → Recover → Resume rejection → retention, plus queue/claim/start/finalizer/recovery exclusion for archived queued/running Jobs.
- Memory V3 export/import now preserves optional event trace_id/span_id as well as execution_mode provenance. Prepared event writes retain trace fields and redacted search projection consistency.
- Ported PR #14 foreign-key pool checks, structured dependency format migration/round-trip/lossy-export tests, and large-archive benchmark harness. The performance workflow is manual-dispatch only to avoid running million-record profiling on every PR update.

Current PR #126 head: 48c8d187a04df09cb0d95431defc78a270084679. Exact-head CI/host acceptance run IDs are tracked in the branch ledger. Candidate stays STAGED until both pass. No merge to main.


## 6.24 Cross-module archive collision guard (2026-12-15)

The Memory/Artifact importer collision audit now includes the new Artifact provenance table. A historical Artifact ref may retain a Job ID even when the corresponding Job row is absent (for example, legacy/orphaned provenance). Importing a new Job with that ID would silently attach the old Artifact to a new history record. The shared bounded collision helper now checks artifact_refs.job_id alongside jobs, facts, usage, decisions, events, steps, and session_events; the single-ID guard matches. Added a rollback regression test proving the archive import rejects the collision without partially inserting the Job. Artifact V4 import uses the same shared helper, so both archive paths enforce the same identity boundary.

Current candidate PR #126 head: 6ac641fe3af030abc575153f9ced5209320fcb7c. Host-runtime acceptance is 2/2 success; standard CI is pending/in progress and remains the final gate for this code head. No merge.


## 6.25 PR #126 exact-head verification closure (2026-12-15)

The current cumulative candidate was rechecked directly against GitHub at head `5b3f8baf178f1dcd66314c425fdda2e7befd5ceb`:
- Base: PR #122 `215a6a81b756ef2eee27f81589f26ef141c21499`; compare is 101 commits ahead / 0 behind, with 58 changed files.
- Exact-head standard CI run `49497211081`: 8/8 jobs passed, including formatting, vet, full `go test -race ./...`, command builds, Chromium browser E2E, and six platform cross-builds.
- Exact-head host-runtime run `49497211390`: 2/2 jobs passed, including real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks.
- A final focused source review checked the shared Memory/Artifact Job-ID collision helper, Artifact V4's use of that helper inside its import transaction, workspace purge's fresh ownership snapshot and refs/blobs-before-owner deletion order, and SQLite foreign-key DSN/migration setup. No new blocking defect was found in those reviewed paths.
- The collision guard includes orphaned `artifact_refs.job_id` provenance, with a rollback regression test; a newly imported Job cannot silently inherit an old Artifact reference.

**Disposition:** PR #126 is now a `VERIFIED_CANDIDATE`, not merely STAGED. It remains Draft and unmerged. This status certifies the exact code candidate and the listed automated checks; it does not certify live external Provider/multi-Agent behavior, the complete Artifact user-facing capture/read product workflow, the full 104-PR/136-branch repository inventory, or final user acceptance. No PR was merged or closed and `main` was not changed.


## 6.26 Trace privacy and event replay identity hardening (2026-12-15)

The next dependency-ordered audit slice identified five source PRs not yet represented in the cumulative candidate: #107–#111. Their behavior/tests have now been semantically ported into PR #126 (not wholesale merged):

- #108: Trace API now drops payload-like and non-scalar attributes, redacts secrets in scalar strings, caps string values, sanitizes direct attribute-map mutations before export, and records stable error classes rather than raw provider/tool error text.
- #109/#111: Event replay rejects empty or duplicate tool-call IDs, duplicate attempt-start events, duplicate results/reconciliations, and attempts/results that reuse already resolved call IDs. This prevents ambiguous durable correlation from being treated as safe replay state.
- #107: legacy session-event migration is tested for repeated Open and for retry after explicit operator repair of duplicate sequence data; migration itself does not choose which ambiguous row to discard.
- #110: concurrent JobEnd calls are tested for a single terminal-write winner.

Current candidate: `c649ce1c678d71b443bdae34d81e2d2cca044147`, 109 commits ahead / 0 behind PR #122 base, 63 changed files. Exact-head standard CI run `49499622548` passed 8/8; exact-head host-runtime run `49499622516` passed 2/2 (Linux Bubblewrap and macOS Seatbelt). The complete race suite, Vet, command builds, Chromium E2E, and six platform cross-builds passed.

**Disposition:** PR #126 remains the cumulative `VERIFIED_CANDIDATE`, Draft and unmerged. Source PRs #107–#111 remain open for provenance; no source PR was closed or merged and `main` was not changed. Live external Provider/multi-Agent acceptance and final user acceptance remain outstanding.


## 6.27 Artifact lifecycle review (2026-12-15)

Completed a source-and-test review of the Artifact V1/V4 lifecycle on PR #126's exact candidate head `5d8539cb647975171f171912aefc5a3008e2a375`.

- Reviewed capture/root confinement, workspace/Job/Step/Event provenance, Blob deduplication and collection, owner-delete guards, read/search limits and isolation, V4 export snapshot/ordering/integrity, V4 preflight/reader/spool/import transaction, trace/span preservation, and workspace purge ownership/rollback.
- Reviewed the associated Artifact, V4 import/preflight/reader/spool, read/search, DAG lifecycle, and workspace purge regression tests.
- No confirmed correctness or security defect was identified in the inspected Artifact lifecycle paths.
- Explicitly retained boundaries: user-facing App/CLI capture/read workflow is not implemented; duplicate Ref IDs fail via uniqueness rather than retry-idempotent semantics; source review did not execute a fresh local test suite.
- Exact-head CI evidence remains valid: standard CI run `49501486649` success and Executor host runtime run `49501486604` success, both for `5d8539cb647975171f171912aefc5a3008e2a375`. No code changed during this review.

**Disposition:** Artifact V1/V4 lifecycle review is `REVIEWED` with no confirmed blocker in scope. PR #126 remains Draft/unmerged. This does not close repository-wide P0 integration, live Provider/multi-Agent acceptance, or final user acceptance. The separate #54/#106 three-way Git integration blocker remains open.


## 6.28 Memory import/export review progress (2026-12-15)

Started the dependency-ordered Memory V2/V3 import/export and retention audit. Review scope includes Store export/import/validation/redaction/retention, CLI import/export, atomic no-replace publication, and associated regression tests.

Two confirmed export/import compatibility defects have been corrected in PR #126:
- Export previously allowed a JSONL record larger than the importer's 8 MiB line bound. Export now uses a matching bounded writer and has a regression test.
- Export could emit malformed legacy Job identity (including an empty Job ID) that the importer rejects. Export now rejects invalid Job/Step/Event identities and event timestamps/sequences, rejects NUL workspace IDs, and maps empty derived session Job IDs to SQL NULL. Regression coverage was added.

Latest code head: `c7851b3622633dd75ea719a96e54fb07f0c06d88`. Exact-head standard CI run `49538216301` was pending and host-runtime run `49538216677` was in progress when this update was written. Superseded-head runs were cancelled and are not reusable evidence.

**Remaining open parity:** the importer additionally limits total archive size to 512 MiB, total records to 1,000,000, and retained identities to 64 MiB aggregate / 1 KiB per field. The exporter does not yet enforce all those same bounds. Memory import spool cleanup also does not surface deferred Close/Remove errors. Do not mark the Memory review complete until the parity gap is resolved and exact-head CI/host-runtime both pass.

PR #126 remains Draft/unmerged. The separate P0 #54/#106 three-way Git integration blocker remains open.


## 6.29 Memory import/export parity hardening (2026-12-15)

Continued the Memory V2/V3 audit and closed the previously identified exporter/importer resource-bound mismatch in the current code candidate.

- Export now enforces the importer's 8 MiB per-record limit, 512 MiB total archive limit, 1,000,000-record limit (including the header, excluding the checksum trailer, matching the validator), and identity budget (1 KiB per retained identity field / 64 MiB aggregate).
- The total archive bound includes the checksum trailer. The data-record counter uses the importer's same header-inclusive count semantics.
- Export validates workspace, Job, Step and Event identity constraints and rejects oversized retained identities rather than emitting an archive that import preflight will reject.
- Added focused tests for the total-byte writer, maximum record count and identity-field budget, alongside the earlier oversized-record and malformed-Job regressions.
- Import spool cleanup now reports Close and Remove errors instead of silently discarding them; cleanup failures are joined with the primary operation error and do not get reported as success.
- This remains a source-level change pending exact-head CI. Do not mark Memory review complete until standard CI and Executor host runtime acceptance both pass on the same final SHA, and the remaining retention/import/export tests and CLI atomic publication paths are reviewed.

Latest code candidate: `97b762bb2d8036c5fa14d9d9f1a7b7edbdd1bfd7` (PR #126, 125 commits, 64 changed paths; Draft/Open/unmerged). Exact-head CI run `49538815348` and host-runtime run `49538815309` were pending at the time of this update. Earlier-head successes/cancellations are not substitutes for exact-head evidence.

Repository-wide P0 remains `IN_PROGRESS`: the #54/#106 real Git three-way integration workspace is still unavailable. No PR or main branch was merged.


## 6.30 Strict Memory archive decoding and CLI publication coverage (2026-12-15)

Further review found that duplicate JSON keys were rejected, but unknown JSON fields were still silently ignored by the default `encoding/json` decoder. This could make an older importer appear to succeed while discarding fields from a newer/extended archive.

- `decodeMemoryImportJSON` now uses `json.Decoder.DisallowUnknownFields` after the duplicate-key scanner, and confirms there is no second JSON value.
- Added regressions for unknown top-level and nested Job fields.
- Export now also rejects an invalid stored `execution_mode` instead of producing a V3 archive the importer will reject.
- Fixed the Memory import CLI success message to emit a real newline.
- Added atomic export publication tests: complete-file publication, no overwrite, cleanup after writer failure, and concurrent publication with exactly one winner.

Latest code candidate: `94390b04c80434f8b0252201e58c23a2d1fbef6a` (PR #126, 133 commits, 64 paths, Draft/Open/unmerged). The most recent CI/host runs observed so far were attached to the superseded parent candidate `941a714f7eab24f2c9bc41d2a8bee21e95afe0c7`; those are not valid verification for the latest SHA. Await exact-head CI and host-runtime runs before closing this review.


## 6.31 Memory import commit-outcome cleanup fix (2026-12-15)

Memory import review identified a commit-outcome ambiguity: deferred temporary-spool cleanup ran after the SQLite transaction had committed, so a Close/Remove error could be returned even though imported rows were already durable. The implementation now closes/removes the spool before commit, while retaining deferred cleanup as a fallback for pre-commit error paths. Cleanup failure therefore aborts before commit instead of reporting a false failed import after durable success.

- Code commit on PR #126: `1e544ba01cb0516e376ca0b002cd444738a00b7f`.
- Exact-head CI and host-runtime verification are pending; no test pass is claimed.
- Memory review remains IN PROGRESS. Remaining checks include V2/V3 round trips, collision/rollback paths, retention lifecycle, CLI path/flag behavior, and exact-head verification.
- PR #126 remains Draft/Open/unmerged. No source PR or main branch was merged.


## 6.32 Protect failed single-Agent replay history from retention (2026-12-15)

A Memory retention audit found that `Resume` accepts failed live Jobs, and the no-DAG-step single-Agent resume path loads/replays persisted Session Events. The prior retention predicate protected only running Jobs and Jobs with unfinished Steps, so a failed single-Agent Job with no Step rows could lose the exact event history needed for explicit Resume.

- Changed live-job pruning eligibility: only `done` or `cancelled` Jobs with no unfinished Step rows are eligible. Queued, claimed, running and failed live Jobs remain protected. Archive Jobs retain their separate historical retention policy.
- Added a regression fixture for a failed Job with no Steps and verified its Session Event remains after pruning.
- Code commits: `5d32404bbb04e476a3cb14d2565d3f369a9e26be`, `a08f740fb9a87e9294d9915d504b00a20270c7ca`.
- Corrected gofmt-only CI failure in `memory_export_test.go` at `66599f17e0b525603688171a1337e150106212ff`.
- Latest candidate `a08f740fb9a87e9294d9915d504b00a20270c7ca`: Standard CI run `49541273510` in progress; Host Runtime run `49541273404` queued/in progress. Exact-head verification remains open.
- Memory review remains IN PROGRESS. PR #126 remains Draft/Open/unmerged; no source PR or main branch was merged.


## 6.33 Runtime cancellation and Memory validator test follow-up (2026-12-15)

The latest integration verification exposed and resolved several test-harness issues; the findings are recorded separately so a failed check is not mistaken for a production-code regression.

- `TestExportWorkspaceRejectsInvalidExecutionMode` held a dedicated SQLite connection while calling `ExportWorkspace`. The exporter needed a pool connection, so the test could deadlock a single-connection pool. The fixture now closes its dedicated connection before export.
- The first real macOS Seatbelt cancellation run reported a delayed descendant side effect. The host test originally cancelled after only the parent shell's start marker, before proving that the background child had been created. Both Seatbelt and Bubblewrap acceptance tests now wait for the descendant PID file before cancellation. On exact code SHA `81c4856cdb1eb49dae13f2af5876b8dd426ae9df`, both real host-runtime checks passed.
- The first full Race run then reached the Memory tests and found that unknown-field fixtures were incorrectly grouped under a duplicate-key error assertion. The fixtures were separated into a dedicated unknown-field rejection test.
- Follow-up CI caught a formatting-only extra blank line, then an accidentally removed invalid-UTF8 fixture, then an unused fixture variable. These test-only issues were corrected in the current candidate; no production Memory importer logic was changed by those corrections.
- Current code candidate: `7d1d82a319ee081a0c36760a0c0dd0773391890c` (PR #126, Draft/Open/unmerged).
- Exact-current-head Standard CI run `49545987318` is pending and host-runtime run `49545986719` is queued. Do not reuse the previous SHA's successful host-runtime result as proof for the current SHA.
- PR #126 remains unmerged; PR #112 remains Draft/Open; main is unchanged.

Memory review remains IN PROGRESS until exact-current-head Standard CI and host-runtime checks complete and the remaining V2/V3, collision/rollback, retention and CLI path review is closed.


## 6.34 Exact-head Standard CI closure; macOS host check pending (2026-12-15)

- Current PR #126 code SHA: `7d1d82a319ee081a0c36760a0c0dd0773391890c`.
- Exact-head Standard CI run `49545987318` completed successfully: changed-Go formatting, `go vet ./...`, full `go test -race ./...`, command builds, all six cross-builds, and Chromium browser E2E passed.
- Exact-head Executor host-runtime run `49545986719`: Linux Bubblewrap descendant-cancellation check passed; macOS Seatbelt job remains queued.
- The same real Seatbelt and Bubblewrap checks passed on prior SHA `81c4856cdb1eb49dae13f2af5876b8dd426ae9df`, but the current SHA's macOS job must complete before recording exact-head two-platform host-runtime acceptance.
- PR #126 remains Draft/Open/unmerged. PR #112 remains Draft/Open/unmerged. Main and all source PRs remain unchanged.
- Memory import/export review remains IN PROGRESS pending the exact-head macOS host-runtime result and remaining V2/V3/collision/rollback/retention/CLI review closure.
- Repository-wide P0 #54/#106 real Git three-way integration remains IN_PROGRESS; this candidate's green Standard CI does not close that separate ancestry/integration requirement.


## 6.35 Recheck PR #54 / #106 ancestry and semantic-port boundary (2026-12-15)

GitHub compare metadata was re-read to keep the P0 integration blocker concrete:

- Compare base `feat/eventlog-trace-correlation` (PR #106 head `74d05b71c234452317ae533423a0d18894caba72`) against head `integration/multi-agent-runtime-20261210` (PR #54 head `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`): **diverged**, 21 commits ahead on the PR #54 side and 900 behind, with merge base `0d3a7dc74cae36f22169865cf7f809123284f276`. GitHub reports 12 changed paths in the comparison.
- PR #116 candidate branch `integration/pr54-pr106-review-candidate-32` is exactly one commit ahead of PR #106 head `74d05b71...`, with 12 changed paths. This is a semantic-port/review candidate, not a merge of the original PR #54 branch.
- The raw #54-vs-#106 divergence and the one-commit #116 semantic candidate are distinct provenance facts. The 32/32 shared-path review and prior CI do not substitute for a real Git three-way merge-tree/reconciliation check.
- Do not close P0 based on PR #116 or PR #126 mergeability. A safe Git workspace capable of producing and testing the real three-way integration is still required.
- No PR was merged; PR #54, #106, #116, #126 remain open/draft as applicable; main is unchanged.


## 6.36 Exact-head CI and two-platform Host Runtime acceptance passed (2026-12-15)

- Current PR #126 code SHA remains `7d1d82a319ee081a0c36760a0c0dd0773391890c`.
- Standard CI run `49545987318`: **SUCCESS** — formatting, Vet, full Race suite, command builds, six cross-builds, and Chromium browser E2E all passed.
- Executor host-runtime run `49545986719`: **SUCCESS** — real Linux Bubblewrap and real macOS Seatbelt isolation/descendant-cancellation checks both passed on the same exact code SHA.
- The temporary SQLite test-connection deadlock and the host-test startup race were corrected; the final exact-head suite passed without weakening runtime assertions.
- PR #126 remains Draft/Open/unmerged, mergeable=true, 146 commits / 67 changed files. Do not merge without user approval.
- PR #112 remains Draft/Open/unmerged with updated plan/review records. Main remains unchanged.
- This closes the current code-candidate CI/host-runtime gate only. P0 #54/#106 real three-way integration remains IN_PROGRESS; real Provider/multi-Agent scenario and final user acceptance remain separate.


## 6.37 Memory archive contract code review closed (2026-12-15)

- The final Memory import/export source and test pass is complete for the archive contract: V2/V3 compatibility, strict JSONL validation and resource bounds, destination collision/orphan checks, transaction rollback, preflight/apply digest consistency, raw-event plus redacted-projection consistency, retention behavior, and CLI argument/path/publication behavior.
- No additional confirmed correctness defect was found in this review pass. Detailed evidence and explicit limitations are recorded in `docs/reviews/MEMORY_IMPORT_EXPORT_REVIEW_PROGRESS_2026-12-15.md`.
- P2 Memory archive contract code review: **REVIEWED**. This does not mean overall Memory/product acceptance is complete; real Provider behavior, multi-Agent workflow acceptance and user acceptance remain separate.
- Exact evidence: code SHA `7d1d82a319ee081a0c36760a0c0dd0773391890c`; Standard CI `49545987318` SUCCESS; Host Runtime `49545986719` SUCCESS (real Seatbelt + Bubblewrap).
- P0 #54/#106 real Git three-way integration remains IN_PROGRESS. PR #126 and PR #112 remain Draft/Open/unmerged; main unchanged.


## 6.38 PR #116 path-coverage audit: semantic candidate is partial (2026-12-15)

A fresh filename-set and Git tree-blob comparison of the current PR heads clarifies the exact scope of the #116 candidate:

- PR #54 changes 55 paths; PR #106 changes 65 paths; 32 paths are changed by both branches.
- The final branch trees have different blob contents for all 32 shared changed paths.
- PR #116 changes 12 paths and touches only **8 of those 32 shared paths**. The other 24 shared paths still have the PR #106 blob at the candidate head; their PR #54 versions have not been reconciled by #116.
- Of the 23 paths changed only by PR #54 relative to PR #106's changed-path set, 15 already have identical final blobs on both branch heads. Eight have different/missing final blobs on the #106 head: `.github/workflows/ci.yml`, `go.mod`, `go.sum`, `plugins/orchestrate/dag/resume_replay_test.go`, `plugins/orchestrate/intent/intent.go`, `plugins/orchestrate/loop/app_acceptance_test.go`, `plugins/orchestrate/loop/app_resume_terminal_test.go`, and `plugins/orchestrate/loop/app_resume_workspace_test.go`. PR #116 carries the three DAG/resume test files with the PR #54 blob; it does not touch the other five divergent paths.
- PR #116 also includes 1 PR #106-only changed path. Filename coverage alone is not semantic proof; tree blob IDs establish which exact file contents currently differ.
- The earlier raw compare remains: PR #54 is 21 commits ahead / 900 behind PR #106 at merge base `0d3a7dc74cae36f22169865cf7f809123284f276`.
- P0 remains IN_PROGRESS. Next safe step is a semantic review of the 32 divergent shared files and the five additional divergent files, then an actual Git three-way merge-tree in an isolated Git workspace. Do not merge PR #116/#126 or close source PRs as a substitute.


## 6.39 PR #126 cumulative candidate provenance map (2026-12-15)

A Git tree blob comparison was also run for PR #126 code HEAD `7d1d82a319ee081a0c36760a0c0dd0773391890c` against the PR #54 and PR #106 branch heads:

- Across the 32 paths changed by both source PRs and having different final blobs on the source heads, PR #126 currently matches the PR #106 blob on 18 paths and contains a third, cumulative integration version on 14 paths. It matches the raw PR #54 blob on none of those 32 paths.
- For the eight PR #54-only changed paths whose final blobs differ or are missing on #106, PR #126 carries the #54 versions of the three new DAG/resume tests, retains the #106 versions of `go.mod`, `go.sum`, `intent.go`, and `app_acceptance_test.go`, and has a distinct CI workflow blob.
- This is useful provenance evidence: PR #126 is a cumulative #106-based semantic integration candidate with explicit custom merges, not a raw branch merge or a direct PR #54 cherry-pick.
- The 14 custom shared-path blobs still require semantic audit against both source versions. Prior Runtime/EventLog/Replay/Trace and Memory reviews cover many relevant behaviors, but the file-level provenance map is not itself proof that every PR #54 behavior is retained.
- P0 remains IN_PROGRESS until the remaining semantic reconciliation is documented and a real isolated Git three-way merge-tree is executed. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main unchanged.


## 6.40 PR #126 custom shared-blob semantic audit — core runtime paths (2026-12-15)

A source-level comparison was performed for the first seven priority custom shared-path files, reading the PR #54 source branch, PR #106 source branch, and PR #126 cumulative candidate rather than relying on blob IDs or marker searches alone.

Reviewed files:
- `kernel/eventlog/replay.go`
- `kernel/session/loop.go`
- `plugins/orchestrate/dag/dag.go`
- `plugins/orchestrate/loop/app.go`
- `plugins/orchestrate/loop/app_reconcile.go`
- `plugins/store/sqlite/store.go`
- `cmd/loom/main.go`

Key reconciliation results:
- Replay: PR #54's older replay implementation does not include the later PR #106 sequence-continuity check, interrupted-tool-round rejection, accepted-model-call/tool-availability semantics, or unsupported-event-kind fail-closed handling. PR #126 retains those PR #106 semantics and adds stricter validation for duplicate model tool-call IDs, duplicate attempt-starts, duplicate tool outcomes/reconciliations, and invalid event ordering. No source behavior regression was confirmed in this comparison.
- Session tool execution: PR #54's implementation is materially smaller. PR #106 adds bounded parallel tool batches (drain the in-flight batch before starting another), panic-to-unknown-outcome handling, and prevents later batches from starting after an error/unknown result. PR #126 retains these protections. Durable attempt-start-before-invocation and unknown-outcome-on-result-persistence-failure remain present.
- DAG: PR #54 includes atomic pending-step claiming (`TrySetRunning`) and attempt-oriented session identity; PR #106 introduces generation-fenced transitions and durable Steer reset/recovery. PR #126 retains the generation fence and the pending-step claim path, and adds definition-checked reset integration with SQLite. The custom PR #126 change broadens the stale-generation error fence: any late error after Steer blocks the newer generation, not only errors already classified as recovery-blocked. This is conservative and closes the case where a provider/model error follows an earlier successful side effect.
- App Resume: PR #126 adds execution-mode checks under the Job lock, rejects archive/unknown modes, and returns a durable terminal result for already-done Jobs while refusing cancelled Jobs. This composes the Memory archive boundary with the existing Resume/recovery flow.
- Operator reconciliation: PR #126 resolves the session ID using the persisted Step generation, so inspection/reconciliation addresses the exact generation history rather than a stale pre-generation identity.
- SQLite Store: PR #126 combines the generation high-water ledger and generation-aware Step writes with versioned JSON dependency encoding/legacy CSV reads, archive execution-mode migration and filters, Artifact schema initialization, transactional live-only crash recovery, and definition-checked Step reset. SavePlan preserves a stable StepID row when its definition changes, advances generation, and keeps Artifact provenance attached to the logical slot; removal of referenced Steps is rejected by the Artifact guard. These are intentional cross-feature integrations, not raw PR #54 or #106 file copies.
- CLI: PR #126 extends the Memory command dispatch with import and uses atomic no-replace export publication. The reviewed changes are additive to the existing command surface.

Disposition: **the seven core custom paths have been semantically reconciled at source level; no confirmed correctness blocker was found in this subset.** This is not the end of the 14-file audit: the remaining custom shared paths and all relevant test-only divergent paths still need review. No local Git three-way merge-tree has been executed, so P0 remains IN_PROGRESS. PR #126 exact-head Standard CI `49545987318` and Host Runtime `49545986719` are SUCCESS on `7d1d82a319ee081a0c36760a0c0dd0773391890c`; those checks do not replace the outstanding three-way integration or live Provider/multi-Agent acceptance.

PR #126 and PR #112 remain Draft/Open/unmerged; main unchanged.


## 6.41 PR #126 custom test-path reconciliation (2026-12-15)

Completed source/test-inventory comparison for the seven custom test blobs paired with the core paths reviewed in §6.40:

- `kernel/eventlog/replay_test.go`: PR #126 retains the PR #106 cancellation/sequence/parallel-reconciliation/unknown-event regressions and adds duplicate start/result, late attempt-start, duplicate tool-call ID, and empty tool-call ID cases.
- `kernel/session/tool_attempt_test.go`: retains cancellation-before-launch, durable attempt-start, panic/error unknown-outcome, bounded-batch sibling-drain/queued-call-stop, and trace-error coverage; PR #126 adds diagnostics preservation for unknown outcomes.
- `plugins/orchestrate/dag/dag_test.go`: retains dependency revalidation, persistence failure, parallel sibling, panic/replay failure, generation fence, Steer/completion barrier, and stale success/unknown-outcome coverage. It adds the generic late-error fence and invalid Job/Step identity tests.
- `plugins/orchestrate/dag/unknown_tool_recovery_test.go`: retains the two base unknown-outcome recovery tests and the PR #106 stale-generation replay uncertainty test.
- `plugins/orchestrate/loop/app_joblock_test.go`: retains process lock acquire/release behavior and PR #106 lease ownership validation.
- `plugins/orchestrate/loop/app_steer_test.go`: combines atomic reset/rollback and replan transition tests, and adds rejection while an Agent call is in flight.
- `plugins/store/sqlite/dag_plan_atomic_test.go`: preserves atomic plan and completed-step invariants, adds the missing-plan-row check and running-Step reset rejection. PR #54's prior explicit changed/reintroduced-StepID generation test is not present under the same name in the candidate file; the new Store implementation uses a durable `dag_step_generations` high-water ledger and stable logical StepID rows. This test-case relocation/equivalence is flagged for a focused follow-up search rather than assumed covered solely from implementation markers.

This completes the source-level inventory of all fourteen custom shared-path blobs (seven core implementation files and seven paired test files). No additional concrete code defect was established in this pass. One explicit regression-test-equivalence question remains around the PR #54 changed/reintroduced StepID generation test and the new ledger/stable-slot semantics; it must be resolved before declaring the semantic audit fully closed.

P0 remains IN_PROGRESS for that test-equivalence check and the still-unexecuted isolated Git three-way merge-tree. Exact-head CI evidence remains Standard CI `49545987318` SUCCESS and Host Runtime `49545986719` SUCCESS on code SHA `7d1d82a319ee081a0c36760a0c0dd0773391890c`. No PR/main merge was performed.


## 6.42 Close StepID reuse regression-test gap (2026-12-15)

The follow-up search found that the new Artifact lifecycle test covered a stable logical StepID across a changed definition, but did not explicitly cover deletion followed by reintroduction of the same StepID. The older PR #54 test `TestSavePlanPreservesGenerationAcrossChangedAndReintroducedIDs` was therefore not treated as equivalent coverage.

Added a focused regression test to PR #126:
- Test: `TestSavePlanPreservesGenerationWhenStepIDIsRemovedAndReintroduced` in `plugins/store/sqlite/dag_plan_atomic_test.go`.
- It saves generation 0, removes the non-terminal StepID from the active plan, reintroduces that ID with a new definition, asserts generation 1 and pending state, then verifies a stale generation-0 write is rejected.
- Code commit / current candidate SHA: `f859813813d96d6d41ba55a72a3435adbc27cae0`.
- Exact-head Standard CI run `49552907663` is in progress; Host Runtime run `49552907608` is queued. The previous SHA's green CI must not be reused as proof for this new head.

This closes the identified test-equivalence gap at source level, pending exact-head CI. P0 still requires an actual isolated Git three-way merge-tree. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main unchanged.


## 6.43 Reconcile the five divergent PR #54-only paths (2026-12-15)

Completed source-level comparison of the remaining five paths that differ between the PR #54 and PR #106 branch heads but were not touched by PR #116:

- `.github/workflows/ci.yml`: PR #54's workflow is a narrower predecessor (no browser E2E job and only a subset of PR branch patterns). PR #106 adds Chromium onboarding E2E and broader feature/bugfix/test branch triggers. PR #126 retains the PR #106 test jobs and patterns, and adds the `integration/runtime-*` trigger needed by the cumulative runtime candidate. No PR #54-only validation job was dropped.
- `go.mod` / `go.sum`: PR #54 lacks `github.com/santhosh-tekuri/jsonschema/v6` and `golang.org/x/text`; PR #106 adds these for the schema validation path. PR #126 matches PR #106 for both dependency files. This is required dependency retention, not accidental dependency drift.
- `plugins/orchestrate/intent/intent.go`: PR #54 has the basic classifier; PR #106 adds `ClassificationTrace` and `ClassifyWithTrace`, preserving the successful fallback request/response so its token usage can be attributed to the owning Job. PR #126 matches PR #106 and retains this accounting behavior.
- `plugins/orchestrate/loop/app_acceptance_test.go`: PR #54 adds the parent/child delegation integration acceptance test. PR #106 extends the same test with persisted parent/child TraceID correlation and restart durability checks. PR #126 matches PR #106, so the PR #54 delegation assertions are present along with the later trace assertions.

Disposition: all five remaining divergent #54-only paths are semantically accounted for in PR #126. Together with §6.40–6.42, source-level semantic reconciliation now covers the 14 custom shared paths and the five divergent #54-only paths. No confirmed behavior loss or new correctness defect was found in these comparisons.

P0 is still **IN_PROGRESS**: this source-level audit does not replace a real isolated Git three-way merge-tree. Host Runtime retry for exact code SHA `f859813813d96d6d41ba55a72a3435adbc27cae0` is now running after the first macOS Seatbelt job was cancelled; Linux Bubblewrap passed again. Standard CI on the same SHA is SUCCESS. Do not infer macOS Seatbelt success until its rerun concludes.


## 6.44 Actual isolated Git three-way merge-tree and conflict reconciliation (2026-12-15)

A real, read-only `git merge-tree --write-tree` was executed on an ephemeral GitHub Actions Ubuntu runner with full repository history. This is the first actual Git merge-tree evidence for the PR #54 / PR #106 source branches; prior file/Blob comparisons were not represented as a merge-tree run.

Exact inputs:
- PR #54 branch `integration/multi-agent-runtime-20261210`: `158c74cd2254358f90f14c7b26f0dd72aef8ec6b`.
- PR #106 branch `feat/eventlog-trace-correlation`: `74d05b71c234452317ae533423a0d18894caba72`.
- Git merge base: `0d3a7dc74cae36f22169865cf7f809123284f276`.
- Diagnostic workflow run: `49569612270`; job: `PR54 PR106 three-way merge-tree audit`.
- The merge-tree output tree ID is `92abfadd460d4b917141bffeaed82dbe39ccb7c7`. It contains unmerged stages and is not a clean merge result.

Git reported content conflicts in exactly eight paths:
1. `plugins/orchestrate/dag/dag.go`
2. `plugins/orchestrate/dag/dag_test.go`
3. `plugins/orchestrate/loop/app.go`
4. `plugins/orchestrate/loop/app_reconcile.go`
5. `plugins/orchestrate/loop/app_tool_reconcile_test.go`
6. `plugins/store/sqlite/dag_plan_atomic_test.go`
7. `plugins/store/sqlite/job_result_test.go`
8. `plugins/store/sqlite/store.go`

Conflict resolution accounting against PR #126:
- Six implementation/test paths already received direct source-level reconciliation in §6.40–6.42: DAG implementation/tests, App, reconciliation implementation, atomic plan tests, and SQLite Store. PR #126 carries deliberate custom integration blobs for these paths.
- `app_tool_reconcile_test.go`: PR #126 intentionally selects the PR #106 version. It retains PR #54's unknown-tool reconciliation, current-generation session, lock ownership, and explicit verification cases, and adds prior-generation-after-Steer plus stale-execution reconciliation tests (verified prior final answer, safe retry, unresolved-attempt gate, idempotency, append-before-step-write recovery, and no reapply after generation advance).
- `job_result_test.go`: PR #126 intentionally selects the PR #106 version. It retains durable result snapshots and invalid-persisted-JSON checks, renames the terminal overwrite test without weakening its contract, and adds the required failed-Job Resume-to-done transition test absent from PR #54's older version.

The other merge-tree auto-merged path `plugins/orchestrate/loop/app_steer_test.go` was not reported as a content conflict; its candidate test coverage was already inspected in §6.41.

Disposition: the actual Git conflict set is now known, and all eight conflicted paths have an explicit PR #126 resolution rationale backed by source/test comparison. The merge-tree output itself is not applied to any branch; PR #126 remains the semantic integration candidate. The first diagnostic workflow revision had shell-summary quoting defects and is not used as evidence; corrected workflow commit `a08ec5f040febaf25d86930514d8ab2872ccb205` produced the above artifact and conflict inventory.

Scope boundary: this closes the immediate PR #54/#106 three-way source-conflict audit, not the entire repository-wide P0 inventory of historical/independent PRs. PR #126 still requires exact-head CI/Host Runtime after the workflow-only update, and remains Draft/Open/unmerged. No source PR or `main` was merged.


## 6.45 Exact-head verification after merge-tree audit workflow correction (2026-12-15)

Candidate head: `a08ec5f040febaf25d86930514d8ab2872ccb205` (workflow-only correction to the read-only merge-tree audit job).

- Standard CI run `49569612270`: all nine jobs SUCCESS, including Go vet/race tests, Chromium browser E2E, six cross-builds, and the PR #54/#106 merge-tree audit job.
- The merge-tree job successfully fetched both source branch heads, computed the merge base, executed `git merge-tree --write-tree`, and uploaded the full output artifact (ID `16894557980`). The merge-tree itself reports eight content-conflict paths; job SUCCESS means the diagnostic ran and preserved the conflict output, not that the branches merge cleanly.
- Host Runtime run `49569612160`: Linux Bubblewrap SUCCESS. The first macOS Seatbelt job was cancelled (not a test failure); an individual rerun was accepted and is queued as job `152659881311`. Do not mark macOS acceptance complete until that rerun finishes.
- PR #126 remains Draft/Open/unmerged. PR #112 remains Draft/Open/unmerged. Main unchanged.

The immediate #54/#106 source-conflict reconciliation is complete at the candidate-review level. The overall repository-wide P0 phase remains IN_PROGRESS because the wider historical/independent PR inventory and final candidate/user review are not yet closed. Live external Provider and real multi-Agent product acceptance remain separate gates.


## 6.46 Repository-wide branch and PR provenance snapshot (2026-12-15)

A complete read-only enumeration was performed through GitHub REST pagination:

- Branches: **136** total (page 1: 100; page 2: 36).
- Pull requests: **126** total (page 1: 100; page 2: 26).
- PR states: **104 open**, **22 closed** (including **4 merged**), **4 merged total**, and **18 closed-unmerged** in this snapshot.
- Every one of the 126 PRs maps to a distinct current branch head.
- The remaining refs are nine non-main branches without a direct PR head, plus `main`. These are not automatically obsolete: some may be base branches, test/provenance anchors, or unsubmitted work.
- Exact branch-head SHAs, PR numbers, open/closed/draft state, and base-branch relationships are recorded in [`docs/reviews/BRANCH_LEDGER_2026-12-15.md`](reviews/BRANCH_LEDGER_2026-12-15.md).

The ledger is intentionally descriptive. Of the 22 closed PRs, 4 are merged and 18 are closed-unmerged; no branches were deleted or PRs closed/merged as part of this ledger update. Branch retirement requires a separate ancestry/tree comparison against the chosen cumulative candidate. In particular, stacked bases must not be treated as independent features or discarded based only on branch age/name.

Current candidate verification correction:
- PR #126 remains Draft/Open/unmerged at `a08ec5f040febaf25d86930514d8ab2872ccb205`.
- Standard CI `49569612270` is SUCCESS.
- Host Runtime run `49569612160`: Linux Bubblewrap SUCCESS; macOS Seatbelt's initial job was cancelled, and its individual rerun is queued (job `152659881311`). This is an incomplete gate, not a code failure and not a pass.
- PR #112 remains Draft/Open/unmerged; the branch ledger is committed on its documentation branch. Main remains unchanged at `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`.

Disposition: repository-wide branch/PR provenance has now been enumerated and recorded. P0 still requires classifying the nine non-main refs without direct PR heads and reviewing whether each closed/open source branch's content is present in or superseded by the cumulative candidate. This inventory is not semantic integration acceptance.


## 6.47 Historical no-direct-PR branch classification and recovered archive-export regression (2026-12-15)

The nine non-main branches without direct PR heads were individually compared against the cumulative candidate and classified in `docs/reviews/BRANCH_LEDGER_2026-12-15.md`. The classification distinguishes:
- ancestor refs already included in candidate history;
- exact aliases of existing baseline/PR heads;
- feature branches whose code and tests are represented by stronger candidate versions;
- validation-only tooling that should remain provenance rather than be merged into runtime CI;
- historical documentation requiring selective reconciliation; and
- the session-event ownership branch whose older implementation is superseded by current bounded/indexable ownership logic.

One concrete regression-test gap was found during that audit: `fix/index-session-event-job-ownership` contained `TestExportWorkspacePreservesArchiveExecutionMode`, which was not present in PR #126. The test was ported to `plugins/store/sqlite/memory_export_test.go`. First CI correctly caught a gofmt issue; that was fixed in commit `183601a6d0005e288f4af9ce38bd11ca7e482545`.

Current PR #126 candidate:
- Head: `183601a6d0005e288f4af9ce38bd11ca7e482545`.
- PR remains Draft/Open/unmerged, base `test/executor-host-runtime-acceptance`.
- Prior unformatted commit `54ef768623e7f34f4995550d4708e3d6d8b2b49c`: Standard CI failed only at changed-Go-file gofmt gate; vet/race/build were skipped by workflow dependency. The Host Runtime workflow for that SHA completed SUCCESS.
- Formatting correction at `183601a6d0005e288f4af9ce38bd11ca7e482545): Standard CI run `49579023178` and Host Runtime run `49579023289` were in progress at the time this entry was written. Exact-head validation remains pending; do not infer success from the previous SHA.
- PR #112 remains Draft/Open/unmerged. Main remains unchanged. No branch cleanup, PR close, or merge was performed.

P0 update: the nine no-direct-PR refs now have an explicit first-pass content disposition. The remaining P0 work is the much larger semantic review of the 126 PR branches, especially the 18 closed-but-unmerged PRs and stacked/open PRs not represented by the cumulative candidate. The inventory is not full repository integration acceptance.


## 6.48 Closed-unmerged PR first-pass semantic reconciliation (2026-12-15)

The complete closed-PR API snapshot contains 22 closed PRs: 4 merged (#1–#4) and 18 closed-unmerged. The 18 closed-unmerged PRs have now all received at least a source/test-level first-pass disposition; stacked Memory Import PRs #15–#22 are treated as one feature lineage rather than eight independent capabilities.

| PR family | First-pass disposition |
|---|---|
| #117 | Diagnostic output on incomplete tool outcomes is already present with its regression test. |
| #115 | All 14 added DAG/Steer/Resume/workspace/generation regression tests are present in the cumulative candidate. |
| #57 | Missing explicit-ReadOnly-only parallel execution rule restored with serial/concurrent regression tests. |
| #50/#49/#48/#45 | Delegation contract, persistence, tool-call identity propagation, and context tests are present; this remains a family-level presence check, not full historical assertion-by-assertion acceptance. |
| #37 | Unknown tool outcome remains fail-closed with durable attempt/replay tests present. |
| #33 | Terminal Job persistence failures are surfaced and all three historical regression tests are present. |
| #22–#15 | One iterative Memory Import CLI lineage; CLI/test and bounded archive/record/count validation are present. |
| #8 | Workspace-scoped retention storage existed; missing CLI dispatch/docs/test restored with dry-run default and explicit destructive apply. |

This closes the **first-pass inventory** of the 18 closed-unmerged PRs, not the entire semantic audit. The four delegation PRs still need assertion-level edge-case comparison, and the 104 open PRs still require relevance/stacking analysis. No PR was merged or closed and no branch was deleted.

PR #126 code head at this update: `4ba53311d516344e74350367d20a361dcb63c782`. Exact-head Standard CI `49582391132` has format, Vet, browser E2E, merge-tree audit, and six cross-builds successful; race detector is still running and command builds are pending. Host Runtime `49582391284` has Linux Bubblewrap successful and macOS Seatbelt queued. No exact-head full pass is claimed.


## 6.49 Open event-log, trace privacy, and SQLite reliability PR audit (2026-12-16)

First-pass source/test comparison against PR #126 exact code head `4ba53311d516344e74350367d20a361dcb63c782`:

| PR | Scope | Candidate disposition |
|---|---|---|
| #109 | Duplicate attempt-start/result replay events | All 3 added regression tests present; fail-closed replay preserved. |
| #111 | Empty/duplicate model tool-call IDs | Both added regression tests present; ambiguous ID lists rejected. |
| #110 | Concurrent JobEnd single-winner behavior | Regression test present. |
| #107 | Legacy session-event migration reopen/retry | Both migration tests present. |
| #105/#108 | Trace privacy boundary | #108 explicitly consolidates #105 and adds exporter panic/fallback-ID hardening; candidate contains both privacy behavior and #108 additions. |

No missing regression test was found in this subset. Treat #105/#108 as one consolidated privacy lineage, not two independent ports. This is source/test audit only; current-head CI is not complete and no real Provider/multi-Agent acceptance is implied. Full open-PR review remains in progress.

Ledger detail commit: 8a24fac175ad3d00843202041fce9a683eed450e.


## 6.50 Open PRs #119–#121 acceptance/reliability reconciliation (2026-12-16)

| PR | Scope | PR #126 candidate evidence |
|---|---|---|
| #119 | MCP duplicate server registration | Both duplicate-name and concurrent single-winner regression tests are present; rejected connection is closed without replacing the original. |
| #120 | Sandbox process-tree cancellation | Descendant-cancellation test present in both Bubblewrap and Seatbelt; cancellation kills the process group. |
| #121 | Queue Worker → App integration | Full SQLite reserve → Worker claim/lease → App execution → durable result/session test is present. |

The #121 test initially arrived with 133 literal diff `+` prefixes. The format gate caught it on intermediate SHA `43cb315e...`; the prefixes were removed in `de752c303de83eef3652fd58c06ea3f90a207fd9`, and raw source was verified clean. Exact-head CI `49585136510` passes formatting; Vet/race/browser/cross-build jobs remain in progress. Host Runtime `49585136488`: Bubblewrap running, Seatbelt queued. No merge or full acceptance claimed.

Ledger detail commit: 452983f9aed5f3398dc494c3bc428dd9a44cf289.


## 6.51 Open PRs #113, #114, #118 follow-up regression reconciliation (2026-12-16)

| PR | Scope | Candidate evidence |
|---|---|---|
| #113 | Late generic error after Steer | `TestLateGenericErrorBlocksSteeredGeneration` present; blocks replay of a new generation when prior external side effects cannot be ruled out. |
| #114 | Execution terminal view privacy/bounds | All 3 failure-privacy, bounded-final-report, and blocked-child-status tests present. |
| #118 | Bounded tool diagnostics | Diagnostic preservation test and implementation present; consolidated with #102/#117 lineage. |

No missing regression test found in this subset. Source/test audit only; exact-head CI still in progress.

Ledger detail commit: 484b42b67bc6c54c73f6995f9000d36cbd4980f0.


## 6.52 Open PRs #100–#104 observability and local execution lineage (2026-12-16)

| PR | Scope | Candidate disposition |
|---|---|---|
| #100 | Trace file privacy | 4 setup/close/permission tests and mode-0600 behavior present. |
| #101 | Bounded local command output and cancellation | Buffer/output/cancellation/descendant tests present; Unix process group cleanup present. |
| #102 | Tool diagnostics on unknown outcome | Implementation/test present; consolidated with #117/#118. |
| #103 | Bounded JSONL rotation | 5 rotation tests + bounded span test present; CI Playwright install path also matches. |
| #104 | Durable Job TraceID | 5 trace/resume tests and `feat/**` workflow trigger present. |

No missing regression test identified in this subset. Source/test audit only. Exact-head CI `49585136510`: format/Vet and six cross-builds passed; race/browser running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: 9cb26eab71378d53222ba2d9d1244cd02e68a8c9.


## 6.53 Open PRs #92–#99 Workspace UI, provider settings, browser E2E, and observability baseline

| PR | Scope | Candidate disposition |
|---|---|---|
| #92 | Home goal entry and durable browser submission | All 7 handler/loopback/Worker lifecycle tests present. |
| #93 | Protected local provider config | All 4 config persistence, validation, and secret-exclusion tests present. |
| #94 | Runtime provider settings UI | All 8 modelconfig/manager and 5 settings security/behavior tests present. |
| #95 | First-run browser onboarding | Playwright setup and onboarding browser flow present in CI. |
| #96 | Durable final execution report | All 3 report, refresh, and UTF-8 bound tests present; report excluded from public JSON projection. |
| #97 | Single-Agent browser lifecycle | Browser scenario present. |
| #98 | Dynamic delegation browser lifecycle | Browser scenario present. |
| #99 | Observability architecture baseline | `docs/AGENT_OBSERVABILITY.md` and execution console design docs present. |

No missing core behavior/test identified in this subset. Browser test definitions are not manual user acceptance. Exact-head CI `49585136510`: formatting/Vet, merge-tree, six cross-builds, and browser E2E passed; race running, command build pending. Host Runtime `49585136488`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: b6fa825ceffe7a54d20867b817ad330c20b119e0.


## 6.54 Open PRs #85–#91 Worker, queue, workspace recovery, and cross-process ownership

| PR | Scope | Candidate disposition |
|---|---|---|
| #85 | Graceful Worker shutdown | Drain-without-cancelling test present. |
| #86/#88/#89 | Workspace-safe recovery | Later #88/#89 coverage supersedes the narrower #86 assertion; all seven #89 authorization/recovery tests present, plus explicit foreign-workspace no-mutation test. |
| #87 | Workspace-scoped queue claims/concurrency | All 7 added tests present. |
| #89 | Claim-to-execution lock handoff | Lock-before-start test present; candidate adds Worker lease ownership coverage. |
| #90 | Cross-process Resume/Worker ownership | All 6 subprocess and lease-recovery tests present. |
| #91 | Worker timeout/cancellation | All 3 timeout and cancelled-context tests present. |

No confirmed missing regression test in this lineage. Exact-head CI `49585136510`: format/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: 1ba3e973df3f7179fc22165ef97b3fdcbc8d875e.


## 6.55 Open PRs #78–#84 queue lifecycle and workspace boundary reconciliation

| PR | Scope | Candidate disposition |
|---|---|---|
| #78 | Jobs/execution pages | All 3 added page/refresh tests present. |
| #79 | Browser submission through Worker/history | End-to-end test present. |
| #80 | Worker errors/cancellation | Runner-error and pre-cancelled queue tests present. Historical cancel-active-job test is superseded by graceful drain semantics; current tests prove claimed work drains on shutdown and is not retried. |
| #81 | Distinct cancelled terminal status | Test present. |
| #82 | Terminal single-Agent reconciliation | Test present. |
| #83 | Workspace isolation for App/history | Both added tests present. |
| #84 | Workspace-scoped queue/Worker | Both added tests present. |

No confirmed missing current-contract behavior in this subset; old cancellation expectation is documented as superseded, not silently dropped. Exact-head CI `49585136510`: format/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: 3cd32dc929657793aa9bb6421029fb1441f91276.


## 6.56 Open PRs #70–#77 usage/privacy, durable queue submission, and job history

| PR | Scope | Candidate disposition |
|---|---|---|
| #70 | Execution observability/privacy baseline | Added tests/behavior represented; refresh test evolved from running-only to active states, and workspace/usage/privacy guards are present. |
| #71 | Reserved Job IDs and direct lifecycle | Both tests present. |
| #72 | Durable queue reservation and atomic claim | All 5 tests present. |
| #73 | Reserved Job completion without duplicate insert | Test present. |
| #74 | Worker concurrency/drain/panic | All 4 tests present. |
| #75 | Worker startup/listener integration | Current main/operations path includes the behavior; no standalone test added by that patch. |
| #76 | Durable submission validation | All 3 tests present. |
| #77 | Bounded Job history | All 3 tests present. |

No missing behavior/test found in this subset. Exact-head CI `49585136510`: format/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: cea2fb374fc2b94c9d63189c0a4028d2a683a615.


## 6.57 Open PRs #62–#69 execution view, offline CLI, and usage accounting

| PR | Scope | Candidate disposition |
|---|---|---|
| #62/#64 | Offline read-only `inspect`/`status` CLI | Not present. New browser execution UI covers interactive use but not offline inspection; record as an unresolved capability gap. |
| #63 | D1 read-only execution projection | All 6 core Builder/App/SQLite tests present; additional trace/privacy coverage exists. |
| #65 | Authenticated execution JSON detail endpoint | Route and all 4 tests present in newer sanitized `executionview` implementation. |
| #66 | D3 execution console design | Design doc and execution/jobs UI implemented. |
| #67 | Durable EventLog usage and privacy | Relevant provider/event/UI aggregate tests present; cache/reasoning availability preserved and private content excluded. |
| #68 | Per-call SQL usage ledger and callback | Partial only: old SQL table/write signature and Router callback remain; no cache availability/provenance migration or estimated callback. User-visible token/cache stats are instead derived from durable Session Event Log usage records. Avoid duplicate ledger absent a concrete need; per-call SQL cost/provenance remains a separately scoped gap. |
| #69 | Bounded `/executions` JSON list and legacy SQL view | Exact JSON list endpoint absent; bounded workspace Jobs UI and newer detail endpoint cover browser workflow, not external API listing. |

The SQL usage table is not the source of the current UI cache totals; the durable Session Event Log is. Offline CLI inspection remains a known gap and is not claimed complete.

Exact-head CI `49585136510`: format/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: d132f05f04e7e119139cc24327c09e82f82a3586.


## 6.58 Open PRs #55–#61 capability discovery, tool contracts/concurrency, and D1 view

| PR | Scope | Candidate disposition |
|---|---|---|
| #55 | Parent `list_agents` capability discovery | Missing; real Multi-Agent usability gap. Runtime validates registered names but parent cannot inspect capability catalog. High-priority integration candidate. |
| #56 | JSON Schema tool input contract | All 9 validator/session tests present. |
| #58 | Read-only concurrency contract | Both serialization and read-only concurrency tests present. |
| #59 | Bounded parallel tool execution | Bounded batch/order and App concurrency-budget tests present. |
| #60 | Dynamic orchestration design | Design direction retained; D1 implementation subsequently completed. |
| #61 | Early D1 execution view | Superseded by #63's newer Builder/App/SQLite projection; semantic parity for older edge assertions remains in focused audit. |

### Race test correction

The test on intermediate SHA `de752c303...` deadlocked because its synthetic tools lacked `ReadOnly=true` while production correctly serializes non-read-only tools. Corrected only the test fixtures in `25d7005844da1e18b88063a8c6beee868f705777`; production concurrency policy unchanged. Exact-head CI `49587952160` and Host Runtime `49587952059` are running; pending.

Ledger detail commit: 0aec0b29b00b1051867c5ae835692d722157c073.


## 6.59 Open PRs #51–#53 invocation-scoped tools, Job snapshots, and trusted tool context

| PR | Scope | Candidate disposition |
|---|---|---|
| #51 | Trusted ToolCallID context propagation | Both context and execution propagation tests present. |
| #52 | Durable Job result snapshots | All 5 added tests present; later terminal-state and resume coverage also present. |
| #53 | Invocation-scoped Agent tools | Both tests present; #55 collision guard and capability catalog remain outstanding. |

No missing behavior from #51–#53 identified. Exact-head Standard CI `49588494054`: merge-tree and six cross-builds passed; Chromium E2E and race running, command build pending. Host `49588494091`: Bubblewrap passed, Seatbelt queued.

Ledger detail commit: 49403170e07952d041234d6d733cca31f8ca64aa.


## 6.60 Delegation contract family #45–#50 assertion-level reconciliation

| PR | Scope | Candidate disposition |
|---|---|---|
| #45 | Base Plan/Report contract | All 4 base tests present. |
| #46 | Graph and durable delegation persistence | All 4 graph tests and 13 persistence/recovery assertions present; later terminal and rollback coverage added. |
| #47 | Persistence reopen/duplicate identity | Covered by reopen, plan identity validation, and same-tool-call idempotency/conflict tests. |
| #48 | Temporary Agent, tool allowlist, budget/deadline, context refs | Deferred intentionally. Current V1 uses registered Agent names and explicitly rejects unsupported per-task budgets/context refs; do not port without enforcement and resolution design. |
| #49 | ToolCallID context | Test present. |
| #50 | Combined contract/context/persistence stack | All 14 added tests present. |

The actionable adjacent Multi-Agent gap remains #55's read-only `list_agents` catalog. Temporary-Agent contract expansion stays deferred.

Ledger detail commit: c658f7db668b32938b26519ff6246db03a304561.



## 6.61 PR #55 capability discovery integration and exact-head acceptance (2026-12-16)

PR #55's missing parent-side Agent capability discovery has now been ported to the cumulative PR #126 candidate. This supersedes the earlier “#55 missing” dispositions in §§6.58–6.60 and the matching branch-ledger notes.

- Parent invocation receives a read-only, invocation-scoped `list_agents` tool.
- The catalog is deterministic (Agent definitions sorted by name) and reports registered Agent descriptions plus each Agent's allowlisted tool metadata.
- Declared actions/permissions are metadata only; the catalog does not grant effective authorization or expose implementation/plugin internals.
- The parent is excluded from child candidates. Child Agents do not inherit `list_agents`, including after Resume.
- Invocation-scoped tool registration rejects global registry name collisions.
- Regression coverage includes catalog ordering, allowlist scoping, absent registry, parent-only exposure, Resume scoping, and collision rejection.

Exact code head: `18e969243e48155329e45305fb8257affa6c29af`.
- Standard CI run `49589667463`: SUCCESS (Go format/Vet/race/tests/build, PR #54/#106 merge-tree audit, Chromium browser E2E, and all six linux/darwin/windows amd64/arm64 cross-build jobs).
- Host Runtime run `49589667969`: SUCCESS (real Linux Bubblewrap and macOS Seatbelt runtime acceptance).

This closes the code/CI gate for the #55 capability-catalog integration only. It does not establish live external Provider quality, real-world multi-Agent task success, or final user acceptance. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; main unchanged.


## 6.62 Offline execution status CLI integration (2026-12-16)

The offline execution-status capability from the historical #62/#64 line was missing from the cumulative candidate. The two source PRs are not equivalent: #62 provides a JSON-only `inspect` command and an explicit SQLite `mode=ro` opener; #64 provides the more useful text + JSON `status` output, but its implementation calls `sqlite.Open`, which runs schema creation/migrations and chmod. That write-capable opener violates the intended read-only inspection contract.

Decision: port the #64 text/JSON status consumer, but use a hardened `sqlite.OpenReadOnly` boundary informed by #62. The opener requires an existing regular file, rejects memory/URI inputs, resolves and URI-encodes the filesystem path, uses SQLite `mode=ro`, and performs no schema setup, migration, chmod, or write initialization. Added tests cover missing/directory paths, no accidental DB creation, and rejected writes. Status tests cover text output, JSON validity, unresolved side-effect warnings, privacy-conscious event summaries, and the missing-database case.

Candidate code head: `18085f448991be9ff2eb253148990b1f8c79d76a`.
- Standard CI run `49670663307`: in progress at documentation update.
- Host Runtime run `49670663427`: Linux Bubblewrap in progress; macOS Seatbelt queued.
- Do not reuse the previous #55-only SHA's green CI as evidence for this new code head.

The earlier §§6.57 and PR #62/#64 audit notes describing the capability as absent remain historically accurate for their recorded SHAs; this section records the new integration candidate. CLI is not accepted until both exact-head workflows pass. PR #126 remains Draft/Open/unmerged; main unchanged.


## 6.63 Durable task-entry and worker lineage audit (PR #71–#90, 2026-12-16)

The cumulative candidate at code head `18085f448991be9ff2eb253148990b1f8c79d76a` contains the main execution path and regression coverage from the #71–#90 durable task-entry / queue / worker stack. This was checked against candidate source files and test functions, not inferred from branch ancestry alone.

Present in the candidate:
- Caller-reserved task IDs and durable Job lifecycle; pre-reserved execution uses `RunReservedTask` / `RunReservedTaskWithLease` rather than inserting a duplicate Job.
- SQLite durable queue reservation, selected Agent persistence, FIFO paging/high-water marks, atomic workspace-scoped claim, and bounded worker dispatch.
- Worker CLI service, loopback task submission (`POST /jobs`), bounded workspace-scoped Job history (`GET /jobs`), home submission page, Job history page, and read-only execution detail page.
- Cross-package lifecycle tests drive browser submission through SQLite reservation, Worker dispatch, `RunReservedTask`, terminal persistence, and Job history; deterministic test provider only, not external Provider acceptance.
- Worker tests cover bounded concurrency, graceful drain, cancellation vs failure, panic handling, workspace scoping, Job lease ownership, abandoned-job recovery boundaries, and no blind retry.
- Queue claim uses a distinct `claimed` state. Worker acquires the durable Job lock before `StartClaimedJob` transitions to `running`; Resume uses the same lock/lifecycle checks. This closes the claim-to-execution ownership gap described in #89.
- `plugins/orchestrate/loop/app_resume_cross_process_test.go` includes subprocess lock-holder tests for running-Job Resume ownership and claimed-Job recovery after worker process exit (the key #90 cross-process assertions).
- Workspace authorization is checked before recovery mutation; exact-workspace history/execution reads and atomic queue claims are fail-closed. Terminal Job states are immutable under reconcile/failure finalization.

Key exact candidate test evidence:
- Worker: `TestWorkerHoldsJobLockFromBeforeClaimThroughRunnerReturn`, `TestWorkerLeavesQueuedJobUntouchedWhenJobLockIsHeld`, `TestWorkerRecoversAbandonedJobsOnlyAfterLeaseAndWorkspaceRecheck`, `TestWorkerDoesNotAutomaticallyRetryPreviouslyRunningJob`, `TestWorkerStopsIntakeAndDrainsClaimedJobOnShutdown`.
- SQLite queue: `TestClaimQueuedJobForWorkspaceChecksScopeAtomically`, `TestConcurrentWorkspaceClaimsHaveSingleAuthorizedWinner`, `TestListQueuedJobsAfterUsesStableFIFOAndScanHighWaterMark`, `TestArchivedJobsAreExcludedFromWorkerQueueAndRecovery`.
- HTTP/product path: `TestBrowserGoalSubmissionRunsThroughLoopbackServerEndToEnd`, `TestSubmittedJobRunsThroughWorkerAndAppearsInHistory`.
- Cross-process: `TestResumeWaitsForCrossProcessExecutionOwnerBeforeRecovery`, `TestResumeRecoversClaimedJobOnlyAfterWorkerProcessExits`.

Disposition: the #71–#90 capability family is substantially represented in the candidate; do not re-port these PRs as independent missing features. Remaining acceptance boundaries are real Provider execution and operational recovery under actual process crashes / uncertain external side effects. Deterministic test-provider lifecycle tests do not prove those external conditions.

Exact code head `18085f448991be9ff2eb253148990b1f8c79d76a`: Standard CI run `49670663307` SUCCESS (all jobs); Host Runtime run `49670663427`: Linux Bubblewrap SUCCESS, macOS Seatbelt remained queued at last poll. Host-runtime matrix is therefore not fully green. PR #126 and PR #112 remain Draft/Open/unmerged; main unchanged.


### PR #91 worker timeout lineage follow-up

A focused check of PR #91 confirms its per-Job cooperative timeout is also already present at the same candidate SHA: `Worker.JobTimeout`, CLI `-job-timeout` (default 30m; zero disables; negative values rejected), and timeout handling that persists `failed` even when a provider returns `context.Canceled` or nil after the deadline. Tests are in `plugins/orchestrate/worker/worker_lifecycle_test.go`: `TestWorkerJobTimeoutBoundsGracefulShutdown` and `TestWorkerJobTimeoutFailsWhenRunnerReturnsNil`. Timeout does not prove external side effects were absent; automatic retry remains disabled.


## 6.64 Workspace onboarding, Provider settings, and execution UX audit (PR #92–#98)

The cumulative code candidate at `18085f448991be9ff2eb253148990b1f8c79d76a` contains the following source and regression coverage:

- #92: server-rendered Workspace home goal form, recent workspace Jobs, browser form submission through the existing durable `POST /jobs` queue path, and redirect to the execution page. Browser form fields are validated; callers cannot override workspace identity through form parameters.
- #93/#94: local OpenAI-compatible Provider configuration and runtime manager; API keys are excluded from the public settings projection and page rendering, blank updates preserve the current key, environment overrides are read-only, and connection-test failures do not return provider response bodies. Config parsing rejects unknown fields/trailing JSON; settings routes retain loopback/same-origin guards.
- #95: real Chromium onboarding suite starts the Worker and a local mock OpenAI-compatible Provider. It exercises first-run setup, connection test, save/apply, goal submission, Worker execution, and persisted completion.
- #96: the execution view reads the durable final Job result and renders it with HTML escaping; raw model prompts/output and private task/error content remain outside the public execution projection.
- #97/#98: the same browser suite has separate single-Agent and dynamic-delegation scenarios. The delegation scenario checks parent/child persistence, dependency report handoff, parent report validation, and terminal parent completion.

This is a usable local Workspace/onboarding path with deterministic mock-Provider browser coverage. It is not evidence of live external Provider quality, billing behavior, or final user acceptance. Exact-head Standard CI run `49670663307` is SUCCESS; Host Runtime run `49670663427` has Linux Bubblewrap SUCCESS and macOS Seatbelt still QUEUED, so the host matrix remains open.

## 6.65 Observability, process lifecycle, and replay-integrity audit (PR #99–#111)

The current candidate includes the reviewed implementation/test slices:

- #99: observability contract documentation distinguishes durable execution facts, trace spans, and derived operational metrics.
- #100: opt-in local JSONL trace files are created/restricted to owner-only permissions; tests cover new and pre-existing files and exporter shutdown.
- #101/#120: local command output is bounded while stdout/stderr continue to drain; Unix cancellation kills the process group and has descendant-process regression coverage. Windows currently terminates only the direct child; cross-compilation does not establish Windows process-tree cleanup.
- #102/#117/#118: tool stdout/stderr diagnostics are retained when a tool returns an error, while the durable outcome remains incomplete/unknown and is not treated as successful execution.
- #103: rotating JSONL trace storage is bounded (10 MiB active file, three backups, bounded span records); tests cover rotation, oversized records, close behavior, and restrictive permissions.
- #104: stable Job TraceID is persisted and inherited by delegated child Jobs; Resume starts a new root span under that identity rather than claiming continuity with an old in-memory span. Regression tests cover legacy Resume and persistence failure.
- #105/#108: trace attributes are filtered/redacted at creation and finalization, scalar values are bounded, and raw error strings are replaced with stable classifications; direct attribute-map mutation and exporter panic/concurrency cases are tested.
- #106: SessionEvent TraceID/SpanID correlation is persisted through the API/EventLog/SQLite path with a backward-compatible migration; untraced and legacy events remain valid.
- #107: legacy session-event migration is idempotent and can be retried after explicit operator repair; migration does not choose or delete conflicting history.
- #109/#111: replay rejects duplicate attempt starts, duplicate outcomes, start-after-completion, and empty/duplicate model tool-call IDs. Ambiguous orphan attempts remain recovery-blocking rather than being silently retried.
- #110: concurrent terminal Job completion has a single durable winner.

These are source/test and exact-head CI findings, not proof of every operating-system runtime behavior. The current Host Runtime gate remains incomplete until the macOS Seatbelt job for exact SHA `18085f448991be9ff2eb253148990b1f8c79d76a` completes. PR #126 and PR #112 remain Draft/Open/unmerged; main is unchanged.


## 6.66 Earlier mainline and RAW-RAG retrieval gap audit (PR #23–#44, 2026-12-16)

Focused candidate/source reconciliation found:

- #23/#27 Memory Import CLI and the earlier #10–#14/#24 archive lifecycle are represented in the cumulative candidate; the current archive import/export path remains bounded, workspace-scoped, and explicit about archive execution mode.
- #28/#29 Artifact Blob/Ref capture and #30/#31 bounded workspace-scoped Artifact Read + metadata-only Search are present, with size, provenance, corruption, cancellation, and workspace-isolation tests.
- #32–#38 DAG persistence, terminal Job finalization, durable tool-attempt events, fail-closed replay, and explicit unknown-outcome handling are represented by the current reliability implementation and focused tests.
- #39's task-derived retrieval evaluation was absent. Added `plugins/store/sqlite/memory_retrieval_eval_test.go` and `docs/MEMORY_RETRIEVAL_EVAL.md` to the candidate. The deterministic smoke set reports fixed-cutoff P@3, Recall@3, and MRR@3; workspace leakage is a hard failure. It is not a benchmark over private production history.
- #40's relaxed lexical fallback was absent. Ported a bounded strict-AND-first, pairwise-AND fallback; it only broadens when strict search returns no evidence, requires two distinct matching terms, caps query terms, and supports overlapping CJK trigrams. Added English and Chinese natural-language regression tests. This remains lexical retrieval, not semantic retrieval.
- #41 Interview Edition remains an isolated release branch and is intentionally not folded into the product candidate.
- #42's baseline/progress notes are superseded by the current master plan and branch ledger.
- #43 Resume JobLock release errors are surfaced without hiding the original execution error; the candidate contains the combined-error regression test.
- #25's stacked-PR CI behavior is represented by the current CI workflow. #26's optional local independent-validation script is not in the candidate; GitHub CI already provides the repository's standard validation path, so this is an operational convenience rather than a product blocker.
- #44 is not merged wholesale. Its relevant reliability behavior was reconciled individually; its raw branch remains a separate provenance source.

New retrieval candidate head: `fa816660ea05bbb81fa151ce637f0eb0e1f2d96f`. The first exact-head CI attempt on predecessor `0a57eaf152450746c92e6ea65afe58b56fadb448` stopped at gofmt only (`memory_index_test.go`: one extra blank line and one field-alignment correction); both were corrected in `fa816660ea05bbb81fa151ce637f0eb0e1f2d96f`. Exact-head Standard CI run `49673439539` is in progress; Host Runtime run `49673439595` has Linux Bubblewrap in progress and macOS Seatbelt queued. No pass is claimed for this head. PR #126 remains Draft/Open/unmerged; main unchanged.


## 6.67 Runtime / Memory / Artifact / Multi-Agent architecture-boundary audit (2026-12-16)

Added `docs/ARCHITECTURE_BOUNDARIES_AUDIT.md` after inspecting the exact PR #126 candidate tree and key implementation paths.

Decision: the code is not four unrelated systems and package count alone is not a defect. Shared Job identity, Session Event Log, SQLite persistence, JobLock, and read-only ExecutionView form a coherent substrate. Runtime, DAG, delegation, Worker, Memory, and Artifact have distinct responsibilities that should not be mechanically collapsed.

The concrete gaps are cross-boundary:
- Agent memory retrieval currently searches redacted session-event projections; Artifact search is metadata-only and Artifact bytes require explicit bounded reads. Artifact content is not yet a first-class source in memory_search.
- Runtime execution semantics are distributed across Job lifecycle, session/event replay, optional DAG, per-invocation delegation graphs, Worker dispatch, and ExecutionView. Their distinction needs one canonical architecture/ownership map.
- The top-level loop App remains a large integration coordinator; only extract responsibilities where a stable seam exists and one lifecycle owner is preserved.
- Plugin extension is mixed: Tool/AgentDef use Slots, while several core dependencies use constructor injection. This is not a reason to route everything through a universal Slot mechanism.
- Existing design documents contain stale status statements (e.g. artifact archive absent, list_agents awaiting integration, plugin isolation described as design-only despite later implementation notes).

No wholesale rewrite, package consolidation, generic Workflow DSL, memory microservice, vector DB, or recursive/multi-user/distributed Agent expansion is recommended. Next steps: reconcile docs, create a source-of-truth/derived-projection ownership matrix, define an explicit Artifact-to-Memory indexing policy, then continue acceptance gates. This is an architecture audit, not a claim of product acceptance.


## 6.68 Runtime / evidence ownership matrix and exact-head retrieval-test correction (2026-12-16)

Added an explicit ownership matrix to `docs/ARCHITECTURE_BOUNDARIES_AUDIT.md` for Job, SessionEvent, DAG Step, Delegation, Artifact, and Memory projection. It names each source of truth, derived projection, primary writer, readers, recovery owner, and retention/deletion owner, followed by invariants for lifecycle authority, projection rebuildability, provenance, and deletion lineage.

The exact-head Standard CI run `49673439539` on `fa816660ea05bbb81fa151ce637f0eb0e1f2d96f` failed one retention test, not the retention delete itself: the test searched a phrase containing four terms, while the intentional strict-first lexical fallback can return a still-existing event that matches multiple shared terms (the returned row was the newer event, not the pruned row). The regression fixture now adds a unique `pruneonlytoken` to the old event and searches that unique token, so the test directly verifies that deleted source content is absent from FTS rather than assuming the broader natural-language fallback must return zero unrelated-but-overlapping hits. No production retrieval behavior is changed by this test correction.

This correction requires fresh exact-head Standard CI and Host Runtime results. The previous CI failure remains recorded and is not treated as a pass. PR #126 and #112 remain Draft/Open/unmerged; main unchanged.


## 6.69 Architecture ownership matrix and design-document status reconciliation (2026-12-16)

Added the explicit source-of-truth / derived-projection ownership matrix in `docs/ARCHITECTURE_BOUNDARIES_AUDIT.md` for Job, SessionEvent, DAG Step, Delegation, Artifact, and Memory projection. The matrix names primary writers, readers, recovery owners, and retention/deletion owners, and records the invariants that prevent derived projections from becoming lifecycle or replay authorities.

Reconciled current status summaries in the domain design documents:
- `MEMORY_RAW_RAG.md`: Artifact V1 archive/read/metadata-search now exists in the cumulative candidate; its body is not yet a source for Agent `memory_search`. Retrieval smoke metrics exist, but real labelled-task evaluation remains open.
- `DYNAMIC_ORCHESTRATION.md`: invocation-scoped `list_agents` is present in the candidate; it is metadata discovery, not authorization. ExecutionView and browser task surfaces are candidate implementation, not final product acceptance.
- `PLUGIN_ISOLATION.md`: process-level plugin isolation implementation is distinguished from the still-unimplemented wasm design. Historical “zero infrastructure” wording is explicitly time-scoped to the original design review.
- `MULTI_AGENT_RUNTIME_V1.md`: current candidate implementation is distinguished from final real-provider/user acceptance; scope remains single-parent and single-level.

PR #126's retention regression test was corrected in code commit `65d3268e917de139aa6ff8205a7b64065a33b25d`: it now queries a unique token that exists only in the pruned event, avoiding a false failure caused by the intentionally broader strict-first/pairwise lexical fallback matching a different surviving event. This changes only the test fixture/assertion, not production retrieval semantics. Exact-head Standard CI run `49675125561` on code SHA `65d3268e917de139aa6ff8205a7b64065a33b25d` completed SUCCESS: Go formatting/Vet/race tests, command build, Chromium browser E2E, PR54/PR106 merge-tree audit, and all six cross-builds passed. Exact-head Host Runtime run `49675125155`: Linux Bubblewrap SUCCESS; macOS Seatbelt remains QUEUED at this update. The host-runtime matrix is not yet fully green.

PR #126 and #112 remain Draft/Open/unmerged; main unchanged. Real external Provider, operational crash/side-effect, Artifact-body retrieval policy, and final multi-Agent user acceptance remain separate gates.

## 6.70 Artifact-to-Memory retrieval policy decision (2026-12-16)

Added `docs/ARTIFACT_MEMORY_RETRIEVAL_POLICY.md` before implementation. Decision: Artifact capture does not imply content indexing; default remains metadata-only. Only explicitly opted-in, workspace-scoped, supported UTF-8 text artifacts may be indexed, with a 256 KiB initial extraction ceiling, redaction before projection, typed Artifact provenance, bounded excerpts, transactional revoke/delete, and deterministic rebuild. Binary/unknown formats, sensitive credential files, crawling, OCR, embeddings, and vector databases remain out of scope for the first slice.

The policy requires a separate Artifact projection; it explicitly forbids synthetic SessionEvent IDs or reuse of the event projection as an Artifact authority. Agent `memory_search` integration is gated on typed mixed-source evidence results, workspace-isolation tests, deletion/rebuild tests, and labelled mixed-source retrieval evaluation. No Artifact body indexing code has been added yet.


## 6.71 Executor host runtime acceptance completed on exact candidate SHA (2026-12-16)

The previously queued macOS Seatbelt job has now completed. For exact code head `65d3268e917de139aa6ff8205a7b64065a33b25d`:

- Standard CI run `49675125561`: SUCCESS.
- Executor Host Runtime run `49675125155`: SUCCESS; Linux Bubblewrap and macOS Seatbelt jobs both completed successfully.
- PR #126 remains Draft/Open/unmerged, based on `test/executor-host-runtime-acceptance`; main remains untouched.

This closes the candidate's current CI and host-runtime automation gates. It does not close live external Provider behavior, end-to-end multi-Agent task quality, Artifact-to-Memory implementation, or final user acceptance. No code changes were made for this status update.

## 6.72 Artifact retrieval implementation seams from code inspection (2026-12-16)

Inspected the current code-level integration points before implementation. The existing `api.MemoryHit` / `MemorySearcher.Search` contract is SessionEvent-shaped, and `plugins/pack/memory/context.go` performs neighboring SessionEvent expansion. Artifact retrieval must therefore introduce typed evidence provenance and must not synthesize EventIDs or event context for Artifact hits. Existing Artifact `media_type` is currently always written as `application/octet-stream`, so it cannot safely determine text eligibility; use content validation plus conservative filename/type rules. The Artifact schema currently has no indexing opt-in or policy version; add default-off opt-in metadata separately from immutable provenance. The policy document now records these constraints and recommends schema/API tests before projection implementation.

Current decision: no code integration yet. The next code slice starts with typed evidence + default-off indexing metadata, then redaction/projection/delete/rebuild, and only then `memory_search` mixed-source response assembly. This order avoids accidentally treating Artifact as a SessionEvent or making capture implicitly searchable.


## 6.73 Artifact Memory phase 1: typed evidence and default-off opt-in (2026-12-16)

Implemented the first constrained code slice on PR #126: API-level typed evidence (`session_event` vs `artifact`), stable source ID, an Artifact provenance envelope, and an explicit per-Ref indexing policy table keyed by workspace + ref. Missing policy rows are default-off; normal Artifact capture does not create an opt-in. Store methods support workspace-scoped enable/revoke/query and reject missing/cross-workspace refs. Existing SessionEvent search now populates the typed source kind and source ID without changing its query semantics.

Added tests for default-off after capture, explicit enable/revoke with policy-version tracking, rejection of missing/cross-workspace refs, and typed SessionEvent adapter provenance. The exact code head `23805c84d68adbe2d7f65173b54941d94d37126b` passed Standard CI run `49677276153`: format, Vet, full race suite, command build, Chromium browser E2E, all six cross-builds, and merge-tree audit. Host Runtime run `49677276167`: Linux Bubblewrap passed; macOS Seatbelt is still queued. The phase 1 code/tests are Standard-CI validated; the full host-runtime matrix remains pending.

Not implemented in this slice: Artifact text extraction, redaction, separate Artifact content projection, deletion/rebuild, or mixed-source Agent `memory_search`. Those remain the next steps after CI validates the contract and migration.


## 6.74 Artifact Memory phase 2: bounded redacted projection (2026-12-16)

Added a separate Artifact search projection and FTS5 index on PR #126. Rebuild is explicit and workspace-scoped; only refs with explicit opt-in policy are considered. Each candidate is capped at 256 KiB, must pass source-path + filename extension allowlists, must be valid UTF-8 without NUL bytes, and is rejected when it resides in sensitive directories or uses credential-like filenames. Blob SHA-256 is verified before the redacted text is persisted. `artifact_blobs.media_type` is not trusted for eligibility.

Projection rows preserve workspace ID, Ref ID, Blob SHA-256, source path/name, and policy version. Insert/update/delete triggers maintain the separate FTS index. Policy changes invalidate the projection transactionally; Ref deletion cascades to projection and FTS cleanup; rebuild replaces only the selected workspace. Tests cover default-off, redaction, unsupported/binary/oversize inputs, workspace isolation, repeat rebuild, policy revocation, and Ref deletion.

Exact code head `e317987520f64ea1489ad5015e4852bcd03ff5c8` has passed formatting and Vet; the full race suite, browser E2E, cross-builds and host-runtime matrix are still running. Do not mark phase 2 validated until exact-head workflows complete. Artifact query/ranking API and mixed-source `memory_search` integration remain the next implementation slice.


Workflow progress update for phase 2 code head `e317987520f64ea1489ad5015e4852bcd03ff5c8`: formatting, Vet, Chromium browser E2E, all six cross-builds, merge-tree audit, and Linux Bubblewrap have passed. The Go race suite is still running; macOS Seatbelt remains queued. Full validation remains pending.

CI correction/retry for Artifact Memory phase 2: exact-head Standard CI at `e317987520f64ea1489ad5015e4852bcd03ff5c8` failed only in the new FTS5 test query because a hyphenated query sample was interpreted as FTS syntax. Replaced it with an alphanumeric literal sample in fix commit `004cf10f7927fca2844dfb79e7948d767f843dd8`. New exact-head Standard CI run `49678937357` and Host Runtime run `49678937326` are running. Validation remains pending.

## 6.75 Artifact Memory phase 3: workspace-scoped query API (2026-12-16)

Added `Store.SearchArtifactMemory(ctx, workspaceID, query, limit)` on PR #126. It searches only the separate redacted Artifact FTS5 projection, joins the current per-Ref opt-in policy, enforces workspace scope in SQL, and rejects stale policy-version rows. Results carry the typed `artifact` evidence kind, a stable workspace-qualified source ID, and the Artifact provenance envelope (Ref ID, digest, source path, filename, capture time). Artifact results leave SessionEvent-only fields empty; they do not invent EventID, SessionID, JobID, sequence, or event kind.

Added tests for typed provenance, absence of synthetic SessionEvent identifiers, workspace isolation, policy revocation, missing workspace rejection, and cancelled contexts. Code commits: `b65b65d7623b254096ef40c5c878c0acea6f9ff1` and `b43bcb4ece8f90a5d761bab3fd50bd01737b9aff`. This slice is committed to the PR #126 branch but **not yet CI-validated**; no test pass is claimed for these commits.

Not implemented yet: mixed-source rank merge, wiring Artifact hits into Agent `memory_search`, and mixed-source retrieval evaluation. The next step is exact-head CI for this query API; only after it passes should mixed-source assembly begin.


## 6.76 Mixed-source Memory retrieval (2026-12-16)

After the Artifact query API exact-head checks passed on `b43bcb4ece8f90a5d761bab3fd50bd01737b9aff` (Standard CI and Executor Host Runtime both SUCCESS), the SQLite `MemorySearcher.Search` adapter was extended to query SessionEvent and explicitly opted-in Artifact evidence in parallel sequence and merge the two independently ranked result sets using Reciprocal Rank Fusion (RRF, constant 60). Raw BM25 scores from separate FTS corpora are not compared directly. Results are deterministically ordered by fused score, evidence time, then typed source key; the requested result limit is applied after fusion.

Typed evidence and source-specific provenance are retained. Artifact hits do not acquire EventID, SessionID, JobID, sequence, event kind, or adjacent SessionEvent context. Added mixed-source tests for both evidence kinds, workspace isolation, output limit, provenance, and Artifact policy revocation.

Code commits on PR #126: `755be619bcdba9c2551db1058d7937c18741bb0d`, `30629baa278129e307926bf2b0471c9fb48ec36c`, `a077e7974682ff2d938e4a9bd3b38d110888f910`. Exact-head CI run `49696945714` and Executor Host Runtime run `49696945751` are pending/in progress; this mixed-source slice is **not yet validated**. Do not mark complete until all exact-head jobs finish.

Next: if exact-head checks pass, inspect and test the complete Agent `memory_search` response path with mixed evidence and confirm SessionEvent-only context expansion remains isolated. Then add a small offline retrieval evaluation across both sources. No PR merge or main-branch changes are authorized.


Validation correction for mixed-source phase: first exact-head run `49696945714` stopped at the changed-Go-file formatting gate; it did not reach Vet or tests. The failure was formatting-only (comment indentation and gofmt field alignment), not a test or implementation failure. Corrected in commits `d82bd97548fa303d6b23cc77530e5a12f4eab430` and `0bd36170eb9227504e954f9d096828d8ce3b4d09`. New exact-head CI run `49697174422` and Host Runtime run `49697174484` are queued. Mixed-source validation remains pending.


Second formatting retry: run `49697174422` also stopped at the gofmt gate because grouped fields in a composite literal required canonical alignment. Corrected in `2092101ee57f56f324401d0816280c304eb15565`. New exact-head Standard CI run `49697283733` and Host Runtime run `49697283754` are pending. No code tests have run on the corrected exact head yet.


Latest status for corrected mixed-source code head `2092101ee57f56f324401d0816280c304eb15565`: gofmt and Vet passed; all six cross-builds and merge-tree audit passed; Chromium E2E and full Go race test remain in progress. Executor Host Runtime run `49697283754` completed SUCCESS on both Linux Bubblewrap and macOS Seatbelt. Standard CI run `49697283733` remains in progress; phase 3 mixed-source retrieval is still pending exact-head validation.

## 6.77 Mixed-source Agent memory_search integration audit and offline smoke evaluation (2026-12-16)

Inspected the complete runtime path on PR #126:
- `cmd/loom/main.go` registers `memory.Pack` with the SQLite Store as its `api.MemorySearcher`.
- `plugins/pack/memory/pack.go` invokes the mixed-source Store.Search implementation and serializes its typed evidence.
- `plugins/pack/memory/context.go` expands neighboring SessionEvents only for SessionEvent evidence (or legacy hits with an empty evidence kind). Artifact evidence retains its typed provenance and is never expanded through SessionLog.
- `plugins/pack/memory/pack_test.go` has a regression test proving Artifact hits do not load adjacent SessionEvents, even if malformed legacy session fields are populated.

The prior exact code head `2092101ee57f56f324401d0816280c304eb15565` passed Standard CI run `49697283733` and Executor Host Runtime run `49697283754`; the latter passed both real Linux Bubblewrap and macOS Seatbelt jobs. Standard CI included Go checks/race tests, Chromium browser E2E, merge-tree audit, and all six cross-builds.

Added `plugins/store/sqlite/memory_mixed_retrieval_eval_test.go` in code commit `e1e0a40ae417de57cc900cb4de1654e5e235914a`. The deterministic task-derived smoke evaluation exercises both SessionEvent and Artifact evidence, typed source identity, repeat-query ordering stability, and workspace isolation. This is not a labelled benchmark on real user histories.

**Exact-head validation for `e1e0a40ae417de57cc900cb4de1654e5e235914a` is pending.** The previous SHA's green checks are not inherited. Agent memory_search integration is code-wired and covered by pack-level regression tests; live external Provider behavior, operational multi-Agent quality, and final user acceptance remain separate gates.

### §6.77 validation follow-up — formatting-only correction (2026-12-16)

The first CI attempt for mixed retrieval evaluation commit `e1e0a40ae417de57cc900cb4de1654e5e235914a` stopped at the changed-Go-file gofmt gate. The exact diff identified only two struct-literal alignment changes in `memory_mixed_retrieval_eval_test.go`; Vet and race tests were skipped and therefore no test result was produced by that attempt.

Applied the exact gofmt alignment correction in code commit `76714ed0a707aaf6c76113d55c5375840549f61e`. New exact-head Standard CI run `49718941020` and Executor Host Runtime run `49718940955` are in progress. No previous-head result is being carried forward.

Latest checkpoint for exact code head `76714ed0a707aaf6c76113d55c5375840549f61e`: changed-Go-file gofmt gate has passed. Vet is currently running; race tests and command builds are pending behind it. Chromium E2E and the remaining cross-build jobs are still running, Linux Bubblewrap is running, and macOS Seatbelt is queued. Merge-tree audit has passed. This is an in-progress checkpoint, not a completed CI acceptance.


## 6.78 Mixed-source retrieval tie stability follow-up (2026-12-16)

The mixed-source smoke evaluation passed on exact code head `76714ed0a707aaf6c76113d55c5375840549f61e`: Standard CI run `49718941020` and Executor Host Runtime run `49718940955` both completed successfully. The Standard CI covered formatting, Vet, full Go race tests, command builds, Chromium browser E2E, merge-tree audit, and all six cross-builds; Host Runtime passed real Linux Bubblewrap and macOS Seatbelt checks.

A further retrieval-order review found that SessionEvent FTS results were ordered only by BM25 before applying the source-level limit. Equal BM25 scores therefore had no explicit stable secondary order, which could make source ordinals—and consequently RRF scores—vary when multiple equally ranked events compete. Fixed the query ordering to BM25 ascending, event timestamp descending, then event ID ascending. Added a regression test with identical-content/equal-time events inserted in a different order and repeated searches asserting the stable ID order.

Code commits: `06fc67cfe174cff453e82f9b723525bbc7ebf387` and `c23567dd230a55096a088736df9c17308b771653`. **This follow-up has not yet passed exact-head CI; validation is pending for code head `c23567dd230a55096a088736df9c17308b771653`.** The previous head's green CI is not inherited. This is a deterministic ranking correctness fix, not a change to retrieval scope or ranking formula.


### §6.78 validation correction — formatting-only retry (2026-12-16)

The first exact-head Standard CI attempt for `c23567dd230a55096a088736df9c17308b771653` stopped at changed-Go-file gofmt. The only reported diff was one extra blank line before the newly appended deterministic tie-order test in `memory_mixed_search_test.go`; Vet, race tests, and command builds were skipped. No test failure was observed because tests did not run.

Removed that extra blank line in code commit `a156f59bf3d5d7c47c749515901dd60cb88e5994`. This is the new exact code head. The prior head's CI results do not validate this correction; new exact-head Standard CI and Host Runtime results are pending.


### §6.78 validation correction — Vet type mismatch (2026-12-16)

The exact-head Standard CI for `a156f59bf3d5d7c47c749515901dd60cb88e5994` passed gofmt but failed at Vet in the newly added tie-order test: `eventlog.Row.Seq` is an `int`, while the fixture supplied `int64`. Race tests and command builds were skipped after Vet failed. This was a compile-time fixture type mismatch, not a runtime test failure.

Corrected the fixture to use `Seq: i + 1` in code commit `73f48d60739df0a0deeb5000a7e8ed67c79af948`. This is the current PR #126 code head. The previous run's green browser, cross-build, merge-tree, Bubblewrap, and Seatbelt jobs remain evidence for their own workflow attempt, but the full Go checks did not pass and no results are inherited by the corrected head. Exact-head CI validation for `73f48d60739df0a0deeb5000a7e8ed67c79af948` is pending.

### §6.78 exact-head validation completed (2026-12-16)

The corrected code head `73f48d60739df0a0deeb5000a7e8ed67c79af948` passed exact-head Standard CI run `49721125643` and Executor Host Runtime run `49721125667`. Standard CI passed changed-Go formatting, Vet, the complete race suite, command builds, Chromium browser E2E, merge-tree audit, and all six cross-builds. Host Runtime passed both real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks. This closes automated and host-runtime validation for that exact SHA only; external Provider, real multi-Agent quality, and final user acceptance remain open.

## 6.79 Artifact Memory stale-provenance query guard (2026-12-16)

A consistency review found that Artifact Memory search joined the current Artifact Ref and current enabled policy/version, but did not compare the indexed projection's digest and display provenance fields with the current Ref row. Artifact capture is append-only through the public API and `ArtifactRef` is documented as immutable, but the query boundary should still fail closed if stored Ref metadata is changed by a migration, repair, or direct database mutation.

Updated `SearchArtifactMemory` to require exact equality for projection vs current Ref `sha256`, `source_path`, and `file_name`, in addition to workspace, policy-enabled, and policy-version checks. Added regression coverage that mutates each of those three current Ref fields after indexing (the digest case points to another valid same-workspace Blob to preserve the foreign-key constraint) and asserts the stale projection is no longer searchable.

Code commits: `857abdfd26bb8588383336a09cd59cafaf2ef98f` and `b091e4291184006a3fe5c3b58abfe4ea12e09d93`. Exact-head CI has not yet been observed for `b091e4291184006a3fe5c3b58abfe4ea12e09d93`; do not treat the preceding §6.78 green runs as validation of this change. This is a fail-closed consistency guard and regression test, not a new indexing feature.

### §6.79 workspace artifact purge FTS regression coverage (2026-12-16)

The policy/rebuild/ref-deletion audit confirmed that policy mutation transactionally deletes the projection (FTS delete trigger removes postings), re-enabling requires a subsequent explicit rebuild, and Ref deletion cascades both its policy and projection. The existing tests cover revoke → re-enable → rebuild → Ref delete and verify no stale FTS match remains.

One lifecycle edge was not directly asserted: the workspace-wide `DeleteWorkspaceArtifacts` path. Added a regression test that indexes the same content in two workspaces, purges one workspace, verifies its projection is gone and only one FTS posting remains, then confirms the other workspace can still retrieve its Artifact. Code commit: `600a5aec3d8c9b4d0dba546bf0003f30b8fa0122`.

Exact-head CI is pending for this new test. This is additional lifecycle/isolation coverage; no production behavior was changed.

## 6.80 Workspace purge and Artifact Memory FTS lifecycle cross-path coverage (2026-12-16)

The DeleteWorkspaceArtifacts path already has a workspace-isolation regression that verifies projection cascade, FTS posting cleanup, and continued searchability in a second workspace. The separate ApplyWorkspacePurge path also deletes workspace Artifact refs and blobs inside its immediate transaction, but its existing tests did not explicitly prove that Artifact Memory policy/projection rows and FTS postings are removed through the foreign-key and trigger chain.

Added TestApplyWorkspacePurgeClearsOnlyWorkspaceArtifactMemoryProjectionAndFTS to plugins/store/sqlite/workspace_purge_apply_test.go. It indexes identical content in two workspaces, purges one workspace through ApplyWorkspacePurge, then verifies the purged workspace has no policy or projection, exactly one FTS posting remains, and the other workspace can still retrieve its Artifact.

Code commit: 18c4cbc26b358688ace16d695d80302b0a2a6036. Exact-head Standard CI and Host Runtime validation are pending. This is regression coverage for an existing cleanup path; production behavior is unchanged.

Archive-boundary review in the same pass confirmed that Artifact V4 exports raw Artifact refs/blobs but not the derived Artifact Memory policy or FTS projection. Import inserts refs/blobs without creating opt-in policy rows, so imported artifacts remain non-searchable until a caller explicitly opts in and rebuilds the projection. This is the intended fail-closed behavior: derived search data is rebuildable and is not portable authority. Memory Export V3 remains a separate event/job/step history format and does not serialize Artifact evidence as synthetic SessionEvents.


## 6.81 Artifact V4 import resets derived Memory indexing authority (2026-12-16)

Added `TestArtifactV4ImportDoesNotTransferMemoryIndexOptIn` to `plugins/store/sqlite/artifact_memory_index_test.go`. The regression creates an explicitly indexed Markdown Artifact in a source workspace, exports it through Artifact V4, and imports it into a different destination workspace. It asserts that import creates neither an `artifact_memory_index_policy` row nor an Artifact Memory projection, and that the imported content is not searchable by default. It then explicitly opts in the destination Ref, rebuilds its projection, and verifies the Artifact becomes searchable with destination-workspace provenance.

This locks down the security boundary already implemented by Artifact V4: archives transport raw refs/blobs, not derived search authorization or FTS state. An import cannot silently inherit the source workspace's indexing consent. The test changes no production behavior.

Initial code commit: `760a14bc1f2cb3fc5b66c00a3d8d958d3fc3d557`. Its first Standard CI attempt stopped at changed-Go-file gofmt because of one extra blank line before the new test; Vet and tests were skipped, so no behavioral failure was observed. Removed only that blank line in follow-up commit `2a2bd927877f18125f99590ca52840655e672a58`. Exact-head Standard CI and Host Runtime validation for the corrected head are pending; prior-head results are not inherited.


## 6.82 Archive Jobs excluded from the legacy recovery listing (2026-12-16)

A Runtime lifecycle review found that the paginated recovery APIs and worker claim/start/finalize paths excluded `execution_mode='archive'`, but the older unpaged `ListRecoverableJobsForWorkspace` query still selected any `claimed` or `running` Job in the workspace. Imported archive history is normally terminally inert, but malformed or legacy archive rows with those statuses could still appear as recovery candidates to callers using this compatibility API.

Updated the legacy listing query to require `execution_mode='live'` and extended `TestArchivedJobsAreExcludedFromWorkerQueueAndRecovery` to assert the unpaged API also excludes archive history. This aligns all recovery-listing surfaces without changing recovery policy for live Jobs.

Code commits: `0c7d5373e731af3298692f056c0886be2dafa643` and `ea1999ac102dcdaeb8ee9ec81cf6d283009bc015`. Exact-head Standard CI and Host Runtime validation for `ea1999ac102dcdaeb8ee9ec81cf6d283009bc015` are pending; previous CI results do not validate this follow-up.


## 6.83 Tool-attempt reconciliation respects read-only Archive Jobs (2026-12-16)

A cross-layer lifecycle audit found that `Resume` already rejects `execution_mode='archive'`, but the operator tool-attempt inspection and reconciliation entry points did not independently enforce the execution mode. In particular, `ResolveToolAttempt` could append a reconciliation event to imported historical session data when its Job status was still `running` or `failed`.

Both `ListUnknownToolAttempts` and `ResolveToolAttempt` now require a live Job before inspecting or mutating tool-attempt state. Added `TestArchiveJobsRejectToolAttemptInspectionAndReconciliation` to assert that archived history is rejected and no session event is appended. This preserves Archive immutability consistently across Resume and operator recovery surfaces.

Code commits: `24034c58d3b16ea3ddd8a1c452b66f45fffd9be2` and `0e87ed0391ffcf711e619016a242a1421b7cfceb`. Exact-head CI is pending; earlier green runs do not validate this follow-up.


### §6.83 validation update

The first exact-head run for `0e87ed0391ffcf711e619016a242a1421b7cfceb` stopped at the changed-Go-file gofmt gate due to one extra blank line in the new test; vet, race tests, and builds were skipped. Formatting was corrected in `8c9adf2481f9ce6de624e524622a5cf3c9171a96`. New exact-head runs: CI `49733677297` and Host Runtime `49733677142`, both pending at the time of this update.


### §6.84 exact-head validation and Runtime recovery audit (2026-12-16)

The current PR #126 code head `8c9adf2481f9ce6de624e524622a5cf3c9171a96` passed exact-head Standard CI run `49733677297` and Executor Host Runtime run `49733677142`. Standard CI passed all nine jobs, including changed-Go formatting, Vet, the complete race suite, command builds, Chromium browser E2E, merge-tree audit, and all six cross-builds. Host Runtime passed both real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks.

A follow-up source audit traced the Runtime recovery boundaries without finding a new production defect to patch in this pass:

- Delegation persists its plan before launching children, validates each persisted task against the submitted task definition, and rejects inconsistent terminal execution/report pairs.
- Each child Job uses the same durable JobLock as direct Resume; the App integration refuses to expose delegation if that lock is unavailable. The lock is acquired before the child Job is made visible and held through child execution and report persistence.
- A terminal delegation report is reused rather than rerunning the child. If child JobEnd succeeded but report persistence did not, recovery reconstructs the report from the durable JobResult. Contradictory terminal child state is rejected.
- Partial parallel waves retain completed reports and resume only unfinished tasks; dependency failures are propagated before dependent work is launched.
- Parent cancellation is checked before scheduling another wave and again after child recovery, before starting new child work.

This audit is source-level review plus the existing regression coverage; it is not a new live-provider or multi-Agent end-to-end acceptance result. No code change was made for this review. PR #126 and PR #112 remain Draft/Open/unmerged; main remains untouched.


### §6.85 parent recovery of interrupted delegation calls (2026-12-16)

A further source-level review traced the parent session's interrupted `delegate_tasks` call through `resumeSingleAgent` and `reconcileDelegationAttempts`:

- Parent recovery replays the durable session log and handles only unresolved `delegate_tasks` attempts specially. Unknown outcomes for ordinary tools remain fail-closed and require operator reconciliation.
- If no durable delegation plan exists for the interrupted call, recovery records `not_executed`; it does not start child work based only on the model-call/attempt-start event.
- If a durable plan exists, recovery re-enters the same Runtime invocation using the original parent Job ID and tool-call ID. Persisted terminal child reports are reused, while unfinished children follow the stable child Job recovery path.
- Only after the Runtime returns the full report set does parent recovery append the reconciliation event, reload the event log, and replay again. If the process crashes after child/report persistence but before that event append, the same recovery path can safely repeat from durable delegation state.
- Parent Agent reconstruction checks whether the Job is a delegated child before granting parent-only delegation tools, preventing child sessions from inheriting the parent capability.

No production change was justified by this pass. This is source-level lifecycle review, not live-provider or end-to-end multi-Agent acceptance. Existing exact-head CI evidence remains scoped to code head `8c9adf2481f9ce6de624e524622a5cf3c9171a96`; documentation update is on PR #112 only.


## 6.86 Workspace purge removes durable delegation lineage (2026-12-16)

A SQLite lifecycle audit found that `ApplyWorkspacePurge` deleted workspace-owned Jobs and their ordinary dependent rows, but did not delete the associated `delegation_plans` and `delegation_tasks`. Those tables intentionally do not use cascading Job foreign keys because child Job rows may be compacted while a terminal report remains authoritative. That design made explicit workspace cleanup responsible for deleting the delegation rows itself; omitting them left task objectives, reports, and child Job identities behind after the owning workspace was purged.

Updated `WorkspacePurgeCounts` and the read-only preview to report delegation plan/task rows attributable through the parent Job's workspace. `ApplyWorkspacePurge` now deletes those task rows and then their plan rows inside the same `BEGIN IMMEDIATE` transaction, before deleting the workspace Job snapshot. Child Job rows are already included in the workspace Job snapshot because delegated children inherit the parent's workspace. The cleanup remains exact-workspace scoped; unrelated workspace delegation records are preserved.

Added regressions for preview attribution, complete parent/child/plan/task deletion, and rollback when a late Job deletion fails after delegation rows have been removed. This closes a real data-retention and workspace-purge consistency gap; it does not change normal delegation execution or terminal report recovery.

Code commits: `195f1bb7b1947b388aebc00152935a3f9709a3a4`, `2861ae84d9b9d461451a1a66c6e222d63acd8feb`, `5b0d2d18067b3209f0813ff2a6bdd9805d671656`, `b7e071d5c93023d4384b454af2c18188fb569bac`, `afd20986e6a207e8d7623d4329c4d315fdb1db61`, `8c6cb0b565fef65860b176e778784efc08cc0d44`, and `012acf7e365538760d87da039e59408e99e72fd3`. Exact-head Standard CI and Host Runtime results are being checked for the current code head; no earlier SHA's result is reused.


### §6.86 exact-head validation correction

The first Standard CI run `49751834855` on intermediate code head `012acf7e365538760d87da039e59408e99e72fd3` stopped at the changed-Go-file gofmt gate. The output identified formatting only: struct-field alignment and extra blank lines in the new purge tests. Vet, race tests, and command builds were skipped; this was not a behavioral test failure. Corrected formatting in commits `3c1ac95c898ad44bf1fa08a7ac39707f8205cbe5`, `dc4e88c431484ce0ccacaaa5c9447a2a57460db7`, and `b5bd0e2db09bcbd5408a63fed10876885d16347a`. Exact-head Standard CI run `49752041280` and Host Runtime run `49752041265` are now running for code head `b5bd0e2db09bcbd5408a63fed10876885d16347a`; no previous-head result is reused.


### §6.86 delegation execution-state guard

The same persistence-boundary pass also found that `UpdateDelegationExecution` allowed a planned task to be written directly as completed or failed, even though those outcomes require a materialized child Job. The store now permits planned → running, planned → blocked, or planned → cancelled; completed/failed outcomes require the task to have entered running first. The final update uses the previously read status as a compare-and-swap predicate and checks `RowsAffected`, so a stale writer cannot silently overwrite a newer state. Added regressions for pre-start completed/failed rejection and adjusted terminal-report fixtures to pass through running.

Code commits: `acee6727b7fc08be012f01251b37d6f36cbb9ac1` and `5afa748c3fade5ce35b8083f0b58aed8179ac3bb`, followed by formatting-only correction `17ffe6244deb00ab4fd55501416e48338386063e`. Exact-head Standard CI `49752402911` and Host Runtime `49752402970` are pending/running for the current head; no previous-head result is reused.


### §6.86 rollback-test formatting correction

Exact-head Standard CI `49752402911` stopped at gofmt only: the new rollback assertion map needed column alignment after two delegation checks were added. Vet and race tests were skipped in that attempt; no behavioral failure was observed. Corrected in `c6676ff861dcc96e5ff535180ec45c1246be638b`. New exact-head Standard CI `49752538426` and Host Runtime `49752538430` are pending/running for that SHA. Earlier-head results are not inherited.


### §6.86 delegated child creation rollback regression

Added `TestEnsureDelegatedJobRollsBackChildWhenExecutionTransitionFails`. It injects a failure into the planned → running update after the child Job insert and verifies the transaction leaves neither a child Job row nor a partially advanced delegation record. This directly exercises the atomicity guarantee for Child Job creation plus durable association. Test commits: `7651101331a1b42ec9d33f64e975852c5eece32b` and formatting correction `3d21c2c8c06b5f9a2dfd9da58aa6c75b27b9ca80`. Exact-head CI/Host Runtime runs for the new head are pending; no prior-head results are inherited.


### §6.86 parent Job ownership required before plan persistence

A final orphan-lineage check found that `CreateDelegationPlan` could persist a plan/task set even when its `parent_job` did not exist. `EnsureDelegatedJob` later rejected child materialization, but the plan itself remained orphaned. The SQLite persistence boundary now checks parent Job existence inside the same transaction before accepting either a new or idempotent plan. The missing-parent regression now asserts that no plan, task, or child Job row is left behind; existing storage fixtures explicitly create their parent Jobs. This makes the parent → plan → task → child identity chain complete from its first durable write.

Code commits: `8f60be0cfadfb04f27bf62b33b56e5fa52514ba8` and `e0914381bacf595235ddcdf393f681ac9ad9daa2`. Exact-head Standard CI `49753235447` is pending and Host Runtime `49753233286` is running for this head; no earlier-head validation is inherited.


### §6.86 parent-fixture formatting correction

The first Standard CI attempt for the parent-existence guard (`49753235447`) stopped at gofmt only: one `parent-2` fixture call was indented one tab too far. Vet and race tests were skipped. Corrected in `05b500bbc7151064f99d965a03b918a6b1f2c54f`; exact-head Standard CI and Host Runtime results for this SHA are pending and will be evaluated independently.


### §6.86 current exact-head validation checkpoint

For code head `05b500bbc7151064f99d965a03b918a6b1f2c54f`, Host Runtime run `49753385588` completed SUCCESS: real Linux Bubblewrap and macOS Seatbelt both passed. Standard CI run `49753385660` remains IN_PROGRESS. Its changed-Go-file gofmt and Vet steps have passed; the full race suite is running, Chromium browser E2E is running, and the merge-tree audit has passed. Cross-builds are still finishing. No overall Standard CI pass is claimed until all jobs complete.


### §6.86 exact-head validation completed

Code head `05b500bbc7151064f99d965a03b918a6b1f2c54f` passed exact-head Standard CI run `49753385660` and Executor Host Runtime run `49753385588`. Standard CI passed all nine jobs: changed-Go-file gofmt, Vet, full `go test -race ./...`, command builds, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six cross-builds. Host Runtime passed real Linux Bubblewrap and macOS Seatbelt. This validates the current source/test candidate and host isolation checks; it is not live external Provider acceptance, real-world multi-Agent quality acceptance, or final user acceptance.


### §6.87 Artifact V4 event provenance must resolve

A cross-lifecycle audit found that Artifact V4 preflight rejected a ref whose referenced Event existed under a different Job, but accidentally accepted a non-empty `event_id` that did not exist in the archive at all. That allowed an imported Artifact Ref to retain dangling event provenance. Preflight now requires every non-empty EventID to resolve in the archive's event index and then verifies exact Job ownership. Added an import regression that rewrites a valid archive's ref to a missing Event ID, recomputes the archive digest, and verifies rejection occurs before any destination Job, event, blob, or ref is inserted.

Code commits: `0be65d27e63f05d20893394d7367bb1d95082a1c` and `367cbc268d8a633a32975faa2b6014bb85429f23`. Exact-head CI and Host Runtime runs for this new head are not yet visible; validation is pending and no earlier-head results apply.


### §6.87 formatting correction and exact-head rerun

The first Standard CI attempt for the missing-event provenance regression (`49754596850`, code head `367cbc268d8a633a32975faa2b6014bb85429f23`) stopped at the changed-Go-file gofmt gate only. The diff showed expression spacing and map-key alignment in the new test; Vet, race tests, and command builds were skipped. Corrected in `4be3e7573c35d7782525e7449669ee04edd91f3a`. New exact-head Standard CI `49754733505` and Host Runtime `49754733394` are queued/pending for that SHA; no earlier-head results are reused.


### §6.87 archive-fixture digest correction and latest validation

While preparing the malformed-archive regression, review of its frame-rewrite helper caught a fixture bug before behavioral execution: the recomputed digest initially included the four-byte trailer marker, whereas the V4 reader hashes only the magic and frames before that marker. Corrected the helper to hash the frame stream first, then append marker and digest in `75b049149b76a5dd2fd4dc548a1ac07982edaff1`. The intermediate run `49754733505` was superseded/cancelled by the new push before its Go tests ran; its merge-tree audit and several cross-builds had passed, but it is not a validation result for the latest head. Latest exact-head Standard CI `49754892532` is pending and Host Runtime `49754892533` is running for `75b049149b76a5dd2fd4dc548a1ac07982edaff1`.



## 6.88 RAW-RAG status and operational-permission documentation reconciliation (2026-12-17)

A documentation consistency pass found that the opening status and the earlier Session Event security subsection in `docs/MEMORY_RAW_RAG.md` still described the pre-Artifact-CLI state and said the SQLite WAL/SHM permission boundary had not yet been addressed. Later sections already documented the completed mixed SessionEvent/Artifact retrieval, Artifact CLI, and workspace purge work, while `docs/OPERATIONS.md` now records the operational sidecar controls.

Updated the RAW-RAG document to make its current-state summary consistent with the implemented candidate:
- Workspace-scoped FTS5/trigram search uses the redacted projection; mixed SessionEvent/Artifact retrieval and provenance-preserving RRF are implemented.
- Artifact CLI capture/read/metadata search and explicit Memory enable/disable are available; capture remains default-off for indexing.
- V4 archive, workspace dry-run/explicit purge, and artifact projection/FTS cleanup are documented as implemented.
- Real user-task retrieval evaluation, complete retention/erasure orchestration, static encryption/key lifecycle, external-copy deletion, and workspace rebind remain open.
- WAL/SHM files follow process umask; sensitive Unix-like deployments require a private database directory and `umask 077` (or service-manager `UMask=0077`). This is operational access control, not encryption.

Integration-candidate documentation commit: `df7af7d6abd1bd492117baac63ba74a7e8df69ea` on `integration/runtime-artifact-v1-stack`. This commit changes documentation only; exact-head CI and Host Runtime validation must be checked independently. No production code or test behavior changed. PR #126 remains Draft/Open/unmerged; PR #112 remains Draft/Open/unmerged; `main` and source PRs are unchanged.

## 6.89 Git / Worktree execution-isolation boundary audit (2026-12-17)

A follow-up architecture audit checked whether the current Runtime's durable Job/Workspace identity also owns a Git branch or Git Worktree. It does not. The distinction is now explicit:

- The SQLite `jobs` row persists `workspace_id` and `workspace_path`; it has no Git repository identity, branch, commit SHA, Worktree path, or Worktree lifecycle fields.
- The Worker is configured with one canonical `WorkspacePath`. Recovery revalidates that path against the persisted Job workspace before resuming, but it does not provision a per-Job directory.
- `cmd/loom/main.go` resolves one `workDir`, constructs one Executor, and registers `plugins/pack/code.Pack{Exec: exec, Root: workDir}` plus `plugins/pack/files.Pack{Root: workDir}`.
- `plugins/pack/code/pack.go` explicitly documents that the Executor.Root is fixed at Setup and concurrent Jobs share it; per-Job Git branches / working directories are future work.
- Delegated child Agents are built through the same App and tool packs, so delegation does not implicitly create a separate filesystem root. Durable child Job identity and JobLock protect lifecycle ownership, not filesystem write isolation.
- Docker, Bubblewrap, and Seatbelt constrain process capabilities around the configured workspace; they do not themselves create a unique Git Worktree or prevent two authorized Jobs from editing the same mounted files.

Conclusion: Loom currently has durable task/workspace identity, Git-managed source history, and host/process sandboxing, but **not Job-scoped Git Worktree isolation**. Do not describe current multi-Agent execution as isolated parallel code work. In particular, increasing child concurrency is not equivalent to safe parallel editing when Agents share one workspace.

No Worktree manager, automatic branch/commit policy, merge/conflict resolver, or Job-owned cleanup is being introduced in this pass. Those capabilities should be considered only when real parallel code-editing is an accepted product requirement. A future minimal design must first define ownership and recovery for: (1) Job/Child Job -> isolated path + branch, (2) stable commit/checkpoint identity across Resume, (3) explicit integration into the parent workspace, and (4) safe cleanup that never deletes a shared or still-recoverable workspace. Until then, keep shared-workspace behavior explicit and avoid adding speculative Git orchestration infrastructure.

This is a source-level architecture audit, not a new runtime feature or end-to-end parallel-editing acceptance. PR #126 remains Draft/Open/unmerged on its existing base; this documentation entry is confined to the master-plan branch. No source PR or `main` was modified.

## 6.90 Workspace path identity and recovery/rebind boundary audit (2026-12-17)

A source audit traced Workspace identity from CLI startup through Job persistence, Worker recovery, Resume, and destructive cleanup:

- `resolveWorkspace` converts the supplied path to an absolute path, resolves symlinks when possible, cleans it, and derives `workspace_id` as SHA-256 of that canonical path. The path and ID are therefore location-derived, not a portable project identity.
- New Jobs persist the resolved Workspace ID/path. Moving or renaming the directory changes the derived ID; starting Loom at the new location therefore selects a different Workspace namespace. Existing Jobs are not silently adopted.
- Direct Resume validates the Job's stored Workspace ID/path against the App's current Workspace before recovery mutation. Worker recovery independently re-reads Job status and ownership after acquiring its execution lease, then rejects candidates whose Workspace ID or canonical absolute path differs from the Worker's configured root.
- Workspace purge is explicitly scoped by the derived Workspace ID and takes a fresh Job ownership snapshot inside `BEGIN IMMEDIATE`. It does not infer ownership from a similar directory name or a moved path.
- No supported Workspace rebind/move operation was found. There is no migration that updates Job ownership, Artifact refs, delegation lineage, Memory projections, or other workspace-scoped records to a new path identity.

Operational consequence: moving a Loom workspace/database pair is not currently a supported transparent Resume operation. Do not work around this by manually rewriting `workspace_id` or `workspace_path` in SQLite; that could split or misattribute Job, Artifact, Memory, and delegation provenance. Preserve the original path for recovery, or treat the moved directory as a separate Workspace until an explicit, transactional rebind design exists.

Decision: keep path-derived identity for the current single-user/local model; do not add a rebind command as a quick path-string update. A future rebind must define whether identity is preserved or re-derived, validate the target root, hold the relevant Job execution locks, update all workspace-owned records atomically, rebuild derived projections, and prove that old/new paths cannot concurrently claim the same recoverable Jobs. Until those semantics and a real migration use case are established, fail-closed rejection is safer than automatic adoption.

This is a source-level audit and documentation-only clarification, not a new migration or feature. PR #126 remains Draft/Open/unmerged on its existing base; this entry is confined to the master-plan branch. No source PR or `main` was modified.


## 6.91 Memory / Artifact retention, archive and deletion boundary audit (2026-12-17)

This pass separates four operations that must not be described as interchangeable: SessionEvent retention, Workspace purge, archive export/import, and deletion of external backup copies. The reviewed source is the cumulative candidate on PR #126 at `df7af7d6abd1bd492117baac63ba74a7e8df69ea`; the latest commit is documentation-only, so the inspected implementation is unchanged from the candidate code head. PR #126 remains Draft/Open/unmerged.

### SessionEvent retention is deliberately narrow

- `PreviewSessionEventRetention` and `PruneSessionEventsBefore` operate on raw `session_events` for one explicit Workspace and cutoff. Events without a provable Job owner are excluded.
- Archive-mode Jobs are eligible regardless of their historical Job/Step statuses because imported archive history is non-executable.
- Live-mode Jobs are eligible only when Job status is `done` or `cancelled` and no Step remains non-`done`. Failed live Jobs are retained, including a failed Job with no Steps, because the current lifecycle does not prove that its event history is no longer needed for recovery/reconciliation.
- Raw event deletion and redacted search-projection/FTS cleanup are coupled through the SQLite delete trigger. Rebuilding the search index does not resurrect a pruned event because the raw source is gone.
- This operation does not delete Jobs, Steps, Facts, Usage, Artifacts, Delegation records, or user-created exports/backups. It is event retention, not Workspace erasure.

### Workspace purge is a separate logical deletion boundary

- Preview is read-only and reports workspace-attributable Jobs, Steps, Facts, Usage, Decisions, legacy Events, SessionEvents, Delegation plans/tasks, and Artifact rows; unowned NULL/orphan records are reported separately rather than guessed into a Workspace.
- Apply obtains a fresh exact Job ownership snapshot under `BEGIN IMMEDIATE`, then deletes dependent Artifact refs/blobs, Job-owned records, SessionEvents (with projection/FTS cleanup), Delegation rows, and Jobs in dependency order in one transaction.
- Artifact-only Workspaces are handled even when no Job rows exist. Repeated apply is idempotent, other Workspaces are isolated, and injected late failures roll back the transaction.
- Artifact Ref deletion cascades its Memory opt-in policy and projection; FTS deletion follows the projection trigger. A Blob is collected only after the last Ref in that same Workspace is gone.
- Rows whose ownership cannot be established safely remain untouched. This is intentional fail-closed behavior, not a promise that every legacy/orphan row is included.

### The two archive formats have different coverage

| Format | Included | Not included / important semantics |
|---|---|---|
| Memory JSONL V2/V3 | Jobs, DAG Steps, raw SessionEvents, checksum and source workspace metadata | Not a full Workspace backup: excludes Artifact blobs/refs, Facts, Usage, Decisions, Delegation policy/state, project files, model/API secrets and external dependencies. Import remaps to an explicit destination Workspace and forces every imported Job to `execution_mode=archive`; imported history cannot be resumed as live work. |
| Artifact V4 | Jobs, Steps, raw SessionEvents, Artifact blobs/refs, and opaque Job ownership for EventIDs whose raw events were already pruned | Does not transfer Artifact Memory opt-in policy. Imported Artifact refs remain default-off for Memory indexing and require explicit re-authorization. This is a separate archive contract, not a SQLite database backup or complete deployment restore. |

Both formats preserve sensitive raw content. Checksums detect accidental corruption/truncation; they do not encrypt archives or authenticate their origin. Archive files and import spools must be treated as sensitive data. A successful import is a history migration, not proof that external tools, project files, secrets, model configuration, or remote side effects have been restored.

### Backup resurrection and secure-erasure limits

A local purge cannot revoke copies already made outside the live database: exported JSONL/V4 archives, cold backups, SQLite Online Backup snapshots, copied database/WAL files, cloud sync, or user-managed replicas. Restoring an older snapshot can reintroduce rows that were later pruned or purged. No backup inventory, deletion registry, tombstone overlay, or restore-time erasure reconciliation was found in the reviewed candidate.

Deleting SQLite rows is logical application-level deletion, not a verified secure erase of storage media or every historical page/WAL/backup copy. The existing private-directory/umask guidance is access control, not at-rest encryption or cryptographic erasure. Do not promise that Workspace purge makes historical copies unrecoverable.

### Decisions and remaining P2 work

1. Keep SessionEvent retention narrow; do not silently extend it to Jobs/Steps/Facts/Usage/Artifacts.
2. Keep Workspace purge explicit and workspace-scoped; preserve unknown-owner rows rather than guessing.
3. Keep Memory JSONL and Artifact V4 as distinct documented transfer formats. Do not label either as a complete backup.
4. Do not add generic backup/tombstone infrastructure before there is a concrete backup inventory, restore workflow, retention requirement, and threat model.
5. Memory JSONL exporter/importer resource-bound parity is implemented and covered by regression tests. The CLI top-level help and `docs/OPERATIONS.md` were subsequently reconciled on PR #126: V3 export / V2+V3 import, explicit empty destination, forced archive mode, archive omissions, retention/purge semantics, external-backup limits, and the fact that Artifact V4 has no CLI export/import command are now explicit. P2 remains IN_PROGRESS pending real user-approved retrieval evaluation. Static encryption/key lifecycle remains a separate deployment-driven decision.

No production code change was justified by this audit. This is a source/test and documentation-boundary review, not secure-erasure certification, a full backup/restore acceptance, or real-task retrieval-quality acceptance.


## 6.92 CLI and operations contract consistency audit (2026-12-17)

Reviewed the cumulative PR #126 candidate after §6.91 and compared the actual `cmd/loom` command dispatch/flags with `docs/OPERATIONS.md`, `docs/MEMORY_IMPORT.md`, `docs/MEMORY_RAW_RAG.md`, and the retrieval evaluation contract.

Findings and corrections committed to PR #126 (not merged):

- `loom memory import` was implemented, exposed through command dispatch, and covered by CLI tests, but omitted from the top-level `loom` usage text. The help now lists its explicit existing-empty-target requirement and `-in` archive argument.
- `docs/OPERATIONS.md` still described the obsolete JSONL V1 export-only contract, claimed import was unsupported, and omitted current prune/purge and Artifact CLI semantics. It now describes V3 export, V2/V3 import, explicit destination remapping, forced `execution_mode=archive`, raw archive sensitivity/checksum limits, format omissions, event retention, workspace purge, and external backup resurrection.
- The operations guide now lists the actual Artifact CLI surface (capture/search/read and explicit Memory indexing enable/disable/search) and explicitly states that Artifact V4 currently has Store/API support but no CLI export/import subcommands.
- No runtime archive format, import transaction, retention rule, purge behavior, or Artifact storage behavior changed in this pass.

Candidate commits:
- `af509aff` — add `memory import` to top-level CLI help.
- `ccc946d1` — align operations documentation with current archive, retention, purge and Artifact CLI behavior.

Validation status at audit time: source files were re-read from the exact PR #126 head `ccc946d126760d49dd82f952d78d7b72aa9fe1ee`; the help line and operations section were verified in that tree. Standard CI and Host Runtime CI were running for this exact head at the time of this entry; do not infer success until those exact runs complete. PR #126 remains Draft/Open/unmerged on its existing base. PR #112 remains Draft/Open/unmerged on its existing base. No source PRs were closed, no branches deleted, and `main` was not modified.

Decision: keep P2 IN_PROGRESS only for the labelled, user-approved real-history retrieval evaluation and any concrete failure-driven follow-up. Do not add Artifact V4 CLI commands, a backup service, tombstone overlay, encryption/key management, or embedding infrastructure without a demonstrated requirement.



## 6.93 MCP external-tool side-effect and recovery classification audit (2026-12-17)

A focused source audit traced the MCP tool adapter into the durable tool-attempt protocol:

- `plugins/pack/mcptools/pack.go` wraps arbitrary third-party MCP tools as Loom `api.Tool` values. The adapter already used explicit `DefaultAction: Confirm` and `Declared: true`, correctly refusing to trust server-provided read-only claims for approval.
- The wrapper did not set `Irreversible`. Consequently, the durable `tool_attempt_started` event could record a generic MCP call as non-irreversible even though the adapter has no provider-specific knowledge of whether the remote operation writes state, sends a message, charges an account, or triggers another external effect.
- `kernel/session/loop.go` persists attempt metadata before invoking the tool. If the process exits after invocation but before the result event is durable, recovery must not infer success or absence of a remote side effect. `Idempotent` is also not inferred from a tool name or a server annotation; it requires a provider-specific guarantee.

Correction committed to PR #126:
- `60a75240` — all generic MCP-wrapped tools now set `Irreversible: true`. This is deliberately conservative: unknown external outcomes cannot enter automatic self-heal/retry paths as if they were safe to repeat.
- `ec6df65a` — added a regression test asserting MCP tools require explicit confirmation, are marked irreversible, do not claim idempotency, and do not claim read-only semantics.

Decision and limits:
- Keep `Idempotent` false for generic MCP tools. A future provider adapter may set it only when it can prove a stable remote idempotency-key contract and test duplicate submission against that provider.
- This metadata correction improves fail-closed recovery classification; it does not make a remote operation idempotent, query its outcome, undo it, or guarantee exactly-once execution.
- No provider-specific idempotency-key propagation or remote outcome lookup was found in the generic MCP bridge. P1 therefore remains OPEN until a concrete side-effecting provider integration proves duplicate suppression and post-timeout outcome reconciliation.
- The new regression test and full CI for the exact PR #126 head must pass before treating this correction as validated. No live external provider or credentials were used.

PR #126 remains Draft/Open/unmerged on its existing base. This entry is confined to the master-plan branch; no source PRs were closed, no branches deleted, and `main` was not modified.



## 6.94 Bounded Multi-Agent delegation and P4 readiness audit (2026-12-17)

A source-level pass compared the versioned delegation contract, scheduler, App wiring, child Agent construction, and DAG execution model.

### What is implemented and durable

- The parent receives `delegate_tasks` and `list_agents` as invocation-scoped tools. Child Agents are built without those parent-only tools, including after direct child Resume; this prevents accidental recursive delegation and capability leakage.
- A delegation plan is structurally validated and its dependency graph is checked before child Jobs are materialized. The complete plan and stable child Job IDs are persisted before any child starts.
- Runtime scheduling is bounded by host policy (defaults in App wiring: at most 16 tasks per invocation and 4 concurrent children). Ready tasks run in bounded waves; dependencies are passed to later tasks as structured prerequisite reports.
- Each child has a stable Job identity, execution lock, durable event history, and report lifecycle. Recovery resumes the same child Job rather than creating a replacement. A terminal report is checked against the child Job result when that row remains available.
- Parent Resume reconciles the persisted delegation invocation before replaying the parent conversation. Existing cross-process acceptance exercises a parent/child crash boundary and same-child recovery.
- DAG execution separately persists the complete plan before starting steps, uses generation-fenced transitions for Steer/replan races, and blocks on ambiguous prior-generation outcomes rather than silently rerunning them.

### Explicit V1 limits (not bugs to paper over)

- Delegation is one level deep by construction: only the top-level parent receives delegation tools. Child Agents cannot recursively delegate.
- `ContextRefs` and per-task `BudgetUSD` are rejected by contract validation because context resolution and per-task budget enforcement are not implemented.
- The runtime supports a bounded static task graph for one parent invocation. It does not yet let a running child dynamically add tasks, revise a live graph, or transfer ownership of an execution to another parent.
- Child reports carry summaries, artifact references, verification evidence, and unresolved items. The contract validates their shape and task/Agent identity, but it is not a general artifact authorization or cross-workspace reference resolver.
- Concurrency is bounded, but this does not establish filesystem isolation. The existing code pack still uses the configured Workspace root; Jobs/Child Jobs do not receive private Git Worktrees or automatic branch/merge ownership.
- Scripted/local acceptance proves persistence and recovery mechanics, not collaboration quality across live model providers, the quality of task decomposition, or correctness of generated code changes.

### Decision / P4 entry gate

Keep the current bounded one-level delegation model until a real task evaluation demonstrates that recursive or dynamically mutating delegation is necessary. Do not add context-reference resolution, per-task budgets, nested scheduling, or Worktree orchestration speculatively.

P4 (DAG/dynamic coordination) may begin with a narrow design spike only after P3 has:
1. A user-approved real task set with parent decomposition and child output acceptance criteria.
2. Measured outcomes for delegated vs. direct execution (quality, retries, wall time, token/cost, and operator interventions).
3. A clear artifact handoff and workspace-write ownership rule for tasks that modify code.
4. Live-provider acceptance for at least one representative collaboration path, while retaining deterministic local recovery tests.

Until those conditions are met, P3 remains PARTIAL and P4 remains NOT STARTED. This is a source-level readiness audit and plan update, not a live-provider benchmark or a new runtime feature. PR #126 remains Draft/Open/unmerged on its existing base; PR #112 remains Draft/Open/unmerged on its existing base. No source PRs were closed, no branches deleted, and `main` was not modified.

## 6.95 Shared-workspace write-concurrency and retrieval-metric audit (2026-12-17)

A source-level audit followed the P3 scheduler into the actual file tools and command executors, and reconciled the Memory retrieval smoke-test metric definitions against the implementation.

### Shared-workspace write boundary

- `cmd/loom/main.go` registers one `code.Pack` with `Root: workDir`, one `files.Pack` with the same root, and one shared command executor rooted at that same workspace. Child Agents are built through the same App/Host and therefore receive the same registered tool implementations.
- `plugins/pack/code/pack.go` resolves each `write_file` path and calls `os.WriteFile` directly. There is no per-path mutex, atomic temp-file/rename protocol, optimistic content-version check, or child-specific write root in this tool. Concurrent writes to the same path are therefore not serialized or conflict-detected; callers must not assume deterministic last-writer semantics or safe merge behavior.
- `run_command` uses the same configured executor root. The local executor starts commands in subdirectories of that root; Docker mounts the whole root at `/work` (with `.git` read-only), and the other sandbox modes constrain process access but do not provision a distinct workspace per Job.
- `plugins/pack/internal/pathguard.Resolve` protects lexical traversal and existing symlink escapes, but its own comment explicitly warns that callers must avoid untrusted concurrent processes replacing path components between validation and file I/O. The check-then-open sequence is not a race-free filesystem capability boundary.
- The durable JobLock protects Job lifecycle ownership/recovery. It is not a workspace-wide or path-level write lock, and distinct Child Job IDs do not mutually exclude writes to the same file.

### Decision

This is a real P3 boundary, not evidence that the current scheduler is incorrect for read-only/research tasks. Until workspace ownership exists, code-modifying child tasks that may overlap on the same files must be serialized by task design or explicitly assigned disjoint paths. Parent/child parallelism must not be described as isolated parallel code editing.

Do not add a generic lock manager as a partial substitute: a process-local mutex would not coordinate multiple Loom processes, while a cross-process path lock still would not provide reviewable branch isolation, conflict resolution, or safe parent integration. The next code-editing slice should be designed as one coherent Job/Child Job workspace ownership contract: private working directory or Git Worktree, stable commit/checkpoint across Resume, explicit parent integration, conflict handling, and safe cleanup. It should be justified by a user-approved real task set and tested across process restart. Until then, keep P3 PARTIAL and keep P4 NOT STARTED; do not claim write isolation.

### Memory smoke-metric implementation check

The deterministic retrieval test has exactly one labelled relevant event per query and uses fixed cutoff `k=3`. Its Precision@3 calculation is therefore `1/3` when the expected event appears and `0` otherwise, even if fewer than three results are returned; Recall@3 is binary for that one relevant event; MRR@3 uses the expected event's reciprocal rank. This matches the evaluation document's stated convention. The test logs aggregate P@3 / Recall@3 / MRR@3, but only enforces Recall@3 = 1.0 as a hard quality assertion; P@3 and MRR@3 are diagnostic output, not acceptance thresholds. Workspace leakage remains a hard failure.

No production code changed in this audit. The retrieval fixture remains a task-derived lexical smoke test, not a labelled private-history benchmark or evidence of semantic retrieval quality.

## 6.96 P2/P3 evaluation execution contract (2026-12-17)

This entry turns the existing P2 retrieval and P3 collaboration gates into an executable acceptance protocol without importing private user history into Git or CI.

### P2: local retrieval evaluation

- The current exporter is an archive/transfer mechanism, not a query-filtered benchmark exporter. Treat any export as sensitive raw history; never attach it to a PR, commit it, or use it as a CI fixture.
- The first real-history evaluation must be assembled locally from a user-approved, manually minimized and redacted sample. Preserve stable synthetic event IDs and workspace labels, but remove credentials, personal data, client identifiers, and unrelated business content before annotation.
- Keep query text, relevance labels, and retrieved payloads as separate local files. Label multiple relevant events where appropriate; report macro Recall@1/3/5, Precision@3/5, MRR, empty-result rate, and workspace leakage. Do not reuse the smoke test's one-relevant-event denominator for a multi-relevant labelled set without stating the metric convention.
- Record a baseline before changing retrieval code. For every miss, identify whether the evidence was absent from the event corpus, removed by redaction, rejected by query construction, or ranked below the cutoff. Only the last two categories justify retrieval algorithm changes; missing capture is an ingestion/lifecycle problem.
- No private sample is currently present in the repository, and no production retrieval-quality claim is made. P2 remains IN_PROGRESS pending this local evaluation and review of its aggregate results.

### P3: representative collaboration acceptance

Use a small, user-approved task set with explicit acceptance criteria and classify each task by write ownership before running it:

1. **Read-only parallel tasks:** children may inspect different concerns and return evidence/report references; verify parent aggregation, provenance, unresolved questions, and bounded scheduling.
2. **Disjoint-path code tasks:** only permit parallel edits when each child owns an explicitly non-overlapping path set; verify changed-file lists and run the integrated test suite after parent review.
3. **Overlapping-path code tasks:** serialize writers under the current shared-workspace design. Do not interpret successful Job completion as conflict detection or isolation.

For each task, compare delegated execution with a direct single-agent baseline using output acceptance, test outcomes, retries, wall time, token/cost, operator interventions, and changed-file overlap. Include at least one process-restart recovery run. A successful scripted provider test is not a substitute for representative live-provider collaboration.

### Tool idempotency is not workspace ownership

The code pack's `write_file` is marked `Idempotent: true` because repeating the same overwrite request has the same intended file contents in the absence of intervening writers. This flag does not serialize distinct writes, detect stale content, protect against lost updates, or isolate child workspaces. The current `eventlog.Replay` reports every durable attempt-start without a result as `UnknownToolAttempt` and blocks automatic replay regardless of its `Idempotent` bit; that is the correct fail-closed behavior. If an operator later verifies `not_executed` and resolves the attempt, a subsequent write still has no content-version precondition and can overwrite a different writer's newer change. Keep the existing conservative shared-workspace restriction until write ownership and parent integration are implemented and accepted.

No production code or private user data changed in this audit. P2 remains IN_PROGRESS, P3 remains PARTIAL, and P4 remains NOT STARTED.

## 6.97 MCP transport, server-initiated requests, and side-effect boundary audit (2026-12-17)

A follow-up source audit traced the generic MCP tool wrapper through Manager, Client, stdio/Streamable HTTP transports, and the server-initiated elicitation/sampling adapters.

### Confirmed safety boundary

- Every exposed MCP tool is wrapped with `DefaultAction: Confirm`, `Declared: true`, and `Irreversible: true`. The wrapper deliberately does not trust third-party annotations to claim read-only or idempotent behavior. The session layer therefore serializes these tools conservatively and treats an interrupted started call as an unknown outcome.
- `Manager.Call` routes by the registered `server__tool` name to the selected Client; `Client.CallTool` sends a `tools/call` request using the caller's context. Streamable HTTP binds the request to that context and closes the response body on return; stdio waits on either the matching response, process exit, or caller cancellation.
- A transport error, timeout, process exit, malformed response, or MCP tool-level `isError` response is not proof that the remote server performed no side effect. The conservative irreversible classification remains appropriate; do not downgrade MCP calls to retryable based on an error string or local timeout.
- Stdio MCP server processes receive only explicitly configured environment entries plus PATH, HOME, and LANG, rather than the complete Loom process environment. This reduces accidental credential inheritance, but explicitly configured environment values and HTTP authorization headers remain sensitive configuration that must be scoped to the intended server.

### Server-initiated elicitation and sampling

- Elicitation is opt-in per server connection. The current approval adapter flattens URL/form requests into a text prompt; form answers are parsed as string key/value pairs, not validated against MCP field types, required constraints, or enum constraints locally. The remote server remains responsible for validating submitted values. This is a deliberately limited text interaction, not a structured-form UX.
- Sampling is also opt-in. The protocol parser accepts bounded plain-text messages only (up to 100 messages and 200,000 characters), rejects tool use and non-text content, and rejects requests for other server context. The current adapter routes the request through Loom's configured model caller rather than inventing a second model stack; it defaults to the `default` route. The adapter itself does not add a distinct per-sampling approval step or a separate budget, so the effective budget/policy boundary is the injected Router/Call implementation.
- Server-initiated requests are handled outside the normal Agent tool list. They are protocol callbacks nested within the active MCP operation, not independent Agent tool calls with their own durable ToolCallID. The enclosing MCP tool attempt remains the durable recovery boundary; if the outer call has no durable result, Resume must continue to fail closed.
- In Streamable HTTP, a server-initiated request received in an SSE response is handled asynchronously, and its reply is posted separately. This is protocol plumbing, not evidence of remote tool idempotency or exactly-once execution.

### Decision

Keep the current blanket irreversible classification for generic MCP tools. Do not add automatic retries, trust remote read-only annotations, or infer a safe outcome from transport cancellation. A future provider-specific MCP integration may narrow this only when it supplies a concrete operation identity/idempotency contract and a remote outcome lookup/reconciliation path, with tests covering timeout-after-submit and duplicate submission.

The elicitation and sampling limitations are explicit product-scope constraints, not blockers for the current P1 fail-closed behavior. If a structured form UX or independent sampling budget becomes a real requirement, design that as a separate capability with its own acceptance tests. No production code or live external provider was changed or exercised in this audit. PR #126 remains Draft/Open/unmerged on its existing base; PR #112 remains Draft/Open/unmerged on its existing base. No source PRs were closed, no branches deleted, and `main` was not modified.

## 6.98 Memory and Artifact archive import integrity audit (2026-12-17)

A source audit traced Memory JSONL V2/V3 and Artifact V4 export/import paths, including the preflight validators, private spool files, transaction boundaries, and DAG validation.

### Confirmed import guarantees

- Memory import copies the caller stream into a bounded private temporary spool, syncs it, performs a complete read-only validation pass, then opens one destination transaction and replays/revalidates the same spool. Checksum, parser, projection, or constraint errors roll the transaction back. Imported Jobs are forced to `archive`; the source execution mode is provenance, not permission to resume.
- Memory JSONL validation is strict about supported versions, record order, unknown fields, duplicate JSON keys (including case-fold aliases), UTF-8, line/archive/record/identity limits, duplicate Job/Step/Event identities and event sequence pairs, ownership references, checksum, and physical EOF. The importer rebuilds the redacted search projection from preserved raw events.
- Artifact V4 import similarly uses a bounded synced 0600 spool, strict framed metadata parsing, payload/aggregate limits, archive digest and physical EOF checks, blob SHA-256 verification, preflight identity/provenance checks, and one transactional replay. It verifies the applied summary and projection count before commit. Imported Jobs are forced to `archive`.
- Both importers revalidate the exact spooled bytes during apply; the caller-owned input stream is not reread after preflight. The spool is removed on normal completion/error paths. Abrupt process termination can still leave a temporary spool file; this is cleanup residue, not a partially committed import.

### Concrete validation gap: Artifact V4 dependency cycles

- Artifact V4 preflight verifies that each Step dependency names an existing Step in the same Job and rejects duplicate dependency IDs, but `artifactV4Preflight.finish()` does not detect self-dependencies or longer dependency cycles.
- The runtime DAG constructor (`plugins/orchestrate/dag.DAG.validate`) explicitly rejects cycles. Artifact import does not call that constructor; it validates and inserts the archived Step rows directly.
- Because imported Jobs are forced to `archive`, this does not make imported work automatically executable or bypass Resume's archive-mode guard. It does mean a malformed/corrupt-but-checksummed archive can be accepted as historical data even though its dependency graph could never be accepted as a runtime DAG.
- Normal plan creation goes through DAG validation, so this is primarily a defensive archive-integrity gap (including protection against externally constructed archives or manually corrupted source databases), not evidence that normal Loom planning emits cycles.

### Decision / implementation

- Implemented on the existing PR #126 integration candidate in commits `ede46f3` (Artifact V4 preflight cycle detection) and `c61656a` (focused preflight tests).
- Preflight now rejects self-loops and multi-step cycles while continuing to accept valid acyclic dependencies. The implementation reuses the existing preflight graph and does not change the archive wire format.
- Imported Jobs remain forced to `archive`. Exact-head PR #126 Standard CI run `50004524553` passed all 9 jobs, and Host Runtime run `50004524758` passed both Linux Bubblewrap and macOS Seatbelt. The cycle-check hardening is accepted at source/CI level; this does not replace representative archive-import acceptance with externally constructed cyclic archives.
- Do not change the existing Memory V2/V3 format or add a new archive version for this validation-only hardening.

This audit and narrow hardening did not use private session data or exercise a live external provider. P2 remains IN_PROGRESS pending the approved local retrieval evaluation and successful CI/acceptance of the Artifact V4 cycle check. PR #126 remains Draft/Open/unmerged on its existing base; PR #112 remains Draft/Open/unmerged on its existing base. No source PRs were closed, no branches deleted, and `main` was not modified.


### Artifact V4 cycle-check verification refresh (2026-12-17)

- Re-read `artifact_import_v4_preflight.go`, `artifact_import_v4_preflight_test.go`, and the importer entry point at PR #126 head `c61656a938ed8173aaaa0ef72c4f46359f087341`.
- Confirmed the import path calls `validateArtifactV4Archive` against the synced private spool before applying records. Focused tests cover self-loop rejection, multi-step cycle rejection, and acceptance of an acyclic graph; existing importer tests cover malformed archives and destination non-mutation/rollback generally.
- There is not yet a dedicated end-to-end import test that constructs a checksummed cyclic Artifact V4 archive and asserts destination non-mutation. This is a narrow test-coverage improvement candidate, not a known bypass: the preflight gate is on the actual import path.
- Exact-head Standard CI run `50004524553`: 9/9 jobs passed. Exact-head Host Runtime run `50004524758`: Linux Bubblewrap and macOS Seatbelt both passed.
- PR #112 documentation head at this update: `5b72bf35fa83bb190ced28886647080c765ab08e`; its CI run `50004590015` passed all 8 jobs. Both PRs remain Draft/Open/unmerged on their existing bases; `main` remains untouched.


### Artifact V4 cyclic-import end-to-end regression (2026-12-17)

- Added TestImportArtifactArchiveRejectsCyclicStepsBeforeDestinationMutation on PR #126 head b6f1f2b8304520372e9af48b14be401f172558fe.
- The test starts from a real exported V4 fixture, inserts self-loop and two-node-cycle Step frames, recomputes the archive checksum, and invokes the public ImportArtifactArchive path.
- Both malformed-but-checksummed archives must fail with the dependency-cycle validation error. The test then asserts that destination Jobs, Steps, raw Events, search projections, Blobs, and Refs remain absent.
- This closes the previously identified end-to-end test-coverage gap if the exact-head CI passes. CI has not yet appeared for b6f1f2b; do not mark it accepted until Standard CI and Host Runtime complete.
- PR #112 documentation head da9323c099c70cc51b6fc23c9353961a15dc94db has exact-head CI run 50009916646 completed successfully. Both PRs remain Draft/Open/unmerged on their existing bases; main remains untouched.


### Artifact V4 cyclic-import end-to-end regression — CI accepted (2026-12-17)

- PR #126 test commit `b6f1f2b8304520372e9af48b14be401f172558fe` added a public-import-path regression using checksummed self-loop and two-node-cycle archives, asserting rejection before any destination Jobs, Steps, SessionEvents, search projections, Blobs, or Refs are written.
- The test was formatted in follow-up commit `2b067c7d9a7376b6e41766ac3ed930893e626e6d`; no test logic or production behavior changed in that formatting-only commit.
- Exact-head Standard CI run `50058105026` completed successfully (9/9 jobs), including Go checks, Chromium E2E, cross-builds, and historical merge-tree audit.
- Exact-head Host Runtime run `50058105013` completed successfully (2/2 jobs): Linux Bubblewrap and macOS Seatbelt.
- The cyclic-archive end-to-end non-mutation coverage gap is now closed at source/CI level. No claim is made that the test was run locally; GitHub CI is the verification evidence.
- PR #126 remains Draft/Open/unmerged on base `test/executor-host-runtime-acceptance`; PR #112 remains Draft/Open/unmerged on base `feat/eventlog-trace-correlation`. No source PRs were closed, no branches deleted, and `main` was not modified.

### Artifact V4 concurrent-import atomicity regression — CI accepted (2026-12-17)

- Added `TestImportArtifactArchiveConcurrentSameDestinationIsAtomic` on PR #126 in commit `734e2b5dbfc0645009e3b80edeba5524a73611ac`. It opens two independent SQLite Store instances against the same database file, races imports of the same Artifact V4 archive into one destination workspace, requires exactly one successful import, and checks the persisted Job/Event/projection/Blob/Ref state for completeness.
- The initial Standard CI run `50060158503` exposed only a gofmt failure caused by an extra blank line. Formatting-only follow-up commit `1bade10c7d1ef2aa8622aaeea8a4a7e85b9a2630` removed it without changing test or production logic.
- Exact-head Standard CI run `50060578586` completed successfully, and exact-head Host Runtime run `50060578596` completed successfully. The Artifact V4 same-destination concurrent-import atomicity regression is accepted at source/CI level. No claim is made that the test was run locally.
- Follow-up source audit confirmed both importers use bounded private temporary spools, preflight validation, one destination transaction, replay-time revalidation, post-write count/projection checks, and spool cleanup before commit. Artifact V4 spool tests explicitly verify mode 0600 and removal on Close; Memory import closes/removes its spool before commit. Context cancellation is checked between reads, but cannot interrupt an underlying Reader already blocked inside Read.
- PR #112 documentation head `eeb3b3fe17f5bb9a5346d40d049e2ba857a84979` passed exact-head CI run `50060658153`; this acceptance update is a subsequent commit and requires its own CI result.
- Both PRs remain Draft/Open/unmerged on their existing bases. No source PRs were closed, no branches deleted, and `main` was not modified.

## 6.99 Artifact Memory policy, projection, FTS, and Blob lifecycle audit (2026-12-17)

A source-and-test audit reviewed `artifact_memory_index.go`, `artifact_memory_policy.go`, `artifact_memory_search.go`, the Artifact schema/triggers in `artifact.go`, and the corresponding SQLite tests at PR #126 head `66110be3e72e5fd8a53532325fa79b0bb29c420a`.

### Confirmed lifecycle guarantees

- Capture creates the immutable Artifact Ref and workspace-scoped content-addressed Blob, but does not create an indexing policy. Missing policy is default-off.
- Opt-in is explicit and scoped by `(workspace_id, ref_id)`; the policy write is constrained by a matching Ref. Policy versions must be positive.
- Every policy mutation invalidates the existing projection in the same transaction. Revocation therefore removes the derived projection, and the projection-delete trigger removes its FTS5 postings. Search additionally joins the current enabled policy and requires the policy version and current Ref metadata to match the projection.
- Rebuild is workspace-scoped and transactional. It acquires the SQLite writer reservation before reading candidate metadata, processes bounded batches, checks size/text/extension/path eligibility, verifies Blob length and SHA-256, redacts the content, and commits the rebuilt projection as one unit. A failed or canceled rebuild rolls back the prior projection deletion and partial inserts.
- The text eligibility gate uses an extension allowlist, checks both source path and display filename, rejects sensitive directory components and selected credential filenames, rejects binary/invalid UTF-8/NUL payloads, and enforces a 256 KiB projection limit. It does not trust the Blob media-type field.
- Deleting a Ref cascades its policy and projection; the FTS delete trigger removes the matching postings. The Blob is collected only when no other Ref in the same Workspace references the digest. Workspace Artifact deletion and Workspace Purge remove only that Workspace's refs/blobs and derived index rows.
- Artifact V4 archive import intentionally does not transfer source indexing policy or derived projections. Imported Refs remain default-off until the destination explicitly opts them in.
- Existing tests cover default-off, explicit opt-in/revocation, redaction, sensitive/binary/oversize rejection, Windows-style path checks, stale projection metadata, workspace isolation, FTS cleanup, Ref deletion, shared-Blob retention, workspace purge, and import default-off behavior.

### Remaining boundaries and decision

- These guarantees describe logical SQLite state and transactional visibility. They do not securely erase prior page contents from database backups, copied database files, WAL/SHM files, filesystem snapshots, or exported archives. Restoring an older backup or re-importing an earlier export can reintroduce previously deleted content. Do not describe policy revocation, Ref deletion, or Workspace Purge as secure erasure.
- FTS trigger cleanup is covered by focused tests, but no separate crash/power-loss test currently proves physical media reclamation. SQLite transaction atomicity protects logical consistency; physical erasure is a different operational problem.
- The allowlist/redaction policy is conservative but not a formal secret classifier. It cannot guarantee detection of every credential or private datum embedded in otherwise eligible text. Explicit opt-in remains a user trust boundary; do not index all artifacts by default.
- No production code change was justified by this audit. P2 remains IN_PROGRESS pending user-approved local retrieval-quality evaluation and the broader backup/retention operational contract. No private user history was copied to the repository or CI.

### Verification state

- PR #126 Standard CI exact head `66110be3e72e5fd8a53532325fa79b0bb29c420a`: run `50062106238`, 9/9 jobs successful.
- PR #126 Host Runtime exact head `66110be3e72e5fd8a53532325fa79b0bb29c420a`: run `50062105737`; Linux Bubblewrap passed, macOS Seatbelt remained queued at the time of this audit. Host Runtime is therefore not yet fully accepted for this head.
- PR #112 previous documentation head `8b9bb8d57ae58ff2962b51f6582ab29bf3f12a12`: exact-head CI run `50061455608` succeeded. This new documentation update requires its own exact-head CI.
- Both PRs remain Draft/Open/unmerged on their existing bases. No source PRs were closed, no branches deleted, and `main` was not modified.



## 6.100 Artifact V4 export cancellation audit (2026-12-17)

A follow-up source audit compared cancellation behavior across the Memory JSONL V3 exporter and Artifact V4 exporter after the Memory JSONL per-record cancellation fix.

### Finding and correction

- Artifact V4 export already checks the request context while iterating Jobs, Steps, raw SessionEvents, Blobs, and Artifact Refs, and checks once more before committing its read transaction and writing the checksum trailer.
- The separate opaque historical EventID provenance query (used when retention has pruned the raw SessionEvent but an Artifact Ref still retains its provenance) was the one iteration without a per-record cancellation check. A cancellation triggered while writing one provenance frame could therefore allow later provenance frames to be emitted before the final cancellation check.
- PR #126 adds a cancellation check at the start of each historical-provenance iteration and closes the active rows on cancellation.
- A regression test creates two pruned event references, cancels from the writer after the first opaque provenance frame, and asserts that the second frame is not emitted.
- The preceding Memory JSONL V3 change checks cancellation before processing each Job, Step, and SessionEvent row. Its regression test cancels after the header and first Job record and verifies that no later Job or checksum record is emitted.

### Snapshot and publication boundaries

- Both exporters read through a single SQLite read transaction, so the exported logical rows are drawn from one database snapshot rather than independently timed per-table reads.
- The exporters commit their read transaction before writing the final checksum/trailer. A writer failure or cancellation during final trailer publication can leave an incomplete stream at the caller's destination; the stream is not itself an atomic filesystem publication protocol.
- The Memory JSONL CLI wraps export in a same-directory temporary file, sets POSIX mode 0600, syncs and closes it, and publishes with a no-replace hard link. A failed export does not publish the destination path; abrupt process termination can leave a hidden temporary file. On Windows, Go Chmod does not establish a restrictive DACL, so permissions inherit from the parent directory ACL.
- Artifact V4 export is currently a Store-level streaming API; do not infer that the Memory JSONL CLI's atomic publication guarantees automatically apply to every caller of Artifact V4 export.
- These are logical snapshot and publication guarantees, not secure-erasure guarantees. A partial stream, temporary file, backup, WAL/SHM copy, filesystem snapshot, or exported archive may retain sensitive data outside the live Workspace database state.

### Verification state

- Memory JSONL per-record cancellation implementation and regression test are in PR #126 commits 9321a626eefe6a6f776a9959f84df28e78d502cf and de3261aeea8188f7a99bea276ebcdbc2f25b0f5b; exact-head Standard CI run 50064828561 and Host Runtime run 50064828569 both succeeded.
- Artifact V4 provenance cancellation implementation is commit efa54603a5893ce883f668b654c17c1d7f3d0c07; its regression test is commit 117861944e68e365000f94fdd8adc152edc7b4ac. The new exact-head CI is pending and must be checked against the final PR #126 head before acceptance.
- No local execution is claimed. The new regression is source-reviewed but not yet CI-accepted.
- Both PRs remain Draft/Open/unmerged on their existing bases. No source PRs were closed, no branches deleted, and main was not modified.


## 6.101 SQLite WAL, backup/restore, and workspace-purge operational boundary audit (2026-12-17)

A source audit reviewed SQLite initialization, file permissions, retention, Workspace Purge, and the available CLI entry points at PR #126 code head `117861944e68e365000f94fdd8adc152edc7b4ac`.

### Confirmed database configuration

- `sqlite.Open` enables WAL mode, `busy_timeout=5000`, `synchronous=NORMAL`, and foreign keys through the SQLite DSN. The Go connection pool is limited to one open connection per Store.
- On non-Windows systems, `Open` chmods the main database file to `0600`, but this happens after schema initialization. The implementation does not chmod the containing directory or explicitly chmod the WAL/SHM sidecars.
- `store_permissions_test.go` explicitly documents that WAL/SHM sidecar modes follow the process umask (0644 under the default CI umask) and that the containing directory must therefore be private when raw session data is stored. The test verifies sidecar creation and main DB mode; it does not assert sidecar modes.
- Operational implication: a private database file alone is not a sufficient confidentiality boundary while WAL sidecars exist. Users must keep the database and its sidecars inside a directory inaccessible to other local users. On Windows, the implementation relies on inherited ACLs; it does not establish a restrictive DACL itself.

### Backup and restore inventory

- No supported SQLite backup/restore CLI, Store API, checkpoint command, `VACUUM INTO` flow, or backup registry was found in the current code tree.
- Memory JSONL V2/V3 export/import is not a database backup: it excludes Artifact blobs/refs, Facts, Usage, Decisions, Delegation state/policy, project files, model/API secrets, and external dependencies. Artifact V4 is a separate Store-level archive stream and is not a full database backup either.
- Because the live database uses WAL, copying only the main `.db` file while the database is active is not a supported consistent-backup procedure. A future backup feature must use SQLite's online backup API or a documented SQLite-consistent snapshot procedure that accounts for WAL state; it must also define restore validation and sidecar handling.
- No automatic checkpoint, secure-delete, media-sanitization, or backup-retention policy is implemented by the reviewed paths. Do not infer that closing a Store, pruning events, deleting Artifact Refs, or purging a Workspace securely erases old pages or copies.

### Workspace retention and purge boundary

- `memory prune-events` and `memory purge-workspace` are dry-run by default; permanent deletion requires explicit `-apply`.
- Workspace Purge obtains a fresh Job ownership snapshot under an immediate writer transaction and deletes only rows attributable to the exact Workspace ID. Orphan/NULL/unattributable rows are intentionally preserved. Artifact refs/blobs are removed workspace-scoped; session-event deletion triggers derived projection/FTS cleanup transactionally.
- Purge does not remove user-created exports, copied database files, external backups, filesystem snapshots, or old WAL/SHM copies. Restoring a prior database snapshot or importing an old archive can reintroduce data.
- The existing sidecar permission test and CLI messaging already expose the key operational caveat. No production code change is justified by this audit; changing permissions on an arbitrary caller-owned parent directory would be unsafe, and chmodding transient sidecars once would not prove that future recreated sidecars remain private.

### Decision and follow-up

- Keep the current SQLite-first architecture; do not add a backup subsystem or server database solely to address this audit.
- Before claiming production-grade backup/restore or secure erasure, define a dedicated operational contract: private DB directory creation/validation, SQLite-consistent backup, restore into a fresh path, integrity check, sidecar lifecycle, retention, and explicit limits on physical erasure.
- P2 remains IN_PROGRESS. This source audit is not a backup/restore acceptance test, does not claim local execution, and does not change the existing data-erasure caveats. PR #126 remains Draft/Open/unmerged on its existing base; PR #112 remains Draft/Open/unmerged on its existing base. No source PRs were closed, no branches deleted, and `main` was not modified.


## 6.102 SQLite WAL durability and checkpoint behavior audit (2026-12-17)

Follow-up source review of `plugins/store/sqlite/store.go` and the existing export transaction boundaries:

### Durability contract

- The SQLite DSN explicitly selects WAL mode and `synchronous=NORMAL`; it does not configure `synchronous=FULL`, `wal_autocheckpoint`, or a custom checkpoint policy.
- Under SQLite WAL semantics, `synchronous=NORMAL` preserves database consistency across power loss, but transactions committed since the most recent WAL sync/checkpoint may be lost after power failure. It is therefore not equivalent to a guarantee that every acknowledged commit survives sudden power loss.
- This is a durability/performance trade-off, not evidence of a source bug. Do not silently change to FULL without measuring the write-latency impact and defining the product's durability promise.

### Checkpoint and WAL growth

- No application-owned `PRAGMA wal_checkpoint`, `wal_autocheckpoint`, checkpoint scheduler, or WAL-size monitoring path was found in the reviewed source tree. SQLite's built-in default auto-checkpoint behavior therefore remains in effect; Loom does not currently expose an operational checkpoint contract.
- Long-lived read transactions can prevent a checkpoint from fully resetting/truncating WAL frames that are still needed by an active reader. The Artifact V4 and Memory JSONL exporters intentionally use a consistent read transaction while traversing their snapshot. This is correct for consistency, but a slow/blocked export over a large database can extend the reader lifetime and contribute to WAL growth.
- Exporters release the read transaction before writing the final checksum/trailer. This bounds the read snapshot to the DB traversal, but does not make the overall streaming destination atomic.
- A single-connection `database/sql` pool serializes operations through one Store handle; it does not by itself prevent another process/Store from holding a read snapshot or prevent WAL growth.

### Decision

- Keep `synchronous=NORMAL` for now; no evidence currently justifies changing the durability/performance contract.
- Do not add a background checkpoint goroutine or automatic truncate checkpoint without measurements and multi-process coordination analysis. A forced truncate checkpoint can block or fail to complete while readers are active.
- Future observability should report WAL size and checkpoint results. A Store-level `(*Store).BackupTo(ctx, destinationPath)` now uses SQLite's Online Backup API, validates the resulting database, syncs it, and publishes without overwriting an existing destination; this is a consistent database snapshot primitive, not a complete backup/restore operations subsystem.
- Add a stress/acceptance test only when a reproducible checkpoint starvation or unbounded WAL-growth failure is demonstrated; current evidence is a documented operational risk, not a reproduced defect.
- No production code was changed in this audit. No local execution is claimed. P2 remains IN_PROGRESS.


## 6.103 SQLite Online Backup implementation and streaming-export WAL implications (2026-12-18)

Follow-up implementation review against PR #126 head `92fea34` and the operational documentation:

### Online backup implementation

- `plugins/store/sqlite/backup.go` adds `(*Store).BackupTo(ctx, destinationPath)` using the modernc SQLite driver's Online Backup API through `database/sql.Conn.Raw`. It copies in 128-page batches and checks cancellation between batches; an individual driver `Step` call is not forcibly interruptible by context.
- The destination parent must already exist. A temporary database is created in that same directory, validated with `PRAGMA integrity_check` and `PRAGMA foreign_key_check`, synced, and published with an atomic no-replace hard link. Existing destinations are never overwritten; filesystems without the required hard-link behavior fail closed.
- Unix temporary backup files inherit `os.CreateTemp` owner-only permissions (0600). Windows relies on inherited ACLs. The backup is not encrypted and must be stored in a private directory.
- Errors after destination publication now explicitly name the published path. In that case the destination may exist even though the method returns an error; callers must inspect and validate it before retrying.
- Tests cover restoration into a newly opened Store, destination no-overwrite, cancellation cleanup, URI-reserved path characters, and transaction-boundary consistency while a second Store performs concurrent writes. The concurrent test also waits for its writer goroutine before reporting backup errors and has a once-only startup signal to avoid a stranded waiter.
- PR #126 head `92fea34` passed its CI and executor-host runtime workflows, including race tests, cross-builds, Chromium E2E, bubblewrap, and Seatbelt. This is CI evidence, not a local-machine run or a destructive in-place production restore acceptance.

### Long read transaction and WAL implications

- Both Memory JSONL and Artifact V4 exporters hold one read-only SQLite transaction while streaming rows/frames to the caller's `io.Writer`. This is required for a coherent snapshot. A slow network writer or blocked consumer can extend the read transaction and delay full WAL checkpoint progress.
- Exporters check context at record boundaries, but cannot forcibly interrupt a `Write` call already blocked inside an arbitrary caller-provided writer. Callers should prefer a local file as the export target and transfer it after export, or provide a writer with its own timeout/cancellation behavior.
- After database traversal, exporters commit the read transaction before writing their final checksum/trailer. This shortens the snapshot lifetime at the end, but the overall streamed output is still not an atomic file publication unless the caller adds that layer.
- Operations guidance now describes observing the `-wal` file, using `PRAGMA wal_checkpoint(PASSIVE)` as a non-waiting best-effort checkpoint (which does perform checkpoint work), and avoiding forced `RESTART`/`TRUNCATE` while active readers may need the WAL.

### Remaining boundary and decision

- `BackupTo` is a Store API only. There is still no backup CLI, schedule, retention/rotation policy, automated restore/swap/rollback, encrypted backup format, or full workspace-plus-database snapshot orchestration.
- No application-owned checkpoint scheduler or WAL metrics were added. Keep SQLite defaults and `synchronous=NORMAL`; do not add background checkpointing or forced truncation until real workloads demonstrate a measurable need and multi-process coordination is specified.
- P2 remains IN_PROGRESS. The next useful acceptance is a documented operator restore drill into a fresh path that validates the DB and its matching workspace, followed by measured WAL behavior under a deliberately slow export writer. Do not call the current Store API a complete disaster-recovery system.
- PR #112 remains Draft/Open/unmerged on its existing base. PR #126 remains Draft/Open/unmerged on its existing base. No PR was merged, no base was changed, and `main` was not modified.


## 6.104 Long-reader WAL checkpoint regression and exact-head validation (2026-12-18)

PR #126 added `plugins/store/sqlite/wal_checkpoint_test.go` with `TestLongReadTransactionDefersWALCheckpointProgress`.

### Regression coverage

- Opens two independent Store handles against the same file-backed SQLite database and disables automatic checkpointing for the controlled test.
- Establishes a read snapshot before a separate writer commits 256 rows with 16 KiB payloads.
- Verifies that the long reader continues to observe its original snapshot and that `PRAGMA wal_checkpoint(PASSIVE)` cannot checkpoint all frames while that reader remains active.
- Releases the read transaction, runs PASSIVE checkpoint again, and verifies all remaining frames are checkpointed and all 256 committed rows remain visible.
- The test deliberately avoids RESTART/TRUNCATE; it proves checkpoint progress behavior without introducing a forced checkpoint policy into production.

### Exact-head verification

- PR #126 code head: `1e1d9adebd6d1a8dfa339a31fc6121e2095ddfdb`.
- Standard CI run `50104702974`: SUCCESS. Go checks (including race detector), command builds, Chromium browser E2E, PR54/PR106 read-only merge-tree audit, and all six cross-builds passed.
- Executor Host Runtime run `50104702864`: SUCCESS. Real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks both passed.
- These results apply to the exact code head above. No local execution is claimed.

### Decision and remaining work

- This closes the deterministic long-reader/checkpoint regression test; it does not measure WAL growth under a deliberately slow export writer or prove a production workload's maximum WAL size.
- Keep SQLite's default auto-checkpoint behavior and `synchronous=NORMAL`; do not add a background checkpoint scheduler, forced truncation, or new database infrastructure without workload measurements.
- Next P2 acceptance: a controlled slow-writer export test that measures reader lifetime and WAL/checkpoint behavior, followed by an operator restore drill into a fresh database path with matching workspace validation. The existing `BackupTo` API remains a database snapshot primitive, not a full disaster-recovery workflow.
- PR #126 remains Draft/Open/unmerged on base `test/executor-host-runtime-acceptance`; PR #112 remains Draft/Open/unmerged on base `feat/eventlog-trace-correlation`. No PR was merged or retargeted, and `main` was not modified.


## 6.105 Slow Memory Export writer WAL regression and exact-head acceptance (2026-12-18)

PR #126 added `plugins/store/sqlite/memory_export_wal_test.go` with `TestSlowMemoryExportWriterExtendsWALReadSnapshot`.

### Regression coverage

- Opens two independent Store handles against the same file-backed SQLite database and disables automatic checkpointing on the writer handle for a controlled test.
- Starts a Memory JSONL workspace export and blocks its writer on the first Job record, after the exporter has begun traversing its read snapshot.
- Commits another Job through the second Store handle while the export writer is blocked.
- Runs `PRAGMA wal_checkpoint(PASSIVE)` and verifies that not all WAL frames can be checkpointed while the export snapshot remains active.
- Releases the writer and verifies that the export completes with only the original Job (the concurrent Job is excluded from the established snapshot).
- Runs PASSIVE checkpoint after export completion and verifies that all remaining frames can be checkpointed.

This is a deterministic integration regression test for snapshot lifetime and checkpoint progress. It is not a throughput benchmark, does not establish a production maximum WAL size, and does not simulate a real network transport. The test does not justify adding an application checkpoint scheduler or forced TRUNCATE policy.

### Exact-head verification

- PR #126 exact code head: `5254b1b0f920ab804322fb112e38a8bc3241a9a9`.
- Standard CI run `50106357425`: SUCCESS. Go checks (including the configured test/race gate), Chromium browser E2E, PR54/PR106 merge-tree audit, and all six cross-build jobs passed.
- Executor Host Runtime run `50106357422`: SUCCESS. Real Linux Bubblewrap and macOS Seatbelt jobs both passed.
- These results apply to the exact head above. No local execution is claimed.

### Decision and remaining work

- The controlled slow-writer regression is now covered and accepted by the exact-head CI and host-runtime workflows.
- Keep SQLite's default auto-checkpoint behavior and `synchronous=NORMAL`; no background checkpoint scheduler, forced truncation, or new database infrastructure is justified by this test alone.
- Next P2 acceptance is an operator restore drill into a fresh database path, validating SQLite integrity, foreign keys, restored records, matching workspace files, and the documented failure/rollback boundary. This remains an operational acceptance task, not a reason to claim that `BackupTo` is a complete disaster-recovery system.
- PR #126 remains Draft/Open/unmerged on base `test/executor-host-runtime-acceptance`; PR #112 remains Draft/Open/unmerged on base `feat/eventlog-trace-correlation`. No PR was merged or retargeted, and `main` was not modified.


## 6.106 Restore path identity constraint and operator guidance (2026-12-18)

A follow-up review of the current Workspace identity contract identified a restore constraint that must be explicit in the operator guide:

- Workspace identity is derived from the normalized absolute workspace path. It is location-derived, not a portable repository identity.
- Restoring a workspace's files under a different absolute path produces a different Workspace ID. Existing Jobs retain their recorded Workspace ID/path; the current implementation does not support moving or rebinding a Workspace, and Resume must not silently adopt the new path.
- Therefore, a database backup and its matching workspace files must be restored to the original canonical absolute path if the goal is to preserve the existing Workspace identity and its resumable-job lineage. Restore testing should use an isolated environment that can reproduce that path.
- If the original path cannot be preserved, treat the result as a new workspace or historical inspection/migration scenario. Do not manually rewrite Workspace IDs or paths to force Resume; no safe migration/rebinding protocol is implemented.
- Updated `docs/OPERATIONS.md` on PR #126 with this explicit limitation in commit `2473761dc93201331da1e166593b7fe2f378cee5`.

This closes a documentation gap, not the restore drill itself. The remaining P2 operational acceptance still needs a controlled, repeatable exercise that restores the database and matching workspace together, verifies database integrity/foreign keys and expected records/files, and documents rollback without touching a live deployment. No local or destructive production restore is claimed. PR #126 remains Draft/Open/unmerged on its existing base; PR #112 remains Draft/Open/unmerged on its existing base. No PR was merged or retargeted, and `main` was not modified.


## 6.107 SQLite backup/restore workspace-lineage drill (2026-12-18)

PR #126 now includes `TestSQLiteBackupRestorePreservesWorkspaceIdentityAndFiles` in `cmd/loom/main_test.go`.

### Exercise performed by the automated test

- Creates a private temporary workspace and a marker file, then resolves its canonical absolute path and path-derived Workspace ID.
- Creates a file-backed SQLite Store and a Job referencing that exact workspace identity/path.
- Calls the existing `Store.BackupTo` Online Backup API into a separate restore-point directory.
- Closes the source Store, moves the original database aside, and publishes the backup file at the original configured database path while leaving the matching workspace files at their original canonical path.
- Reopens the restored database and verifies the Job's Workspace ID/path and task, reads the workspace marker file, runs `PRAGMA integrity_check`, and confirms `PRAGMA foreign_key_check` returns no rows.

This is an automated isolated restore exercise, not an operator-performed production drill. It demonstrates database snapshot restoration plus workspace lineage preservation when the original canonical workspace path is retained. It does not test cross-path migration/rebinding, live service cutover, a restore CLI, backup retention, or a production rollback runbook.

### Exact-head verification

- PR #126 exact code head: `5ac28e0840edd0cde746cdfcd397d68bb5403ef4`.
- Standard CI run `50109027006`: SUCCESS, including Go checks/race gate, Chromium browser E2E, merge-tree audit, and all six cross-build jobs.
- Executor Host Runtime run `50109027027`: SUCCESS, including real Linux Bubblewrap and macOS Seatbelt checks.
- The earlier run `50107988011` was cancelled while a newer commit superseded it; it is not used as evidence. No local execution is claimed.

### P2 disposition

The automated database-plus-workspace restore-lineage regression is now covered and exact-head CI/Host Runtime validated. The operational capability remains intentionally narrower: `BackupTo` is a Store API; there is no backup/restore CLI, schedule/retention manager, automatic production database replacement, or rollback coordinator. Do not describe the test as full disaster-recovery acceptance.

Next P2 work should be a focused audit of backup failure/publication boundaries and a clear operator decision record for the absence of a safe restore command, followed by the remaining Artifact/Memory lifecycle checks. Keep production restore orchestration out of scope until a real deployment contract exists. PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged.


## 6.108 Property-based DAG invariant pilot (2026-12-18)

A deliberately narrow property-based testing pilot was added to PR #126.

- Test-only dependency: `pgregory.net/rapid v1.3.0`; it is not imported by production packages and introduces no production runtime behavior.
- Test: `plugins/orchestrate/dag/dag_rapid_test.go`, `TestRapidGeneratedDAGInvariants`.
- Generated graphs use backward-only dependency edges, so inputs are valid DAGs by construction while allowing disconnected nodes, parallel-ready sets, joins, and transitive dependency shapes.
- Properties checked: generated DAG acceptance; exact `Ready` set against an independent dependency-state calculation after each topological completion; `Downstream` against independent reachability; Reset scope; cycle rejection; and dangling-dependency rejection.
- Deterministic regression tests remain unchanged. Rapid is not replacing them or changing production DAG code.
- Module version and checksums are pinned to v1.3.0.

### First exact-head validation

- Code head before the generator-quality correction: `3a059925606168520cad43063165675c7fe98fcd`.
- Standard CI run `50110187225`: SUCCESS, including formatting, Vet, race tests, command builds, Chromium browser E2E, merge-tree audit, and all six cross-builds.
- Host Runtime run `50110187194`: Linux Bubblewrap SUCCESS; macOS Seatbelt was still queued at the last observation.
- Review found that the initial generator forced a chain, making the Ready property too weak to exercise real parallel readiness. The pilot was therefore strengthened before acceptance; the initial green Standard CI is not reused as evidence for the corrected test.
- No local execution is claimed.

## 6.109 Branching DAG property-test correction (2026-12-18)

The Rapid generator was corrected in PR #126 commit `23708c85bb4c24391b85cfd2b4d1abbfa12213b3`.

- Removed the mandatory chain. Each node may depend on any earlier node, producing valid acyclic graphs with disconnected components and genuinely parallel-ready nodes.
- At each topological boundary, the test independently derives the complete expected Ready set from dependency completion state and compares membership and cardinality with `DAG.Ready()`.
- Downstream reachability and Reset scope continue to be checked against independent calculations.
- Cycle mutation now reverses one generated edge to guarantee a cycle; if a generated graph has no edges, the test injects a self-cycle. Dangling dependency rejection remains covered.
- This is test-only; production DAG behavior and deterministic tests are unchanged.

### Validation state

- PR #126 exact code head: `23708c85bb4c24391b85cfd2b4d1abbfa12213b3`.
- The prior SHA's Standard CI and Host Runtime results are not evidence for this corrected head.
- New exact-head workflows have not yet been observed; do not claim validation until Standard CI and both Linux Bubblewrap/macOS Seatbelt checks pass.
- PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged.


## 6.110 Memory Export/Import generated round-trip pilot (2026-12-18)

A test-only Rapid property pilot was added to PR #126 in commit `8cabc4d0db18f559e503123300aba7b080bfcfba`.

- Test: `plugins/store/sqlite/memory_roundtrip_rapid_test.go`, `TestRapidMemoryExportImportRoundTrip`.
- Generates small acyclic step dependency graphs with optional backward edges, plus varied step input/output values.
- Exercises the real SQLite path: create source Job/Steps/raw SessionEvents, ExportWorkspace, validate archive, ImportWorkspace into a different Workspace identity/path, then ExportWorkspace again and validate the second archive.
- Compares all data records after normalizing the intentional import transformations: destination Workspace ID/path and forced `archive` execution mode. Job historical state, Step fields/dependencies, and raw SessionEvent payload/trace/span/timestamps must remain equivalent.
- Existing deterministic validation, corruption, rollback, cancellation, and V2/V3 compatibility tests remain unchanged.
- Test-only dependency; no production code changes.

### Validation state

- PR #126 code head: `8cabc4d0db18f559e503123300aba7b080bfcfba`.
- Standard CI run `50112093402` and Host Runtime run `50112093751` were queued when this entry was written.
- No local execution is claimed. This pilot is not accepted until the exact-head Standard CI and both Linux Bubblewrap/macOS Seatbelt checks succeed.


## 6.111 Memory round-trip pilot formatting correction (2026-12-18)

- The first CI attempt for commit `8cabc4d0db18f559e503123300aba7b080bfcfba` stopped at the changed-Go-file formatting gate. It identified one gofmt alignment in the new test; Vet and race tests were skipped, so this was not a test-logic result.
- Corrected the alignment in PR #126 commit `c92c09f636d5410bfc8c1aebd04dc0d3406dba01`.
- The exact-head Standard CI and Host Runtime workflows for `c92c09f` were queued at the time of this note. No acceptance is claimed until they complete successfully.


## 6.112 Memory round-trip property-test helper correction (2026-12-18)

The first Standard CI run for code head `c92c09f636d5410bfc8c1aebd04dc0d3406dba01` reached Vet and failed because the new Rapid callback's `*rapid.T` was passed to a helper requiring `*testing.T`. Formatting, browser E2E, six cross-builds, and merge-tree audit passed; race tests and command builds were skipped after Vet failed. The helper did not need testing APIs, so PR #126 commit `c5b87ef7617d1d9a022d67fdb2e24236a2b557ce` changes it to return records plus an error and leaves failure reporting to the caller's Rapid test context. This is a test-only compatibility fix; no production code changed. Exact-head CI for the correction is pending and must be evaluated independently. The previous SHA's results are not reused. PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged.


## 6.113 Empty Workspace Memory Export/Import round-trip boundary (2026-12-18)

PR #126 adds a deterministic zero-record lifecycle test in commit `251a0dd1168a6d825af5d128e10aad4561aac035`.

- Test: `plugins/store/sqlite/memory_empty_roundtrip_test.go`, `TestEmptyWorkspaceMemoryExportImportRoundTrip`.
- Exercises an empty source Workspace through ExportWorkspace, full archive validation, ImportWorkspace into a distinct destination Workspace ID/path, and a second ExportWorkspace.
- Asserts zero Jobs/Steps/Events at each stage, a valid V3 checksum archive, the destination Workspace identity in the re-exported header, and zero data records.
- This closes a gap in the Rapid round-trip pilot, whose generated cases always contained one Job and at least one Step. It does not replace the existing deterministic tests for malformed archives, historical Job status, collisions, or transactional rollback.
- Test is deterministic and adds no production behavior.

### Validation state

- PR #126 exact code head: `251a0dd1168a6d825af5d128e10aad4561aac035`.
- Standard CI and Host Runtime workflows had not yet appeared when this entry was written. Exact-head validation is pending; no local execution is claimed.
- PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged.


## 6.114 SQLite Online Backup failure/publication boundary audit (2026-12-18)

A focused source and test audit was performed against PR #126 code head `251a0dd1168a6d825af5d128e10aad4561aac035`.

- `BackupTo` validates its inputs and destination parent, creates a same-directory temporary file, copies via SQLite Online Backup in bounded page batches, syncs the file, validates `integrity_check` and `foreign_key_check`, checks cancellation before publication, then uses a same-filesystem hard link for atomic no-replace publication.
- Existing-destination behavior is fail-closed; a pre-canceled context leaves no destination; tests cover concurrent transaction consistency, restorable contents, URI-reserved paths, and missing parent directories.
- Temporary database and SQLite sidecars are removed on the normal error/return path. The online-backup handle is finished on both success and early exit; cleanup Finish errors on early exit are intentionally secondary to the primary failure.
- **Publication is the commit point.** If temporary-link removal or parent-directory sync fails after `os.Link` succeeds, `BackupTo` returns an error while the destination may already exist. The error explicitly names the published destination. Operators must inspect and validate that path before retrying; they must not assume every returned error means no backup was published.
- The operational guide already documents this post-publication ambiguity, hard-link requirement, file/parent-directory sync behavior, and the absence of CLI/scheduling/retention/automated restore orchestration.
- Current tests do not inject failures into `os.Link`, temporary-link removal, or directory sync, and the cancellation test exercises pre-cancellation rather than deterministic cancellation between page batches. These remain testability gaps, not evidence of a production defect.
- No production code change was justified by this audit. Introducing a generic filesystem abstraction solely to inject rare publication failures would be disproportionate at this stage.

### Decision / next step

Keep the current fail-closed atomic publication design. Before adding fault-injection seams, first decide whether a narrow internal filesystem-operations interface is warranted by an actual supported deployment requirement. Continue P2 with Artifact/Memory lifecycle coverage and a separate bounded cancellation test only if it can be deterministic without broadening production abstractions.

Validation context: PR #126 code head `251a0dd1168a6d825af5d128e10aad4561aac035` Standard CI passed 9/9; Linux Bubblewrap passed; macOS Seatbelt remained queued at the time of this audit. No local execution is claimed.






## 6.117 Artifact V4 imported shared-blob reference lifecycle (2026-12-18)

PR #126 adds `TestArtifactArchiveImportPreservesSharedBlobReferenceLifecycle` in commit `1b213b6e014967dd8ad3b7e17cfbb5fdc68504b1`.

- Captures two distinct Artifact refs with identical payload bytes and exports them in one V4 archive.
- Imports the archive into a different empty Workspace and verifies that the destination contains one deduplicated workspace-scoped blob and both independent refs.
- Deletes the first imported ref and verifies the shared blob remains; deletes the final ref and verifies the blob is collected.
- This joins the archive import path with the existing last-reference garbage-collection behavior, ensuring import does not break shared-blob closure or deletion semantics.
- Test-only change; no production behavior changed.

### Validation state

- PR #126 exact code head `1b213b6e014967dd8ad3b7e17cfbb5fdc68504b1`: Standard CI run `50209434264` passed all 10/10 jobs, including Go formatting, Vet, the complete race suite, command builds, Chromium browser E2E, merge-tree audit, and all six cross-builds.
- The same exact head passed Host Runtime run `50209434269`: real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks both succeeded.
- A later test-only follow-up was briefly added and then cleaned up after source review found an existing, more complete default-off import test; the current PR #126 head is `dbf34bb3b9551052377897b5b13d6a0a7d48ac3e`. Its exact-head CI has not yet appeared, so the green result above applies only to `1b213b6e`.
- PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged. No local execution is claimed.

## 6.118 Artifact import and Memory lifecycle cross-boundary audit (2026-12-18)

A follow-up source review at PR #126 head `1b213b6e014967dd8ad3b7e17cfbb5fdc68504b1` checked Artifact V4 import, Artifact Memory policy/rebuild/search, Ref deletion, and Workspace Purge.

- Import writes the raw Artifact Blob and Ref records only. It does not insert `artifact_memory_index_policy`, `artifact_memory_search_projection`, or FTS postings.
- The existing `TestArtifactV4ImportDoesNotTransferMemoryIndexOptIn` is stronger than a simple empty-policy assertion: it starts with a source Ref that is explicitly indexed, exports/imports it, verifies destination default-off and no search hits, then explicitly opts in and rebuilds at the destination before confirming searchable destination provenance.
- Policy mutation deletes the old projection in the same transaction; projection triggers remove FTS postings. Search requires current enabled policy, matching policy version, and matching current Ref digest/path/name.
- Ref deletion cascades policy and projection. Blob collection is workspace-scoped and waits for the final Ref.
- `ApplyWorkspacePurge` takes a fresh Job ownership snapshot under an immediate transaction, deletes that Workspace's Artifact refs/blobs before dependent Job rows, and relies on FK/FTS triggers to clear derived index state. Existing tests cover rollback, idempotency, cross-workspace preservation, and FTS cleanup.
- No production-code change was justified by this audit. The extra duplicate assertion considered during the review was removed; the existing end-to-end import test remains the canonical coverage.
- Operational follow-up: Workspace Purge is an offline destructive operation. `docs/OPERATIONS.md` now requires stopping every Loom process/Worker sharing the database before `-apply`; the CLI prints the same warning because the SQLite transaction cannot cancel in-flight Agent/tool side effects or prevent a later writer from repopulating the Workspace.

This is source/test coverage review, not a claim of physical secure erasure. SQLite/FTS deletion guarantees logical transactional state only; backups, WAL history, filesystem snapshots, and previously exported archives remain separate copies.
- PR #112 documentation head before this entry: `0a935f7451c9760fee8a6259609f864c6d024ee3`; its CI was in progress.
- No local execution is claimed. Both PRs remain Draft/Open/unmerged on their existing bases; `main` is unchanged.

## 6.116 Artifact V4 import transaction rollback boundary (2026-12-18)

PR #126 adds `TestImportArtifactArchiveRollsBackAllRowsWhenReferenceInsertFails` in commit `25818acf6851055f75172f1c7e167edd2d4e9ff2`.

- Builds a non-empty V4 archive containing a Job, raw SessionEvent, Artifact blob, and Artifact ref.
- Installs a test-only SQLite trigger in the destination database that deterministically aborts the Artifact-ref insert after earlier archive records have been replayed.
- Verifies that the import returns the injected failure and leaves no destination Job, SessionEvent, search projection, Artifact blob, or Artifact ref behind.
- Source review confirms import preflight occurs before mutation, replay is performed inside one SQLite transaction, the replayed content hash and record summary are compared with preflight, persisted row counts and event projections are checked, and the private spool is removed before transaction commit.
- This test exercises rollback after multiple classes of rows have already been written. It is test-only and adds no production behavior.

### Validation state

- PR #126 exact code head: `25818acf6851055f75172f1c7e167edd2d4e9ff2`.
- Standard CI passed all 9 jobs, including Go checks, race/build gates, Chromium browser E2E, merge-tree audit, and six cross-builds.
- Host Runtime passed both real Linux Bubblewrap and macOS Seatbelt checks.
- PR #112 exact code head before this documentation update: `4414a825cf9d9bd28377e6cdaa1a215582b69548`; its Standard CI passed.
- No local execution is claimed. PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged.

## 6.115 Empty Artifact V4 archive round-trip boundary (2026-12-18)

PR #126 adds `TestEmptyArtifactArchiveImportExportRoundTrip` in commit `61c25967815356ca3892914135bf0004430bf20b`.

- Exports a workspace with no Jobs, Steps, SessionEvents, Artifact blobs, or Artifact refs.
- Imports the archive into a distinct empty destination workspace, re-exports it, and imports the second archive into a third empty workspace.
- Asserts that every export/import summary remains exactly zero and that the archive can complete repeated V4 validation/import cycles.
- This complements the empty Memory JSONL V3 round-trip test; both archive families now explicitly exercise their zero-record boundary.
- Test-only change; no production behavior changed.

### Validation state

- PR #126 exact code head: `61c25967815356ca3892914135bf0004430bf20b`.
- Exact-head Standard CI and Host Runtime checks are pending. Do not reuse the prior `251a0dd` Standard CI or Host Runtime results as acceptance for this new test.
- PR #126 and PR #112 remain Draft/Open/unmerged on their existing bases; `main` is unchanged. No local execution is claimed.


## 6.119 Job-scoped Child workspace isolation implementation reconciliation (2026-12-19)

PR #128 (`design/job-scoped-worktree-boundary`) has advanced beyond its earlier design note. At reviewed code head `5283c01ca9cbc8fbe82b6d7cfec1f3725cb6e564`, the production CLI injects a Child tool factory that allocates or recovers a per-Job committed-tree snapshot before building fresh Code/Files tools and the configured executor rooted at that Child directory. Child resume requires the persisted isolated workspace. Child Artifact capture, report collection, direct-Child Parent read authorization, and explicit no-overwrite acceptance are wired in the implementation.

- Detailed implementation and acceptance boundaries: `docs/reviews/PR128_JOB_SCOPED_CHILD_WORKSPACE_REVIEW_2026-12-19.md`.
- Feature-branch design document: `docs/JOB_SCOPED_WORKSPACE_ISOLATION.md` (rewritten at PR #128 head to replace obsolete pre-integration status).
- Coverage includes snapshot/path/resource validation, materialization verification, allocator pending/ready recovery, two allocated distinct roots, durable immutable store metadata, scoped Code/Files tools, Child resume guard, Child Artifact capture, and collector behavior.
- Important distinction: distinct allocator roots are tested, but a full orchestration-level concurrent two-Child Parent/peer isolation acceptance test is still missing. The complete Child capture -> report -> Parent read -> explicit accept/reject workflow also lacks a single end-to-end acceptance test.
- Exact code head `5283c01` CI run `50418792715`: Chromium browser E2E and six cross-builds passed; Go checks failed at gofmt for `cmd/loom/main.go`, `plugins/orchestrate/loop/app_delegation.go`, and `plugins/store/sqlite/delegations.go`. Vet/race/command builds were not reached; merge-tree audit was skipped. No exact-head Host Runtime pass is claimed.
- Keep PR #128 Draft/Open/unmerged. Formatting correction, exact-head Standard CI + Host Runtime, orchestration-level two-Child isolation, and complete Artifact handoff tests remain acceptance gates. Local executor is not an OS sandbox; Child V1 has no Git metadata/CLI or automatic merge/copy-back.

This is a source/test/CI reconciliation, not a security sign-off or feature-complete declaration. No code PR was merged and `main` remains unchanged.


## PR #128 formatting correction and exact-head rerun (2026-12-19)

The follow-up CI run `50419935473` on `367ad0b` again identified three changed Go files at the gofmt gate. Formatting-only corrections were committed on the PR #128 branch: `23373e2` (`cmd/loom/main.go`), `2167ce5` (`plugins/orchestrate/loop/app_delegation.go`), and `00db517` (`plugins/store/sqlite/delegations.go`). New exact head is `00db517f225bd5a866413ce1b053e3e2fcdad7b1`; its Standard CI checks are queued. No validation result is inferred from prior heads. PR #126 remains the base/mainline at `b39ff2a5fe654c367a01ce8d3c1f4b158c6c297c`; no merge or main change.


## PR #128 formatting correction attempt 3 (2026-12-19)

Run `50420706428` on `0786a144` again failed the Go formatting gate, with the emitted diff isolating remaining closure-brace and JSON error-branch indentation in `cmd/loom/main.go`. Rewrote the entire Child artifact capture closure in commit `9287ecd0a1c1d5ce7bd5689765f90d3669e953b6`. Exact-head run `50420799422` is queued; no pass is claimed. Full Child isolation and Artifact-handoff acceptance gaps remain unchanged.


## PR #128 validation follow-up (2026-12-19)

The Child artifact closure syntax correction `0232b8a` passed browser E2E and all six cross-builds but exposed a gofmt issue in `app_delegation.go`. Commit `5f9d0b3` fixed the exact formatter diff; its run `50422868187` passed formatting but Vet found a stale test call missing the new context argument. Commit `5089742` fixes the test call; exact-head run `50422978537` was pending at note time, so no result is claimed. Runtime lock inspection confirms Child lock acquisition precedes delegated Job creation and remains held across recovery/execution, including workspace allocation. Outstanding acceptance gaps: orchestrator-level concurrent Parent/two-Child isolation, full Child Artifact handoff E2E, directory durability/pathguard review, and source-root relocation/retention policy. #128 remains Draft/Open/unmerged; #126 and main are unchanged.

## PR #128 exact-head CI and acceptance refresh (2026-12-19)

PR #128 head `386c322dd1dc6c772e7b09cfa3f445317c5ddbc0` passed Standard CI run `50423013399`: formatting, Vet, race tests, command builds, Chromium browser E2E, and six cross-builds. The merge-tree audit was skipped. No Executor Host Runtime workflow was associated with this head; no Bubblewrap/Seatbelt pass is claimed.

Fresh review confirms two important acceptance gaps remain: (1) no concurrent orchestration-level test proving two Child Jobs cannot read/write Parent or peer files; (2) no complete Child Artifact capture -> report -> Parent authorization/read -> explicit accept/reject E2E. The allocator's two-Child test is sequential and proves distinct directories only. The current Artifact collector tests do not prove the full handoff.

Accepted-file publication uses `os.OpenRoot`, `O_EXCL`, and file `Sync`, but does not sync the containing directory; crash durability of the directory entry remains unproven. Pathguard/TOCTOU and absolute source-root relocation/retention also remain open.

Feature document `docs/JOB_SCOPED_WORKSPACE_ISOLATION.md` now records the exact-head CI evidence and current limitations. Keep #128 Draft/Open/unmerged. Standard CI success is not feature acceptance or security sign-off; Local executor is not an OS sandbox. No code PR was merged and `main` remains unchanged.
## PR #128 concurrent allocator test follow-up (2026-12-19)

Added `TestAllocateConcurrentChildrenGetIndependentWorkspaces` (`bd0f8a8`) to exercise four concurrent Child workspace allocations through a shared allocator and SQLite store, checking unique roots and peer marker-file absence. Feature documentation was updated in `9babb97`.

Boundary: this is allocator-level concurrency coverage only. It does not yet prove Orchestrator-level Child execution or tool/process isolation from Parent and peer roots. The new allocator test was subsequently validated by exact-head Standard CI run `50424143653` on PR #128 head `347d396a51d60360d7dd5cb0b79d1e0827f095a7`: Go checks, Chromium E2E, and all six cross-builds passed. The merge-tree audit was skipped. No dedicated Executor Host Runtime workflow ran for this feature head.

Still open: concurrent orchestration isolation E2E; full Child Artifact handoff E2E; parent-directory durability; pathguard/TOCTOU; source-root relocation/retention.
## PR #128 allocator test formatting correction (2026-12-19)

Run `50424063449` on merge head `074eca5` / PR head `9babb97` failed only the Go formatting gate on `internal/jobworkspace/allocator_test.go`; the log isolated import ordering and one extra blank line. Commit `ea4d62e` applies the exact correction. No check run is currently attached to that commit, so the new concurrent allocator test is not yet validated. Feature documentation records this state in `347d396`.

## PR #128 exact-head validation refresh (2026-12-19)

PR #128 head `347d396a51d60360d7dd5cb0b79d1e0827f095a7` passed Standard CI run `50424143653`: Go formatting, Vet, race tests, command builds, Chromium browser E2E, and six OS/architecture cross-builds. The merge-tree audit was skipped. This validates the concurrent allocator-level test added for four Child Jobs, but does not close orchestration-level concurrent Parent/two-Child isolation. No dedicated Executor Host Runtime workflow ran for this head, so no new Bubblewrap/Seatbelt acceptance is claimed.

PR #112 documentation CI run `50424162788` also passed all eight jobs (Go checks, Chromium browser E2E, and six cross-builds). PR #126 remains independently green on its exact head, including the dedicated Host Runtime run `50210341796` (Linux Bubblewrap and macOS Seatbelt both passed) and Standard CI `50210341857`.

Remaining #128 gates: concurrent orchestrator-level isolation E2E; full Artifact capture -> durable report ref -> Parent direct-child authorization/read -> explicit accept/reject E2E; accepted-file directory-entry durability; pathguard/TOCTOU; source-root relocation and retention. All three PRs remain Draft/Open/unmerged; `main` is unchanged.


## PR #128 concurrent scoped-tool isolation slice (2026-12-19)

Added `TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint` (`db62cee`) in `cmd/loom/main_test.go`. It concurrently runs two independently scoped Child tool sets, verifies Parent/peer files are not listed or read through relative traversal, and checks each write stays inside its own Child root. This closes a missing concurrent tool-binding test layer, but does not exercise the Orchestrator scheduler or real `RunChild`; full concurrent delegation E2E remains open. The new code head's exact CI has not yet been confirmed. The prior run `50425891700` was for the earlier documentation head and had macOS arm64 cancelled, so it must not be reused as proof.


## PR #128 Orchestrator-level concurrent Child isolation acceptance (2026-12-19)

PR #128 added `TestDelegatedChildrenExecuteConcurrentlyInDisjointWorkspaces` in `plugins/orchestrate/loop/app_delegation_workspace_e2e_test.go`. The test drives the real App/delegation runtime with two Child AgentDefs and concurrently executing Child Jobs, each assigned a distinct persisted execution path and injected scoped read/write tools. A barrier forces overlapping writes; assertions verify per-Child write isolation and denial of Parent/peer secret-path probes without marker mutation.

Exact-head Standard CI run `50431464771` on code SHA `e94d4373d75e2d23a7694a6077786200fab0f856` passed all eight executed jobs: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and six OS/architecture cross-builds. Merge-tree audit was skipped. This closes the previously missing Orchestrator-level concurrent Child isolation test layer. The test uses injected scoped tools; production CLI Code/Files root binding is separately covered by the concurrent scoped-tool test. Local executor remains outside the OS sandbox boundary.

Remaining #128 acceptance: complete Child capture -> durable report ref -> Parent direct-child authorization/read -> explicit accept/reject E2E, including no-overwrite and restart/failure; accepted-file parent-directory durability; pathguard/TOCTOU; source-root relocation and retention. No dedicated Executor Host Runtime workflow ran for this exact code head, so no new Bubblewrap/Seatbelt result is claimed. PR #128 remains Draft/Open/unmerged; PR #126 and `main` remain untouched.


## PR #128 Artifact handoff and exact-head CI refresh (2026-12-19)

- Code commit `36eeef54dab5f3a87b62375b2b213a247898302c` removes the unused CLI delegation import and fixes gofmt alignment in Child Artifact IO wiring.
- Exact-head Standard CI run `50435068534` completed successfully: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. The merge-tree audit was skipped.
- Production artifact callbacks were extracted to `cmd/loom/child_artifacts.go`. The restart/explicit-acceptance test persists the Child report ref across SQLite reopen, checks Parent direct-Child authorization/read, explicit no-overwrite publication, repeated-accept rejection, and unrelated-Job rejection.
- Publication now stages and syncs a temporary file before atomic hard-link publication, then removes the staging name and syncs the containing directory on Unix-like systems. Windows file-content sync is retained, but equivalent directory-entry crash durability is not claimed.
- This test is callback/storage integration coverage, not a single Orchestrator-runtime end-to-end test spanning capture tool execution through Parent acceptance. Crash interruption between publication and receipt, retry/idempotency semantics, and stale staging-file recovery remain open.
- PR #128 remains Draft/Open/unmerged. No dedicated Executor Host Runtime workflow ran for this exact head; no new Bubblewrap/Seatbelt acceptance is claimed. Local executor remains outside the OS sandbox boundary.


### Artifact acceptance recovery decision (2026-12-19)

V1 acceptance is create-only and fail-closed, not transparently idempotent. If publication succeeds but the process exits before returning its receipt, the target may already hold the complete synced payload; retry refuses to overwrite it. Recovery requires explicit inspection and digest comparison against the Artifact ref. A crash before publication can leave a hidden temporary staging file; automatic age-based cleanup is deferred because it cannot prove no active writer owns the file. Do not claim automatic crash recovery or idempotent acceptance.


### PR #128 Child workspace durability ordering (2026-12-19)

- The latest PR #128 head `4198ba8393db2506d1791a34b5e809cc95278eae` passed exact-head Standard CI run `50435811566`: formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds. Merge-tree audit was skipped.
- Snapshot files are synced after writes, followed by deepest-first directory sync (including the snapshot root) before materialization completes. Windows directory-entry durability remains explicitly unclaimed.
- Job workspace allocation syncs its parent directory before allocation proceeds, syncs the Job directory after publication and before SQLite marks the snapshot ready, and applies the same ordering when recovering a pending published workspace.
- Reuse of an existing ready execution path now rejects relaxed group/other permissions, with a regression test on platforms where POSIX permission bits are meaningful.
- This narrows the filesystem/SQLite durability ordering gap on Unix-like systems; it is not a claim of identical Windows crash durability or an OS sandbox for Local shell execution.

Allocation-root follow-up: `ensurePrivateRoot` now syncs the allocation root's parent directory after creation, before Child Job directories depend on it. This persists the configured root directory entry on Unix-like systems; equivalent Windows directory-entry durability is not claimed. The follow-up code head is awaiting exact-head CI.


## PR #128 exact-head acceptance refresh (2026-12-19)

- Current feature head reviewed: `0f939bd91357f8e43a61b284a437f78aacaa3657`.
- Exact-head Standard CI run `50436372856` completed successfully: Go checks, Chromium browser E2E, and six Windows/Linux/macOS amd64/arm64 cross-builds passed; merge-tree audit was skipped.
- The current feature includes allocator-level concurrent Child allocation, production scoped Code/Files tool concurrency, and a real App/delegation-runtime two-Child concurrency test that rejects Parent/peer path probes.
- Artifact handoff has durable callback/storage coverage across SQLite reopen, Parent direct-Child authorization/read, explicit create-only acceptance, repeat/no-overwrite rejection, and unrelated-Job rejection. It is not yet a single Orchestrator-runtime capture -> report -> read -> accept/reject E2E.
- Unix-like filesystem durability ordering is now explicit: file data sync precedes deepest-first directory sync; Job directory sync precedes SQLite ready state; accepted-file publication syncs the Parent directory. Windows directory-entry crash durability is not claimed.
- No dedicated Executor Host Runtime workflow ran for this exact #128 head. PR #126's Bubblewrap/Seatbelt success is separate evidence and must not be attributed to #128.
- Remaining: runtime-level Artifact handoff E2E and crash-window injection; pathguard/TOCTOU review; absolute source-root relocation and retention/cleanup policy. Local executor remains non-sandboxed for arbitrary shell processes.
- Feature documentation was refreshed on `design/job-scoped-worktree-boundary` in commit `a64f4e5d8c127247ad1d444ae5450842f1533435`. PR #128 remains Draft/Open/unmerged; no `main` merge.



## 6.120 Child workspace Host Runtime workflow eligibility and exact-head acceptance (2026-12-19)

PR #128 (`design/job-scoped-worktree-boundary`) now has exact-feature-head real Host Runtime evidence. This closes the missing Bubblewrap/Seatbelt automation gate for the current feature source tree, not the remaining Artifact handoff/product acceptance gates.

### Workflow defect and correction

The initial review found that `.github/workflows/executor-host-runtime.yml` listened only to PR base branches `main`, `fix/**`, `test/**`, and `feat/**`. PR #128 targets `integration/runtime-artifact-v1-stack`, so its target branch did not match. Standard CI could pass while the dedicated host-runtime workflow never ran for the feature.

The workflow was corrected in three places:

- PR #126 integration branch commit `1934c03689b125b50a74e46ed0669a0810e3d820` adds `integration/**` to PR branch filters.
- PR #126 integration branch commit `02c15ab903ee81b9fae27e3a2c5d40b20855bbc4` explicitly checks out `github.event.pull_request.head.sha || github.sha`, avoiding reliance on a default merge/base ref.
- PR #128 feature branch commit `2ee53b9a26cefaf025b1f2d538beb0fd184eb52e` adds `push` triggers for `design/**` and `integration/**`, includes the explicit head checkout, and ensures feature-branch pushes can run Host Runtime even if the base-branch PR event is stale.
- PR #126's dedicated target branch `test/executor-host-runtime-acceptance` received the same explicit PR-head checkout correction in commit `d430dfb69f17d9468dbe6b5841d2e9ca55262a86`.

The first #126 attempt exposed the checkout issue: macOS setup-go failed before Seatbelt execution because the checked-out tree had no `go.mod`. This was an infrastructure/setup failure, not a runtime test failure. The corrected #128 feature-push workflow then checked out the intended feature tree and ran both platform tests.

### Exact evidence

- PR #128 source/test head `43132974620498f96a9ec503ce0ecd84e4ccfee1`: Standard CI run `50439601063` SUCCESS. Formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and six Windows/Linux/macOS amd64/arm64 cross-builds passed; merge-tree audit skipped.
- PR #128 feature code/workflow head `2ee53b9a26cefaf025b1f2d538beb0fd184eb52e`: Host Runtime run `50444205178` SUCCESS. Real Linux Bubblewrap and macOS Seatbelt descendant-process cancellation/isolation tests both passed. The three commits after `4313297` modify only workflow configuration and documentation, not Go source or tests.
- PR #128 feature documentation records the same evidence in `docs/JOB_SCOPED_WORKSPACE_ISOLATION.md`.

### Remaining #128 acceptance

The host-runtime automation gap is closed for the current source tree. Still outstanding:

1. One Orchestrator-runtime E2E covering actual Child `capture_artifact` tool execution -> durable report ref -> Parent direct-Child authorization/read -> explicit accept/reject.
2. Deterministic injected crash-window tests around temporary-file staging, atomic publication, and the gap before returning the receipt. V1 remains create-only/fail-closed and does not claim idempotent retry or automatic stale-temp cleanup.
3. Complete pathguard/TOCTOU review and operational policy for persisted absolute source roots, relocation, workspace retention, and cleanup.
4. Final external Provider and multi-Agent product acceptance remains separate from deterministic test-provider coverage.

Local executor remains a working-directory/tool boundary, not an OS sandbox. Unix-like directory sync ordering is implemented; equivalent Windows directory-entry crash durability is not claimed.

PR #126, #128, and #112 remain Draft/Open/unmerged. No merge to `main` and no `main` modification occurred.


## 6.121 Artifact workspace-root hardening and exact-head CI completion (2026-12-19)

This entry supersedes the older #128 head and validation status recorded above.

- PR #128 current source/test head `2193153c158a26137ec5d7da78e1f5f787085312`.
- Exact-head Standard CI run `50444553287`: **SUCCESS**. Formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. Merge-tree audit skipped.
- Exact-head Host Runtime run `50444553279`: **SUCCESS**. Linux Bubblewrap and macOS Seatbelt real descendant-process isolation/cancellation tests both passed.
- Artifact capture now rejects a final-component symlink root and compares Lstat identity with the opened `os.Root`. Persisted Job root ownership uses Lstat and rejects a final-component symlink before identity comparison.
- Parent acceptance uses `openVerifiedDirectoryRoot` to reject a final-component symlink and verify the opened directory identity before publishing. Regression tests cover capture-root and Parent-acceptance-root symlinks.
- Scope clarification: this hardening checks the final root path component; it does not claim every ancestor component of an absolute path is symlink-free. Ancestor-path assumptions remain in the pathguard review.
- Remaining #128 work is unchanged in substance: one real Orchestrator-runtime capture -> durable report -> Parent read -> accept/reject E2E; deterministic publication crash-window injection; broader pathguard/TOCTOU review; source-root relocation and retention/cleanup policy.
- Local executor remains a working-directory/tool boundary, not an OS sandbox. Unix-like directory-entry sync is implemented; equivalent Windows crash durability is not claimed.
- PR #128 remains Draft/Open/unmerged. No merge to `main` and no `main` modification occurred.


## PR #128 exact-head publication crash-window validation (2026-12-19)

PR #128 source head `fecead84304fe2ef87038bb30eb29df393ccdfba` completed both exact-head validation workflows:

- Standard CI run `50445679070`: SUCCESS — Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and six Windows/Linux/macOS amd64/arm64 cross-builds. Merge-tree audit was skipped.
- Executor Host Runtime run `50445679061`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt jobs both passed.

The feature adds deterministic publication interruption coverage for (1) staged payload before atomic link, (2) link published before receipt completion, and (3) cancellation after staging. The post-link retry refuses to overwrite the existing target; cancellation prevents publication and removes the staged file. The context check immediately before publication is retained.

This closes the exact-head automation gate for the current PR #128 source SHA and validates these publication-helper crash windows. It does not provide a durable acceptance journal, idempotent retry, or automatic stale-temp cleanup; ambiguous post-publication recovery remains manual digest reconciliation. The full Orchestrator-runtime capture -> report -> Parent read -> accept/reject E2E and the remaining pathguard/source-root lifecycle review are still distinct acceptance items. PR #128 remains Draft/Open/unmerged; no merge to `main` is implied.


### PR #128 pathguard TOCTOU review finding (2026-12-19)

A fresh source review confirms that `pathguard.Resolve` performs symlink/path validation and returns a pathname that is opened later by separate `os.*` calls. A concurrent process able to mutate workspace components can race the check and subsequent use. Existing tests cover static traversal and symlink escapes, not a deterministic component-swap race. Therefore this helper is best-effort path validation, not race-resistant confinement. The remediation is to move in-process read/write/list/stat operations to descriptor/root-relative `os.Root` operations and add regression coverage where deterministic testing is possible. Arbitrary Local shell execution remains outside the hostile-process boundary; this finding must not be conflated with Bubblewrap/Seatbelt runtime isolation. Keep #128 security review open until the file-tool path and remaining command boundary are reviewed. This finding is distinct from the green exact-head CI result and from the still-missing full Orchestrator Artifact handoff E2E.


### 2026-12-19 — root-relative file operations

PR #128 now moves in-process Code/Files read, write, list, and stat operations to `os.Root`-anchored operations after lexical relative-path validation. Static symlink-escape regressions cover these paths. Local Executor additionally rejects workdirs that resolve outside its configured Root, but this remains a pre-exec check-then-use and Local shell execution is not a hostile-process sandbox. Exact PR #128 head `f305a085f9c87bd8bd168455903af9477fac6b86` has Standard CI run `50449974242` queued and Host Runtime run `50449974250` pending; no pass is claimed. `os.Root` does not prevent traversal through mount points or bind mounts, so deployment mount topology remains in the workspace trust boundary. See `docs/reviews/PR128_JOB_SCOPED_CHILD_WORKSPACE_REVIEW_2026-12-19.md` for the detailed boundary and remaining acceptance items.

## 6.122 PR #128 root-relative filesystem boundary and exact-head validation (2026-12-19)

PR #128 source/test head `f305a085f9c87bd8bd168455903af9477fac6b86` now has both exact-head workflows completed:

- Standard CI run `50449974242`: **SUCCESS** — Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and six Windows/Linux/macOS amd64/arm64 cross-builds passed. The PR54/PR106 merge-tree audit was skipped.
- Executor Host Runtime run `50449974250`: **SUCCESS** — real Linux Bubblewrap and macOS Seatbelt isolation/cancellation tests passed.

The implementation moves in-process Code/Files read/write/list/stat to root-relative `os.Root` operations after lexical validation, and Local Executor rejects statically symlink-resolved workdirs outside its configured root. The latter remains a pre-exec check-then-use and does not confine arbitrary Local shell commands. `os.Root` does not prevent mount/bind-mount traversal; deployment mount topology remains a trust boundary.

The green exact-head automation closes the CI gate only. It does not close the security review or acceptance work. Remaining #128 items:

1. One Orchestrator-runtime E2E spanning actual Child Artifact capture, durable report ref, Parent direct-Child authorization/read, and explicit accept/reject.
2. Broader ancestor-path/pathguard review, including mount topology assumptions.
3. Absolute source-root relocation and workspace retention/cleanup policy.

PR #128 remains Draft/Open/unmerged. PR #126 and `main` remain untouched.

## 6.123 PR #128 trailing-separator root hardening and Artifact runtime E2E (2026-12-19)

Current source/test head: `511d0ea47c95bb6563c2ceac16235c094013898e`.

A follow-up review found a final-component symlink bypass when a configured directory path ends in a separator. The root-opening paths now normalize with `filepath.Clean` before `Lstat` and `OpenRoot` in Code/Files, Artifact capture, and Parent Artifact acceptance. Regression tests cover trailing-separator symlink roots across these paths. Ancestor path components and mount/bind mounts remain explicit trust-boundary limitations.

Added `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E`, exercising the real Orchestrator Parent/Child tool-call flow: Child writes and captures a file, its Artifact ref is included in the persisted report, Parent reads the direct Child Artifact, and Parent explicitly accepts it. Production callback/storage restart and authorization tests remain separate complementary coverage.

Exact-head workflow state:
- Standard CI run `50452882119`: **in progress** at last check. gofmt and Vet passed; race-enabled tests were running. Six cross-builds and Chromium browser E2E completed successfully. Merge-tree audit skipped.
- Executor Host Runtime run `50452882118`: **SUCCESS**, both Linux Bubblewrap and macOS Seatbelt jobs passed.

The Standard CI result must be checked before declaring this head fully validated. PR #128 remains Draft/Open/unmerged; PR #126 and `main` remain untouched.

## 6.124 PR #128 exact-head validation and Artifact runtime acceptance (2026-12-19)

Current PR #128 source/test head: `c0d0b0de3e60e2a3be56b8fa96d4640142910c91`.

- Standard CI run `50456011153`: **SUCCESS** — changed-Go formatting, Vet, race-enabled full Go tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. Merge-tree audit skipped.
- Executor Host Runtime run `50456011183`: **SUCCESS** — real Linux Bubblewrap and macOS Seatbelt isolation/cancellation passed.
- Added Orchestrator-runtime test `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E`: Parent delegates; Child writes and captures; Artifact ref is persisted in the report; Parent performs authorized direct-Child read and explicit acceptance. Callback/storage tests separately cover SQLite reopen, no-overwrite, unrelated-Job rejection, crash windows, and cancellation.
- The intermediate head `079edcb` failed only the changed-Go formatting gate due to an extra blank line in `cmd/loom/child_artifacts_test.go`; commit `c0d0b0d` corrected it. Exact-head validation above is green.

Acceptance remains distinct from automation: review ancestor path components and mount/bind-mount assumptions; inspect remaining `pathguard.Resolve` callers; define source-root relocation and workspace retention/cleanup policy. Local shell remains outside the hostile-process boundary. Artifact acceptance remains fail-closed without a durable idempotent receipt journal or automatic stale-temp cleanup; ambiguous post-publication recovery is manual digest reconciliation. PR #128 remains Draft/Open/unmerged. PR #126 and `main` remain untouched.

## 6.125 Child workspace relocation and physical-retention boundary (2026-12-19)

PR #128 allocator persists absolute source/execution paths; allocation root is derived from the SQLite database directory. Ready workspaces can resume without the source repository, but pending allocation recovery depends on the recorded source root. Moving the database/allocation tree to a different absolute path is not supported transparently and fails closed.

SQLite `ApplyWorkspacePurge` deletes DB-owned workspace records, Jobs, snapshots, Artifact refs/blobs, and delegation rows, but does not delete Child workspace directories under `job-workspaces`. Therefore workspace purge is not physical erasure of Child execution files. Do not add blind `RemoveAll` cleanup: DB and filesystem changes are not atomic, and live/recoverable Job data could be lost. A future explicit cleanup workflow requires Job-lock coordination, durable quarantine/journal state, path identity verification, crash recovery, and dry-run/confirmation. V1 retains orphaned files rather than guessing.



## 6.126 PR #128 exact-head validation refresh (2026-12-19)

PR #128 current head `0088cfce924c11a9c2c18af96e2c353d0f995f77` has completed both exact-head workflows:

- Standard CI run `50456533437`: **SUCCESS** — Go checks (formatting, Vet, race-enabled full tests), command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. Merge-tree audit was skipped.
- Executor Host Runtime run `50456533451`: **SUCCESS** — real Linux Bubblewrap and macOS Seatbelt runtime isolation/cancellation jobs both passed.
- This exact-head validation includes the Orchestrator-runtime Child Artifact capture → persisted report ref → Parent direct-Child authorization/read → explicit acceptance E2E, plus callback/storage restart, authorization, no-overwrite, and publication crash-window coverage.

The remaining #128 work is no longer the missing Artifact handoff E2E or pending CI. It is review of ancestor path/mount assumptions, persisted absolute-root relocation, workspace retention and physical cleanup, and explicit platform/security limitations. Local shell remains outside the hostile-process sandbox boundary; Windows directory-entry crash durability is not claimed. Workspace Purge deletes DB-owned records but does not physically delete Child workspace directories. V1 intentionally retains those files; a future cleanup design must use coordinated Job locking, durable quarantine/journal state, path identity verification, crash recovery, and dry-run/explicit confirmation rather than blind `RemoveAll`.

PR #128 remains Draft/Open/unmerged. PR #126 Standard CI at head `0619281e75c36447be63842baebaf54f5b9a7754` is also **SUCCESS** (run `50444550699`); its Host Runtime status was not re-established in this refresh. PR #126, #128, and #112 remain unmerged; `main` was not modified.


## 6.127 Workspace lifecycle and physical cleanup design (2026-12-19)

Added `docs/WORKSPACE_LIFECYCLE.md` as a design-only protocol. It separates DB purge, quarantine, and physical deletion; requires a transactional Workspace lifecycle gate before freezing Job membership; requires deterministic Job-lock acquisition and authoritative terminal/recovery checks; and defines a durable per-Job cleanup journal with planned/quarantining/quarantined/deleting/deleted/blocked states. It explicitly notes that current Job locks do not provide a Workspace-wide creation gate or fencing generation, and that a stable cross-restart directory identity is not yet available. Quarantine, physical deletion, retention, and crash recovery remain unimplemented. The current implementation continues to retain Child workspace directories after DB purge.


## 6.128 PR #126/#128 workflow-conflict resolution (2026-12-19)

The new PR #128 read-only three-way merge audit isolated the actual conflict to two CI workflow files only: `.github/workflows/ci.yml` and `.github/workflows/executor-host-runtime.yml`. Integration-only commits since the original #128 base touched only these files; the merge-tree did not report Go source conflicts. The workflows were reconciled to retain both branch trigger sets, PR-head checkout behavior, and explicit macOS source checkout.

PR #126 integration head is now `a1772dd727ab2c5dfad9eac64f5edb54313761fb` and GitHub reports `mergeable=true`; Host Runtime run `50467272955` passed, Standard CI run `50467272923` was still completing Go checks at last check. PR #128 received two-parent sync commit `9c6bfcf77b883a43e11f14baa143ca8b50fb8596` (parents: prior feature head `2201dfe...` and integration head `a1772dd...`). This makes integration an ancestor of the feature branch and GitHub reports `mergeable=true`, `behind_by=0`. It is a branch synchronization commit only, not a PR merge or `main` change. Exact-head Standard CI `50467536697` and Host Runtime `50467536724` remain pending/running; previous-head checks are not reused.


## 6.128 PR #126/#128 workflow-conflict resolution (2026-12-19)

The new PR #128 read-only three-way merge audit isolated the actual conflict to two CI workflow files only: `.github/workflows/ci.yml` and `.github/workflows/executor-host-runtime.yml`. Integration-only commits since the original #128 base touched only these files; the merge-tree did not report Go source conflicts. The workflows were reconciled to retain both branch trigger sets, PR-head checkout behavior, and explicit macOS source checkout.

PR #126 integration head is now `a1772dd727ab2c5dfad9eac64f5edb54313761fb` and GitHub reports `mergeable=true`; Host Runtime run `50467272955` passed, Standard CI run `50467272923` was still completing Go checks at last check. PR #128 received two-parent sync commit `9c6bfcf77b883a43e11f14baa143ca8b50fb8596` (parents: prior feature head `2201dfe...` and integration head `a1772dd...`). This makes integration an ancestor of the feature branch and GitHub reports `mergeable=true`, `behind_by=0`. It is a branch synchronization commit only, not a PR merge or `main` change. Exact-head Standard CI `50467536697` and Host Runtime `50467536724` remain pending/running; previous-head checks are not reused.


## 6.129 EventLog reconciliation provenance safety fix (2026-12-19)

The cumulative integration candidate now distinguishes operator verification from an original tool result during EventLog replay. Existing producers already mark `resolved_by=operator` for explicit human reconciliation and `resolved_by=delegation_runtime` when the delegation runtime reconstructs an exact result from durable Child Job outcomes. Replay previously ignored that provenance and used both details as tool output. The ported PR #127 change only replays the exact result for `delegation_runtime`; operator detail is labeled as verification context and explicitly states that the original tool output is unavailable.

Port commit on #126: `fb146a049e764ce35886f09a414db17905d0ffaf` (three EventLog implementation/test files). Source PR #127 exact-head CI `50217216446` passed; the ported #126 head Standard CI `50467696024` is still running, while Host Runtime `50467696032` passed. #128 has been synchronized with this integration head in merge commit `6af91d3551d79ecb6934b1b361760aa0dc229dbd`; the PR-level gofmt gate then found two trailing-blank-line issues in Code/Files pack files. Those are corrected in #128 head `e0a9500a1ee5d5c93376d411d3caf86097f9ee4f`; exact-head Standard CI `50467795105` and Host Runtime `50467795119` are pending. No current-head validation is inferred from predecessor runs.


## 6.130 Delegation-runtime replay regression and PR #128 resync (2026-12-19)

Added `TestReplayDelegationRuntimeReconciliationPreservesExactToolResult` to ensure the `resolved_by=delegation_runtime` path preserves the exact structured result, complementing the operator-verification labeling regression. Integration head: `74d0812a84c26de8b590fa9269969583afaa6d87`; exact-head Standard CI `50467921743` and Host Runtime `50467921765` are queued.

PR #128 was synchronized to this base in two-parent commit `661ad8f7baab2f13abf4859c1841f687861bb6c5`. The feature branch includes the new EventLog test; compare is `behind_by=0`, GitHub reports `mergeable=true`. Exact-head Standard CI `50467939507` is pending and Host Runtime `50467939509` is running. Previous-head checks are not reused.


## 6.131 Exact-head validation completed — EventLog replay provenance and Child workspace (2026-12-19)

The latest cumulative code candidate is fully validated on the exact PR heads:

- PR #126, `integration/runtime-artifact-v1-stack`, head `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e`: Standard CI run `50468648320` **SUCCESS**; Executor Host Runtime run `50468648335` **SUCCESS**.
- PR #128, `design/job-scoped-worktree-boundary`, head `9fcb20a33eb2c98acce9c98f641f77249d50e8ee`: Standard CI run `50468679142` **SUCCESS**; Executor Host Runtime run `50468679134` **SUCCESS**.

Standard CI includes changed-Go formatting, Vet, race-enabled Go tests, command builds, Chromium browser E2E, configured cross-builds, and the applicable merge-tree audit. Host Runtime validates the configured real Linux Bubblewrap and macOS Seatbelt paths. These results supersede the earlier pending notes in §§6.129–6.130 for the current exact heads; no predecessor SHA is used as evidence.

The replay hardening now enforces that `resolved_by=delegation_runtime` can reconcile only a started `delegate_tasks` attempt. A regression rejects applying the delegation-runtime marker to another tool identity; the exact structured Child result remains preserved for the legitimate delegation path. PR #128 is synchronized with #126 (integration head is an ancestor; compare previously verified `behind_by=0`).

Current operational/security limitations remain unchanged: Local shell is not an OS sandbox; `os.Root` does not prevent mount/bind-mount traversal; ancestor path and deployment mount topology remain trust assumptions; persisted absolute paths do not support transparent relocation; Workspace Purge removes DB-owned records but retains Child workspace directories; Artifact acceptance does not claim automatic idempotent recovery after ambiguous publication; Windows directory-entry crash durability is not claimed. These are explicit V1 boundaries, not failures of the passing CI.

PR #126, #128, and documentation PR #112 remain Draft/Open/unmerged. No merge was performed and `main` was not modified. Live external-provider behavior, representative real-world multi-Agent quality, and final product acceptance remain separate gates.


## 6.132 Follow-up exact-head validation — Child workspace documentation cleanup (2026-12-19)

PR #128 advanced from `9fcb20a33eb2c98acce9c98f641f77249d50e8ee` to `f994af785ec9e63ab64aa346607a58b60c7a9e17` with a documentation-only correction to the stale package-level comment in `plugins/pack/code/pack.go`. The comment now accurately states that fresh Code tool instances are bound to each Job's execution root and executor, including delegated Child Jobs; it no longer describes the obsolete shared-root design.

The exact new #128 head `f994af785ec9e63ab64aa346607a58b60c7a9e17` passed Standard CI run `50470486772` (**SUCCESS**) and Executor Host Runtime run `50470486748` (**SUCCESS**). The push-triggered checks for the same SHA also passed: CI `50470481951` and Host Runtime `50470481952`. Documentation PR #112 head `a9807a9297f1a99b53adf53e3e335100aafb2f58` passed CI run `50470445409` (**SUCCESS**).

The earlier exact-head evidence for #126 `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e` remains valid. PR #126, #128, and #112 remain Open/Draft/unmerged; no merge or `main` modification occurred. These checks establish code/build/runtime regression status for the stated commits; they do not replace real workload quality evaluation or close the separately documented operational boundaries (workspace relocation, physical Child-directory purge, mount topology, Local shell isolation, and artifact crash-recovery semantics).


## 6.133 Delegation scheduler / recovery review (2026-12-19)

Reviewed the current PR #128 head `f994af785ec9e63ab64aa346607a58b60c7a9e17`. The scheduler persists a complete immutable plan and stable Child IDs before execution, schedules dependency-ready tasks within per-invocation task/concurrency budgets, persists terminal reports, and resumes partial waves without rerunning authoritative terminal Children. App integration requires a shared JobLock. Cancellation stops later waves and waits for in-flight Children.

Cross-process tests cover recovery after Child report persistence but failed Parent EventLog reconciliation, repeated fresh-process recovery, and an external side effect with an unresolved tool outcome. The latter fails closed without replay until explicitly reconciled; the same Child Job identity is retained.

**Capability boundary:** `Runtime.Execute` runs one immutable plan per `delegate_tasks` invocation. A Parent may review its reports and issue a later invocation, but the scheduler does not append/revise tasks within an executing plan. There is no unified durable Parent-objective budget/task lineage across multiple invocations. Per-invocation budgets are not global budgets.

Next design gate: if native incremental replanning is introduced, preserve immutable invocation history and Child identities, persist each new plan revision before launch, enforce cumulative Parent-level budget and permission checks, and expose prior reports/artifacts as evidence. Unknown external side effects remain blocked pending explicit reconciliation. No production code was changed in this review.

Documentation update commit: `392ea8064f204bdd6c63457628c67563529d7509` on `docs/loom-master-plan`. Exact-head CI for the resulting docs branch commit is required before calling this documentation update validated. PR #112/#126/#128 remain Draft/Open/unmerged; `main` is untouched.


## 6.134 Delegation depth and cumulative-budget boundary review (2026-12-19)

A focused follow-up inspected the delegation contract, runtime policy, App tool construction, and SQLite persistence at code head `f994af785ec9e63ab64aa346607a58b60c7a9e17`:

- Delegation is structurally **one level deep** today. `buildParentAgent` adds `delegate_tasks` to the top-level Parent; delegated Children are constructed through `buildAgentWithExtraTools` / `buildAgent`, not `buildParentAgent`, so they do not inherit the delegation capability. Do not describe recursive Child→Grandchild delegation as implemented.
- `RuntimePolicy.MaxTasks` and `MaxConcurrent` constrain one tool-call invocation. The App defaults are 16 tasks and 4 concurrent Children. They do not cap the sum of tasks across repeated `delegate_tasks` calls made by the same Parent Job.
- The durable execution record carries `ParentJobID` and `ToolCallID`; SQLite stores each invocation under that pair and preserves stable Child Job IDs. This is sufficient to recover an individual invocation, but it is not a durable objective-level budget/lineage ledger across multiple invocations.
- The contract contains `Task.BudgetUSD`, but validation rejects positive per-task budgets because enforcement is not implemented. There is no cumulative token/cost ceiling in the delegation runtime contract reviewed here.

This is an explicit product capability boundary, not a CI failure. Keep the current one-level behavior and per-invocation limits honest. Before enabling recursive delegation or claiming objective-wide resource control, design and test a durable Parent-objective execution scope with ancestry/depth, cumulative task/token/cost accounting, and restart-safe enforcement. Do not add a guessed limit without a coherent persisted accounting boundary. No production code changed in this review.

## 6.135 Router budget and per-Job accounting boundary (2026-12-19)

The delegation budget review was extended to the existing LLM budget and usage paths at code head `f994af785ec9e63ab64aa346607a58b60c7a9e17`:

- `plugins/llm/budget.Budget` supports in-memory parent/child budget reservations, but its `spent` and `reserved` counters are process memory; no durable restore/reconciliation interface is provided.
- The CLI constructs one `router.Router.Budget` (`budget.New("job", budgetUSD, nil)`) and shares that Router with model calls. This is a Router/process-wide budget object, not a persisted budget object keyed by Parent Job or delegation objective.
- SQLite has per-Job `usage` rows (`RecordUsage(job, ...)`), which are a better durable source for per-Job accounting than the in-memory Router counter.
- However, `App.sessionSpent()` returns `Router.Budget.Spent()` without a Job ID, and delegated Child `finishChild` passes that value to `Store.JobEnd(childJobID, ...)`. Consequently, `jobs.spent` for a Child is populated from the shared Router counter, not a Child-scoped counter. Treat `jobs.spent` as unreliable for per-Job delegated cost attribution in this path.

Design consequence: do not build Parent objective budget enforcement on `jobs.spent` or on a restarted in-memory `Budget` instance. A correct implementation needs durable usage aggregation keyed by Job/Parent objective, clear treatment of shared Parent+Child calls, and atomic/reservation semantics across concurrent Children and process restarts. The existing usage table may provide the accounting substrate, but its write completeness and attribution need their own verification before relying on it. No production code changed in this review.

## 6.136 Usage callback and durable attribution gap (2026-12-19)

A follow-up traced the concrete usage write path at code head `f994af785ec9e63ab64aa346607a58b60c7a9e17`:

- `kernel/api.WithJobID` is applied to direct, Parent, DAG, and delegated Child execution contexts before model calls. The Job identity is therefore available in the `context.Context` received by `router.Router.Do`.
- `router.Router.OnUsage` is currently declared as `func(route, model string, in, out int, cost float64)`. It does not receive the call context, so it cannot reliably attribute a successful model call to the Job that initiated it.
- The CLI's `buildApp` constructs the Router and configures its budget/routes/policy, but does not wire `OnUsage` to SQLite `Store.RecordUsage`. The existing `usage` table and `RecordUsage` method therefore must not yet be treated as a complete, live accounting ledger for normal CLI execution.
- `Store.RecordUsage` currently discards the `DB.Exec` error and returns no error. Even after wiring, a failed usage insert would be silent unless this contract is corrected and the caller handles/report failures.

This closes an important uncertainty from §6.135: the existing usage table is not presently a verified per-Job accounting substrate. The minimum safe next step is to propagate the call context (or an explicit immutable accounting identity) through the usage callback, wire the callback at the application composition boundary, and make persistence failure observable. Then add tests proving Parent/Child attribution, concurrent Child isolation, non-Job calls, and write-failure behavior. Only after those pass should durable per-Job aggregation or Parent-objective budget reservations be designed on top. No production code changed in this review.


## 6.137 Usage attribution implementation prerequisites (2026-12-19)

The follow-up implementation review confirmed one useful existing primitive and one additional accounting distinction:

- SQLite already exposes `JobAgent(id)`, backed by the persisted `jobs.agent` field. Once the Router usage callback receives its original call context, the application composition layer can resolve both `api.JobIDFrom(ctx)` and the persisted Agent identity without adding Agent identity to the Router API.
- The Router currently replaces a provider response with estimated input/output token counts when both provider usage counters are zero. A usage callback must preserve whether the recorded token counts are estimated; otherwise the existing `usage.estimated` column cannot be populated truthfully.
- Context propagation is preserved through the CLI's classifier adapter: it adds the no-classify marker to the incoming context and calls the same Router. Thus classifier fallback model calls can retain the originating Job ID when classification happens inside a Job. Calls made outside a Job should remain explicitly unattributed rather than being assigned to a guessed Job.

The implementation should therefore carry the original context and an explicit estimated-usage flag to the accounting boundary, resolve Agent identity there, and make persistence failures observable without silently retrying a provider call that may already have incurred cost. That last requirement needs a deliberate result/error contract: a database write failure after a successful provider response must not be mistaken for a provider failure and trigger an automatic duplicate model request. This is a design constraint, not permission to discard the successful response or suppress the accounting error.

CI for the preceding documentation head `e2264f914c8f5e09e148b85866d8d5be83ab9f98` completed successfully: all 8 jobs passed (Go checks, Chromium browser E2E, and six cross-build targets). No production code changed in this follow-up review.

## 6.138 Model-call usage callback failure semantics (2026-12-19)

A caller-path review confirms that returning a usage-persistence error as the primary error from `router.Router.Do` would be unsafe:

- `kernel/session.Agent` treats any `a.Call` error as a failed model call and returns without accepting the response. Its normal loop and final-summary path both follow this contract.
- `plugins/orchestrate/planner.Planner.ask` treats a call error as a planning failure.
- `plugins/pack/mcptools.RouterSampler.Sample` converts a call error into a failed MCP sampling request.
- Most importantly, `plugins/orchestrate/intent.Classifier.ClassifyWithTrace` retries its fallback call after any returned error (up to its configured retry bound). A persistence error returned after a successful provider response can therefore cause another billable provider request.
- The Router's own provider/key retry loop is inside `callModel`; the current usage callback runs only after `callModel` has returned success. This does not protect callers that retry the higher-level `Router.Do` operation.

The safe V1 callback contract must separate provider outcome from accounting outcome. A usage-write failure must not be returned as the primary `Router.Do` error after a successful provider response. The Router should preserve and return the successful response, while reporting the accounting failure through a distinct, explicit error/observability channel (for example, a dedicated `OnUsageError` callback and trace attribute). The CLI composition layer must make that channel visible to the operator; silently swallowing it is not acceptable. This preserves caller semantics and prevents accounting failures from being misclassified as provider failures.

The accounting callback should receive the original call context and a normalized usage record only after provider success. The record must include the resolved model alias, route, input/output token counts, cost, and whether token counts were estimated. The application adapter should derive Job ID from the context, resolve Agent identity through the persisted Job record when a Job ID exists, and leave calls without a Job ID unattributed. SQLite `RecordUsage` must return its insert error so the adapter can report it.

Two reliability limits must remain explicit:

1. A synchronous callback can report an insert failure, but cannot make the provider call and SQLite commit atomic. A process crash after provider success and before the usage insert can still leave an unrecorded billable call. If the product later requires crash-complete accounting, it needs a durable pre-call attempt/intent record and an explicit unknown-outcome reconciliation state, not a claim that a post-response callback is lossless.
2. The current usage table has no stable model-call idempotency key. Do not add automatic persistence retries until a unique call identity and duplicate-safe insert/update semantics exist. A single synchronous insert attempt plus an explicit surfaced failure is safer than a retry that can duplicate accounting rows after an ambiguous commit.

No production code changed in this review. The immediate implementation boundary is now sufficiently constrained to add a context-aware usage record callback, a non-fatal but mandatory accounting-error reporting path, and focused tests for caller retry behavior, estimated usage, Job/Agent attribution, and SQLite write failure. Durable per-Job budget reservation/enforcement remains a separate later design.

## 6.139 Provider usage availability is the estimation authority (2026-12-19)

A provider-adapter review found that the Router should not infer whether token usage is estimated solely from numeric zero values:

- `api.Usage` already carries `TokenUsageAvailable` specifically to distinguish a provider-reported zero from absent/unavailable metrics.
- The OpenAI-compatible provider sets that flag only when both prompt and completion counters are present and valid.
- `router.Router.Do` currently estimates both counters when `Prompt == 0 && Completion == 0`, ignoring `TokenUsageAvailable`. This conflates an explicit provider-reported zero with unavailable usage and makes the eventual `usage.estimated` value untrustworthy if it repeats the same numeric heuristic.

The usage-normalization step should use `!resp.Usage.TokenUsageAvailable` as the authoritative estimation condition. When provider metrics are available, preserve the reported values even if a counter is zero. When unavailable, estimate input/output and set the accounting record's `Estimated` flag to true. Add a Router test for explicit zero-valued-but-available usage and a second test for unavailable usage that verifies both estimates and the flag.

This is a narrowly scoped correctness fix that belongs with the usage callback implementation, not a reason to change provider pricing or token estimation algorithms. The existing callback should receive the normalized counts and the explicit `Estimated` flag, not reconstruct availability from the normalized integers.

Implementation sketch for the next code change:

- Replace the positional callback with a small value record (route, model alias, input/output tokens, cost, estimated) and pass the original call context separately.
- Keep callback errors out of the primary `Do` return error after provider success. Report them through a separate error hook and an operator-visible CLI diagnostic; include a safe accounting-status attribute on the active Router span.
- Resolve Job ID from the original context in the CLI composition adapter; resolve Agent only for a non-empty Job ID. A Job lookup failure is an accounting failure to report, not a reason to retry the provider call.
- Change SQLite `RecordUsage` to return its insert error, capture one timestamp for both `ts` and `day`, and leave database transaction semantics unchanged.
- Do not introduce an asynchronous queue or automatic insert retry in V1. The synchronous attempt makes failures visible but still does not provide crash-atomic accounting.

Focused acceptance tests: (1) provider-reported zero usage remains non-estimated; (2) missing provider usage is estimated; (3) Job and Agent attribution is exact; (4) non-Job calls remain unattributed; (5) SQLite insert failure is surfaced through the accounting-error hook while the successful response is returned; (6) the intent classifier makes exactly one provider request when the accounting write fails; (7) concurrent Child calls do not cross-attribute; and (8) the callback is invoked exactly once for the selected successful provider response, never for failed fallback attempts. Until these pass, do not claim usage persistence is complete or use it for durable budget enforcement.


## 6.140 Job lifecycle and shared Router budget accounting boundary (2026-12-19)

A follow-up source review traced the Router budget through CLI composition, direct execution, Parent execution, delegated Child completion, and SQLite terminal persistence. The existing budget value is not a per-Job accounting source:

- The production CLI creates one `budget.Budget` and assigns it to the shared Router. All model calls in that process—including concurrent Jobs and delegated Children—reserve and settle against the same in-memory counters.
- `Budget.Reserve` returns a once-only settlement closure. A successful provider response settles actual estimated/normalized cost; a failed provider attempt settles zero. Reservations and spent totals are not restored from SQLite after process restart.
- `App.sessionSpent()` reads the shared Router Budget's aggregate `Spent()`. The delegated Child finalizer passes that same aggregate into the Child `JobEnd`; Parent finalization also uses the aggregate. Therefore `jobs.spent` can duplicate process-wide spend across Parent/Child rows and cannot be interpreted as Job-scoped cost.
- The direct Job path currently persists a zero spend value even though classification or the direct model call may have consumed the shared Router budget. This is another reason not to use `jobs.spent` as a complete billing ledger.
- The Router's reservation settlement is not protected by a deferred release guard around provider invocation. A panic from a configured `ChatFunc` can bypass the normal success/failure settlement and leave an in-memory reservation outstanding until process exit or budget rollover. This is a bounded process-local accounting defect, not durable spend.
- SQLite `JobEnd` persists the caller-supplied `spent` value; it does not derive or reconcile it from usage rows. `RecordUsage` still ignores `Exec` errors, obtains `ts` and `day` from separate clock reads, and is not wired to the CLI Router callback. The usage table is therefore neither complete nor a trustworthy source for budget enforcement.
- The current callback signature has no original context, Job ID, Agent identity, or estimated flag. The already documented §6.136–§6.139 callback design remains necessary, including the non-fatal accounting-error channel after provider success and exact context-based attribution.

Implementation boundary:

1. Keep the existing shared process budget explicitly process-scoped; do not relabel its aggregate as per-Job spend.
2. First implement the context-aware normalized usage callback and operator-visible, non-fatal persistence-error reporting from §6.139. Return SQLite insert errors and use one timestamp for both timestamp/day fields.
3. Add regression coverage for direct, Parent, and concurrent Child attribution, including the shared-budget aggregate not leaking into per-Job spend fields.
4. Protect reservation release on every non-success path, including panic, without converting a successful provider response into a retryable model-call failure.
5. Treat durable per-Job budget limits, restart reconciliation, and cross-Child reservations as a separate design. They require durable reservation/attempt identities and explicit unknown-outcome semantics; the usage callback alone cannot provide them.

No production code changed in this review. Until the callback, lifecycle attribution, and reservation-release tests pass, neither `jobs.spent` nor the current `usage` table may be used to claim accurate per-Job accounting or durable budget enforcement.


## 6.141 Intent-classifier model calls precede Job identity binding (2026-12-19)

A further context-flow review found that not every model call in a Job starts with the Job ID attached:

- `App.runTask` invokes `intent.Classifier.ClassifyWithTrace(parent, task)` before either `runDirectWithIDMode` or `runSingleAgentWithTraceAndIDMode` adds `api.WithJobID` to the context.
- For `RunTaskWithID`, the durable Job row is also created later, inside the selected execution path. For a reserved Worker Job the row already exists, but `runReservedTaskLocked` does not itself attach the Job ID before classification.
- The successful intent-classifier exchange is retained as `ClassificationTrace` and later written to the Job EventLog by `logClassificationTrace`, after the Job path has created/identified the Job. That EventLog write is not a usage-table write.
- Separately, Router's optional bandit feature classifier runs inside `Router.Do` and receives the calling context; its nested model call can inherit an already-bound Job ID. These two classifier paths must not be conflated.

Consequences for usage accounting:

1. A context-aware Router callback alone will still leave the intent-classifier fallback call unattributed (or incorrectly treat it as a non-Job call).
2. Attaching Job ID before classification is necessary but not sufficient for `RunTaskWithID`: the Job row and persisted Agent identity may not exist yet, so a synchronous adapter that requires `JobAgent(jobID)` cannot resolve attribution at that point.
3. The implementation must choose an explicit lifecycle contract: either create/identify the durable Job and its intended Agent before billable classification, or suppress immediate accounting for this one classifier call and persist its normalized usage from the retained `ClassificationTrace` after Job identity is established. Do not silently write an unattributed row and later guess its owner.
4. Add separate acceptance coverage for both the intent classifier and Router's nested bandit classifier, including direct, reserved Worker, and ordinary non-Job entry paths.

This finding is a prerequisite to the §6.139 callback implementation. No production code changed in this review.


## 6.142 Router budget reservation panic cleanup (2026-12-19)

Implemented a narrowly scoped lifecycle fix on the code integration branch `integration/runtime-artifact-v1-stack`:

- After a successful `Budget.Reserve`, Router now defers the once-only settlement closure with zero as a safety release.
- The normal success path still settles the actual normalized cost before returning the provider response; the deferred call becomes a no-op because settlement is guarded by `sync.Once`.
- Ordinary provider failures still settle zero immediately; the deferred call is likewise a no-op.
- If the configured provider function panics, stack unwinding invokes the deferred zero settlement. The panic continues to propagate; it is not converted into a provider response or a successful call.
- Added `TestDoReleasesBudgetReservationWhenProviderPanics`, asserting that the panic remains observable and both the budget ratio and spent amount return to zero.

Code commits:
- `21725ccd1c111136494f1c141597929d13d33849` — `fix(router): release budget reservation on panic`
- `9b2f28f4e07f4fec5b10b91104d8aa950bdb043c` — `test(router): cover budget reservation cleanup on panic`

Exact-head CI is running for the test commit: Standard CI run `50485540291` and Executor Host Runtime run `50485540286`. At documentation time, jobs were still queued/in progress; do not treat this change as accepted until both exact-head runs finish successfully. This fix addresses only in-memory reservation cleanup on panic. It does not solve durable per-Job attribution, usage persistence, crash reconciliation, or Job-scoped budget enforcement.


### §6.142 verification update — formatting correction (2026-12-19)

The first Standard CI attempt for the panic regression test exposed a formatting-only failure in the changed test file. The Go checks log identified gofmt differences (including alignment already present in the file and the newly appended empty method body); this was not a compile or test failure. The test file was formatted and committed as `eba18903944679104b0fc808e90bdedd4de54d68` (`style(router): format budget panic regression test`).

The earlier exact-head Host Runtime run `50485540286` completed SUCCESS on the behavior-changing test commit `9b2f28f4e07f4fec5b10b91104d8aa950bdb043c`. The earlier Standard CI run `50485540291` is not green because its Go checks failed on formatting; other jobs were still running at last inspection. A push CI run `50485593764` was created for the formatting-corrected commit and had not yet exposed job results. Therefore the panic fix remains **not fully accepted** until the corrected commit's Go checks and complete CI pass; do not infer success from the Host Runtime run or from the formatting-only correction.


## 6.143 Provider-reported zero usage must not be estimated (2026-12-19)

A focused implementation followed the existing §6.139 rule that `api.Usage.TokenUsageAvailable`, not the numeric token values, determines whether Router usage must be estimated.

Code changes on `integration/runtime-artifact-v1-stack`:

- `e807ffcac6b1268d46cce6ed68a259d680c426cd` — `fix(router): trust provider usage availability flag`.
- `7714d075e0ebd7b827cd1f6171ed7944ea99d6d7` — `test(router): cover provider-reported zero token usage`.
- `Router.Do` now preserves provider-reported input/output counters when `TokenUsageAvailable` is true, including the valid `0, 0` case. It estimates only when the provider marks token counters unavailable.
- Added regression coverage for both available zero-valued counters (must remain zero and cost zero) and unavailable counters (must estimate positive input/output values).

Verification status at documentation time: the PR #126 head is `7714d075e0ebd7b827cd1f6171ed7944ea99d6d7`; exact-head CI runs have not yet appeared. This implementation and its tests are therefore pending CI and are not marked accepted.

This change intentionally does not yet introduce the context-aware usage callback, persistence error channel, SQLite error propagation, or per-Job accounting. Those remain a separate, coupled implementation boundary. In particular, the existing positional callback still lacks context and the CLI does not wire it to SQLite; `jobs.spent` remains a shared process-budget aggregate and must not be interpreted as per-Job cost.


### §6.143 verification update — formatting correction (2026-12-19)

The first push CI run for `7714d075e0ebd7b827cd1f6171ed7944ea99d6d7` failed only at the changed-Go-files gofmt check. The job log identified one extra blank line before the newly appended regression test; Vet, race tests, and command builds were skipped by the workflow after that formatting gate. The test file was corrected and committed as `6914716080d8a2fa38a9b74f198b03db14ac25c1` (`style(router): format usage regression tests`). A new push CI run `50486199733` was created for the corrected head and was pending at documentation time. Do not treat the usage-availability fix as accepted until the corrected exact-head CI and required Host Runtime checks finish successfully.


### §6.142 acceptance update (2026-12-19)

The panic-reservation cleanup was subsequently verified on the corrected exact head `eba18903944679104b0fc808e90bdedd4de54d68`: Standard CI and Executor Host Runtime acceptance completed successfully. This closes the formatting follow-up described above; the panic cleanup itself is accepted.

### §6.143 acceptance update (2026-12-19)

The formatting-corrected provider-usage availability change was verified on exact head `6914716080d8a2fa38a9b74f198b03db14ac25c1`: Push CI, PR CI, and Executor Host Runtime acceptance all completed successfully. The fix preserving valid provider-reported zero token counts is accepted.

## 6.144 Context-aware usage persistence and Job-scoped cost projection (2026-12-19)

A first implementation slice now connects successful Router calls to durable usage rows without treating process-wide budget counters as per-Job costs.

Code changes on `integration/runtime-artifact-v1-stack`:

- `88f07d2856825b3202dcfbb6f8ab1dab0dd93b22` — add `router.UsageRecord` and `OnUsageRecord(context.Context, UsageRecord)`; retain the legacy positional `OnUsage` callback for compatibility.
- `84a1529b6201606079ce18b2dd48bfa7e901ede2` — expose usage observer failures as a trace attribute and through optional `OnUsageError`.
- `aba31d318445d34596042883713889b0693125b6` — centralize usage normalization so live Router calls and deferred classifier accounting use the same provider-availability rule.
- `5f8face0c4dad2b0f195302071c5620e2bd7d481` / `1498ce59fe2cc3f44ca766bb68585b9403788a01` — wire CLI usage persistence to the original call context's Job ID and persisted Job Agent identity; calls without a Job ID are deliberately not assigned to a guessed Job.
- `ea70b8a9972d088401341f8f347cf1c0ab66161c` — make SQLite `RecordUsage` return insertion errors and derive `ts` and `day` from one timestamp.
- `29974a481350075ac408bd2ddc2f741c05d1b06c` — add `JobUsageCost`, a sum over persisted usage rows for exactly one Job.
- `db68b0624439f805e9e6e83047edb0aaf43a5eda` / `9835d32d7acb3f5a5956f08e764fe01397c64ff7` — have Parent and Child terminal lifecycle paths write their own persisted per-Job usage sum to `jobs.spent`, rather than copying the shared Router budget aggregate.
- `3dd474293b14fcb38cf151e7f60a0a25fb37c1ea` / `1b4548b4054e77f84eafe971e5c44c5dc98e62b3` — defer successful intent-classifier fallback usage until the durable Job and Agent identity exist, then persist its normalized usage against that Job.
- Regression tests cover context propagation, normalized values, estimated-usage metadata, non-fatal observer failures, SQLite insert errors, consistent timestamps, and per-Job sum isolation.

Important semantics and remaining limits:

1. Router observer persistence errors do not convert a successful provider response into a failed model call. The CLI reports them to stderr; Router also records a trace attribute. This avoids triggering an upper-layer retry that could make a second billable provider request.
2. Calls with no Job ID are not written into a fabricated Job. The intent classifier's successful pre-Job exchange is instead accounted from its retained `ClassificationTrace` after `JobAgent(jobID)` can be resolved.
3. Parent and Child `jobs.spent` now derive from their own persisted usage rows in the SQLite implementation. This is a persisted-usage projection, not a durable budget reservation or a guarantee against process crash between provider success and usage insertion.
4. If usage insertion fails, the diagnostic is visible but the corresponding row is absent; therefore the persisted total may undercount. Durable pre-call attempt records and unknown-outcome reconciliation remain future work.
5. The shared in-memory Router budget remains a process-wide admission guard. This change does not implement Parent objective budget enforcement, cross-Child reservation accounting, or restart recovery for budget reservations.
6. The intent classifier fallback path and Router's nested bandit classifier are distinct. The former is now deferred and accounted from ClassificationTrace; the latter inherits the original Job context through Router.Do when invoked during a Job. Additional lifecycle acceptance tests are still required for ordinary RunTask, caller-assigned Job IDs, reserved Worker Jobs, direct responses, and non-Job calls.

Verification status: the cumulative PR #126 head is `c0d11d7c0d3d3e9849ff548eefc5bdf7347e21c6`. Exact-head CI runs had not yet appeared when this entry was written. The implementation and tests are therefore **pending CI**, not accepted. Do not infer correctness from the earlier green head `6914716...`.


### §6.144 verification update — formatting correction (2026-12-19)

The first CI attempt for cumulative head `c0d11d7c0d3d3e9849ff548eefc5bdf7347e21c6` stopped at the changed-Go-files gofmt gate. The job log identified one extra blank line before `TestDoEmitsContextAwareNormalizedUsage` in `plugins/llm/router/router_test.go`; the failure occurred before Vet, race tests, and command builds, and is not evidence of a compile or behavioral failure. The test file was corrected in `4dd3f3ffa247c093e99d85e178e8f2d306ec93a5` (`style(router): format context usage tests`). The corrected head's exact-head CI and Host Runtime results are pending; §6.144 remains unaccepted until they complete successfully.


### §6.144 PR-diff formatting correction (2026-12-19)

The push-event formatting check for `4dd3f3ffa247c093e99d85e178e8f2d306ec93a5` passed, but the PR-diff formatting check compared the full branch delta and found two additional gofmt differences: the initial Router struct field alignment and an extra blank line in `plugins/store/sqlite/usage_test.go`. Both were corrected in `92ebc1c0b60309672b3e0a4adf0a54b0855303fb` and `2736ad4d326d2a7c249c967ec33cd36208e38db5`. The new cumulative head is `2736ad4d326d2a7c249c967ec33cd36208e38db5`; its exact-head push/PR CI and Host Runtime results are pending. Do not treat the previous push-only gofmt pass as acceptance.


### §6.144 verification progress (2026-12-19)

For corrected exact head `2736ad4d326d2a7c249c967ec33cd36208e38db5`:

- Push CI run `50487212166`: changed-Go formatting, Vet, all six cross-builds, and Chromium browser E2E have passed. Race-enabled Go tests are still running; command builds have not started yet.
- PR CI run `50487216619`: changed-Go formatting, Vet, all six cross-builds, and the three-way merge-tree audit have passed. Race-enabled Go tests and Chromium browser E2E are still running.
- Executor Host Runtime acceptance run `50487216681` is pending and had not yet exposed jobs.
- The documentation PR's own CI run `50487237364` is also in progress.

These are partial checks, not a complete acceptance result. The usage-accounting slice remains pending until exact-head race tests, command builds, Chromium E2E, and both Host Runtime targets complete successfully.

### §6.144 exact-head acceptance and integration-lineage refresh — 2026-12-19

The exact-head verification for PR #126 cumulative candidate `2736ad4d326d2a7c249c967ec33cd36208e38db5` is now complete:

- Push CI run `50487212166`: SUCCESS. Changed-Go formatting, Vet, race-enabled Go tests, command builds, Chromium browser E2E, and all six Linux/macOS/Windows × amd64/arm64 cross-builds passed.
- PR CI run `50487216619`: SUCCESS. The same Go/browser/cross-build checks passed, together with the read-only PR54/PR106 three-way merge-tree audit.
- Executor Host Runtime run `50487216681`: SUCCESS on both real Linux Bubblewrap and macOS Seatbelt runtime jobs.
- This accepts the tested usage-accounting code slice at this exact SHA. It does not establish durable budget reservations, crash-safe provider-call accounting, or restart reconciliation; the limitations in §6.144 remain.

The current branch comparison also clarifies the relationship between the two code candidates:

- PR #126 integration branch head is `2736ad4d326d2a7c249c967ec33cd36208e38db5`.
- PR #128's workspace branch shares merge base `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e` with #126, but is not synchronized with the newer #126 head: comparison reports #128 as 293 commits ahead and 25 commits behind. The 25 commits unique to #126 since that merge base touch seven paths: `cmd/loom/main.go`, Router implementation/tests, orchestration lifecycle files, SQLite store, and usage tests.
- The #128-vs-#126 file comparison identifies the workspace/artifact implementation surface across 36 paths. This is a scope/provenance inventory only; it is not a clean merge-tree result and does not prove that wholesale branch integration is safe.
- Integration policy remains: retain #126 as the cumulative code line and port/reconcile #128's workspace slices against the current #126 head, with fresh exact-head Standard CI and real Host Runtime validation. Do not treat #128's earlier green checks on its older base as validation of a combined tree.

Documentation PR #112 CI run `50487393629` also completed SUCCESS (Go checks including race tests and command builds, Chromium browser E2E, and six cross-builds). No PR was merged and `main` was not modified.

### §6.145 Child workspace and artifact boundary source review — 2026-12-19

A focused source review was performed against PR #128's current feature branch, without changing its code:

- Snapshot inspection is based on a clean committed Git tree, records an immutable commit/manifest identity, enforces bounded file/count/byte/tree-list limits, and rejects unsupported symlinks, submodules, LFS pointers, non-portable path aliases, and unsupported object modes before materialization.
- Materialization re-reads and compares the source commit tree against the persisted manifest, writes into a private staging directory, verifies the resulting tree, and publishes by rename before persisting the ready transition. Pending recovery verifies a previously published final directory or discards/rebuilds staging from the recorded source commit.
- Child artifact read/accept paths require a trusted Parent Job identity and verify direct-child ownership. Text inspection is bounded; acceptance is bounded, writes a fully synced temporary file, publishes with no-overwrite link semantics, and syncs the containing directory.
- Code/Files pack operations use root-relative `os.Root` operations after opening a verified workspace root; this is stronger than the retained legacy check-then-use resolver.

No new source-level blocker was identified in these reviewed paths. This is a static review, not a combined-tree acceptance result. The existing trust-boundary limitations remain: same-user hostile filesystem mutation and mount/bind-mount topology are outside the claimed sandbox boundary; workspace relocation is unsupported; physical purge does not erase Child workspace directories; and a ready Child workspace is intentionally mutable, so its original snapshot manifest is provenance, not a content-integrity assertion over subsequent work.

Integration disposition is unchanged: do not wholesale merge PR #128. Port the workspace, tool-scoping, artifact, and lifecycle slices onto the current PR #126 head, then require fresh tests and real Linux/macOS Host Runtime checks on the combined exact SHA. The current branch comparison remains 293 commits ahead / 25 behind with common ancestor `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e`.

### §6.146 DAG Planner usage attribution correction — 2026-12-19

A follow-up lifecycle audit found a concrete gap in the usage-persistence slice: `runDAG` created a durable Job and propagated its Job ID into Planner/executor contexts, but did not persist the Job's Agent identity before the first Planner model call. The CLI Router usage observer correctly refuses to invent an Agent identity; consequently DAG Planner usage could fail attribution and be omitted from the per-Job usage projection.

PR #126 integration branch fix:
- Commit: `89a5d437b4721886df206997604578d601edf8bd`
- File: `plugins/orchestrate/loop/app.go`
- `runDAG` now persists the stable Agent identity `planner` immediately after `JobStart`, before trace setup and the first Planner call. If the store supports `SetJobAgent` and persistence fails, the Job is terminated with an explicit error rather than proceeding with silently un-attributable usage.
- This mirrors the existing direct/parent Agent identity setup and keeps the Router independent of SQLite.

Verification status at documentation time:
- The branch comparison confirms PR #126's integration head is the fix commit above; PR #128 is now 293 commits ahead / 26 behind the integration line, with the same merge base `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e`.
- No workflow run was yet returned for this new exact SHA. The fix is therefore implemented but not accepted; fresh exact-head Standard CI and Host Runtime checks remain required.
- A focused regression test for DAG Planner identity/usage attribution remains to be added or confirmed in the package test suite before acceptance.

### §6.147 DAG usage attribution regression test and Child recovery audit — 2026-12-19

The focused regression assertion has now been added to the existing end-to-end DAG acceptance test on PR #126:
- Commit: `106e2e56abf2b77c22b4860a3ed41d0f6e0b3134`
- File: `plugins/orchestrate/loop/app_acceptance_test.go`
- The fake Planner callback reads the Job ID from its call context and queries SQLite during the very first Planner call. It asserts that the Job already has Agent identity `planner`; after execution, the test also verifies that the persisted Job identity remains `planner`.
- This tests ordering, not merely the final row: the identity must exist before Planner model work can trigger usage observation.

Additional static lifecycle review on the current PR #126 integration head:
- `resumeSingleAgent` reconstructs the parent Agent from the persisted Job Agent identity. It refuses to select an arbitrary Agent when identity is absent; for a delegated child it checks the durable child marker and builds a normal child Agent without parent-only delegation tools.
- Child execution persists the child Agent identity before model calls. Child completion calculates cost from rows scoped to the child Job ID when the usage projection is available, then writes the terminal Job result.
- Parent delegation recovery only retries a call when a durable delegation plan exists. If no plan exists, it records `not_executed` rather than launching children during recovery. A repeated execution uses the stable persisted plan and child Job IDs.
- SQLite terminal delegation reports are immutable; an exact repeat of the same terminal status/report is idempotent. Conflicting terminal replacements are rejected.
- `ValidateTerminalChild` cross-checks a report against a surviving child Job row; when that row is absent, the durable terminal delegation report remains authoritative. `RecoverChild` still requires the child Job row for a non-terminal/in-progress recovery; missing rows fail closed rather than recreating an ambiguous child.

No new source-level blocker was identified in these reviewed paths. This is static source review plus a newly authored regression test; the test has not yet been executed on the updated code SHA. The combined PR #126 + PR #128 tree is still not accepted, and the existing 293-ahead / 26-behind divergence remains.


### §6.148 Workspace tool path-confinement slice ported to the integration line — 2026-12-19

A narrow, independently useful portion of PR #128's workspace implementation has been semantically ported onto the current PR #126 integration head. This is deliberately not a wholesale merge of the 293-commit feature branch.

Code changes on `integration/runtime-artifact-v1-stack`:
- `1881d66db88da53ca765b9a33849443c0cd612ee` — extend `plugins/pack/internal/pathguard` with lexical relative-path validation and a verified `os.Root` opener. The legacy `Resolve` helper is explicitly documented as check-then-use compatibility code, not a race-resistant I/O boundary.
- `54fc78c0f7d40ca3bddf4d020917f5b94ed24143` — add tests for lexical traversal rejection, root identity verification, and symlinked workspace-root rejection.
- `1f363c4cd38de60d947a3843749284bcd306d687` — port Code pack file reads/writes to root-relative `os.Root` operations, bound reads to 100 KiB + 1 byte, and expose a fresh `Tools()` factory so callers can bind tool instances to a Job's root/executor.
- `a1c6bf8db8b82d34201a123b68800c06daff5337` — add Code pack isolation, root symlink, and symlink-escape regression tests.
- `3d9cae3d41fe5c4e4d72885a7e0f51903753b1b6` — port Files pack directory listing/stat operations to verified root-relative operations and add the same per-root `Tools()` factory. Also make malformed `list_dir` JSON fail explicitly instead of silently treating it as an empty path.
- `3441599b89c036808e45157738c6223fff6d6f10` — add Files pack root-isolation and symlink-escape tests, plus malformed-argument regression coverage.

Security scope: this closes the check-then-use gap for the Code/Files pack filesystem operations by anchoring the actual operations to an opened `os.Root`. It does not make Local shell execution an OS sandbox, prevent mount/bind-mount traversal, or protect against a same-user hostile process changing deployment topology. Those limits remain explicit. The new `Tools()` factories are additive; the existing pack Setup path now registers its own factory-produced instances. This slice does not yet wire the factories into Child Job allocation—that requires the separate allocator/lifecycle port.

Exact-head verification for `3441599b89c036808e45157738c6223fff6d6f10` completed successfully:
- Push CI run `50499946285`: SUCCESS.
- PR CI run `50499951226`: SUCCESS, including the PR54/PR106 three-way merge-tree audit.
- Executor Host Runtime run `50499951263`: SUCCESS on both real Linux Bubblewrap and macOS Seatbelt jobs.
- Formatting, Vet, race-enabled Go tests, command builds, Chromium browser E2E, and all six cross-builds passed.

At this head, PR #128 remains Draft/Open/unmerged. Its branch is 293 commits ahead and 33 commits behind the #126 integration line, with common ancestor `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e`. This port changes six paths only; the workspace snapshot/allocator, Child lifecycle wiring, and Artifact handoff remain separate future slices. No PR was merged and `main` was not modified.


### §6.149 Job-scoped tool rebinding must preserve the Agent's global security contract — 2026-12-19

The first workspace path-confinement slice is green on exact code head `3441599b89c036808e45157738c6223fff6d6f10` (Push CI `50499946285`, PR CI `50499951226`, Host Runtime `50499951263`; Go checks, Chromium E2E, all six cross-builds, Linux Bubblewrap, and macOS Seatbelt succeeded). The PR54/PR106 three-way merge audit also succeeded on the PR run.

A follow-up review found the next required integration seam: Code/Files packs now expose per-Job `Tools()` factories, but the current `buildAgentWithExtraTools` rejected any replacement whose name was already globally registered. That made it impossible to bind a Child Agent's explicitly allowlisted `read_file` / `write_file` / `run_command` tools to its own workspace without publishing them globally or weakening the allowlist.

The integration line now contains:
- `e9a0903a2b1bf0de0b5336de1d6ded13f9454bee` — permit invocation-scoped replacement only when the tool is already explicitly allowlisted by the Agent and the replacement preserves the complete security/replay contract: name, schema, irreversible, idempotent, default action, declared status, and read-only status. A global tool not allowlisted by that Agent remains rejected. A new tool name can still be added invocation-scoped under the existing rules.
- `1396737bccbe5ed417024a683a73aabd599f5373` — add acceptance coverage for successful per-Job rebinding, rejection when ReadOnly changes, and rejection of a globally registered tool not in the Agent's allowlist.
- `c73320d918ac9c42ff99be9764a4afe91970769e` — correct the non-allowlisted regression fixture to register a real global tool before asserting rejection.

This change is an integration prerequisite, not yet the workspace allocator wiring. Child execution still uses the existing global pack tools until a trusted allocator callback can provide the Child Job's persisted execution root and executor. No claim is made that Child Jobs are isolated at runtime yet. Exact-head verification for `c73320d918ac9c42ff99be9764a4afe91970769e` completed successfully: Push CI `50500396051`, PR CI `50500400951`, and Host Runtime `50500400691` all passed; the latter verified real Linux Bubblewrap and macOS Seatbelt.


### §6.150 Invocation-scoped tool contract review and AgentDef immutability — 2026-12-19

A follow-up review of the new Job-scoped tool rebinding seam found two correctness issues worth fixing before wiring in the Child allocator:

- The replacement contract compared execution/replay metadata and schema but not the model-facing `Description`. A Job-scoped replacement could therefore preserve execution authority while silently changing the instruction text the model sees. `sameToolSecurityContract` now also requires exact Description equality.
- `buildAgentWithExtraTools` copied `api.AgentDef` by value but retained the shared `Tools` slice backing array. Appending an invocation-only tool could therefore mutate the plugin registry's backing storage. The method now clones the allowlist slice before any append.

Regression coverage in `plugins/orchestrate/loop/app_acceptance_test.go` now rejects a Description-only change and proves an invocation-only addition does not mutate a registry slice with spare capacity.

Code commits on `integration/runtime-artifact-v1-stack`:
- `d5f57ffcefc8163e5ad0f0785cc8d69d7af4a426` — include Description in the scoped replacement contract and clone AgentDef.Tools.
- `40d1773e6b4e2abbd368ff155d5ebc35daca63ac` — add regression tests for both cases.

Exact-head verification for `40d1773e6b4e2abbd368ff155d5ebc35daca63ac` at the time of this update:
- Push CI `50500923924`: formatting, Vet, and all six cross-builds passed; race-enabled Go tests and Chromium E2E were still running.
- PR CI `50500928536`: formatting, Vet, all six cross-builds, and PR54/PR106 merge-tree audit passed; race-enabled Go tests and Chromium E2E were still running.
- Host Runtime `50500928605`: SUCCESS on both real Linux Bubblewrap and macOS Seatbelt jobs.

This is still a narrow tool-construction correctness fix. It does not yet allocate a Child workspace or establish runtime isolation. The next integration slice remains the durable SQLite snapshot assignment + allocator + Child execution/resume wiring. PR #126/#128/#112 remain Draft/Open/unmerged; `main` is unchanged.


## 6.151 Current integration checkpoint and roadmap reconciliation — 2026-12-23

### PR #126 exact-head verification

Current cumulative integration candidate:
- PR: https://github.com/thkx/loom/pull/126
- Branch: `integration/runtime-artifact-v1-stack`
- Exact head: `c6553b98ead509a1b13a6c74666d0147915786f8`
- Base: `test/executor-host-runtime-acceptance`
- PR state: Draft/Open; not merged.
- Exact-head PR-triggered Standard CI: run `51252323890`, SUCCESS.
- Exact-head PR-triggered Executor Host Runtime: run `51252323903`, SUCCESS (Linux Bubblewrap and macOS Seatbelt).
- Exact-head push-triggered Standard CI: run `51252319913`, SUCCESS.
- Exact-head push-triggered Executor Host Runtime: run `51252319932`, SUCCESS (Linux Bubblewrap and macOS Seatbelt).

No result from an earlier SHA is used as evidence for this checkpoint. No merge, retarget, source-PR mutation, or `main` change was performed.

### P5-J exit-candidate review

The current engineering-workspace integration has reached a P5-J exit candidate, pending explicit phase review rather than automatic advancement.

Reviewed areas with no newly identified blocking defect:
- Child Artifact publication and recovery: durable publish intent, no-overwrite publication, digest verification on recovery, and explicit Parent acceptance are covered by interruption/concurrency/symlink tests.
- Usage ledger and reconciliation: call-ID idempotency, unknown-pricing preservation, DAG Step attribution, retired-Step attribution, and recovery ordering are covered by focused tests.
- SQLite reconciliation no longer holds event Rows while performing nested DB queries; a single-connection regression test guards against pool deadlock.
- Exact-head Standard CI, browser E2E, cross-builds, Linux Bubblewrap, and macOS Seatbelt all pass on the same current SHA.

Non-blocking follow-up:
- A crash in the narrow temporary-file publication window may leave an orphaned `.loom-artifact-accept-*.tmp` file. This does not permit target overwrite or corrupt accepted content. Stale-temp cleanup is deferred to a separately scoped maintenance slice and does not reopen P5-J.

External Provider acceptance remains deliberately unexecuted. It requires explicit user approval and must not consume real Provider credentials during routine CI. Automated tests use deterministic mocks.

### Roadmap consistency issue — do not silently advance

The phase taxonomy in Sections 4–5 of this document is an older P0–P7 roadmap (P5 = user-centered assistant experience, P6 = end-to-end real-world validation, P7 = multi-user/scale-out). The currently agreed engineering execution plan in the active project context uses a different P0–P8 sequence (P5 = Autonomous Engineering Workspace, P6 = dynamic multi-Agent collaboration, P7 = long-term Memory governance, P8 = multi-user/productization).

These are materially different phase definitions, not a wording variation. This document must not be treated as authority for entering the next phase until the roadmap is reconciled with the active project plan. In particular:
- P5 is an exit candidate, not declared formally complete by this documentation update.
- P6 implementation has not started.
- Before P6 starts, review its goal, architecture, boundaries, acceptance criteria, and phase slices with the user.
- Do not silently reinterpret the old P6 product-validation scenario as the agreed dynamic multi-Agent phase.
- Keep PR #126 Draft/Open and unmerged unless the user explicitly authorizes a merge.


---

## 7. Canonical active execution roadmap (2026-12-23)

**This section supersedes the legacy P0–P7 phase taxonomy in Sections 4–5 above for current execution decisions.** The older taxonomy is retained as historical planning context only. Do not use its old P5/P6/P7 labels to infer current phase status.

The active engineering sequence is:

| Phase | Canonical objective | Current status |
|---|---|---|
| P0 | Repository foundation, integration convergence, engineering governance | Implemented baseline; final exit review remains part of the bounded phase review |
| P1 | Core Agent Runtime and model invocation reliability | Implemented baseline; final exit review remains part of the bounded phase review |
| P2 | Tools, task execution, durable Job lifecycle and recovery | Implemented baseline; final exit review remains part of the bounded phase review |
| P3 | Workspace isolation, execution security and host sandbox contracts | Implemented baseline; exact-host acceptance evidence is recorded on the current candidate |
| P4 | Reliable execution core, lifecycle, observability and recovery integration | Implemented baseline; final exit review remains part of the bounded phase review |
| P5 | Autonomous Engineering Workspace: integrated Runtime, Provider routing/usage, budgets, isolated execution, artifacts, durable Jobs and operator visibility | DONE — formally accepted by the user on 2026-12-23 against `docs/P5_EXIT_REVIEW_2026-12-23.md` and code SHA `c6553b98ead509a1b13a6c74666d0147915786f8` |
| P6 | Dynamic multi-Agent collaboration: capability-driven assignment, bounded DAG execution, adaptive follow-up and parent-owned verification | DONE — bounded Mock-first acceptance completed 2026-12-23; P6-A/B/C/E DONE; P6-D correctly deferred (no demonstrated need for recursive delegation) |
| P7 | Long-term Memory governance: source provenance, RAW-RAG, derived-memory lifecycle, compression, correction, erasure and evaluation | ACTIVE — P7-B deterministic derived-memory lifecycle core in progress |
| P8 | Multi-user and productization: workspace/tenant isolation, permissions, resource coordination, operations and integrations | Not started |

### 7.1 Current integration baseline

- Main code candidate: PR #126, branch `integration/runtime-artifact-v1-stack`.
- Current exact code head: `c756433e457ff0ce34f666b99a57a5e99df4efd2`.
- PR #126 remains Draft/Open/unmerged; its base is `test/executor-host-runtime-acceptance`.
- Exact-head Standard CI run `51286667997` and Executor Host Runtime run `51286668039` both completed SUCCESS on `c756433e`; the former includes formatting, Vet, full race-enabled Go tests, command builds, Chromium Browser E2E and six platform cross-builds; the latter includes Linux Bubblewrap and macOS Seatbelt.
- PR #112 is the documentation review branch only; it remains Draft/Open/unmerged. Its changes do not alter the code integration baseline.
- No default-branch change is authorized by this checkpoint.

### 7.2 Phase transition discipline

Every phase review must separate:
1. **Core objective:** what the phase is responsible for delivering.
2. **Blocking exit gates:** correctness, safety, data integrity, security, and required verification.
3. **Non-blocking maintenance:** known bounded issues that do not invalidate the phase contract.
4. **Deferred external acceptance:** Provider/device/product checks that require environment access, user approval, or additional budget.
5. **New proposals:** ideas that must not silently expand the active phase.

A phase is accepted when its bounded objective and blocking gates are met and the user accepts the review. It is not held open indefinitely for every possible improvement. Conversely, passing CI alone does not equal product acceptance.

### 7.3 P5 and P6 transition

- P5 was formally accepted by the user on 2026-12-23 against `docs/P5_EXIT_REVIEW_2026-12-23.md` and exact code SHA `c6553b98ead509a1b13a6c74666d0147915786f8`. Its bounded objective is complete; the report's explicit limitations remain tracked.
- P6 execution plan and scenario design live in `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md`; P6 is active following P5 acceptance and project-lead review of objectives, non-goals, architecture, scenarios, and bounded slices.
- The project lead owns routine product/technical decisions, research, implementation, testing, and phase management. User approval remains required for paid external Provider calls, irreversible/destructive operations, PR merges, and changes to the default branch.
- Current P6 design reuses the existing single-parent/single-level delegation, DAG, Job lifecycle, workspace and security contracts. It must not rebuild them.
- The need for child-to-grandchild delegation is an evidence-based decision gate, not a default requirement.
- Routine acceptance remains mock-based. Real external Provider calls require explicit user approval and a bounded budget.

### 7.4 Roadmap governance

The canonical roadmap is now the P0–P8 table in this section plus the phase-specific review artifacts. Any future plan edit must update this canonical section and affected phase documents together. Historical sections must not be silently relabelled or treated as current execution authority.

### 7.5 Documentation branch maintenance protocol

PR #112 (`docs/loom-master-plan`) is a continuously maintained project-governance and documentation branch, not a one-time roadmap snapshot. Keep its scope separate from the code integration branch PR #126.

Update PR #112 at meaningful project checkpoints, especially when any of the following changes:
- phase status, exit decision, entry criteria, or acceptance evidence;
- integration baseline, exact code SHA, PR state, or CI/host-runtime result;
- architecture decisions, explicit non-goals, security boundaries, or known limitations;
- implementation scope, dependency order, deferred work, or newly discovered risks;
- P6 scenarios, acceptance criteria, or the decision to begin/stop a phase.

For each update:
1. Update the canonical roadmap and every affected phase/review artifact in the same documentation change.
2. Record exact refs/SHAs and distinguish implemented, tested, reviewed, proposed, and unverified claims.
3. Record the observation date and evidence source for time-sensitive status; never carry forward a green result to a different code SHA.
4. Keep updates checkpoint-based rather than committing every conversational micro-step. Avoid unnecessary CI churn, but do not leave a material decision or status change undocumented.
5. Verify the latest PR #112 head and its checks after pushing. If a run is cancelled because a newer documentation commit superseded it, report that accurately and wait for checks on the latest head; do not present a cancelled run as a failure or a pass.
6. Keep PR #112 Draft/Open/unmerged unless the user explicitly authorizes a state change. It is documentation governance, not permission to merge PR #126 or change the default branch.

PR #126 remains the implementation/integration candidate. When its code or acceptance status changes materially, update the relevant PR #112 records without copying implementation code into the documentation branch.


### 7.6 P6-A evidence correction — 2026-12-23

A focused source review against PR #126 exact code SHA `c6553b98ead509a1b13a6c74666d0147915786f8` found that the existing suite already proves a genuine failure-driven adaptive second delegation round: `plugins/orchestrate/loop/app_replan_acceptance_test.go`, test `TestParentCanReplanAfterFailedChildReport`. The parent consumes the first failed Child report, submits a second delegation invocation to a different registered Agent, consumes the fallback report, completes the root Job, and persists separately attributable reports for both ToolCallIDs. The P6 proposal has been corrected; do not plan or implement basic multi-round delegation as new functionality.

Other verified existing contracts include capability discovery/allowlist metadata (`app_capabilities_test.go`), bounded parallel scheduling and partial-wave recovery (`delegation/runtime_test.go`), dependency graph validation and failure blocking (`delegation/graph_test.go` and runtime tests), and independent per-Child workspace allocation (`internal/jobworkspace/allocator_test.go`).

Remaining candidate evidence gaps are narrower: successful-review-driven follow-up (rather than fallback after a failed Child), explicit cross-round parent-event chronology/artifact provenance assertions, and a full end-to-end dependency-order scenario if current integration tests do not already establish it. These are test-mapping candidates only; no production-code deficiency has been demonstrated. P6 is active under the project-lead decision model. The remaining work is the mock-only, test-first cross-round artifact-review acceptance gap described in the P6 plan; no production defect has yet been demonstrated.

PR #112 documentation head before this checkpoint was `db8faa7ade8383086b7190c805b388c61c47d369`; its exact-head CI run `51257105672` completed SUCCESS across Go checks, Chromium browser E2E, and six platform cross-builds. The current PR #126 code head remains `c6553b98ead509a1b13a6c74666d0147915786f8`, with previously recorded exact-head PR and push CI/Host Runtime acceptance still successful. This documentation-only update does not alter PR #126 or `main`.


## P6-A evidence review checkpoint — cross-round persistence and artifact provenance (2026-12-23)

A source-level review of the current PR #126 test fixtures confirms that cross-process delegation recovery, public Parent Resume, and end-to-end child Artifact capture/read/accept are each covered, but each fixture currently exercises a single delegation invocation. Separately, `TestParentCanReplanAfterFailedChildReport` proves two durable invocations and distinct report attribution, but does not assert full cross-round parent EventLog chronology or artifact provenance. The remaining P6-C candidate is therefore one composed mock-based acceptance test joining successful-review-driven follow-up, second-round artifact attribution, and parent replay/resume while preserving first-round history. This is a test-evidence gap only; no production defect has been demonstrated. No code changed and P6 remains proposal-only. See `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md` §12.


## P6-A checkpoint — independent parallel scenario already covered (2026-12-23)

Further review of PR #126 `app_acceptance_test.go` confirms `TestRunTaskCompletesParentDelegationChildAndIntegrationLoop` already forces two independent child model calls to overlap (a serial scheduler fails), checks both reports at the parent, completes the root Job, and verifies parent/child TraceID correlation after SQLite reopen. The OpenAI-compatible integration fixture separately verifies both durable child reports and child tool-authority boundaries. Therefore, the previously proposed additional independent two-deliverable end-to-end test is unnecessary and is removed from the P6-A gap list. Remaining candidates are successful dependency-chain ordering through the full App path (if not already covered) and the composed successful-review-driven second round with cross-round event chronology and Artifact provenance. No production code changed; P6 remains proposal-only. See `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md` §13.

## P6-A checkpoint — successful dependency chain already covered (2026-12-23)

`TestRuntimeSchedulesDynamicPlanWithinConcurrencyBudget` in `plugins/orchestrate/delegation/runtime_test.go` exercises a successful four-step DAG (`a` and `b` in parallel, `c` after both, `d` after `c`). Its fake child executor rejects any dependent task unless all declared dependency reports are already completed. This proves successful dependency availability/order at the Runtime boundary; it is not a full Parent App tool-path test, but there is no demonstrated defect or sufficient reason to duplicate it at App level. Remove the proposed three-step chain test from the P6-A gap list. The remaining high-value candidate is one mock-based composed scenario for successful-review-driven second-round delegation, cross-round parent EventLog chronology, per-invocation Child Job / Artifact provenance, and replay/resume preserving both rounds. No production code changed; P6 remains proposal-only. See `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md` §14.
## P6-A checkpoint — review-driven second invocation is the remaining composed gap (2026-12-23)

Inspection of `plugins/orchestrate/loop/app_delegation.go` confirms the App can expose Parent tools for reading, verifying, and reviewing direct Child artifacts when host callbacks are configured. The review tool persists `accepted` / `rejected` / `needs_work` against the Child artifact and declared criterion; the Parent model, not the tool, decides whether to delegate again.

Existing tests separately cover: failed-report-driven second delegation (`TestParentCanReplanAfterFailedChildReport`); one-round App artifact capture/read/accept (`TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E`); durable review decisions at the CLI/store layer (`TestChildArtifactReviewPersistsTrustedParentDecision`, `TestChildArtifactVerificationReviewBindsCompletedAttempt`); single-invocation Parent Resume; and single-invocation cross-process report/EventLog recovery. No single App-level test currently composes successful round-one Child output, Parent artifact read + `needs_work` review, a distinct second delegation invocation, round-two artifact provenance, and Parent EventLog replay preserving both rounds.

Remaining test-only candidate: add one mock-based App acceptance test for that composition. Assert distinct ToolCallIDs, Child Job IDs, Artifact refs/digests, durable review attribution, chronological Parent events, and replay after closing/reopening SQLite. Do not add full multi-round crash Resume to this test unless evidence shows the existing single-invocation Resume/recovery contracts do not compose. No production defect is demonstrated and no production code changed. P6 remains proposal-only. See `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md` §15.

## P5 formal acceptance checkpoint — 2026-12-23

The user formally accepted P5 (Autonomous Engineering Workspace) against `docs/P5_EXIT_REVIEW_2026-12-23.md`, using PR #126 exact code SHA `c6553b98ead509a1b13a6c74666d0147915786f8`. P5 is DONE for its bounded objective. This acceptance does not claim live external Provider quality/latency/cost validation, does not erase the recorded non-blocking artifact temporary-file cleanup item, does not merge PR #126, and does not authorize P6 implementation. P6 remains proposal-only pending review of its objectives, non-goals, scenarios, architecture and slices, followed by separate explicit user authorization. PR #112 and PR #126 remain Draft/Open/unmerged.


## 7.7 P6 proposal review checkpoint — 2026-12-23

After the user's formal P5 acceptance, the P6 proposal was reviewed against the current PR #126 source and tests. The P5 acceptance prerequisite is now satisfied; the remaining P6 proposal review and separate implementation authorization are not.

The source review confirms that `list_agents` provides a read-only catalog of registered Agent descriptions and allowlisted tool metadata, while the parent model chooses assignments and the delegation runtime independently validates AgentDef registration. Child tool authority remains bounded by the selected AgentDef allowlist. Existing tests establish catalog fidelity and failure-driven multi-round delegation, but do not establish general natural-language selection quality or compose successful artifact review, a targeted second round, and cross-round artifact/event replay in one App-level acceptance scenario.

The remaining high-value candidate is the mock-only composition recorded in `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md` §15–16. Do not add a deterministic role router, recursive delegation, cross-invocation DAG edges, or production behavior without concrete scenario evidence and a failing test. P6 is active under project-lead ownership. The next slice is the composed cross-round artifact-review acceptance test; it is test-first and uses Mock Providers only. No code changed in this documentation checkpoint. PR #126 remains Draft/Open/unmerged.


### 7.8 P6 activation and first implementation checkpoint — 2026-12-23

P6 is ACTIVE under project-lead ownership. This checkpoint supersedes the proposal-only and separate-user-authorization wording in the earlier P6 proposal-review notes (§7.7 and historical P6 records). The project lead owns routine product/technical decisions, research, implementation, testing, code review, and phase progression. Explicit user approval remains required for paid external Provider calls, irreversible/destructive operations, PR merges, and changes to the default branch.

The first P6 implementation slice is a Mock Provider-only, test-first App acceptance scenario in PR #126: successful first-round Child Artifact production; Parent read and durable `needs_work` review; a distinct second delegation invocation; second-round Artifact production and Parent acceptance; then SQLite reopen and Parent EventLog replay proving both rounds' ToolCallIDs, Child Job IDs, Artifact refs/digests, review attribution, and chronological tool-result history remain durable.

P6-C acceptance code head `d1a2f403106fe35e5f79a1d3bb82328f01f4f2cc` passed exact-head Standard CI run `51265501754` and Executor Host Runtime run `51265501713`: full Go race tests, Vet, formatting, command builds, Browser E2E, six cross-builds, Bubblewrap and Seatbelt all passed. Capability-assignment test head `2ef57bb831eb014524903980811e0139473b3f9c` passed exact-head Standard CI run `51267502546`; its Host Runtime Bubblewrap check passed and Seatbelt was cancelled (inconclusive). Parent orchestration-policy code head `92c916511dca93d21069344c027c78716acbe438` passed exact-head Standard CI run `51268363822`; Linux Bubblewrap passed and macOS Seatbelt was cancelled (inconclusive). Current bounded-test code head `2c5de63d500e94e1d0255b12643d2392da2a03df` is in exact-head Standard CI run `51269118931` and Executor Host Runtime run `51269118929`; no result is claimed yet.

No production behavior, recursive delegation, fixed role router, or cross-invocation DAG edges are introduced by this slice. Real Provider calls remain separately gated. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.


### 7.9 P6-B capability assignment checkpoint — 2026-12-23

P6-A baseline contract/scenario inventory is complete. The first P6-C successful review-driven cross-round Artifact/provenance/replay acceptance scenario passed exact-head CI at code SHA `d1a2f403106fe35e5f79a1d3bb82328f01f4f2cc`. Broader P6-C lifecycle recovery remains in progress.

P6-B is now active. PR #126 adds Mock-only acceptance contracts that exercise the Parent's actual `list_agents` call before delegation, capability-description/tool-metadata inspection, selection of the registered Agent whose declared capability matches the task, visibility of an unavailable declared tool, and exact Child tool allowlist enforcement. A separate Runtime test verifies an unregistered Agent is rejected before plan persistence or Child launch. Existing Agent construction tests continue to cover under-allowlisted tools and security-contract mutation.

Current code head `2ef57bb831eb014524903980811e0139473b3f9c`; exact-head Standard CI run `51267502546` and Executor Host Runtime run `51267502744` were pending at the last observation. The superseded `f8ea562f6f7ea4bf81271adc9b1a0eb2f16eece3` Go-check run stopped at gofmt only and the alignment differences were corrected. No current-head validation result is claimed until both workflows finish. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.


### 7.10 Parent orchestration policy checkpoint — 2026-12-23

P6-B now includes an explicit Parent-only planning/decomposition policy appended to the top-level Agent system prompt. It defines goal understanding, direct-vs-delegate judgment, capability discovery, bounded task decomposition, true dependency edges, acceptance criteria, artifact/report review, targeted follow-up, Parent-owned final verification, and independent routine technical decisions. Child prompts do not receive this Parent policy.

Regression tests cover policy delivery to the actual Parent request, non-inheritance by Child Agents, capability-driven selection, unavailable tool visibility, exact Child allowlists, and rejection of unknown Agents before persistence/launch. This proves deterministic prompt/protocol boundaries, not general live-model reasoning quality.

Parent orchestration-policy code head `92c916511dca93d21069344c027c78716acbe438` passed Standard CI and Linux Bubblewrap; its macOS Seatbelt job was cancelled and remains inconclusive. Current bounded-test code head `2c5de63d500e94e1d0255b12643d2392da2a03df` is in exact-head Standard CI run `51269118931` and Executor Host Runtime run `51269118929`. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.



### 7.11 P6-C cross-round Parent Resume checkpoint — 2026-12-23

This checkpoint supersedes the earlier proposal-only and pending-authorization language in historical P6 sections, including §7.7. P6 is ACTIVE under project-lead ownership; routine technical decisions, implementation, test strategy, and phase progression are owned by the project lead. Explicit user approval remains reserved for paid external Provider calls, irreversible/destructive operations, PR merges, and changes to the default branch.

P6-B capability-driven assignment and Parent planning/decomposition policy are implemented. The deterministic Mock contracts cover Parent capability discovery, matching Agent selection, unavailable tool visibility, exact Child tool allowlists, unknown-Agent rejection before persistence/launch, Parent-only orchestration instructions, and non-inheritance of those instructions by Child Agents. These contracts do not claim general live-model reasoning quality.

P6-C already has a passing uninterrupted two-round Artifact review scenario. The next composed recovery scenario is now implemented in PR #126: after round-one Artifact A receives a durable `needs_work` review, the Parent execution is interrupted before round two; SQLite is closed/reopened and the App is reconstructed; public `App.Resume` must replay the durable review receipt and start a distinct second delegation; the second Child produces Artifact B and the Parent accepts it. The test then checks durable reports, review attribution, distinct ToolCallIDs/Child Job IDs/Artifact refs/digests, and chronological EventLog replay.

- Parent-policy baseline SHA `d9702169ad1108395b03532601419885be6de3b7`: Standard CI run `51270896075` SUCCESS; Executor Host Runtime run `51270896064` SUCCESS, including Linux Bubblewrap and macOS Seatbelt.
- Current cross-round interruption/Resume test SHA `4876f1fd5044eedd14ac9eeccdf3ce994be2c955`: exact-head Standard CI run `51274440576` and Host Runtime run `51274440596` are queued/running. The Standard CI formatting step passed and Vet was in progress at the last observation; no full validation claim is made yet.
- The prior intermediate test SHA `4cc4c8e740984b6ece6db2faccdc073cfc5e6a6a` failed only the changed-Go-file gofmt gate due one switch-case indentation. The correction is in `4876f1f`.
- Current phase status: P6-B implemented and CI-validated; P6-C active pending cross-round interruption/Resume exact-head validation. P6 is not complete.
- PR #126 and PR #112 remain Draft/Open/unmerged. No PR merge or default-branch modification is authorized or performed.


### 7.12 P6-C cross-round Parent Resume exact-head validation update — 2026-12-23

The cross-round interruption/Resume acceptance scenario is implemented in PR #126 at code SHA `4876f1fd5044eedd14ac9eeccdf3ce994be2c955`. The test simulates a durable first-round `needs_work` review, interrupts the Parent before round two, closes/reopens SQLite, reconstructs the App, resumes through public `App.Resume`, completes a distinct second delegation, and verifies durable reports, review attribution, distinct Child Job IDs/Artifact refs/digests, and chronological EventLog replay. It uses only a deterministic Mock Provider.

- Exact-head Standard CI run `51274450089`: SUCCESS. Formatting, Vet, full race tests, command builds, Chromium Browser E2E, merge-tree audit, and all six cross-builds passed.
- Exact-head Executor Host Runtime run `51274450152`, attempt 1: Linux Bubblewrap SUCCESS; macOS Seatbelt was CANCELLED without a test result. This is inconclusive, not a Seatbelt test failure.
- The cancelled macOS Seatbelt job was individually re-run as attempt 2; at this update it remains QUEUED. No Seatbelt pass is claimed for SHA `4876f1f` until that job completes successfully.
- P6-B capability-driven assignment and Parent planning/decomposition policy are DONE. P6-C remains IN_PROGRESS until the exact-head host-runtime gate and the remaining P6 scenario review are closed. P6 is not complete.
- PR #126 and PR #112 remain Draft/Open/unmerged. No PR merge or default-branch modification is authorized or performed.


## P6-C validation checkpoint — 2026-12-23

PR #126 exact code head `c756433e457ff0ce34f666b99a57a5e99df4efd2` passed both exact-head validation workflows:

- Standard CI run `51286667997`: SUCCESS — formatting, Vet, full race-enabled Go tests, command builds, Chromium browser E2E, and six platform cross-builds.
- Executor Host Runtime run `51286668039`: SUCCESS — Linux Bubblewrap and macOS Seatbelt.

The latest mock-only P6-C regression, `TestParentReportsFollowUpChildFailureWithoutClaimingSuccess`, verifies that when an initial delegation succeeds but a follow-up verification Child fails, the Parent receives the failure report and does not claim the requested result is complete or verified. Both delegation invocations remain durably attributable. This supplements the successful review-driven multi-round Artifact scenario and the cross-round interruption/Parent Resume scenario.

Canonical phase status: P6-A DONE; P6-B DONE; P6-C IN PROGRESS; P6-D remains deferred/not presumed; P6-E pending. P6 is not complete. No live external Provider quality, latency, or cost validation is claimed. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged. No paid Provider calls, PR merges, or default-branch changes were made.


## P6-C exit / P6-E activation — 2026-12-23

P6-C (multi-round adaptive collaboration) is DONE for its bounded objective. Evidence on PR #126 exact code head `c756433e457ff0ce34f666b99a57a5e99df4efd2` includes:

- Successful review-driven second-round Artifact workflow with distinct invocation/Child identities, durable review provenance, and ordered Parent EventLog replay (`TestParentReviewsArtifactAndDelegatesTargetedSecondRound`).
- Cross-round interruption, SQLite reopen, App reconstruction, public Parent Resume, second-round completion, and preservation of both rounds.
- Successful first delegation followed by failed follow-up verification; Parent truthfully reports incomplete/unverified outcome and retains both durable reports (`TestParentReportsFollowUpChildFailureWithoutClaimingSuccess`).
- Parent cancellation prevents subsequent scheduler waves; in-flight Child outcomes settle durably; untouched tasks remain planned; cancellation during recovery cannot start a Child. Dedicated Runtime tests cover these boundaries.

Exact-head code validation: Standard CI `51286667997` SUCCESS and Executor Host Runtime `51286668039` SUCCESS, including full Go race tests, Chromium Browser E2E, six cross-builds, Linux Bubblewrap, and macOS Seatbelt.

P6-E is ACTIVE for the final end-to-end acceptance matrix and exact-head evidence review. P6-D remains deferred because current scenarios do not demonstrate a need for recursive delegation. No live external Provider quality/latency/cost claim is made; acceptance remains Mock-first. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.

PR #112 documentation head `8294ef9d4b047a8857330584fe57f446e396f816` passed exact-head CI run `51290178287` (Go checks, Chromium Browser E2E, and six platform cross-builds).


## P6-E acceptance matrix checkpoint — 2026-12-23

The P6 end-to-end acceptance matrix is now recorded in `docs/P6_MULTI_AGENT_COLLABORATION_PLAN.md`. It maps capability assignment, independent parallel work, dependency ordering, Parent-owned Artifact review/publication, adaptive multi-round provenance, interruption/recovery, honest partial-failure reporting, execution-view integrity, and privacy to existing deterministic tests.

The real Chromium browser suite is not merely onboarding smoke coverage: `tests/browser/first-run.spec.js` also tests dynamic Parent→Child delegation with a dependent task and Child Artifact capture → Parent read/accept → HTTP download, including exact downloaded bytes and filename. Browser-driven multi-round crash recovery is not claimed; that is covered by App/SQLite recovery acceptance tests.

The matrix is based on PR #126 exact code SHA `c756433e457ff0ce34f666b99a57a5e99df4efd2`, whose Standard CI run `51286667997` and Executor Host Runtime run `51286668039` both passed. P6-E remains ACTIVE pending final source-level review and phase exit decision. Current evidence demonstrates no justified additional production change; avoid duplicating tests. No live external Provider quality or reasoning-quality claim is made.


## P6 exit checkpoint — 2026-12-23

P6 (Dynamic Multi-Agent Collaboration) is DONE for its bounded objective. Final source-level review confirmed that the P6-E acceptance matrix maps to real tests present on PR #126 exact code head `c756433e457ff0ce34f666b99a57a5e99df4efd2`:

- Capability-driven assignment and authority: `TestParentSelectsRegisteredAgentFromCapabilityCatalog` checks the Parent's actual capability-catalog call, matching registered capability metadata, unavailable-tool visibility, and the Child's exact tool allowlist; `TestRuntimeRejectsUnknownAgentBeforePersistenceOrLaunch` independently enforces registration.
- Parallel work and Parent integration: `TestRunTaskCompletesParentDelegationChildAndIntegrationLoop` forces two Child model calls to overlap, checks both reports at the Parent, and verifies shared TraceID correlation after SQLite reopen.
- DAG correctness: Runtime tests cover successful dependency ordering within the concurrency budget, dependency blocking after failure, and cancellation/recovery boundaries; graph tests cover cycle rejection.
- Parent-owned Artifact review/publication: App-level tests cover Child capture, Parent read/review/accept; Chromium browser E2E checks the published download's HTTP status, filename, content length, and exact bytes.
- Adaptive rounds and durability: `TestParentReviewsArtifactAndDelegatesTargetedSecondRound` covers `needs_work`, targeted follow-up, accepted second-round Artifact, SQLite reconstruction, durable review provenance, distinct Child Job IDs and Artifact digests, and ordered EventLog replay.
- Honest failure and privacy: follow-up failure is reported as incomplete/unverified with separately durable reports; execution-view tests cover missing-child semantics, event ordering, malformed review evidence, and exclusion of private reconciliation details.

Exact-head validation remains Standard CI `51286667997` SUCCESS and Executor Host Runtime `51286668039` SUCCESS on the same code SHA. PR #112 documentation commit `0b36391b70a3475b8d932a0c4cd31b445b03a29f` passed its own exact-head CI run `51293001434` SUCCESS. Both PRs remain Draft/Open/unmerged; `main` is unchanged.

Acceptance boundary: this closes deterministic, Mock-first engineering acceptance. It does not claim general live-model assignment/reasoning quality, real external Provider quality/latency/cost, or customer/device acceptance. P6-D remains deferred because no scenario justified recursive delegation. At the P6 exit decision, P7 was next and not yet started; P7-A was subsequently opened on 2026-12-23. No paid Provider calls, merges, or default-branch changes were made.


## P7 kickoff — 2026-12-23

P7 (Long-term Memory governance) is now ACTIVE. P7-A begins with a source-level contract and baseline review; it does not authorize a new storage engine or speculative memory abstraction.

Initial implementation facts from PR #126 code head `c756433e457ff0ce34f666b99a57a5e99df4efd2`:
- SessionEvent retrieval is workspace-scoped SQLite FTS5/trigram with BM25 ordering; Artifact evidence is separately opt-in and workspace-scoped.
- Mixed-source ranking uses reciprocal-rank fusion (RRF), then recency only as a tie-breaker. There is no explicit importance, confidence, decay, task-state, or user-feedback signal in the ranking formula.
- Raw events remain authoritative; search projection is derived and redacted. The current heuristic redaction is not encryption or complete DLP.
- Retention currently has separate event pruning, Artifact reference/blob lifecycle, and workspace purge paths; user-created exports/backups remain outside automatic erasure.
- Deterministic task-derived smoke tests exist, but the held-out, user-approved labelled real-history evaluation described in `docs/MEMORY_RETRIEVAL_EVAL.md` has not been run.

### P7-A — Governance contract and evaluation baseline

Status: IN PROGRESS.

Deliverables:
1. Define evidence identity, provenance, workspace scope, trust level, and source immutability.
2. Define importance as explicit, explainable evidence metadata—not a model-generated permanent truth. Missing importance must have a neutral default.
3. Define temporal relevance separately from source truth: recency may affect retrieval usefulness but must never rewrite or invalidate historical evidence. Decay must be bounded, deterministic, configurable, and testable with a fixed clock.
4. Define confidence as provenance/verification quality, not model fluency or repetition count. Conflicting evidence must remain visible and must not be silently collapsed into one fact.
5. Define correction as an append-only superseding/retraction relationship with actor, reason, timestamp, and source reference. Never mutate raw history to “correct” it.
6. Define deletion/retention boundaries across raw sources, derived projections, Artifact refs/blobs, exports, backups, and workspace purge; explicitly identify which copies Loom can and cannot erase.
7. Define an offline evaluation protocol with multiple relevant labels, paraphrases, hard negatives, workspace-leakage hard failures, and fixed-clock ranking comparisons. Private raw history and source mappings remain local and are not committed.
8. Record the current ranking baseline (BM25 per source + RRF; event timestamp tie-break only) before proposing a production ranking change.

Exit criteria:
- Contract reviewed against existing tables, APIs, source IDs, deletion paths, and tests.
- A small synthetic fixture can prove deterministic ranking under a fixed clock, explainable score components, and unchanged source/provenance.
- A labelled-evaluation protocol and decision gates exist; no claim of real-history retrieval quality without an approved local dataset.
- Any production schema/API change is justified by a concrete gap and has rollback/rebuild behavior for derived data.

P7 sequencing:
- P7-A: governance contract + baseline (current).
- P7-B: smallest metadata/projection change justified by P7-A, if required.
- P7-C: correction/conflict and provenance lifecycle.
- P7-D: retention/erasure boundary and operational controls.
- P7-E: labelled retrieval evaluation and ranking calibration.
- Embeddings, vector databases, cross-workspace global memory, autonomous permanent summaries, and broad multi-user tenancy remain evidence-gated and are not default P7 deliverables.

No paid Provider calls are required or authorized for P7-A. No PR merge or default-branch change is implied.

## P7-A source-level governance baseline review — 2026-12-23

The exact PR #126 code baseline `c756433e457ff0ce34f666b99a57a5e99df4efd2` has been reviewed against the P7 governance invariants. The detailed source mapping, retention boundaries, current ranking algorithm, evaluation baseline, and remaining gaps are recorded in [P7_MEMORY_GOVERNANCE_BASELINE_REVIEW_2026-12-23.md](reviews/P7_MEMORY_GOVERNANCE_BASELINE_REVIEW_2026-12-23.md).

Key finding: current mixed retrieval is independent per-source BM25 followed by RRF (constant 60). Timestamps provide limited deterministic tie-breaking only; importance, evidence confidence, and temporal decay are not scoring components. Existing typed provenance, workspace filtering, redacted rebuildable projections, and default-off Artifact indexing should be reused.

P7-A source mapping is complete but the phase remains IN_PROGRESS pending a fixed-clock synthetic ranking/evaluation fixture and final metadata/API decision. No production schema/API change, vector infrastructure, paid Provider call, PR merge, or default-branch change is implied.

P7-A now has a test-only fixed-clock temporal-decay contract fixture in PR #126 (`plugins/store/sqlite/memory_ranking_contract_test.go`). It covers missing/future timestamps, exact half-life boundaries, invalid configuration, timestamp immutability and deterministic repeatability. Its 30-day test vector is not a production default; no retrieval behavior or schema has changed.


## P7-A exact-head validation checkpoint — 2026-12-23

PR #126 code head `546e1ea85c74eedaa14e2682d3e1b9bab3601468` now has exact-head validation evidence:
- Standard CI push run `51297731351`: SUCCESS.
- Standard CI pull-request run `51297740164`: SUCCESS.
- Executor Host Runtime pull-request run `51297740435`: SUCCESS, including Linux Bubblewrap and macOS Seatbelt.
- Executor Host Runtime push run `51297731358`: workflow conclusion FAILURE because the Seatbelt job was cancelled; its Linux Bubblewrap job passed. The matching PR-triggered Seatbelt job passed. Do not conflate the cancelled push run with the successful PR-triggered host acceptance.

PR #112 documentation head `de7541257994ea45c8ac7489507d1558160f9ef0` passed exact-head CI run `51297660718` (Go checks, Chromium browser E2E, and six platform cross-builds). This is the pre-checkpoint documentation SHA; the present documentation update will require its own exact-head CI.

The P7 fixed-clock temporal-decay fixture is test-only. Its 30-day half-life is a test vector, not a production default. No production retrieval behavior, schema, or API has changed. P7-A remains IN_PROGRESS pending a final evidence-based decision on whether derived ranking metadata/API changes are justified. PR #126 and PR #112 remain Draft/Open/unmerged; the default branch is unchanged.

## P7-A mixed-source RRF baseline assertion — 2026-12-23

PR #126 added an exact-score assertion to `plugins/store/sqlite/memory_mixed_search_test.go` at code SHA `82407b8702b91f5dcb8441fa47d872640e520657`. The test runs the real SQLite-backed mixed SessionEvent/Artifact search path and verifies that each source's rank-1 result receives the existing RRF baseline score `1/(60+1)`. This protects the current cross-source ranking contract without duplicating the implementation in a test-only helper.

Exact-head validation runs:
- Standard CI push `51301598373`: queued/in progress at documentation time.
- Standard CI pull request `51301609032`: queued/in progress at documentation time.
- Executor Host Runtime push `51301598342`: queued/in progress at documentation time.
- Executor Host Runtime pull request `51301609031`: queued/in progress at documentation time.

No result is claimed until those exact-head runs complete. The assertion does not define importance/confidence scales, choose a composite ranking formula, or approve a production decay half-life. No production ranking, schema, or API behavior changed. P7-A remains ACTIVE; P7-B remains conditional. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-A exact-head validation update — 2026-12-23

Code SHA `82407b8702b91f5dcb8441fa47d872640e520657`: Standard CI push `51301598373` SUCCESS; Standard CI pull request `51301609032` SUCCESS. Linux Bubblewrap passed in both host-runtime runs. The initial Seatbelt jobs were cancelled; individual retries are queued (job IDs `158487941133`, `158487952891`) and remain pending. Documentation SHA `251e0a337e7575fa62b0d10f8082686b9c748d93` passed Standard CI run `51301755803` SUCCESS. P7-A remains active; no production ranking/schema/API change, PR merge, or default-branch change was made.


## P7-A neutral legacy semantics and exact-head verification — 2026-12-23

PR #126 code SHA `82407b8702b91f5dcb8441fa47d872640e520657` now has two separate deterministic contracts: the test-only injected-clock decay reference and a real SQLite mixed-source RRF assertion pinning rank-1 SessionEvent and Artifact evidence to `1/(60+1)`. These tests protect the baseline; they do not combine decay, importance, or confidence into production scoring.

P7-A decision: no production schema/API change is justified. Missing/legacy importance or confidence metadata contributes no adjustment; no arbitrary numeric default is invented. Without approved derived ranking metadata, current per-source BM25 + RRF behavior must remain unchanged. Missing timestamps are neutral in the test-only decay helper; the 30-day value is only a test vector, not a production default. P7-B remains conditional. P7-A remains IN_PROGRESS because no composite scoring model or labelled-data improvement has been established.

Exact-head verification:
- Code SHA `82407b8702b91f5dcb8441fa47d872640e520657`: Standard CI push `51301598373` and PR `51301609032` SUCCESS; Linux Bubblewrap passed. Fresh macOS Seatbelt retries are queued as jobs `158553317287` (push) and `158553325026` (PR), so Host Runtime is not yet fully green.
- Documentation SHA `35a1bfb122118d113af043556b35fa87367a94b8`: Standard CI run `51304664785` SUCCESS across Go checks, Chromium browser E2E and six cross-builds.
- PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-A mixed-source deterministic tie ordering — 2026-12-23

PR #126 code SHA `248aadb7026aaa9e1f7498cfc7a66565403a1368` adds a focused assertion to the real SQLite mixed SessionEvent/Artifact search test: equal rank-1 RRF scores are ordered by evidence timestamp, so the later-captured Artifact precedes the deliberately old SessionEvent. Repeated searches assert stable ordering. This is a test-only change; production ranking, schema and API are unchanged.

Host Runtime for the preceding code SHA `82407b8702b91f5dcb8441fa47d872640e520657`: PR Seatbelt retry `158553325026` and Linux Bubblewrap passed; push Seatbelt retry `158553317287` was cancelled. The new code SHA requires fresh exact-head CI. The preceding docs SHA `728403fae46035c562c5697df6fe0bf3878de3be` completed Standard CI successfully (Go checks, Chromium E2E and six cross-builds). P7-A remains active; P7-B remains conditional.


## P7-A / CI checkpoint — 2026-12-23 (latest)

Current PR #126 code head: `8dbd873027374bfca26443286ee78afeb610b3bc`. PR #126 remains Draft/Open/unmerged. The preceding code SHA `248aadb7026aaa9e1f7498cfc7a66565403a1368` passed Standard CI on both push (`51327272441`) and pull_request (`51327284983`) events. Linux Bubblewrap passed in both corresponding Host Runtime runs. The macOS Seatbelt jobs were cancelled before any step ran: their GitHub job records have no runner assignment (`runner_id=0`) and no steps. This is inconclusive for Seatbelt and must not be described as a test failure or pass.

The Seatbelt job's overall timeout was raised from 15 to 45 minutes at `8dbd873027374bfca26443286ee78afeb610b3bc` to tolerate macOS runner allocation delays. The Seatbelt verification step remains capped at 3 minutes and the Go test at 2 minutes. Exact-head workflows for this new SHA are pending: Standard CI push `51330510921`, Standard CI PR `51330517071`, Host Runtime push `51330511123`, Host Runtime PR `51330517074`.

PR #112 documentation head `3c4188bc91c324946243ff0d41a15ae951fc8a74` passed Standard CI run `51327362349`. P7-A remains active; no production ranking/schema/API change, paid Provider call, PR merge, or default-branch change was made.


## Delivery velocity and CI feedback policy — 2026-12-23

The 45-minute Seatbelt timeout introduced at `8dbd873027374bfca26443286ee78afeb610b3bc` was judged too permissive: it increased worst-case feedback latency without fixing runner allocation. It is superseded by `31cd01107687431ec9faf16b415bc1463fd31404`: restore the 15-minute job timeout; run Seatbelt on pull_request and explicit workflow_dispatch only; retain Linux Bubblewrap on push and pull_request; keep the 3-minute Seatbelt step and 2-minute Go test bounds. PRs still receive real Seatbelt validation while duplicate push-triggered macOS queueing is removed.

Project execution policy: prioritize end-to-end, user-visible vertical slices; timebox governance and infrastructure work; avoid waiting for low-risk exhaustive checks before continuing independent product work; never claim an unrun security check passed. Each active milestone must state the user capability it delivers and its executable acceptance criteria. P7 is not allowed to become indefinite memory-ranking research: close it on a minimal evidence-backed governance contract, then advance to product-facing delivery.

## P7 lifecycle scope correction — 2026-12-23

The original P7 kickoff over-weighted ranking metadata and did not fully specify memory admission, consolidation, compression, budget control, and selective forgetting. That was an incomplete decomposition of the user's long-term-memory goal. The new lifecycle contract in [P7_MEMORY_LIFECYCLE_DESIGN.md](P7_MEMORY_LIFECYCLE_DESIGN.md) supersedes the narrower P7 sequencing below wherever they conflict.

Current implementation distinction:
- Existing RAW-RAG is a provenance-preserving evidence archive and lexical retriever, not yet a complete derived-memory lifecycle.
- Evidence archive, derived memory, and task working context are separate layers with separate retention and budget rules.
- Raw SessionEvents and Artifact bytes remain authoritative; derived summaries must retain leaf provenance and exact critical values, and must never replace raw evidence.
- Consolidation is selective, not per-message. Similarity proposes candidates; factual/provenance review decides merge, preserve, supersede, or reject.
- Context eviction, derived-memory expiry, evidence pruning, user erasure, and external backup deletion are distinct operations.
- Prompt-token, derived-storage, and raw-evidence budgets are tracked separately. No fixed weights, quotas, or decay half-life are selected without measurement.

Amended P7 sequence:
1. P7-A — governance/lifecycle contract and deterministic acceptance fixtures (DONE).
2. P7-B — deterministic lifecycle core (ACTIVE): typed derived-memory contract, source lineage, exact deduplication, append-only supersession, storage-budget accounting, and source-deletion invalidation. Production persistence only if tests prove it necessary.
3. P7-C — selective consolidation/compression with bounded candidate clusters, critical-fact preservation, and drift prevention. Provider-assisted operations remain behind explicit budget/approval; deterministic fake judges cover CI.
4. P7-D — correction/conflict, retention, and erasure integration across events, Artifacts, workspace purge, exports, and backups.
5. P7-E — evaluate admission precision, critical retention, compression/fact preservation, provenance, conflict fidelity, retrieval/task utility, drift, erasure correctness, and cost. Ranking calibration is evidence-gated.

Do not start P7-B production persistence until P7-A closes. Keep SQLite/FTS5/RAW-RAG; no vector database, graph store, Redis, memory microservice, or new authoritative raw-memory store is justified. No paid Provider calls are authorized by this documentation update.

Current code baseline is PR #126 SHA `31cd01107687431ec9faf16b415bc1463fd31404`. Current PR #112 documentation updates are on `docs/loom-master-plan`. Both PRs remain Draft/Open/unmerged; `main` is unchanged. Exact-head CI for any new code commit must be checked independently; earlier SHA results are not transferable.

## P7-A closure and P7-B activation — 2026-12-23

P7-A governance/lifecycle design is CLOSED. The completed contract is documented in [P7_MEMORY_LIFECYCLE_DESIGN.md](P7_MEMORY_LIFECYCLE_DESIGN.md), and the phase decision is recorded in [P7_MEMORY_GOVERNANCE_PLAN.md](P7_MEMORY_GOVERNANCE_PLAN.md). The current evidence/retrieval implementation and the missing derived-memory lifecycle are explicitly distinguished.

P7-B is ACTIVE. PR #126 now contains the typed, workspace-bound derived-memory contract, exact duplicate consolidation, immutable inputs, append-only supersession references, and deterministic derived-storage budget accounting. The budget slice measures serialized bytes and record counts, identifies protected records, and reports configured limit pressure without eviction or fabricated prompt-token estimates. It is not yet persisted or connected to retrieval.

Exact code SHA `c89d9c1e8c4e947e2fa04ee5f877614745800dde` passed Standard CI push/PR and Host Runtime PR (Linux Bubblewrap and macOS Seatbelt). Budget SHA `f1a1393d93e18c4f0ac2f7c57e0be8c10fdc58ec` passed Standard CI push/PR and Linux Bubblewrap push; its macOS Seatbelt PR job was cancelled before any runner step started, so Seatbelt is unverified for that SHA. Current code SHA `a6bae4af1219a496c26f720667cf309c8c6685fd` adds deterministic source invalidation/erasure planning, rejects cyclic supersession graphs and cross-workspace lineage, and is under exact-head Standard CI and Host Runtime validation. Formatting, vet, and platform cross-build checks have passed; race tests, Chromium E2E, and PR Seatbelt remain in progress/queued. SQLite integration and full P7-B acceptance remain open. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-B durable-memory implementation update — 2026-12-23

The first persistence vertical slice is implemented on PR #126 code head `0f6986c0b5036035fef7c9aea109cd9a36c75c60`:

- SQLite stores immutable, workspace-scoped derived-memory records with complete typed provenance and supersession lineage.
- Active memory writes validate that SessionEvent/Artifact sources exist in the same workspace; provenance-incomplete successors can preserve references to unavailable sources.
- Load is hard-scoped by workspace and validates the decoded record.
- Source invalidation plans are applied under `BEGIN IMMEDIATE`: unavailable creates append-only successors; explicit erase deletes the full supersession-descendant closure.
- Workspace Purge preview/apply counts and deletes derived memories atomically with the rest of the workspace-owned database state.
- New tests cover database reopen, workspace isolation, duplicate rejection, unavailable/erase lifecycle behavior, and purge isolation.

This slice does not yet connect source invalidation to SessionEvent retention pruning or per-Artifact deletion in the same transaction. That is the remaining P7-B lifecycle integration gate. Exact-head Standard CI and Host Runtime validation for `0f6986c0b5036035fef7c9aea109cd9a36c75c60` are queued/in progress; no test pass is claimed until those exact-SHA runs finish. Two preceding attempts stopped at the Go formatting gate because of test-only formatting/alignment, corrected in this current head. No paid Provider calls were made.


## P7-B atomic source lifecycle integration — 2026-12-24

PR #126 code head `f3b53fd945380027031d7e6b3254f136f7a72e76` wires derived-memory invalidation into the existing SQLite source-deletion transactions:

- SessionEvent retention: mark dependent memory lineage provenance-incomplete before raw event deletion, with event search projection cleanup in the same transaction.
- Explicit Artifact Ref deletion: erase directly dependent derived records and supersession descendants in the same transaction as ref deletion/blob collection.
- Workspace Artifact deletion: erase all dependent artifact-derived lineages in the same transaction as workspace refs/blobs.
- Workspace Purge: delete all workspace-derived records atomically with other workspace-owned data.

Regression tests cover successful invalidation and injected source-delete failures that must roll back derived-memory changes. Exact-head Standard CI and Host Runtime checks are pending; no pass is claimed yet. Previous attempts identified formatting and import issues, both corrected; the latest parent push has passed formatting and Vet, with exact-head CI still pending.

## P7-B closure / P7-C activation — 2026-12-24

The earlier P7-B ACTIVE statements above are historical snapshots and are superseded by this phase decision.

- **P7-B CLOSED** at PR #126 exact code head `bd6ee42ff7c92db1ae3ecc57a25ae823e5e49f65`. Exit review: [P7_B_EXIT_REVIEW_2026-12-24.md](reviews/P7_B_EXIT_REVIEW_2026-12-24.md).
- Exact-head PR Standard `51516703199` and Push Standard `51516697649` succeeded; Go checks/race tests, Chromium E2E and six cross-builds passed. PR Host Runtime `51516703180` passed Linux Bubblewrap and macOS Seatbelt. Push Host Runtime `51516697642` passed Linux Bubblewrap; Seatbelt was skipped by design.
- Final bounded review closed the dangling supersession-parent gap with fail-closed validation and regression tests for both unavailable and erase invalidation.
- **P7-C ACTIVE**. Initial plan: [P7_SELECTIVE_CONSOLIDATION_PLAN.md](P7_SELECTIVE_CONSOLIDATION_PLAN.md). Begin with deterministic bounded candidate nomination and eligibility/protection checks. Similarity is candidate evidence only, never merge authority. No paid Provider calls, no automatic eviction, and no retrieval-ranking changes are authorized by this phase activation.
- P7-D and P7-E remain future phases. PR #126 and #112 remain Draft/Open/unmerged; main is unchanged.

## P7-C implementation status — 2026-12-24

P7-C is ACTIVE. PR #126 contains bounded deterministic candidate nomination, fail-closed review eligibility screening, NFKC/full Unicode case-fold/whitespace normalization for comparison features, and expanded input-byte accounting for memory metadata and lineage. These slices are review-only: no model proposal, SQLite application, retrieval-ranking change, automatic merge/delete, or paid Provider call.

Code head: `d35e9f751945e359f00dcc814509cd526c837b6e`. Host-runtime checks passed on the immediately preceding code head `e31fb61666129f7b44e7a1715e38bf994696cd84` (Linux Bubblewrap and macOS Seatbelt). That head's Standard Go gate found import formatting only; the correction is in `d35e9f7`, whose exact-head Standard validation remains pending. Do not mark the P7-C slices accepted yet.

Next: complete exact-head validation; then bounded false-positive/false-negative review and proposal validation contract; only after that design append-only apply. Caller-provided eligibility policy must be built from complete authoritative workspace lineage, protection/correction state, and source storage—not inferred from the candidate batch.

## P7-C proposal validation update — 2026-12-24

PR #126 adds a provider-independent, pure consolidation proposal validator. It re-screens eligibility, enforces a new append-only successor with exactly two reviewed parents and the next revision, preserves the exact source-reference union/timestamps, and rejects dropped protected literals in proposed content. No model call or persistence occurs.

Current code head: `5eb0915c9af481c2a28f40fd8cbf1c79bde3db4f`. Exact-head CI and host-runtime checks are pending. The append-only apply stage must re-check current lineage heads and authoritative policy/source state transactionally to prevent stale-proposal races.

## Post-P7 Runtime interaction and context review candidates — 2026-12-24

The following items were raised during architecture discussion and are **review candidates only**, not accepted implementation requirements or a commitment to add new modules. They must not expand or interrupt P7-C. After P7 is complete, inspect the actual code, tests, runtime boundaries, and existing partial implementations; then decide whether each item is missing, incomplete, already adequate, or unnecessary.

Review candidates:

- **Minimum multi-turn conversation:** user messages and assistant responses remain correctly associated across turns; history is loaded in the right order and scope; tool calls and tool results remain linked to the originating turn; the next turn can continue from durable evidence rather than relying on implicit model recall.
- **Session / conversation lifecycle control:** create, pause, resume, and end sessions; define valid lifecycle transitions and persistence/recovery behavior.
- **Event append semantics:** verify how user messages, assistant outputs, tool-call intents/results, lifecycle changes, and other runtime events are appended to the durable event history; review ordering, idempotency, correlation, partial-failure behavior, and append-only guarantees. Do not assume a generic event-append API is needed if existing EventLog paths already provide the required contract.
- **Conversation / session read path:** verify that a session's event/message history and current durable state can be read with correct ordering, scope, pagination/bounds, and provenance; ensure reads distinguish authoritative events from derived summaries or reconstructed views.
- **Session recovery / resume path:** verify that an existing session can be reopened after pause, interruption, process restart, or recoverable failure, and that continuation reconstructs the correct turn/runtime state without duplicating completed side effects. Distinguish session resume from blindly replaying an entire execution.
- **In-flight interaction and interruption:** distinguish appending new instructions while work is running, interrupting current generation, and cancelling execution. Review semantics, race handling, and safe side-effect boundaries rather than treating these as one generic cancel operation.
- **Streaming output:** verify the complete Provider → Runtime → transport/UI path, including partial text, tool-call deltas, errors, cancellation, and final response persistence. Existing stream interfaces or provider-specific support must not be mistaken for end-to-end streaming.
- **Context management / compaction:** context construction and selection, token budgeting, trimming, hierarchical compaction, preservation of task goals/constraints/decisions/pending work, and recovery from original durable evidence. Keep this distinct from long-term Memory Governance.
- **Cross-module boundaries and observability:** review responsibilities and interactions among Session/Conversation, Turn/Runtime execution, Context Builder/Manager, Memory Governance, EventLog, Artifact, and UI; verify ordering, provenance, recoverability, and context-quality observability.

Review classification for every item: implemented and adequately verified; partially implemented; interface/configuration only; absent; or not justified by current product requirements. Record concrete code paths, tests, and evidence. Fix correctness, security, data-integrity, and downstream-blocking gaps; make bounded improvements where value is clear; defer speculative abstractions or items requiring later real usage.

**Decision status:** no implementation decision has been made. User explicitly requested that these topics be recorded for consideration after P7 completion, with implementation determined only after evidence-based review. Current P7-C scope and priority remain unchanged.


## P7-C implementation and validation refresh — 2026-12-24

Current PR #126 code head: `ed853582a256123e5624027542e52ea1bbe2747b`.

P7-B remains CLOSED. P7-C remains ACTIVE. In addition to bounded deterministic candidate nomination, fail-closed eligibility screening, Unicode comparison normalization, and pure proposal validation, the code now carries source-backed `DerivedMemoryClaim` records. Lifecycle validation checks unique claim IDs, non-empty claim text, exact presence in final content, source identity/timestamp consistency, and source coverage. Proposal validation also checks the claims against the authoritative parent-source union and protected literals.

A further review found that checking each claim as a substring was insufficient: unclaimed text could still be appended to the final proposal. The proposal validator now requires every non-whitespace character in final content to be covered by at least one source-backed claim. A regression case appends an unsupported assertion and expects rejection. This is provenance traceability, not a semantic proof that a claim is entailed by its source.

Exact-head validation for `ed853582a256123e5624027542e52ea1bbe2747b` is still in progress:
- Push and PR Standard CI: formatting passed; six cross-builds passed; Go checks/race tests and Chromium E2E remain in progress. PR merge-tree audit passed.
- Push Host Runtime: Linux Bubblewrap passed; macOS Seatbelt is skipped by workflow design.
- PR Host Runtime: Linux Bubblewrap passed; macOS Seatbelt remains queued.

Do not mark this code slice accepted until exact-head PR Standard CI and PR Host Runtime checks complete. The SQLite append-only proposal-application path is still outstanding. It must atomically revalidate current parent heads, authoritative source availability, workspace scope, and the authoritative protection/correction/conflict state before appending the successor. No paid Provider call, automatic eviction, retrieval-ranking change, or PR merge has occurred.

## P7-C apply-boundary review — 2026-12-24

At code head `ed853582a256123e5624027542e52ea1bbe2747b`, source review confirmed that SQLite already provides an immediate-transaction append path which rechecks authoritative source rows and current lineage heads. However, the current derived-memory schema does not persist authoritative pin/protection or unresolved correction/conflict state; eligibility currently receives those sets plus a completeness boolean from its caller. That boolean cannot prove policy completeness.

Decision: do not ship a transactional consolidation apply API that trusts caller-asserted policy completeness, and do not add a speculative policy store during P7-C. Keep proposal validation pure and fail-closed. P7-D must first define authoritative correction/conflict and protection semantics/storage; the append-only apply path can then revalidate those states, source availability, and current heads inside one SQLite immediate transaction. See `docs/P7_MEMORY_GOVERNANCE_PLAN.md` for the detailed boundary review.

Exact-head CI refresh for `ed853582a256123e5624027542e52ea1bbe2747b`: Push and PR Standard CI both SUCCESS; Push Host Runtime SUCCESS (Linux Bubblewrap; macOS skipped by design); PR Host Runtime Linux Bubblewrap SUCCESS and macOS Seatbelt was cancelled before execution, then explicitly re-queued for a fresh run. The PR Host Runtime gate remains pending until Seatbelt completes. P7-C remains ACTIVE.

## P7-C exact-head verification completed — 2026-12-24

For PR #126 code head `ed853582a256123e5624027542e52ea1bbe2747b`, PR Standard CI `51563945335` and Push Standard CI `51563941596` both completed SUCCESS. PR Host Runtime `51563945346` completed SUCCESS with real Linux Bubblewrap and macOS Seatbelt; Push Host Runtime `51563941536` completed SUCCESS with Linux Bubblewrap (macOS skipped by workflow design). This supersedes the earlier pending/queued status note for this exact SHA.

P7-C remains ACTIVE. The candidate nomination, eligibility, proposal, and claim-coverage code slice is exact-head validated, but CI success does not supply the missing transactional apply path or semantic entailment proof. The apply path remains gated on P7-D defining authoritative protection and correction/conflict state. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.

## P7-D authoritative policy dependency — 2026-12-24

The P7-D source inventory is recorded in `docs/P7_MEMORY_GOVERNANCE_PLAN.md`. Current code has append-only derived-memory lineage and source invalidation, but no authoritative durable records for user pin/protection, correction type/actor/reason, or unresolved conflict state. Consolidation eligibility receives these as caller-supplied sets plus a completeness boolean; Artifact indexing opt-in is a separate policy and is not a substitute.

Decision: keep P7-C proposal validation pure and do not add a caller-authorized transactional apply path yet. P7-D must first define minimal, attributable, append-only protection/correction/conflict semantics; then SQLite can provide authoritative reads/writes and the apply path can re-check policy, source availability, and current lineage heads inside one immediate transaction. No speculative policy framework or retrieval-ranking change is justified. P7-C remains ACTIVE; P7-D prerequisite design is now underway. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


### P7-D governance semantics contract — 2026-12-24

The P7-D source inventory is followed by a defined behavioral contract in `docs/P7_MEMORY_GOVERNANCE_PLAN.md`: version-scoped append-only pin/unpin; distinct correction, clarification, and retraction relations; exact claim-level conflict episodes with explicit attributable resolution/reopening; and a workspace-scoped authority ledger. Consolidation Apply must read validated governance state, source availability, and complete current lineage heads inside the same SQLite immediate transaction that appends its successor. Caller-supplied completeness booleans/ID sets remain non-authoritative.

This is a behavioral contract, not a production schema implementation. Next gate: implement typed event validation and lifecycle tests first, then the minimal SQLite append-only ledger and transaction-bound readers. P7-C remains ACTIVE until transactional Apply is implemented and verified. No Provider call, PR merge, or main-branch change.


P7-D implementation progress: PR #126 now contains typed, append-only governance event definitions and pure validation for event shape and exact workspace-scoped memory/claim targets (pin/unpin, correction/clarification/retraction, conflict open/resolve/reopen). This is not yet an authoritative ledger or state reducer; actor authorization, transition validation, SQLite persistence, and transactional Apply remain outstanding. Exact code head `cf28c35` Standard and Host Runtime workflows are pending/queued. P7-C remains ACTIVE.


### P7-D append-order reducer — 2026-12-24

PR #126 adds a pure governance ledger reducer after the typed event contract. It projects version-scoped pin/unpin and retraction state, tracks unresolved correction/clarification relations until an explicit `relation_resolved` event, and validates conflict open/resolve/reopen transitions in append order. Reopened conflict episodes preserve the exact prior claim pair. Duplicate IDs, invalid transition order, unknown relation settlements, and cross-workspace event histories fail closed.

This is a deterministic projection, not yet an authoritative storage boundary. SQLite append-only persistence, transaction-bound authorization/target/source checks, erasure precedence, and transactional consolidation Apply remain outstanding. Exact code head `e3eedac82c617ab34836d625116d41c403e8b80f`; exact-head workflows are pending. P7-C remains ACTIVE; PR #126 and PR #112 remain Draft/Open/unmerged, and `main` is unchanged.


### P7-D SQLite governance ledger implementation — 2026-12-24

PR #126 now has a minimal workspace-scoped SQLite governance ledger. Event rows carry a durable append sequence and typed payload; the store validates the full workspace memory/claim snapshot, optional live evidence, and the complete prior governance history inside `BEGIN IMMEDIATE` before appending. Readers reconstruct state from validated append order and fail closed on malformed persisted rows or invalid transitions. Workspace purge preview/apply includes the governance ledger; source erasure continues to remove affected derived content even when a memory is pinned, while retaining the historical governance event until workspace purge.

This is a bounded persistence milestone, not the full P7-D exit: `Actor` is a required local attribution label rather than authenticated authorization, and Consolidation Apply is not yet transactionally integrated with governance state, source availability, and current lineage heads. Exact code head `5d7dd79071315b702b3042b6ad5da100b9b9ce75`; PR Host Runtime Acceptance `51585774425` passed real Linux Bubblewrap and macOS Seatbelt; Standard CI `51585774280` remains in progress. P7-D remains ACTIVE; P7-C remains open until the Apply boundary is complete. PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


### P7-C / P7-D transactional consolidation apply — 2026-12-24

PR #126 now adds a single-`BEGIN IMMEDIATE` SQLite `ApplyConsolidationProposal` path. The store reconstructs candidate eligibility, current heads, governance state, and required source availability from authoritative workspace storage; validates the proposal and source-backed Claims; and appends one successor atomically. A durable workspace-scoped identity reservation prevents erased memory IDs from being reused while historical governance references remain. Workspace Purge is the explicit cleanup boundary for both governance events and reservations.

Exact code head: `2b446518ba7e4d26df494d21a3b211b5de29563e`. Formatting passed; Standard CI remains in progress (Vet, race suite, and command build not yet complete). Linux Bubblewrap acceptance passed; Seatbelt was skipped on this run. P7-C / P7-D remain open pending exact-head validation and final review. Actor remains local attribution only, not authenticated authorization. PR #126 and #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D verification refresh — 2026-12-24

PR #126 code commit `229cc38f430e6cfafcff7f6770d552c84b9e7c46` passed exact-head PR Standard CI run `51610773959` (formatting, Vet, full race-enabled Go tests, command builds, Chromium E2E, PR #54/#106 merge-tree audit, and six platform cross-builds). The only Race Detector failure on the preceding attempt was traced to stale test expectations: a brittle internal error-string assertion for pin-blocked Apply and a Workspace Purge expected count that omitted memory-ID reservations. Test-only fixes are in `7a9c571` and `229cc38`; production logic was not changed by these corrections.

PR Host Runtime run `51610773933`: Linux Bubblewrap passed. macOS Seatbelt was cancelled and explicitly re-queued; its rerun remains pending. Push Host Runtime run `51610768382` passed Bubblewrap but skipped Seatbelt by workflow design. Do not claim the full host matrix green until the PR Seatbelt rerun succeeds. P7-C/P7-D remain ACTIVE pending that gate and final review. Actor is still local attribution, not authenticated authorization. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D storage and archive-boundary review — 2026-12-25

A source-invalidation path bypassed the shared DerivedMemory append helper and therefore did not reserve the generated successor ID. PR #126 now routes those successors through `appendDerivedMemoryConn`; a regression verifies that the ID remains unavailable after source-lineage erasure. Exact code head: `52d2fdd519dee6c6a715ab23788147e792ddd8dd`. Push Standard CI run `51625740701` has passed formatting, Vet, Chromium browser E2E, and all six cross-builds; the race-enabled Go suite is still running. Push Host Runtime run `51625740715` passed Linux Bubblewrap and skipped macOS Seatbelt by design; exact-head Seatbelt evidence remains outstanding.

The archive audit also confirmed that Memory Export V2/V3 contains Jobs, Steps, and raw SessionEvents only—not DerivedMemory, governance events, or memory-ID reservations. Artifact V4 is a separate raw Artifact archive and does not transfer Artifact Memory indexing policy/projections. Keep these formats backward-compatible and explicitly history/artifact-only; do not silently import governance actions as trusted policy. A separate derived-memory archive requires an explicit contract for source/workspace remapping, lineage/claim provenance, ID reservations, and imported-governance trust. This is a confirmed P7-D gap; no such archive is implemented. See `docs/P7_MEMORY_GOVERNANCE_PLAN.md` for the detailed review and disposition.

The current-head lineage reconstruction reads and validates all historical DerivedMemory rows even though nomination is bounded to 64 active records. Retain this as a scaling item for measurement rather than prematurely optimizing. Reducer maps are mutable projections but are not authoritative inputs to transactional Apply. Repeated Pin/Unpin events remain append-only; Retraction is one-way in the current contract; Actor remains a local attribution label, not authentication. The code head `52d2fdd519dee6c6a715ab23788147e792ddd8dd` subsequently passed exact-head PR Standard CI run `51625750863` and both real host runtimes in run `51625750799` (Bubblewrap + Seatbelt). `docs/MEMORY_IMPORT.md` was clarified at code commit `073a04044a65230345e85223830e6f6e1f174cf9` to state that V2/V3 history archives exclude DerivedMemory, governance history, and ID reservations; Artifact V4 is separate. This closes the validation gate but not the archive-contract review item: P7-C/P7-D remain ACTIVE, P7-E has not started. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D archive disposition and latest validation — 2026-12-25

PR #126's Memory Export V2/V3 contract is explicitly history-only: Jobs, DAG Steps, and raw SessionEvents; no DerivedMemory, Claims/lineage, governance events, or derived-memory ID reservations. Artifact V4 remains a separate raw Artifact archive and does not transfer Artifact Memory indexing policy/projections or DerivedMemory governance. Neither archive is a full workspace backup, portable long-term-memory snapshot, or governance restore. Checksums detect corruption, not authenticated authorship; external copies remain outside local purge/erasure control.

The P7-D scope decision is to require accurate export/retention/erasure boundaries, not to implement a portable DerivedMemory archive or trusted governance-history import in this phase. Those portability capabilities are explicitly deferred until a separately versioned identity/source-remapping, provenance, reservation-collision, and trust contract exists. This resolves the archive-scope ambiguity but does not itself close P7-D; final governance implementation review and exit criteria remain active. Details: `docs/P7_MEMORY_GOVERNANCE_PLAN.md`, `docs/MEMORY_IMPORT.md`, and `docs/MEMORY_RAW_RAG.md`.

Latest PR #126 head `073a04044a65230345e85223830e6f6e1f174cf9` exact-head PR Standard CI run `51686681917` and Executor Host Runtime run `51686682036` both completed SUCCESS. Host Runtime passed real Linux Bubblewrap and macOS Seatbelt. This latest commit is documentation-only atop the fully validated code head `52d2fdd519dee6c6a715ab23788147e792ddd8dd`.

P7-C/P7-D remain ACTIVE; P7-E has not started. Governance Actor remains local attribution, not authenticated authorization. PR #112/#126 remain Draft/Open/unmerged; `main` is unchanged.


## P7-C / P7-D current status refresh — 2026-12-25

This section supersedes older P7 progress notes above where they describe earlier pending validation or missing transactional Apply work.

PR #126 code head `e90769d6f055e6377254f10252dde54a0572f7f3` passed exact-head PR Standard CI run `51691130128` and PR Executor Host Runtime run `51691130058`. Standard CI passed Go checks, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six cross-builds. Host Runtime passed real Linux Bubblewrap and macOS Seatbelt. Push Standard CI run `51691126585` also passed.

P7-C now includes bounded candidate nomination, eligibility, protected-literal and source-backed claim validation, and a SQLite `ApplyConsolidationProposal` transaction that reconstructs current lineage heads, authoritative source availability, and governance state before appending a successor. Durable memory-ID reservations prevent erased identities from being reused. Candidate proposal generation remains caller-supplied; no production model-generation adapter or paid Provider invocation is included. Claim coverage is provenance traceability, not semantic entailment proof.

P7-D now includes append-only governance events, append-order reduction, transactional SQLite persistence, exact claim-level conflict lifecycle, source-erasure precedence, workspace purge accounting, and transactional consolidation gating. The latest code adds persisted conflict episode lifecycle and exact claim-pair tests. Archive docs explicitly define Memory Export V2/V3 as history-only and Artifact V4 as a separate raw Artifact archive; neither is a full memory-governance backup. Portable DerivedMemory archives and trusted governance-history import are deferred as a separate versioned portability contract.

Known limitations are explicit: governance Actor is local attribution, not authentication/authorization; full historical lineage reconstruction is not bounded by the active-candidate limit and remains a measurement follow-up; Claims do not prove semantic entailment. P7-A/B/C/D are CLOSED for their agreed implementation scope; P7-C/D exact-head validation passed on `22e2a94648fb9295ba76f60e68cdb43d11ada22e` (PR Standard CI run `51693426318`, Host Runtime run `51693426330`). The explicit proposal-generation adapter remains deferred; proposals are caller-supplied and no automatic or paid Provider invocation is part of this scope.

P7-E is ACTIVE. Its evaluation plan is `docs/P7_E_RETRIEVAL_EVALUATION_PLAN.md`. E1 implementation now includes bounded JSONL parsing, strict UTF-8 validation, unique query and disjoint relevance-label validation, callback-based workspace label resolution, multi-label Precision/Recall/MRR and macro aggregation, and whole-result-page workspace-leakage rejection. Synthetic tests only are committed; no private corpus or source mapping is in the repository. The current PR #126 code head is `2bd82fd49855121e35bf82981f5143e6d0d214fe`; exact-head CI and Host Runtime validation are pending. The previous formatting-only CI failure was fixed; the subsequent run is still in progress. No production ranking changes or labelled private-corpus baseline are claimed. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-E1 acceptance and P7-E2 start — 2026-12-25

P7-E1 is CLOSED for its agreed implementation and automation scope. Exact code head `c95bb667c64368f41667f6073e6d230397092b49` passed Standard CI run `51701464617` and Executor Host Runtime run `51701464613`; the latter passed real Linux Bubblewrap and macOS Seatbelt. PR #112 documentation head `90c6e1adc8407e4bfc096956ef84b6cbbe3e72b2` passed CI run `51701385909`.

P7-E2 is ACTIVE. PR #126 contains a synthetic integration test connecting SQLite `SearchEvents` to the callback-based `memoryeval.EvaluateDataset`, with authoritative workspace resolution for labels and returned evidence. The test is committed at `b1bf7f9865a5aa0f203ba15178fe8b3782bd62f2` and passed exact-head Standard CI run `51702883646` and Host Runtime run `51702883625`; all Standard CI jobs, Linux Bubblewrap, and macOS Seatbelt passed. It does not add a production dependency or change ranking.

The first E2 baseline is SessionEvent-only: the current JSONL contract labels Event IDs, and the test invokes `SearchEvents` rather than combined Event/Artifact retrieval. Artifact evaluation requires a separate typed evidence identity and authoritative workspace-resolution contract. The synthetic fixture covers a same-workspace hard negative and a matching event in another workspace; leaked results fail workspace validation. This is integration evidence, not a quality benchmark. No private corpus, source mapping, or real retrieval metric has been committed or run. A local labelled dataset remains an external dependency for actual Precision/Recall/MRR measurement and miss categorization. No production ranking change is authorized. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## Authoritative P7-E status refresh — 2026-12-26

This entry supersedes earlier P7-E status snapshots above where they describe E2 as the latest completed work.

- P7-A through P7-D remain CLOSED for their agreed scope. P7-E remains ACTIVE; P7 as a whole is not complete.
- E1 is CLOSED. E2 synthetic SQLite integration and deterministic mixed-source Store.Search smoke coverage are complete. These are integration/smoke tests, not labelled retrieval-quality benchmarks.
- The event-only evaluator contract has been explicitly generalized to typed Evidence references (`session_event` / `artifact`) across JSONL labels, metric identity, duplicate detection, authoritative source-kind/workspace validation, and result scoring. The private adapter must map dataset aliases to approved local identities and back; real workspace/source IDs and payloads remain local.
- Exact PR #126 code head: `56590762a82e3450181e38e245af6c4f67aa3513`. Push Standard CI `51891389274` and PR Standard CI `51891393667` both SUCCESS; Push Host Runtime `51891389089` and PR Host Runtime `51891393893` both SUCCESS. The typed evaluator implementation is validated at this exact head.
- PR #112 documentation update commit `88eebfc43d8acad42845765dc0f2994442174615` passed documentation validation run `51892157821` (whitespace and Markdown structure checks).
- No approved private labelled corpus has been evaluated; no private alias adapter has been implemented or validated; no real retrieval-quality baseline or miss categorization is claimed. Synthetic scores are not quality evidence. Production ranking is unchanged. E3/E4 have not started.
- Next gate: only after a user-approved local labelled corpus is available, implement and validate the private typed alias adapter locally, then decide whether E3/E4 are justified. Do not put private data/mappings in repository or CI. Do not start the post-P7 architecture review or P8 before P7 is closed.

PR #126 and PR #112 remain Draft/Open/unmerged; `main` is unchanged.


## P7-E strict JSONL parser hardening — exact-head validated (2026-12-26)

The typed Evidence evaluator's bounded JSONL decoder now rejects duplicate object keys at every nesting level before decoding the typed record. This closes an ambiguity in Go's standard JSON decoder, which otherwise accepts repeated keys and silently keeps the later value. Regression coverage includes duplicate top-level keys, nested evidence keys, and escaped-equivalent keys (for example, `id` and `\u0069d`). Unknown fields and trailing JSON values remain rejected.

- Exact PR #126 code head: `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2`.
- Push Standard CI run `51893635285`: SUCCESS (Go checks, Chromium browser E2E, and all six cross-build targets).
- PR Standard CI run `51893639207`: SUCCESS (same matrix plus the read-only PR #54/#106 merge-tree audit).
- Push Executor Host Runtime run `51893635278`: SUCCESS.
- PR Executor Host Runtime run `51893639213`: SUCCESS (real Linux Bubblewrap and macOS Seatbelt).

This is parser-integrity hardening for the evaluation dataset, not a retrieval-ranking change and not a labelled-corpus quality result. No private corpus or alias mapping was used; E3/E4 remain not started. P7-E remains ACTIVE and P7 as a whole is not complete. PR #126/#112 remain Draft/Open/unmerged; `main` is unchanged.


## Current integration checkpoint — 2026-12-26

PR #126 current head is `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2`. Exact-head Standard CI run `51893639207` and Executor Host Runtime run `51893639213` both completed SUCCESS. This supersedes the earlier intermediate token-budget formatting failure at `6ea121a770adc41515b1909fc551db2270490439`; that failed attempt stopped at the Go formatting gate, before Vet/race/build ran, and must not be counted as validation. The subsequent exact-head green runs apply to `4a5e778`.

The cumulative candidate now includes the durable token-budget integration recorded on 2026-12-22: provider attempts reserve available account capacity before dispatch; usage is settled only when provider-reported usage is explicitly available; ambiguous failures or missing usage retain an `unknown` reservation and block automatic retry/fallback. The default `provider:default` account is created only when absent. This is a conservative cumulative budget gate, **not** a provider-side per-request hard cap. No live Provider call was made. Treat this as an implemented, CI-validated runtime capability, not evidence of external billing correctness or real-provider acceptance.

PR #127 remains a Draft source PR; its verified-completion provenance behavior has already been semantically ported into PR #126. PR #128 remains a separate Draft proposal for Job-scoped Child execution workspaces; it is not merged into #126 and is not authorized as a new phase or as a reason to advance P8. Its stated boundaries include absolute persisted paths, no transparent relocation, no physical workspace cleanup, explicit Artifact acceptance, and Local executor root-scoping that is not an OS sandbox. Keep it as a separately reviewed architecture candidate; do not silently absorb its scope.

P7-E remains ACTIVE. E1 and the synthetic E2 evaluator/integration contracts are implemented and exact-head validated, but no approved local labelled corpus has been run, so there is still no real-corpus Precision/Recall/MRR baseline or categorized real miss report. E3/E4 have not started; production retrieval ranking remains unchanged. P7 is not complete, and the post-P7 architecture review/P8 remain gated on P7 closure.

No PR was merged, no branch was deleted, no default-branch change was made, no private corpus was used, and no paid Provider call was made in this checkpoint.


## PR #127 / #128 lineage disposition — 2026-12-26

- PR #127 is still Draft/Open and targets PR #126. Its verified-completion provenance behavior is already ported into the cumulative candidate (recorded above); do not integrate the source PR independently or duplicate the same change.
- PR #128 is still Draft/Open and currently reports head `ba84fe0c8bd07c063d66200f51b51320d75cc8af`, base `74d0812a84c26de8b590fa9269969583afaa6d87`, and `mergeable=false`. A commit comparison against PR #126 head `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2` reports the branches diverged (294 commits ahead / 1,194 behind; common ancestor `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e)); the comparison identifies 39 changed paths in the Child-workspace slice. The earlier green CI cited in the PR body belongs to SHA `f994af785ec9e63ab64aa346607a58b60c7a9e17`, not the current `ba84fe0` head; no matching exact-head workflow run was returned for `ba84fe0` in this check.
- Decision: preserve #128 as an isolated architecture candidate, not as an approved implementation dependency for P7 or a reason to advance P8. Before any future integration, reconstruct its intended patch against the current accepted candidate, re-review its security assumptions and data lifecycle, and run fresh exact-head CI/host-runtime checks. Do not merge the stale branch wholesale.



## Documentation and P7-E status refresh — 2026-12-26

PR #112 documentation branch now contains the restored `docs/MEMORY_RETRIEVAL_EVAL.md` protocol (commit `3ed83e3bba6445def2622faa684eecf65ce56a7b`) and the reconciled P7-E history in `docs/P7_E_RETRIEVAL_EVALUATION_PLAN.md` (commit `8326d523de4b180264e28cd5818ab3d721977801`). The reconciliation removes the stale claim that the evaluator API remains event-only while preserving the SessionEvent-only scope of the first measured baseline. Typed Evidence support does not validate the private alias adapter or an Artifact quality baseline.

- Documentation CI for `3ed83e3`: run `51896216339` — SUCCESS.
- Documentation CI for `8326d52`: run `51896497012` — SUCCESS.
- PR CI for `8326d52`: run `51896504403` was still in progress at this refresh. Six cross-build jobs had completed successfully; Go checks and Chromium browser E2E were still running at the last poll. Do not record the PR workflow as passed until the run completes successfully.
- PR #112 remains Draft/Open/unmerged, head `8326d523de4b180264e28cd5818ab3d721977801`; PR #126 remains Draft/Open/unmerged at code head `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2`; PR #128 remains Draft/Open and divergent/non-mergeable. No PR was merged and `main` was not changed.

P7-A through P7-D remain closed for their agreed scope. P7-E remains active: E1 and synthetic E2 contracts are implemented and validated, but the first real labelled baseline still requires an explicitly approved local corpus and private alias adapter. No real-corpus Precision/Recall/MRR baseline or miss categorization exists; E3/E4 have not started; production ranking remains unchanged. This update records status only and does not authorize private corpus access, paid Provider calls, ranking changes, P6 implementation, or P8.


## Governance correction — P6 authorization boundary (2026-12-26)

This section is the current authoritative decision for P6 and supersedes any earlier statement in this document that P6 was activated, active, implementation-authorized, or complete. Historical P6 checkpoints remain as records of earlier planning and code/test work; they must not be interpreted as current phase authorization or as a current accepted milestone.

- P5 remains DONE and user-accepted against `docs/P5_EXIT_REVIEW_2026-12-23.md` and PR #126 code SHA `c6553b98ead509a1b13a6c74666d0147915786f8`.
- P6 (Dynamic Multi-Agent Collaboration) is PROPOSAL ONLY. No P6 implementation or phase progression is currently authorized.
- Before P6 can begin, review its goal, non-goals, architecture, boundaries, scenarios, phase slices, dependencies, and acceptance criteria as a separate proposal.
- Starting P6 requires a distinct, explicit user authorization after that review. P5 acceptance, historical P6 commits, green CI, and earlier project-lead checkpoint wording do not substitute for this authorization.
- Routine project decisions within already-authorized P7 work remain with the project lead. This does not override the approval boundaries for paid Provider calls, destructive/irreversible actions, PR merges, or default-branch changes.

This correction changes governance/status documentation only. It does not revert or alter historical P6 code, change P7 scope, authorize P8, or authorize any merge.


## Documentation exact-head validation refresh — 2026-12-26

The current PR #112 documentation head `fe8a888557ce635609296745259ba85c8dfade88` was rechecked against GitHub Actions:

- Documentation CI run `51897107809`: completed SUCCESS.
- PR CI run `51897112156`: completed SUCCESS.
- PR #112 remains Draft/Open/unmerged; current head and base are unchanged by this documentation update. PR #126 remains Draft/Open/unmerged at code head `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2`.

This closes the pending exact-head documentation-validation note above. It does not change P7 acceptance: P7-E still requires a user-approved local labelled corpus for the first real retrieval-quality baseline and miss categorization; E3/E4 remain not started. No private corpus, paid Provider call, production ranking change, merge, or default-branch change is involved.


## P7-E project-owned local corpus bootstrap decision — 2026-12-26

This decision supersedes earlier wording that treated a user-supplied, already-labelled corpus as a prerequisite. Loom owns candidate discovery, annotation-worksheet generation, synthetic aliases, the private local adapter, reproducibility manifest, and evaluation command. The user is not expected to manually assemble the dataset.

Source inspection at PR #126 head `4a5e778dc68e7a6157b899d2fba9cba7a79a67a2` established:
- `jobs.status` uses terminal values `done`, `failed`, and `cancelled`; `JobEnd` accepts those exact values. Imported Artifact V4 Jobs are separately marked with `execution_mode='archive'`.
- Production `SearchEvents` associates an event with its Job by taking the prefix before the first `:` in `session_id` (or the whole session ID when no separator exists), then joins that Job and filters by its authoritative `workspace_id`.
- Search uses `session_event_search_projection`, not raw payload, and that projection is redacted. However, redaction is not a guarantee that personal/business-sensitive text is absent; annotation excerpts therefore remain local and require human minimization.
- `sqlite.Open` executes schema initialization, migrations, index creation/rebuild, and other setup. It is not acceptable for a supposedly read-only corpus bootstrap. The local adapter must use a consistent read-only SQLite snapshot/handle and must prove the source DB and WAL state are not modified.
- `Store.SearchEvents` can be reused through a `Store` backed by that read-only snapshot DB handle; the evaluator remains independent of SQLite and Provider packages.

Implementation direction: explicitly invoke the local command for one selected workspace; sample only `done` live Jobs with associated SessionEvents; create task-derived query seeds and bounded redacted candidate excerpts from the originating Job plus same-workspace candidate negatives; generate typed synthetic aliases with a separate private source manifest; do not auto-assign relevance labels. A human reviews query wording, minimizes sensitive text, and assigns relevant/partial/hard-negative labels. Convert only reviewed worksheets to the existing typed evaluator JSONL and run the first measured baseline against SessionEvent retrieval. Artifact retrieval quality remains a separate expansion, despite the generic evaluator supporting typed Artifact evidence.

Privacy and operational constraints: local-only, read-only, no Provider calls, no upload, no CI secrets, no repository fixtures, private output directory/files (0700/0600 where supported), no overwrite by default, and no source IDs/paths/payloads in stdout/stderr or aggregate reports. The explicit local command invocation is the user's approval boundary for the selected workspace snapshot; the assistant does not remotely access the user's local database.

Acceptance tests must cover workspace and Job/session scoping, terminal/live/archive filtering, bounded excerpts, redaction, typed alias uniqueness and resolution, missing/wrong-kind/foreign-workspace rejection, read-only source preservation, private output permissions/no-overwrite, and log/report privacy. Until the command is run locally and labels are reviewed, there is no real retrieval-quality baseline; P7-E remains ACTIVE, E3/E4 remain NOT STARTED, production ranking remains unchanged, and the post-P7 architecture review/P8 remain gated.

Documentation commit: `df76b806f27baff913979cb03381d435ba51b515` updates `docs/P7_E_RETRIEVAL_EVALUATION_PLAN.md` with the implementation contract. This master-plan entry records the decision and source evidence; it does not claim the bootstrap command or adapter has been implemented.

## P7-E local bootstrap implementation checkpoint — 2026-12-26

The initial project-owned local corpus bootstrap is implemented on PR #126 (`integration/runtime-artifact-v1-stack`, checkpoint head `f8b2bbb3c6fb0b5c73215ae00e9f16c9b4c8f1a3`): query-only SQLite opening, consistent online snapshot reuse, bounded workspace-scoped candidate discovery, synthetic worksheet aliases plus separate private source manifest, and the `loom memory corpus-bootstrap` CLI. Formatting, `go vet`, and cross-builds passed at the checkpoint; race tests and browser E2E were still in progress, so full CI validation was not yet established.

The implementation does not create relevance labels, convert to the evaluator JSONL, or run a real baseline. The next code slice is the reviewed-worksheet validator/converter and local alias evaluation adapter. User-side action is limited to explicitly invoking the local command against one chosen workspace; no DB upload, Provider call, CI secret, production ranking change, P6/P8 work, merge, or main-branch modification is authorized. P7-E remains ACTIVE; E3/E4 remain NOT STARTED.

## P7-E combined evaluator integration update — 2026-12-26

The evaluator integration now has explicit deterministic coverage for the combined production `Store.Search` path, not only the earlier SessionEvent-only `SearchEvents` path. The new test covers typed Event/Artifact provenance, preservation of all retrieved result positions, and full/partial/hard-negative metric accounting. This is still synthetic integration evidence, not a real labelled quality baseline.

At code head `6cbac9cad377002264631e1173b5fe9d54700035`, exact-head CI run `51910328678` and Executor Host Runtime run `51910328618` are queued/in progress; validation is pending. The parent code head `513b89dd9fddfeabf68bd1711f95b6561eab232c` had both workflows complete successfully. PR #126 and PR #112 remain Draft/Open/unmerged; no merge or main-branch change is authorized.

P7-E1/E2 remain implemented; E3/E4 remain NOT STARTED until the local worksheet is reviewed and labelled and the corpus is explicitly evaluated. No relevance labels are inferred from provenance. Production ranking remains unchanged; no paid Provider or external upload is used. P7 is not accepted, P8 does not start, and the post-P7 architecture review remains gated until P7 completion.



## P7-E validation correction — 2026-12-26

The combined evaluator integration test is present, but the first exact-head Standard CI run on `6cbac9cad377002264631e1173b5fe9d54700035` failed the changed-Go-file `gofmt` gate on one `HardNegativeEvidence` field alignment. Vet, race tests, and command builds were skipped. The matching Executor Host Runtime run passed Linux Bubblewrap and macOS Seatbelt; this does not substitute for Standard CI.

The formatting-only correction is code commit `f92ecade10fd7ee90b3ac8c74266de4fcd91e918`. Its exact-head CI and host-runtime validation are pending. The documentation workflow for the current #112 checkpoint passed. P7-E remains active; no real labelled baseline exists; P7 is not accepted; P8 and the post-P7 architecture review remain gated. Both PRs remain Draft/Open/unmerged and `main` is unchanged.


## P7-E source-identity hardening and validation — 2026-12-26

Code review identified a provenance-integrity gap in the local evaluator adapter: typed Artifact workspace/ref fields were checked, but `MemoryHit.SourceID` was not checked against the canonical Artifact identity; SessionEvent `SourceID` was likewise not checked against `EventID`. Commit `952044d6ae3fe13cee105e7f50403f13d732ea20` adds fail-closed validation for both canonical identity forms and regression tests for valid, mismatched, and foreign-workspace cases.

Exact-head CI/host-runtime checks for `952044d` are pending. Its predecessor `f92ecade` had gofmt, Vet, and all six cross-builds pass; race tests and Chromium E2E were still running when the branch advanced, so no complete CI pass is claimed for that predecessor. A reproducibility audit also found missing dataset/manifest fingerprints and build/runtime metadata, plus the absence of an immutable per-run DB snapshot in `corpus-evaluate`; these remain required before a real labelled baseline can be considered reproducible. P7-E remains active; no labels/baseline exist; P7 is not accepted and P8/post-P7 architecture review remain gated.


## P7-E private-manifest parser hardening — 2026-12-26

The private evaluator manifest parser now rejects duplicate JSON object keys at every nesting level, in addition to unknown fields, invalid UTF-8, oversized input, and trailing values. It reuses the bounded strict JSON decoder in `internal/memoryeval`; regression tests cover duplicate top-level and nested keys. Current code head is `3f5e0442a94e3a0b0c931657495e5a795e8055f0`; exact-head CI and host-runtime validation are pending.


## P7-E reproducibility controls — 2026-12-26

The local evaluator now creates a private, immutable SQLite online-backup snapshot for each run and executes every production `Store.Search` query against that same snapshot. It fingerprints the exact private manifest, anonymous dataset, and evaluation snapshot; reports the corpus generation timestamp, build revision/modified state, Go version, OS/architecture, and retriever protocol version; and bounds manifest/dataset input sizes. The snapshot is temporary and removed after evaluation. The fingerprint identifies the evaluated snapshot; it does not prove that it is byte-identical to the bootstrap-time snapshot. Exact-head code validation for `81bf7d4f3ae4697c4770e5c77760d31a7544038c` is pending. This closes a reproducibility tooling gap, not the human-labelled baseline gate.


## P7-E formatting correction — 2026-12-26

The first evaluator reproducibility metadata/snapshot implementation head `81bf7d4f3ae4697c4770e5c77760d31a7544038c` failed the changed-Go-file formatting gate in two files. No Vet/race/build result is available for that head. Formatting corrections are in code head `00f634405e1796c2c8f2161c55cadad88ed677b7`; exact-head CI and Host Runtime validation are pending. Do not reuse predecessor statuses.


## P7-E metadata formatting correction — 2026-12-26

The `00f6344` exact-head CI run passed formatting in `cmd/loom/main_test.go` but failed on gofmt alignment in `cmd/loom/memory_corpus_eval.go`; downstream Go checks were skipped. The metadata alignment is corrected in code head `f222bdfe3298abc00b637980d6325b433132a851`. Its exact-head CI and Host Runtime validation remain pending. No previous-head pass is reused.


## P7-E CLI integration coverage — 2026-12-26

Added an end-to-end command test for `memory corpus-evaluate`: temporary SQLite source, private manifest, anonymous JSONL, private per-run online-backup snapshot, production search, and private report. Assertions cover metadata fingerprints, absence of private source IDs/query text in the report, and mode-0600 output. Current code head `54aa08cf14e8bbe0e54cd5e6088ff6f2939b2cec` is awaiting exact-head CI and Host Runtime checks. It remains synthetic contract coverage only; no real labels/baseline have been produced.


## P7-E latest formatting correction — 2026-12-26

The CLI integration-test head `54aa08c` failed only the changed-Go-file gofmt gate (one blank line and one constant alignment); Vet/race/build did not run. Corrected in `8de6fa91885cf26c3eb0b0582f790a103e57c1e7`. Exact-head CI and Host Runtime checks are pending; do not reuse prior-head results.


## P7-E exact-head validation checkpoint — 2026-12-26

Current code head `8de6fa91885cf26c3eb0b0582f790a103e57c1e7` passed all exact-head CI and host-runtime checks: Go checks; Chromium browser E2E; PR54/PR106 merge-tree audit; six darwin/linux/windows amd64/arm64 cross-builds; Linux Bubblewrap; macOS Seatbelt. The CLI-level local corpus evaluator test is included in this green head and verifies private snapshot evaluation, report fingerprints/runtime metadata, no private source/query leakage, and mode-0600 report output. Documentation CI on the previous docs head passed; this checkpoint will be validated separately. This remains synthetic contract coverage, not a real labelled baseline. P7-E and P7 remain unaccepted; P8 and post-P7 architecture review remain gated. PR #126 and #112 remain Draft/Open; main unchanged.


## P7-E2 local evaluator and baseline scope

The local corpus bootstrap, annotation worksheet conversion, typed private alias adapter, and evaluator CLI are implemented. The first measured quality baseline remains SessionEvent-only and uses `Store.SearchEvents` by default; `-retriever combined` is a separate opt-in path for mixed SessionEvent + policy-enabled Artifact evidence. The evaluator uses a private immutable SQLite snapshot and records manifest/dataset/snapshot fingerprints plus build/runtime/retriever metadata. Exact-head green status for the preceding CLI adapter is recorded in the P7-E plan; the current retriever-scope correction is being validated separately. No local labelled corpus has been run, so E2 has no real retrieval-quality baseline; E3/E4 remain not started and production ranking remains unchanged.


## P7-E first-baseline retriever selector validation

The first labelled baseline is now explicitly protected as SessionEvent-only by default: `loom memory corpus-evaluate -retriever session_event` calls `Store.SearchEvents`; any Artifact labels in the selected split fail closed. Mixed-source evaluation remains a separate explicit opt-in using `-retriever combined` and production `Store.Search`. Initial formatting-only failures were corrected; current code head `ed0b522be76675ffe53e3b5343e45a22d30c9ae8` is awaiting exact-head CI and Host Runtime validation. No real labels/baseline exist yet.


## P7-E retriever-scope correction — exact-head validation closed (2026-12-26)

PR #126 code head `ed0b522be76675ffe53e3b5343e45a22d30c9ae8` has completed its exact-head validation: Standard CI run `51914129203` passed Go formatting, Vet, full race tests, command builds, Chromium browser E2E, PR54/PR106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds; Host Runtime run `51914129187` passed real Linux Bubblewrap and macOS Seatbelt checks. The first retrieval baseline is now enforced as SessionEvent-only by default (`Store.SearchEvents`); mixed-source `Store.Search` requires explicit `-retriever combined`. Artifact labels in the selected SessionEvent-only split fail closed.

This closes the code/automation validation gate for this selector change, not P7-E acceptance. No local human-labelled corpus or measured quality baseline exists yet. E2 remains active; E3/E4 remain NOT STARTED; production ranking is unchanged. P7 remains unaccepted and P8/post-P7 architecture review remain gated. PR #126 and #112 remain Draft/Open/unmerged; main unchanged. Documentation CI run `51914155387` passed for the preceding docs checkpoint; this update will receive its own docs validation.


## P7-E annotation quality gate clarification (2026-12-26)

A source-level review of the local worksheet generator/converter found that bootstrap candidates are deliberately bounded and provenance-biased (originating-Job SessionEvents, same-workspace other-Job SessionEvents, and repeated policy-enabled Artifact candidates); they are not random samples and provenance is not relevance. The P7-E plan now defines the manual annotation rubric, query rewriting/category/split requirements, `ignore` semantics, split-family contamination precaution, private-data boundary, and pre-baseline label-distribution checks. The converter enforces structural labels, synthetic identity mapping, and source-family isolation across Development/Evaluation splits for query Jobs, SessionEvent owning Jobs, and Artifact identities. It does not yet emit the full annotation-quality report; query/category/split counts, candidate counts, and label distribution remain a manual preflight requirement. No labels are inferred, no production ranking is changed, and no private corpus has been accessed or uploaded. P7-E remains active pending a locally approved and human-reviewed dataset plus measured SessionEvent-only baseline.

## P7-E source-family split isolation — exact-head validation passed (2026-12-26)

PR #126 code head `2df1d6c4f9dcdb75eef0ec0f28de214d69897965` adds fail-closed split-family validation to worksheet conversion. Query Jobs, SessionEvent owning Jobs, and Artifact identities may not appear in both Development and Evaluation; reuse across queries within the same split remains allowed. Regression coverage exercises each family type. Exact-head Standard CI run `51923448799` passed Go checks, race suite, command builds, Chromium E2E, merge-tree audit, and six cross-builds. Host Runtime run `51923448823` passed Bubblewrap and Seatbelt checks.

The prior `9d105d0` CI failure was a test assertion formatting mismatch (compact-vs-indented JSON), not a race failure or evaluator runtime defect; corrected in `d0c5254`. No real labels or quality baseline exist. E2 remains active; E3/E4 not started; ranking unchanged.


## P7-E2 annotation report — exact-head code validation (2026-12-26)

PR #126 code head `b46fd7480db9b80bcc8ea5c2813e727b8a9b2204` passed Standard CI run [51935462714](https://github.com/thkx/loom/actions/runs/51935462714): Go formatting, Vet, full race tests, command builds, Chromium browser E2E, and six platform cross-builds succeeded. The PR54/PR106 merge-tree audit was skipped by workflow conditions. Executor Host Runtime run [51935462690](https://github.com/thkx/loom/actions/runs/51935462690) passed real Linux Bubblewrap; macOS Seatbelt was skipped by workflow conditions.

The local annotation-quality report command `loom memory corpus-report` is implemented. It validates the worksheet using the canonical converter before emitting aggregate-only diagnostics, including query/category/split counts, candidate kind/split counts, label distribution, shared evidence alias statistics, and split-isolation status. It writes a new private `0600` report and refuses overwrite. The report contains no query text, excerpts, workspace IDs, or source IDs. This supersedes the earlier note that these annotation preflight statistics were manual-only.

The initial CI failure on `366aab5` was a synthetic fixture violating the required fully-relevant-label invariant for q2. The fixture was corrected at `b46fd74`; no validator was weakened and no production retrieval/ranking behavior changed.

E2 remains ACTIVE because no local human-reviewed labelled dataset has been run and no real retrieval-quality baseline or miss-category report exists. The report does not infer relevance; semantic labels remain human judgements. The first measured baseline remains SessionEvent-only; combined Artifact evaluation remains explicit opt-in. E3/E4 remain NOT STARTED; production ranking is unchanged; P7 acceptance and post-P7 architecture review remain gated. PR #126 and #112 remain Draft/Open/unmerged; main unchanged.


## E2 controlled-category compatibility correction — 2026-12-26

Exact-head Standard CI run `51938120675` on code SHA `3ef3fb39b0e62a277fac2a2c9bfac346526e084a` failed only in the race-test suite because two existing synthetic integration fixtures use controlled categories `integration` and `literal-technical`, which were omitted when the category allowlist was introduced. The privacy boundary remains necessary: arbitrary category strings are still rejected so aggregate category keys cannot leak query text or identifiers. Code commit `4a00b5ca1235ba1aa5c18375f20f3201c935ea2d` adds those two existing controlled values and explicit acceptance regression coverage; it does not relax the enum to free text or change retrieval/ranking behavior. Exact-head Standard CI and Host Runtime validation for the correction are pending. The failed run's Chromium E2E, six cross-builds, and merge-tree audit passed; Host Runtime run `51938120602` passed both real Linux Bubblewrap and macOS Seatbelt checks for the predecessor SHA.


## P7-E2 controlled-category correction — exact-head validation passed (2026-12-26)

PR #126 code head `4a00b5ca1235ba1aa5c18375f20f3201c935ea2d` has completed exact-head validation. Standard CI run [51939704257](https://github.com/thkx/loom/actions/runs/51939704257) passed Go checks (including the race suite), Chromium browser E2E, PR54/PR106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds. Host Runtime run [51939704267](https://github.com/thkx/loom/actions/runs/51939704267) passed real Linux Bubblewrap and macOS Seatbelt checks.

The correction restores `integration` and `literal-technical` as explicitly controlled query categories used by existing fixtures; arbitrary category strings remain rejected. No production retrieval/ranking behavior changed. The preceding failure on `3ef3fb3` was limited to the race suite's category validation assertions and is superseded by this exact-head green result.

PR #112 documentation head `96125aab424f5ec3ab3601b677fc6be3cfeaa344` also passed Documentation CI [51939722041](https://github.com/thkx/loom/actions/runs/51939722041) and full PR CI [51939725220](https://github.com/thkx/loom/actions/runs/51939725220). Both PRs remain Draft/Open/unmerged; `main` is unchanged.

This closes the automation gate for the category-compatibility correction only. P7-E2 remains ACTIVE: no local human-reviewed corpus or measured retrieval-quality baseline has been produced. E3/E4 remain NOT STARTED; production ranking remains unchanged; P7 acceptance and the post-P7 architecture review remain gated.


## P7-E bootstrap/evaluation snapshot identity binding — validation pending (2026-12-26)

A reproducibility review found that the previous evaluator created a new snapshot from the current mutable database, which could differ from the database snapshot used to generate annotation candidates. The P7-E flow now retains the exact bootstrap SQLite snapshot as a private `source-snapshot.sqlite`, stores its SHA-256 in the private source manifest, and requires the evaluator to verify and open that same snapshot read-only. The snapshot is mode 0600 inside the mode-0700 private corpus directory and contains the selected Loom database; it must remain local and must not be uploaded or committed. A tampered/mismatched snapshot is rejected before retrieval and report creation.

Implementation head: PR #126 `2146196270c18f8d1c31dc861632c959cac720b8`. Exact-head Standard CI and Host Runtime validation are pending. This closes a reproducibility design gap only if the exact-head code gates pass; no human-labelled baseline exists yet. E2 remains ACTIVE; E3/E4 NOT STARTED; no ranking change, no P7 acceptance, no P8 start.


The snapshot binding also has command-level regression coverage for both sides of the contract: bootstrap retains a mode-0600 source snapshot and records its digest; evaluator rejects a tampered snapshot without writing a report. Latest implementation head is `2146196270c18f8d1c31dc861632c959cac720b8`; exact-head Standard CI and Host Runtime remain pending.


The command help/usage synopsis was corrected alongside the implementation: it now requires `-snapshot` and identifies SessionEvent-only as the default baseline, with combined retrieval explicit. Latest code head: `2146196270c18f8d1c31dc861632c959cac720b8`; exact-head validation pending.


## P7-E2 exact-head verification refresh — 2026-12-26

PR #126 code head `2146196270c18f8d1c31dc861632c959cac720b8` passed Standard CI run [51942242656](https://github.com/thkx/loom/actions/runs/51942242656) and Executor Host Runtime run [51942242704](https://github.com/thkx/loom/actions/runs/51942242704). Standard CI completed formatting, Vet, race tests, command builds, Chromium browser E2E, and all six cross-builds. Host Runtime passed real Linux Bubblewrap and macOS Seatbelt. PR #112 head `bab7cee885416483dc0ab52263256ce84a2eeb35` passed Documentation CI [51942266103](https://github.com/thkx/loom/actions/runs/51942266103) and full CI [51942269465](https://github.com/thkx/loom/actions/runs/51942269465).

The bootstrap preserves the exact private database snapshot used to generate the worksheet, and the evaluator verifies its SHA-256 against the private manifest before reading it. The local bootstrap command uses `-db` for the original database; evaluation uses `-snapshot` for the generated immutable snapshot. These are distinct inputs.

This closes the code/automation verification gate only. P7-E2 remains active until a local human-reviewed dataset is evaluated and aggregate-safe real Precision/Recall/MRR plus miss categories are recorded. E3/E4 remain not started; production ranking is unchanged. PR #126/#112 remain Draft/Open/unmerged; main unchanged.


## Offline annotation export download lifecycle follow-up (2026-12-26)

The self-contained annotation page now defers `URL.revokeObjectURL` for the exported worksheet download by one second after the anchor click. Immediate revocation could race browser download consumption. Added a regression assertion that the generated offline page uses deferred revocation. This does not change worksheet format, labels, privacy boundaries, or evaluator semantics.

- Current code head: `3a2d3eca6c2094ff247487cdad8560bc6c479ec3`.
- Exact-head Standard CI run `51947207435`: IN_PROGRESS at this update; merge-tree audit passed, cross-builds and Chromium E2E are running, Go checks queued.
- Exact-head Executor Host Runtime run `51947207486`: IN_PROGRESS; Linux Bubblewrap and macOS Seatbelt jobs running.
- No prior-head validation is reused. PR #126 remains Draft/Open/unmerged; main unchanged.


## P7-E annotation export hardening — exact-head validation closed (2026-12-26)

PR #126 code head `3a2d3eca6c2094ff247487cdad8560bc6c479ec3` passed exact-head Standard CI run [51947207435](https://github.com/thkx/loom/actions/runs/51947207435): Go formatting, Vet, full race tests, command builds, Chromium browser E2E, PR54/PR106 merge-tree audit, and all six Linux/macOS/Windows amd64/arm64 cross-builds succeeded. Executor Host Runtime run [51947207486](https://github.com/thkx/loom/actions/runs/51947207486) passed real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks.

The annotation worksheet export now defers object-URL revocation for one second after the download click, with a regression assertion in the generated offline page test. This is a narrow browser download-lifecycle hardening change; it does not alter annotation semantics, source privacy, evaluator behavior, or production retrieval/ranking.

PR #112 documentation head `f09f0dc13be7e528c2f372432c84a6eddf563b9e` passed Documentation CI run [51947293344](https://github.com/thkx/loom/actions/runs/51947293344) and full PR CI run [51947298626](https://github.com/thkx/loom/actions/runs/51947298626).

This closes the exact-head automation gate for the export hardening only. P7-E2 remains ACTIVE: no local human-reviewed corpus or measured real retrieval-quality baseline has been produced. E3/E4 remain NOT STARTED; production ranking remains unchanged. P7 acceptance and the post-P7 architecture review remain gated. PR #126 and #112 remain Draft/Open/unmerged; `main` is unchanged.


## Documentation checkpoint CI completed (2026-12-26)

PR #112 documentation head `44ba7a47a395b01a0b1ad63baf6041c1550659b8` passed Documentation CI [51947843953](https://github.com/thkx/loom/actions/runs/51947843953) and full PR CI [51947850341](https://github.com/thkx/loom/actions/runs/51947850341). The full workflow completed Go checks, Chromium browser E2E, and all six Linux/macOS/Windows amd64/arm64 cross-build jobs successfully. This is exact-head evidence for the current documentation commit.

The code candidate remains PR #126 head `3a2d3eca6c2094ff247487cdad8560bc6c479ec3`, with Standard CI [51947207435](https://github.com/thkx/loom/actions/runs/51947207435) and Executor Host Runtime [51947207486](https://github.com/thkx/loom/actions/runs/51947207486) both SUCCESS. The annotation export URL lifecycle hardening is validated; no annotation semantics or production retrieval ranking changed.

P7-E2 remains ACTIVE until a real local human-reviewed corpus has been evaluated and its aggregate-safe retrieval metrics/miss categories recorded. E3/E4 remain NOT STARTED. P7 acceptance and post-P7 architecture review remain gated. PR #112/#126 remain Draft/Open/unmerged; `main` unchanged.


## P7-E unjudged retrieval coverage diagnostic — implementation and validation pending (2026-12-26)

A review of the bounded annotation candidate protocol found that the evaluator could return evidence outside the worksheet's judged candidate set. Those results were scored under the existing fixed-cutoff Precision@K denominator but were not separately visible from judged non-relevant outcomes. Added per-query `UnjudgedHitsAt` and macro-averaged `MacroUnjudgedHitsAt` diagnostics. Unjudged means the retrieved identity is absent from the fully relevant, partially relevant, and hard-negative label sets; explicit `ignore`, unlabelled candidates, and retrieved items outside the candidate worksheet all remain unjudged, not human negatives.

This is a diagnostic only. Precision/Recall/MRR semantics, retriever implementation, production ranking, and source privacy are unchanged. A high unjudged count signals that the measured precision is assessment-incomplete and that candidate coverage should be expanded before making ranking decisions.

- Code head: `ee9757534724cc0e8af84b32db27bde139d8eb51` (formatting correction; supersedes `84bb3ca566a7d952dce29a4475cdbd22f71c852a`).
- The first exact-head Standard CI attempts (`51948667082`, `51948672681`) caught only gofmt alignment in the newly added metric fields; Vet/race/build steps were skipped on those attempts. The formatting-only correction is now included in `ee9757534724cc0e8af84b32db27bde139d8eb51`; new exact-head Standard CI runs `51948804130` and `51948808264` are pending.
- Executor Host Runtime runs `51948667067` and `51948672719` passed Linux Bubblewrap; macOS Seatbelt was skipped by workflow conditions because this change does not touch executor/runtime code. New exact-head Host Runtime runs `51948804097` and `51948808280` are pending/running (Linux Bubblewrap; Seatbelt is conditional).
- No prior-head validation is reused. P7-E2 remains active pending a local human-reviewed corpus and measured baseline. E3/E4 remain not started; production ranking unchanged.

## P7-E2 unjudged-metric validation follow-up (2026-12-26)

- Code branch `integration/runtime-artifact-v1-stack` latest head: `3dbaac15409e56d046c12a7074e0342d54bac962`.
- The unjudged-result diagnostic remains evaluation-only: it does not change retrieval ranking, label semantics, or production behavior.
- PR merge-view CI for predecessor `ee9757534724cc0e8af84b32db27bde139d8eb51` exposed a gofmt alignment issue in `internal/memoryeval/metrics_test.go` that the direct-push run did not expose. Corrected in `3dbaac15409e56d046c12a7074e0342d54bac962`; all validation must be rerun against this exact head.
- Added aggregate-level regression coverage for macro-averaged unjudged counts and rejection of negative unjudged counts. The prior `3dbaac15409e56d046c12a7074e0342d54bac962` validation is superseded; rerun all checks against the new head `3dbaac15409e56d046c12a7074e0342d54bac962`.
- Previous-head Linux Bubblewrap acceptance passed; the macOS Seatbelt job was skipped/queued in that attempt and is not counted as a pass for the new head.
- Documentation CI for the prior docs head `c48c19e29feef44d2d76fa3a5d792ea09b812f49` passed. The current docs update will trigger its own exact-head checks.
- P7-E2 remains incomplete until a real locally sourced, human-reviewed corpus and measured retrieval baseline exist. No synthetic labels are substituted. P7-E3/E4 remain NOT STARTED; production ranking remains unchanged.


## P7-E local corpus preparation command consolidation — implementation and validation pending (2026-12-26)

PR #126 adds `loom memory corpus-prepare` to combine the existing workspace-scoped, read-only corpus bootstrap with generation of the self-contained offline annotation page. It retains the existing bootstrap flags and no-overwrite behavior; one invocation creates the private SQLite source snapshot, anonymous worksheet, private source manifest, and `annotate.html` in the requested new output directory. The existing `corpus-bootstrap` and `corpus-annotate` commands remain available independently.

A CLI integration test covers the combined workflow, private directory/file permissions, worksheet/page source-identity privacy, and refusal to overwrite an existing output directory. Implementation commit: `597841a2e6549a8c4be2c20447c3da524010b70b`. Exact-head Standard CI runs `51955676073` and `51955680239` are still in progress; Executor Host Runtime run `51955676182` passed Linux Bubblewrap, while macOS Seatbelt was skipped because this change does not touch executor/runtime code. No local Go test is claimed outside CI.

This reduces the local preparation workflow by one CLI invocation only. It does not create relevance labels, infer semantic relevance, run the evaluator, or establish a real retrieval-quality baseline. P7-E2 remains ACTIVE pending local human-reviewed labels and measured SessionEvent-only metrics/miss analysis; E3/E4 remain NOT STARTED; production ranking is unchanged. PR #112/#126 remain Draft/Open/unmerged; `main` is unchanged.


## P7-E corpus preparation exact-head validation (2026-12-26)

PR #126 code head `597841a2e6549a8c4be2c20447c3da524010b70b` passed both exact-head Standard CI runs `51955676073` and `51955680239` (all 9 jobs successful, including Go formatting/Vet/race suite, command builds, Chromium browser E2E, merge-tree audit, and six cross-builds). Executor Host Runtime run `51955676182` passed Linux Bubblewrap. The macOS Seatbelt job in Host Runtime run `51955680255` was cancelled; it has been explicitly re-run as job `160647969720` and is queued at this update. This is not recorded as a Seatbelt pass until the rerun completes successfully.

PR #112 documentation head `b9318e7f9197424839de9bfbf9e5e973d569a17a` passed Documentation CI `51955845541` and full CI `51955851515`. `loom memory corpus-prepare` is therefore Standard-CI validated at the exact code head; macOS host-runtime validation remains pending. No local Go test execution is claimed. P7-E2 remains active pending the private local human-reviewed corpus, measured SessionEvent-only baseline, and miss analysis; E3/E4 remain not started and production ranking remains unchanged. PR #112/#126 remain Draft/Open/unmerged; `main` is unchanged.

## Authoritative runtime and documentation checkpoint — 2026-12-27

This section supersedes stale exact-head notes above when they describe an earlier PR #126 or PR #112 head. Historical CI entries remain historical records.

### Current heads and branch roles

- PR #126 code line: `integration/runtime-artifact-v1-stack` @ `d9b43902006bc0b553cc4766ba3d3ce27aca1270`. Exact-head Standard CI `52083045240` and Executor Host Runtime `52083045233` both passed.
- PR #112 documentation line: `docs/loom-master-plan`; the pre-checkpoint head was `480267376b96050af7e1a4713a9df584610b0f66`, with PR CI `52083134920` passing. This checkpoint updates the document itself; the next resulting commit becomes the new documentation head.
- Both PRs remain Draft/Open/unmerged; `main` is unchanged. No merge authorization is implied.
- PR #126 is the sole active code integration baseline. PR #112 is its planning, architecture, audit, and acceptance-governance companion; it must describe the code baseline rather than define a competing implementation line.

### Product objective

Loom is an **Autonomous Engineering Workspace**. The independent AI Agent Harness / Runtime is its core technical foundation. The acceptance standard is the complete engineering workflow: understand the goal and project context, plan and delegate, execute in isolated workspaces, preserve durable state and evidence, handle failures/interruption/recovery, validate, and deliver inspectable, traceable results. Do not narrow the product to a Runtime, or broaden this roadmap into a generic personal assistant.

### Real Provider and safety acceptance

Using a configured OpenAI-compatible Provider, an isolated temporary Git workspace, and a separate SQLite database, the runtime completed real Parent/Child delegation, `read_file`, Artifact capture, durable Job/Session Event/Tool/Trace persistence, interruption, and Resume/recovery. The final Parent and both Child Jobs reached `done`.

A controlled approval-gated `write_file` was then verified: the operation remained pending until approval, executed after approval, and the Job completed. A real `run_command` wrote a marker before the Loom process was interrupted; Resume detected the unknown tool outcome and refused automatic retry, while the marker remained. This proves the tested local safety contract, not generic reconciliation for arbitrary production external systems. No project source files were sent to the Provider.

### Current remaining gates

- Artifact lifecycle: automated SQLite coverage passed, but concurrent-write and real filesystem fault injection remain open.
- P7-E2: the local corpus workflow completed on one query and three candidates; labels were assistant first-pass labels, not human ground truth. Human review, representative sample expansion, measured retrieval metrics, and miss analysis remain required. Production ranking remains unchanged.
- Observability: decision, plan revision, recovery, phase timing, and parent/child fact-chain presentation remain incomplete.
- Productization: team profile, process/WASM plugin isolation, deployment, and operational logging remain open.
- Production external-system reconciliation remains a separate acceptance scope.

P5 (Autonomous Engineering Workspace) remains user-accepted. P6 (Dynamic Multi-Agent Collaboration) remains proposal-only and is not authorized for implementation. P7 remains active. Do not advance P8 or equate green CI with product acceptance.
