# Multi-Agent Runtime V1: Execution and Recovery Contract

Status: implementation design for the integration branch; not an acceptance claim.

## Goal

Close the parent-Agent -> durable child tasks -> parent-Agent loop using the existing session, event-log, DAG, and SQLite foundations. This is a single-parent, single-level delegation MVP. It is not multi-user collaboration, recursive delegation, or a distributed runner.

## Non-negotiable semantics

1. The parent decides whether delegation is useful and chooses the task decomposition, task count, dependencies, and registered Agent assignments.
2. Task count is dynamic. Runtime configuration supplies the V1 safety budgets (maximum tasks per invocation and maximum concurrent children); these are resource guards, not a product-defined fixed Agent count. Per-task cost budgets and context-reference resolution are not supported in V1 and are rejected rather than silently ignored.
3. Validate every assigned Agent against registered Agent definitions before persisting or launching work. A child receives only tools in its AgentDef allowlist. Parent-only delegation capability is never inherited.
4. Persist the complete plan and stable child Job IDs before launching any child. The identity key is (parent Job ID, model ToolCallID, task ID).
5. Child Jobs inherit the parent workspace identity. Child execution records and terminal reports outlive ephemeral Agent instances.
6. A terminal child Job is never rerun merely because its delegation report was not persisted. Reconstruct the report from its durable JobResult and persist it.
7. The parent owns acceptance. A child report marked completed is evidence, not proof that the overall user goal is complete.

## Execution shape

The parent conversation currently reuses the existing durable single-Agent Job and session event-log lifecycle, with its Agent definition persisted on the Job. Resume restores that same Agent and session history. This avoids introducing a second parent lifecycle or storing a synthetic DAG step when the parent has no actual DAG work.

A parent-only `delegate_tasks` tool receives a versioned Plan. Its ToolCallID and parent Job ID come from trusted context, never from model arguments. The runtime validates the plan and budgets, atomically persists it, then schedules ready tasks. Each child is a separate durable Job with its own session/event log. The parent receives ordered structured reports and continues its own ReAct loop to inspect, request follow-up work, or deliver the final result.

The child scheduler must respect dependency edges and a configurable concurrency budget. It may execute a ready wave concurrently and wait before opening the next wave. The number of tasks is not inferred from the concurrency limit: a plan may contain more tasks than can run simultaneously.

## Critical crash window: delegation tool attempt vs child execution

The generic session replay path deliberately blocks when a tool-attempt-start event has no durable result. That is correct for arbitrary side-effecting tools, but a naive `delegate_tasks` implementation would become unrecoverable if the process crashed after persisting/launching children but before the tool result was logged.

Delegation therefore needs a narrow, evidence-based recovery adapter before generic parent-session replay:

- Locate the unresolved `delegate_tasks` attempt by the parent session and ToolCallID.
- Load the durable plan and child execution records for that exact identity.
- For each child, reuse its stable Job ID. If the Job is terminal, read and validate its durable JobResult and reconstruct the immutable child report; do not rerun it.
- If a child is still running or was left planned, resume/reconcile that child according to its own durable event log and Job state. If a child has an unknown tool side effect, keep the execution non-terminal and return a recovery-blocking error; do not persist a terminal `blocked` report or silently retry it. The operator must reconcile the child Job's own event log before that same child Job can resume.
- Only when every task has a durable terminal report may the adapter append a completed tool-result reconciliation event containing the deterministic parent-facing report payload. Generic event replay can then safely continue.
- If no plan exists for the ToolCallID, there is evidence the delegation tool did not reach plan persistence; it can be reconciled as not executed. If a plan exists but child state is incomplete or ambiguous, do not fabricate success.

This is intentionally narrower than weakening generic replay rules. Other tools retain their existing fail-closed behavior.

## Resume and user steering

- Parent Resume restores the persisted single-Agent identity, runs delegation recovery first, then performs ordinary event-log replay.
- Child Resume uses the same stable child Job ID and workspace identity.
- Operator reconciliation supports both DAG step sessions and single-Agent Job sessions (selected as `main` by the CLI). A child with an unknown side-effect outcome remains non-terminal; the parent resume error identifies the child Job ID, after which the operator can run `loom reconcile <child_job_id> main list`, reconcile the reported tool call, and resume the parent again.
- Parent user input is delivered to the parent `main` session Inbox. It must not be confused with ordinary DAG step-reset steering.
- Child task progress is reported to the parent through durable reports, not by sharing child session objects or mutable in-memory state.

## Validation gates

Before calling the runtime complete, tests must cover:

- A simple task that does not delegate.
- A dynamic plan with independent and dependent tasks, including more tasks than the concurrency budget.
- Unknown Agent, disallowed tool, invalid dependency, duplicate ID, and budget rejection before any child launch.
- Idempotent duplicate ToolCallID invocation returning the original child identities.
- Crash after plan persistence, after child Job creation, after child terminal JobEnd but before report persistence, and after all reports but before parent tool-result persistence.
- Recovery of terminal children without rerunning them.
- A child with an unknown external tool outcome remaining non-terminal and preventing parent completion until operator reconciliation.
- Parent Resume and parent Inbox steering.
- Exact-head CI plus a real-model end-to-end acceptance run.

CI success alone is not real-model acceptance.


## Integration status (2026-12-16)

The integration branch now has a passing scripted OpenAI-compatible HTTP adapter acceptance test:

- `TestRunTaskUsesOpenAICompatibleProviderForMultiAgentDelegation` exercises the real OpenAI-compatible HTTP adapter, router, parent Agent, invocation-scoped `delegate_tasks` tool, SQLite-backed delegation runtime, and two child Agents.
- The test verifies the parent-only capability is present on the parent request and absent from child requests; both child reports return through the parent tool transcript; and the parent Job, child Jobs, and completed reports are durable.
- The test server is a local scripted HTTP server. It validates request/response wire behavior and runtime integration, **not** a live external model/provider.
- Exact-head validation for integration commit `d72bf1584456b1ccf6880593bf26e088d435684d` passed:
  - Standard CI: https://github.com/thkx/loom/actions/runs/49806860629
  - Executor Host Runtime (Linux Bubblewrap and macOS Seatbelt): https://github.com/thkx/loom/actions/runs/49806860696

Existing delegation runtime tests additionally cover bounded parallel waves, partial-wave resume without rerunning completed children, stable child identity, dependency blocking, and cancellation boundaries. These deterministic tests are not a substitute for process-kill acceptance against an external side-effecting tool.

### Remaining acceptance work

- [ ] Live external-provider parent -> child -> parent acceptance using an explicitly configured provider/model.
- [ ] Process-kill/restart acceptance at the child JobEnd-before-report-persistence and all-reports-before-parent-tool-result windows.
- [ ] Real side-effecting child tool interruption: prove unknown outcomes remain unresolved until operator reconciliation, then resume the same stable child Job.
- [ ] Parent Resume end-to-end after an interrupted delegation, including reconstruction of the parent-facing report transcript.
- [ ] Final P0 source-branch semantic coverage audit and P1 real side-effect recovery acceptance.

Do not describe Multi-Agent Runtime V1 as fully accepted until these remaining gates are closed. The current result is a passing scripted HTTP/runtime integration gate plus deterministic recovery-unit coverage.


## Recovery acceptance review (2026-12-16, exact branch refresh)

The current PR head is `fad30e61e0605bc85f7a03d5a5f6bc57d0212d85`. This is a documentation-only commit whose parent code head is `d72bf1584456b1ccf6880593bf26e088d435684d`; no production or test source changed in the documentation commit.

Exact-current-head workflows completed successfully:
- Standard CI run `49807589543`: SUCCESS.
- Executor Host Runtime run `49807589561`: SUCCESS (Linux Bubblewrap and macOS Seatbelt).

A source-level review of `resumeSingleAgent`, `reconcileDelegationAttempts`, `Runtime.Execute`, and the scripted HTTP acceptance test confirms the recovery implementation has a narrow evidence boundary: only an unresolved `delegate_tasks` call is reconciled from its durable plan/executions; other unknown tool outcomes still fail closed. Terminal child JobResults can reconstruct a missing delegation report, and a child with an unresolved tool attempt remains non-terminal until its own event log is reconciled.

The current scripted HTTP test covers the uninterrupted parent -> two children -> parent path. It does **not** simulate process termination or invoke Parent Resume after a partially persisted delegation. The existing scheduler unit tests cover partial-wave resume, but do not prove the App/SQLite/EventLog crash windows end to end. This remains a concrete acceptance gap, not a known production defect.

Next recovery tests should use a real temporary SQLite store and durable EventLog rows, with stable parent/child Job IDs, and independently construct these states:
1. Child JobResult is terminal while its delegation execution has no report; Parent Resume must reconstruct and persist the report without another child model call.
2. All child reports are durable while the parent `delegate_tasks` attempt has no tool-result/reconciliation event; Parent Resume must append the structured parent-facing result and continue without rerunning terminal children.
3. A child has an unresolved side-effecting tool attempt; Parent Resume must remain blocked, operator reconciliation must resolve that child event, and a subsequent Resume must reuse the same child Job ID.

These tests should be added at the App/SQLite acceptance boundary. Do not change production recovery code unless a test demonstrates a reproducible invariant violation. Live external-provider and real side-effecting-tool acceptance remain separate gates.


## Exact-head refresh after recovery review (2026-12-16)

The current PR #126 head is `ef09f6be127496dd61a64aa3c2e4dd8cb03fe967`. This is a documentation-only commit; its parent code head is `d72bf1584456b1ccf6880593bf26e088d435684d`. The earlier subsection above naming `fad30e61` as current is historical and superseded by this refresh.

- Standard CI run `49808886980`: SUCCESS on exact head `ef09f6b`.
- Executor Host Runtime run `49808886812`: Linux Bubblewrap SUCCESS; macOS Seatbelt was CANCELLED by the runner, so the aggregate run initially reported failure. The cancelled Seatbelt job was explicitly re-run; its result is pending. This is not evidence of a Seatbelt code failure.
- Source review confirms the current App-level recovery path is present, but the checked-in OpenAI-compatible acceptance test exercises only uninterrupted execution. No App + SQLite + EventLog process-kill acceptance test has yet been added. The three crash-window tests listed above remain open.
- No production change was made during this refresh. The next implementation step remains the first App/SQLite recovery test, beginning with terminal Child JobResult present but delegation report absent, then the parent tool-result gap and unresolved child side-effect case.

## Recovery test inventory refresh (2026-12-16, exact PR head)

The current PR #126 head is `44ab358ab076c81a7a0056ad17ec4715852b67c2` (Draft/Open/unmerged; 290 commits, 101 changed files; base `test/executor-host-runtime-acceptance`). Exact-head workflows are green:
- Standard CI run `49812139691`: SUCCESS.
- Executor Host Runtime run `49812139733`: SUCCESS (Linux Bubblewrap and macOS Seatbelt).

A targeted source/test inventory found that the first App/SQLite recovery seam already exists in `plugins/orchestrate/loop/app_delegation_completed_child_recovery_test.go` as `TestRecoverCompletedChildJobBeforeDelegationReportPersistence`. It seeds a real temporary SQLite parent/child state with a terminal child JobResult and a missing delegation report, injects failure when the parent reconciliation event is appended, constructs a replacement App, and verifies report reconstruction, stable child-job reuse, no duplicate reconciliation on a second pass, and successful event replay. This closes the narrow App/reconcile + SQLite recovery test for the terminal-child/report gap; it is not a process-kill test and does not call the public Parent `Resume` entry point.

The test also exercises the adjacent all-reports-durable / parent-reconciliation-event-missing window by rejecting the parent reconciliation append and recovering it from a fresh App. It does not run the full provider-backed Parent ReAct loop after Resume, nor prove that a child model/tool invocation is not repeated through a real process restart.

Updated acceptance status:
- [x] App/SQLite recovery seam: terminal Child JobResult -> missing delegation report -> replacement App reconstructs report without creating another child Job.
- [x] App/SQLite recovery seam: durable child report(s) -> failed parent reconciliation append -> replacement App persists the parent-facing structured tool result.
- [ ] Public Parent `Resume` end-to-end after interrupted delegation, including reconstructed parent transcript and continued Parent model call.
- [ ] Child unresolved side-effect attempt across process restart, operator reconciliation, and resume of the same stable Child Job ID.
- [ ] Live external-provider Parent -> Child -> Parent acceptance and final P0/P1 audits.

No production code change was justified by this review. The next code acceptance target is the public Parent `Resume` path over the same durable fixture, followed by the unresolved-child-side-effect path. Do not equate the passing scripted HTTP test or these deterministic SQLite recovery tests with live-provider/process-kill acceptance.

## Public Parent Resume acceptance test added (2026-12-16)

Added `plugins/orchestrate/loop/app_delegation_parent_resume_acceptance_test.go` with `TestParentResumeReconcilesDelegationAndContinuesParent`. Unlike the lower-level reconciliation tests, this fixture calls the public `App.Resume` entry point against a real temporary SQLite store and a local scripted OpenAI-compatible HTTP server. It seeds a running parent, a durable delegation plan, a stable terminal child JobResult, and an unresolved parent `delegate_tasks` attempt with no child report.

The acceptance assertions require Resume to reconstruct the child report before parent replay, send the structured report back to the parent model, continue the parent turn to a final answer, mark the parent Job done, preserve the original child Job ID, and make zero child model calls / create no replacement child Job. The test is deterministic and exercises the public Resume + SQLite + EventLog + OpenAI-compatible adapter path; it is not live external-provider acceptance or an OS-level process-kill test. CI for the new test commit is pending at the time of this note.


## Cross-process child side-effect recovery acceptance (2026-12-17)

Added `TestDelegationUnknownToolOutcomeReconcilesAndResumesSameChildAcrossProcesses` in `plugins/orchestrate/loop/app_delegation_cross_process_test.go`. The test uses four independent subprocess phases over a durable temporary SQLite fixture:

1. Seed the parent/child delegation, start a child model/tool attempt, write a local marker representing an irreversible side effect, then exit without recording a tool result or JobEnd.
2. Attempt public Parent `App.Resume`; require it to fail closed with `session.ErrToolOutcomeUnknown`, and verify the child attempt remains unresolved and the marker is unchanged.
3. Reconcile that exact child tool attempt through the public App API, then resume the same child Job ID through a local scripted OpenAI-compatible HTTP server. Verify the child continues once and does not repeat the marker effect.
4. Resume the parent through the public App API and verify it receives the reconstructed child report and completes.

The final assertions require both Jobs to be done, exactly two Jobs total, one completed delegation execution retaining the original child Job ID, and the side-effect marker to remain exactly one write. This is process-boundary recovery acceptance with a local marker and scripted HTTP provider; it is **not** a live external-provider test or proof against a real remote side-effecting service.

Exact-head standard CI for `4c169aedc2d6dcdb6d1be4b251ceb5460ca73dfd` passed: Go formatting, Vet, race tests, command builds, Chromium browser E2E, all six cross-build targets, and the read-only PR54/PR106 merge-tree audit. Linux Bubblewrap runtime acceptance also passed. The macOS Seatbelt job in the corresponding Host Runtime run was cancelled by the runner. Two targeted attempts were also cancelled before producing test logs; these were inconclusive (neither pass nor code failure). A third targeted retry, job `153878741693`, completed successfully, including `Verify real Seatbelt isolation and cancellation`. The Linux Bubblewrap job `153878743309` also completed successfully. Both host-runtime isolation jobs are now green for this code head.

Updated acceptance status:
- [x] Public Parent Resume reconstructs a missing report from a terminal child JobResult and continues the parent turn.
- [x] Cross-process unknown child tool outcome remains blocked until operator reconciliation; the same child Job resumes without repeating the local marker effect; Parent Resume then completes.
- [ ] Live external-provider Parent -> Child -> Parent acceptance.
- [ ] Real remote side-effecting-tool interruption/reconciliation acceptance; local marker coverage is not a substitute.
- [ ] Final P0 historical source-branch semantic coverage audit and P1 real side-effect recovery audit.

The Multi-Agent Runtime remains an integration candidate, not fully accepted. No production runtime code was changed by this test-only acceptance increment.


## Host Runtime retry resolved (2026-12-17)

For Standard CI code head `4c169aedc2d6dcdb6d1be4b251ceb5460ca73dfd`, the previously inconclusive macOS Seatbelt check was retried a third time. Host Runtime run `49843896057` now has both jobs completed successfully: macOS Seatbelt job `153878741693` and Linux Bubblewrap job `153878743309`. The Seatbelt isolation/cancellation step itself completed successfully. This resolves the runner-cancellation uncertainty for this code head; it does not establish live external-provider or real remote side-effecting-service acceptance. The later branch commits `a53b151` and `ddac543` are documentation-only.

## Historical source-branch semantic coverage audit (2026-12-17)

The PR #126 integration candidate was compared against the two historical source branches used by its read-only merge-tree audit:

- PR #106 head `74d05b71c234452317ae533423a0d18894caba72` is an ancestor of the integration candidate; the candidate is 331 commits ahead and 0 commits behind. No source-only commit gap was found for this branch.
- PR #54 head `158c74cd2254358f90f14c7b26f0dd72aef8ec6b` is not an ancestor of the candidate: the branch has 21 source-only commits. A commit-graph gap alone does not prove code loss, so the 21 commits and their affected files were reviewed semantically rather than cherry-picked.

The 21 PR #54-only commits fall into three behavior groups:

1. **Resume ownership and terminal-state safety** — verify workspace ownership before any recovery mutation; preserve completed/cancelled Job terminal states. Current equivalents are in `App.Resume`, with regression tests `TestResumeRejectsForeignWorkspaceBeforeRecoveryMutation`, `TestResumeCompletedDAGReturnsDurableResultWithoutReexecution`, and `TestResumeCancelledJobDoesNotRestartIt`.
2. **Steer/reset concurrency and durability** — reject resets that affect running steps; persist reset state atomically; prevent stale Ready snapshots from claiming invalid work; serialize Steer against completion/replan; preserve reset state if persistence fails. The current implementation uses the stronger `ResetPersistently` / `StartStep` / `TransitionAtGeneration` / `FinishIfDone` path. Regression coverage includes `TestSteerDAGRejectsResetWhenAffectedStepIsRunning`, `TestSteerDAGPersistsResetAtomically`, `TestSteerDAGPersistenceFailureRollsBackMemoryAndDatabase`, `TestSteerRejectsWhileAgentCallIsInFlight`, `TestBeginDAGReplanDetectsSteerThatWonFirst`, and the DAG completion/reset barrier tests.
3. **Generation isolation across replan and recovery** — prevent old session history or late execution results from contaminating a reset/reintroduced Step; preserve generation high-water marks; reconcile unknown attempts against the generation that actually produced them. Current equivalents include SQLite's generation ledger, generation-scoped `SessionIDForStep`, and `recoveryEventGeneration`. Regression coverage includes `TestSavePlanPreservesGenerationWhenStepIDIsRemovedAndReintroduced`, `TestStepSessionIDIsGenerationScopedAndLegacyCompatible`, `TestResolveToolAttemptUsesPriorGenerationAfterSteer`, `TestLateUnknownExecutionBlocksSteeredGeneration`, `TestLateSuccessfulExecutionCannotOverwriteSteeredGeneration`, `TestLateGenericErrorBlocksSteeredGeneration`, and `TestPersistPlanReloadsDurableGenerationAfterReplan`.

Review of the current implementations in `plugins/orchestrate/dag/dag.go`, `plugins/orchestrate/loop/app.go`, `plugins/orchestrate/loop/app_reconcile.go`, and `plugins/store/sqlite/store.go` found the source-branch invariants represented by the current, stricter implementation and regression suite. No missing behavior was identified that justifies cherry-picking the 21 historical commits. This is semantic supersession, not commit ancestry.

P0 source-branch semantic coverage for PR #54 and PR #106 is closed. The original PRs remain untouched; this audit does not merge, close, retarget, or delete either source PR/branch.

Updated acceptance status:
- [x] P0 historical source-branch semantic coverage audit for PR #54 and PR #106.
- [ ] P1 live external-provider Parent -> Child -> Parent acceptance and real remote side-effect interruption/reconciliation audit.


## P1 external side-effect boundary audit (2026-12-17)

The current tool boundary provides useful local evidence but does not yet provide a universal remote idempotency/reconciliation protocol:

- Before calling a tool function, `kernel/session.Agent.execToolWithValidator` persists `tool_attempt_started` with the model ToolCallID, tool name/arguments, and the tool's declared `Idempotent` / `Irreversible` metadata. Failure to persist the start event prevents invocation.
- The tool function receives trusted JobID and ToolCallID context (`api.JobIDFrom` / `api.ToolCallIDFrom`). This lets a concrete integration derive a provider-specific idempotency key when the remote API supports one.
- If the function returns an error, panics, or its outcome cannot be durably recorded, replay remains fail-closed and requires explicit operator reconciliation. The `Idempotent` declaration is metadata, not proof that a remote service deduplicated the request; Loom deliberately does not infer a safe retry from that flag.
- The current public reconciliation path records an operator's verified `completed` or `not_executed` decision in the local EventLog. It does not query a remote provider to discover the authoritative outcome.

Therefore the local marker/subprocess acceptance proves that Loom does not repeat the tested local side effect after reconciliation; it does not prove at-most-once behavior against a real remote service. No provider credentials or concrete remote side-effecting integration are configured in this acceptance environment, so no live-provider claim is made.

A further identity-scope check is required before implementing the first provider adapter:

- The ToolCallID is supplied by the model response and is not globally unique across all sessions/generations of a Job. The durable event stream is scoped by a session ID, which can differ across DAG steps/generations.
- The tool context now exposes all three values: `api.JobIDFrom`, `api.SessionIDFrom`, and `api.ToolCallIDFrom`. `kernel/session.Agent.execToolWithValidator` propagates the current durable session ID from the Session used by the event log.
- Regression `TestExecToolPropagatesJobAndToolCallIdentity` now runs two generation-scoped sessions under the same Job while deliberately reusing the same model ToolCallID; it asserts the tool receives distinct session IDs and the unchanged ToolCallID. This establishes the local identity inputs needed for a provider key, not provider-side idempotency itself.
- A concrete provider adapter should derive its stable key from the complete invocation scope (at minimum JobID + SessionID + ToolCallID, with workspace/provider operation context where required). The tuple must remain unchanged on Resume for the same invocation and differ for distinct session generations. Provider acceptance must still prove duplicate requests map to one remote operation.

P1 remains open for two concrete gates:
1. A real tool integration with a provider-supported idempotency key derived from a stable Loom invocation identity, plus tests proving duplicate requests map to one remote operation.
2. A provider-specific outcome lookup/reconciliation test covering interruption after the remote operation succeeds but before Loom durably records the result.

Do not add a generic automatic retry based only on `Tool.Idempotent`. Keep the current fail-closed/manual-reconciliation behavior until a concrete provider contract and acceptance test prove a safe alternative.


## P2 Memory / Artifact lifecycle audit pointer (2026-12-17)

The first pass of the P2 lifecycle audit is recorded in `docs/MEMORY_RAW_RAG.md`, section 6.3. Artifact V4 capture/export/import, provenance closure, opt-in Artifact Memory indexing, revocation, workspace-scoped search, and session-event prune invariants were reviewed against their implementation and regression tests. No confirmed defect justified a production-code change. P2 remains open for raw database/WAL/backup/export encryption and key lifecycle, broader retention and workspace-erasure orchestration, external-copy deletion responsibility, and workspace identity rebind after moving a directory. Artifact V4 support is not equivalent to complete data governance.


## Exact-head integration verification refresh (2026-12-17)

The current PR #126 integration candidate head is `c55ddd52e698f14873be341db0a035c69d36eeef` (Draft/Open/unmerged; 320 commits, 104 changed files; base remains `test/executor-host-runtime-acceptance`).

Both workflows completed successfully on this exact head:

- Standard CI run `49950822650`: SUCCESS — PR54/PR106 merge-tree audit, Go checks (including race), Chromium browser E2E, and Windows AMD64/ARM64, Linux AMD64/ARM64, Darwin AMD64/ARM64 cross-builds.
- Executor Host Runtime run `49950822630`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt runtime acceptance.

The SQLite permission acceptance added in this increment verifies the enforced Unix-like main database file mode (0600) and confirms WAL/SHM sidecars are created. It deliberately does not assert owner-only sidecar permissions: under the default CI umask, WAL/SHM were observed as 0644. `plugins/store/sqlite/store.go` chmods the main database file after schema initialization but does not currently secure runtime-created sidecars. Sensitive deployments must keep the database and its sidecars in a private parent directory; this is an operational mitigation, not a code-level sidecar permission guarantee or at-rest encryption.

The task-derived Memory retrieval tests in `plugins/store/sqlite/memory_retrieval_eval_test.go` and `memory_mixed_retrieval_eval_test.go` are deterministic lexical smoke tests with synthetic fixtures. They verify known relevant evidence appears in the top-k and workspace isolation holds, but do not measure retrieval quality against labelled real engineering histories. P2 therefore remains open for a real-task precision/recall/ranking evaluation before considering embeddings or hybrid retrieval.

Updated acceptance status:
- [x] Exact-head Standard CI and Host Runtime workflows pass on `c55ddd52`.
- [x] P0 PR #54 / PR #106 semantic coverage audit.
- [x] Local SQLite main-file permission check and explicit WAL/SHM boundary documented.
- [ ] P1 concrete provider idempotency + remote outcome lookup/reconciliation acceptance.
- [ ] P2 at-rest encryption/key lifecycle, broader retention/erasure orchestration, external-copy responsibility, and workspace identity rebind.
- [ ] P2 real-task labelled retrieval evaluation.
- [ ] P3 live external-provider Parent -> Child -> Parent acceptance.

PR #126 remains a draft integration candidate. No merge, base change, source-PR mutation, or `main` modification was performed.

## Latest exact-head verification and scope refresh (2026-12-17)

The current PR #126 candidate code head is `8b83375e74fa7748add4262ea68bad84b68b8db8`. The PR remains Draft/Open/unmerged, with base `test/executor-host-runtime-acceptance`; no source PR or `main` branch was changed.

Exact-head workflows for this SHA are green:

- Standard CI run `49955057185`: Go formatting, Vet, full race suite, command builds, Chromium browser E2E, PR #54/#106 read-only merge-tree audit, and all six Darwin/Linux/Windows AMD64/ARM64 cross-builds passed.
- Executor Host Runtime run `49955057113`: real macOS Seatbelt and Linux Bubblewrap isolation/cancellation checks passed.

The P3 process-boundary recovery path is now covered by `TestDelegationRecoveryUsesDurableChildResultAcrossProcesses` and `TestDelegationUnknownToolOutcomeReconcilesAndResumesSameChildAcrossProcesses`. The latter uses independent OS processes, durable SQLite state, a local side-effect marker, operator reconciliation, same-child Resume, and final Parent Resume. This closes the local process-restart acceptance path; it does not prove a remote service's idempotency or outcome lookup.

The Artifact-to-Memory mixed retrieval path is also present: `Store.Search` combines workspace-scoped SessionEvent and explicitly opted-in Artifact projections using reciprocal-rank fusion. Typed source IDs/provenance are retained, Artifact evidence is not expanded as a synthetic SessionEvent, and revocation/workspace isolation are tested. `memory_mixed_retrieval_eval_test.go` is a deterministic synthetic smoke test, not a labelled evaluation over real user-approved histories.

Current remaining acceptance boundaries:

- [ ] P1: concrete remote provider adapter with provider-supported idempotency key and provider-side duplicate-operation proof.
- [ ] P1: provider-specific remote outcome lookup/reconciliation after remote success but before Loom records the result.
- [ ] P2: real-task labelled retrieval evaluation; encryption/key lifecycle; broader retention/erasure orchestration; external-copy deletion responsibility; workspace identity rebind after directory move.
- [ ] P3: live external-provider Parent -> Child -> Parent quality/behavior acceptance.

Do not infer any of these remaining gates from green CI, local marker tests, or scripted OpenAI-compatible HTTP tests. Keep the current fail-closed recovery semantics until a concrete external provider contract is available.


## Exact-head verification and next acceptance boundary (2026-12-17)

The current PR #126 code head at this checkpoint is `3d4a3885df996e656129c565121efe3cc99f05af` (332 commits, 105 changed files). The PR remains Draft/Open/unmerged on base `test/executor-host-runtime-acceptance`.

Exact-head workflows for `3d4a3885` both completed successfully:

- Standard CI run `49956663180`: changed-Go formatting, Vet, full race suite, command builds, Chromium browser E2E, read-only PR #54/#106 merge-tree audit, and all six Darwin/Linux/Windows AMD64/ARM64 cross-builds passed.
- Executor Host Runtime run `49956663213`: real Linux Bubblewrap and macOS Seatbelt isolation/cancellation checks passed.

The latest Memory regression, `TestMemorySearchKeepsEqualArtifactAndEventIDsAsDistinctEvidence`, verifies that equal raw IDs from different evidence kinds remain distinct, Artifact evidence does not expand adjacent SessionEvents, and the SessionEvent result retains its adjacent context. This closes a specific cross-source identity collision regression; it does not change the broader retrieval-quality boundary.

A targeted integration inventory found the MCP package is a generic protocol client/bridge: `Client.CallTool` forwards a remote tool name and arguments and formats its result. That protocol bridge alone does not supply a provider-specific idempotency key, remote operation lookup, or authoritative reconciliation contract. No concrete remote side-effecting provider acceptance was identified in this inspected path. Therefore do not treat generic MCP connectivity as closing P1, and do not infer remote at-most-once behavior from Loom's local ToolCallID/session identity.

Current acceptance status:

- [x] Exact-head Standard CI and Host Runtime workflows pass on `3d4a3885`.
- [x] P0 PR #54/#106 semantic coverage audit.
- [x] P3 local cross-process Child recovery, operator reconciliation, same Child Job reuse, and Parent Resume.
- [x] Artifact/SessionEvent mixed retrieval implementation and typed-source collision regression.
- [ ] P1 provider-specific idempotency key and duplicate remote-operation proof.
- [ ] P1 provider-side outcome lookup/reconciliation after remote success but before local durable result.
- [ ] P2 labelled real-task retrieval evaluation; encryption/key lifecycle; broader retention/erasure; external-copy responsibility; workspace identity rebind.
- [ ] P3 live external-provider Parent -> Child -> Parent quality/behavior acceptance.

Next work remains evidence-led: inspect candidate real provider integrations only when a provider contract and safe test environment exist; otherwise preserve fail-closed recovery. For P2, use a user-approved local sample for labelled retrieval evaluation rather than committing private history. Do not add embeddings, a vector database, generic retry, or broad retention infrastructure without evidence and a defined acceptance target.

No production runtime code was changed by this checkpoint. No PR merge, base change, source-PR mutation, branch deletion, or `main` modification was performed.


## Exact-head verification and provider-integration inventory (2026-12-17)

The current integration candidate head before this documentation-only checkpoint is `b11ed01e00b189df824a7818bf5fede3584a809a` on `integration/runtime-artifact-v1-stack` (PR #126, Draft/Open/unmerged; base remains `test/executor-host-runtime-acceptance`).

Exact-head verification is complete:
- Standard CI run `49975281908`: SUCCESS — changed-Go formatting, Vet, full `go test -race ./...`, command builds, Chromium onboarding E2E, read-only PR #54/#106 merge-tree audit, and six Darwin/Linux/Windows AMD64/ARM64 cross-builds.
- Executor Host Runtime run `49975281780`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt acceptance.
- The Artifact CLI vertical slice is included in this exact-head validation. Its tests cover bounded reads, cross-workspace read denial, purge dry-run behavior, explicit apply, and preservation of another workspace's artifacts.

A fresh inventory of the exact candidate tree confirms the integration boundary for P1:
- The repository's available external-tool pack is `plugins/pack/mcptools`; the underlying `plugins/mcp` client exposes generic `ListTools` / `CallTool` protocol forwarding.
- The inspected MCP adapter forwards remote tool names and arguments. It does not define a provider idempotency-key contract, remote operation lookup, or authoritative reconciliation API.
- The other inspected packs are Loom-native code, files, general, memory, and research capabilities; no concrete remote side-effecting provider adapter with those guarantees was identified in this candidate tree.
- The model provider package (`plugins/model/openai`) is an LLM transport, not a remote business-side-effect integration.

Therefore P1 remains blocked on selecting a real provider integration and a safe provider-backed test environment. Do not infer remote at-most-once behavior from MCP transport, local ToolCallID/session identity, scripted HTTP tests, or green CI. Keep unknown outcomes fail-closed and require operator reconciliation; do not add generic retries based only on `Tool.Idempotent`.

Updated acceptance status:
- [x] P0 #54/#106 semantic coverage and isolated merge-tree audit.
- [x] P2 Artifact CLI capture/search/read and explicit Memory opt-in/revoke vertical slice; exact-head CI green.
- [x] P3 local cross-process Child recovery, operator reconciliation, same Child Job reuse, and Parent Resume.
- [ ] P1 provider-supported idempotency key and duplicate remote-operation proof.
- [ ] P1 provider-side outcome lookup/reconciliation after remote success but before Loom durably records the result.
- [ ] P2 labelled real-task retrieval evaluation, at-rest encryption/key lifecycle, broader retention/erasure, external-copy responsibility, and workspace identity rebind.
- [ ] P3 live external-provider Parent -> Child -> Parent quality/behavior acceptance.

No production runtime code was changed by this checkpoint. PR #126 remains Draft/Open/unmerged on its existing base; no source PR was modified, no branch was deleted, and `main` was not changed.


## Verification interruption and snapshot-retention acceptance (2026-12-20)

The current PR #126 integration candidate head is `29d052374ff8f040431584178a40dc86af76b33f` on `integration/runtime-artifact-v1-stack`. PR #126 remains Draft/Open/unmerged, based on `test/executor-host-runtime-acceptance`. No merge, base change, source-PR mutation, or `main` modification was performed.

This increment closes the local verification interruption lifecycle across executor cancellation and Parent recovery:

- A verification intent is committed as `running` before the executor is invoked.
- Executor cancellation, timeout, or an error wrapping `context.Canceled` / `context.DeadlineExceeded` is recorded as `unknown` with exit code `-1`, because the command may already have produced side effects.
- Terminal bookkeeping uses a cancellation-detached context with a 10-second bound. This allows the attempt to become durably `unknown` even when the Parent context itself is cancelled; it does not detach or extend the executor run.
- If the terminal write fails, the durable running intent and exact snapshot are retained for recovery.
- `JobEnd`, `RecoverJob`, and the legacy exclusive-database `Recover` path atomically mark unfinished verification attempts `unknown` when their Parent reaches a terminal/recovered state.
- Unknown outcomes retain their exact materialized artifact snapshot. Reconciliation appends an immutable operator assessment; it does not rewrite the executor result, authorize retries, or trigger snapshot deletion. There is no automatic TTL or cleanup policy for unresolved snapshots.

Regression coverage includes cancelled and timed-out executors, Parent-context cancellation while persisting the terminal outcome, and restart recovery proving that the exact on-disk snapshot remains present after `RecoverJob`. Existing tests continue to cover the append-only reconciliation ledger, scope checks, HTTP same-origin/authorization checks, and SQLite persistence across close/reopen.

Exact-head validation for `29d0523` completed successfully:

- Standard CI run `50614994796`: SUCCESS — Go formatting, Vet, race tests, command builds, Chromium browser E2E, PR #54/#106 merge-tree audit, and all six Darwin/Linux/Windows AMD64/ARM64 cross-builds.
- Executor Host Runtime run `50614994768`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt runtime acceptance.
- Duplicate push CI run `50614990600`: SUCCESS.

Updated acceptance status:
- [x] Local executor cancellation/timeout becomes durable `unknown`; unresolved snapshot is retained.
- [x] Parent-context cancellation does not prevent bounded terminal bookkeeping.
- [x] Parent restart recovery marks unfinished attempts `unknown` and retains the exact disk snapshot.
- [x] Manual reconciliation remains append-only, scope-bound, and separate from retry/cleanup authority.
- [x] Exact-head Standard CI and Host Runtime workflows pass on `29d0523`.
- [ ] P3 live external-provider Parent -> Child -> Parent quality/behavior acceptance remains open.
- [ ] P1 provider-supported remote idempotency and authoritative outcome lookup remain open.
- [ ] P2 labelled real-task retrieval evaluation, encryption/key lifecycle, and broader retention/erasure governance remain open.

Do not infer remote at-most-once behavior from these local executor tests. The accepted boundary is durable local uncertainty and evidence preservation, not provider-side reconciliation. Keep unresolved snapshots until a separately designed and explicitly authorized cleanup lifecycle exists.


## P3 verification and reconciliation invariant review (2026-12-20)

After the exact-head CI/Host Runtime acceptance for `a62cba004772c3302123e7ec237c699dd093f410`, the verification persistence path was reviewed again against its durable identity boundaries. This was a read-only code review; no production runtime change was justified by the inspected paths.

Confirmed invariants:

- `StartDelegationVerification` resolves the direct Child task and exact declared criterion, then rechecks artifact ownership, digest, and captured source path inside the transaction that commits the `running` intent and complete artifact manifest.
- `RecordDelegationVerification` accepts only supported terminal states. `unknown` requires an explicit error description and exit code `-1`. It revalidates the stored manifest digest/count, each artifact ref's Child ownership/path/digest, and every blob's bounded size and SHA-256 before finalization.
- Finalization updates exactly one still-`running` row and matches the complete immutable attempt identity (Parent, ToolCall, Task, Child, primary artifact, artifact-set digest/count, criterion, command/args, executor/isolation, and start time). A recovery transition that already changed the row to `unknown` therefore cannot be overwritten by a late executor result.
- Reconciliation insertion is scoped to the exact unknown verification and Parent/ToolCall/Task identity in one transaction. Foreign keys restrict deletion of referenced verification/task history; database triggers reject update/delete of reconciliation entries.
- Reconciliation is intentionally an append-only assessment history, not a mutable resolved flag. Multiple assessments do not rewrite the executor fact, authorize retries, or authorize snapshot cleanup.

No deterministic defect was found in these inspected invariants, so this review adds no runtime code. It is not a claim that the whole P3 phase is complete. Remaining P3 acceptance is live external-provider Parent -> Child -> Parent behavior and quality validation. The current local tests and CI establish local durability, snapshot identity, process recovery, and isolation behavior only.


## P3 Child verification -> Parent review integration checkpoint (2026-12-20)

The current code head before this documentation checkpoint is `da621b43fbbfb38df423846f03c2f2ee2643f7e3` on `integration/runtime-artifact-v1-stack` (PR #126, Draft/Open/unmerged; base `test/executor-host-runtime-acceptance`).

The exact-head PR-triggered automation completed successfully:
- Standard CI run `50623524834`: SUCCESS — Go formatting, Vet, full race suite, command builds, Chromium browser E2E, PR #54/#106 read-only three-way merge-tree audit, and six platform cross-builds.
- Executor Host Runtime run `50623524869`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt checks.
- The separate push-triggered run `50623520364` also passed its applicable jobs; its merge-tree job was correctly skipped by the workflow's PR-event condition. The PR-triggered run above did execute and pass that audit.

Added/validated `TestChildArtifactVerificationReviewBindsCompletedAttempt`: the test creates a Git-backed source baseline, allocates the Child workspace through the production allocator, captures the Child artifact, materializes the exact verification snapshot, executes the local verifier, persists the completed attempt, and records a Parent review bound to that verification ID, criterion, artifact SHA, and artifact-set digest. This closes the previously missing test-fixture lifecycle precondition and exercises the verification-to-review handoff in one SQLite-backed integration path.

A focused read-only review of the Parent review store confirmed that the verification-linked review is checked against the exact Parent invocation, direct Child task, declared criterion, terminal verification identity, and immutable artifact manifest membership. This is an application-level authorization check; it is not a claim that SQLite independently enforces an append-only review ledger.

P3 remains not fully accepted: local execution, snapshot identity, recovery, manual reconciliation, and verification-to-review linkage have automation coverage, but live external-provider Parent -> Child -> Parent quality/behavior acceptance remains outstanding. P1 provider-side idempotency and authoritative outcome lookup also remain open. Do not infer remote at-most-once behavior from local executor tests.

No production runtime code was changed by this checkpoint. PR #126 remains Draft/Open/unmerged on its existing base; no source PR was modified, no branch was deleted, and `main` was not changed.


## P3 exact-head CI closure and integration review (2026-12-20)

The documentation checkpoint commit `0c3831540459625e0fe0f820e855f666c2c45a0a` has now passed its own exact-head automation on `integration/runtime-artifact-v1-stack`:

- Standard PR CI run `50627104152`: SUCCESS — Go checks, full race-enabled test suite, command builds, Chromium browser E2E, PR #54/#106 read-only three-way merge-tree audit, and six Darwin/Linux/Windows AMD64/ARM64 cross-builds.
- Executor Host Runtime run `50627104164`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt runtime checks.
- PR #126 remains Draft/Open/unmerged, with base `test/executor-host-runtime-acceptance`; no changes were made to `main` or the source PRs.

The current integration PR spans 173 files and approximately 28.7k changed lines across runtime, memory/archive, workspace, UI, tests, and CI. This breadth is recorded as review scope, not as a claim that every subsystem has received a fresh line-by-line audit in this checkpoint. The focused P3 verification/reconciliation review found no deterministic defect in the inspected identity, manifest, terminal-write, and reconciliation boundaries. Parent review linkage remains application-validated; SQLite does not independently enforce immutability for the review table.

Acceptance boundary is unchanged: local Child lifecycle, exact snapshot verification, durable unknown outcomes, operator reconciliation, and verification-linked Parent review are covered by tests and CI. Live external-provider Parent -> Child -> Parent behavior/quality acceptance is still required before P3 can be called complete. Provider-side idempotency and authoritative outcome lookup remain open under P1. Do not merge PR #126 or mark P3/P1 complete based only on these local checks.


## P3 Provider HTTP boundary and exact-head verification (2026-12-20)

The current PR #126 integration candidate head is `d0e3d5c0abc2d4fccadd3aabd698cfd6052dbdef` on `integration/runtime-artifact-v1-stack`. PR #126 remains Draft/Open/unmerged, based on `test/executor-host-runtime-acceptance`. No merge, base change, source-PR mutation, or `main` modification was performed.

The Parent -> Child -> Parent artifact acceptance fixture now traverses the actual `openai.Provider.Chat` adapter over a local OpenAI-compatible HTTP server instead of injecting a fake router chat function. The scripted endpoint drives the Parent delegation call, Child artifact capture, Parent artifact read/accept calls, and final Parent response. This exercises the HTTP request/response adapter boundary together with the router, Agent tool loop, SQLite-backed delegation/artifact runtime, and Parent review flow.

Exact-head automation for `d0e3d5c` completed successfully:

- Standard PR CI run `50630909821`: SUCCESS — Go checks, race-enabled tests, command builds, Chromium browser E2E, PR #54/#106 read-only merge-tree audit, and all six Darwin/Linux/Windows AMD64/ARM64 cross-builds.
- Executor Host Runtime run `50630909804`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt runtime acceptance.
- Push-triggered CI run `50630905780`: all applicable jobs passed; its merge-tree audit was skipped as expected for the push event.

This is a local scripted HTTP compatibility fixture, not a live external-provider run. It does not establish provider-specific idempotency keys, duplicate remote-operation prevention, remote outcome lookup, or real-model task quality. Those P1/P3 acceptance gates remain open.

Updated acceptance status:

- [x] Parent -> Child -> Parent artifact acceptance traverses the OpenAI-compatible HTTP adapter.
- [x] Exact-head Standard CI and Host Runtime workflows pass on `d0e3d5c`.
- [ ] P3 live external-provider Parent -> Child -> Parent behavior and quality acceptance.
- [ ] P1 provider-supported idempotency and authoritative remote outcome lookup/reconciliation.
- [ ] P2 labelled real-task retrieval evaluation and remaining encryption/retention governance.

Keep PR #126 Draft and unmerged. Do not mark P1/P3 complete based on this local fixture or green CI.

## P1 Provider idempotency and outcome-lookup audit (2026-12-21)

The current PR #126 head is `d5db362e6b27403e2263c7f963afd1dbfcda9df7` on `integration/runtime-artifact-v1-stack`. PR #126 remains Draft/Open/unmerged, based on `test/executor-host-runtime-acceptance`.

Exact-head automation is green:
- Standard PR CI run `50647242369`: SUCCESS — Go checks, Chromium browser E2E, PR #54/#106 read-only merge-tree audit, and all six platform cross-builds.
- Executor Host Runtime run `50647242417`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt runtime checks.
- Push CI run `50647238027`: all applicable jobs passed; its merge-tree audit was skipped as expected for a push event.

A focused source audit of `kernel/session/loop.go`, `kernel/eventlog/replay.go`, `plugins/orchestrate/loop/app_reconcile.go`, `kernel/api/types.go`, `plugins/model/openai/provider.go`, and `plugins/pack/mcptools/pack.go` establishes the current safety boundary:

1. The session loop persists `tool_attempt_started` before entering a tool function. If the function returns an error or panics after entry, the attempt remains outcome-unknown; failure to persist the final result is also treated as unknown.
2. Generic replay blocks on unresolved attempts. The persisted `Idempotent` metadata does not currently authorize automatic replay; this is deliberately fail-closed.
3. Operator reconciliation is explicit and scoped to a recovery-blocked attempt. It requires a non-empty evidence detail and records either `completed` or `not_executed`; only after every unknown call in that tool round is reconciled can the step be reopened. A completed assessment does not reconstruct the original tool output, and a not-executed assessment only makes reconsideration safe.
4. The MCP tool adapter marks third-party tools irreversible and calls `Manager.Call`; it does not supply a stable provider idempotency key or expose authoritative remote-operation lookup.
5. The OpenAI-compatible model adapter's retryable HTTP errors feed model-key cooling/rotation. That is model-request availability behavior, not an idempotency or outcome-lookup mechanism for side-effecting tools.

No generic provider-side idempotency-key or authoritative outcome-lookup contract is present in the inspected runtime path. This is an acceptance gap, not proof of a production defect. Do not infer remote at-most-once behavior from the local event log, a local HTTP fixture, or the `Idempotent` metadata flag alone.

### P1 acceptance gates

- [ ] Select one real side-effecting provider/tool integration as the reference case; document its actual idempotency and operation-status semantics before designing a generic interface.
- [ ] The adapter derives/reuses a stable idempotency key for the same durable Job + ToolCallID + operation across process restarts. Secrets and sensitive request payloads must not be copied into diagnostic events.
- [ ] The provider can authoritatively report succeeded, definitely-not-executed, or still-unknown for that key/operation. HTTP timeout or connection loss alone must never be interpreted as not executed.
- [ ] Recovery maps authoritative success to a reconstructed result, authoritative absence to a safe retry using the same key, and ambiguous status to the existing operator-reconciliation path.
- [ ] Process-boundary tests cover interruption before request submission, after remote acceptance but before response, and after response but before durable tool-result append. Verify no duplicate remote operation and stable Job/ToolCall identity.
- [ ] Run one live external-provider Parent -> Child -> Parent acceptance and record provider/model, task, observable result, intervention points, and any remaining limitations.

The next implementation should be adapter-specific and evidence-driven. Keep generic replay fail-closed; do not weaken it or add a speculative provider abstraction before a concrete provider's contract is known.

Current status:
- [x] C1 exact-head CI and Host Runtime checks on `d5db362`.
- [x] C3 source audit of tool-attempt persistence, replay blocking, explicit reconciliation, MCP wrapper, and model-provider retry boundary.
- [ ] P1 provider-backed idempotency and authoritative outcome lookup.
- [ ] P3 live external-provider task-quality acceptance.

PR #126 remains Draft/Open/unmerged. No production source was changed by this audit; `main` and source PRs remain untouched.

## Exact-head checkpoint and next execution gate (2026-12-21)

Documentation checkpoint `c3944044f636249360a2967f77fee020fcd5e7be` is now validated:
- Push CI run `50647982115`: SUCCESS — Go checks, Chromium browser E2E, and six Darwin/Linux/Windows AMD64/ARM64 cross-builds.
- PR #126 remains Draft/Open/unmerged on `test/executor-host-runtime-acceptance`.

The P1 source audit is complete at the local-runtime boundary. The repository contains no configured concrete remote side-effecting provider adapter or provider sandbox credentials. The generic MCP bridge is not sufficient evidence for provider idempotency or authoritative outcome lookup. Therefore the next remote-provider acceptance cannot be responsibly implemented or claimed from this repository state alone. Keep unknown outcomes fail-closed; do not add a speculative generic provider abstraction.

Execution routing:
1. P1/C4 resumes when one concrete provider/tool and its safe test credentials/environment are available. The required provider contract and crash windows are listed in the preceding P1 acceptance section.
2. Continue non-blocked Memory work without importing private history into Git: prepare the labelled retrieval evaluation from a user-approved local export as specified in `docs/MEMORY_RETRIEVAL_EVAL.md`. Existing synthetic task-derived metrics remain smoke/regression evidence only.
3. Keep the outstanding encryption/key lifecycle, broader retention/erasure, external-copy responsibility, and workspace identity-rebind items explicit; do not represent session-event pruning or workspace purge as complete data governance.

No production source changed in this checkpoint. No PR merge, base change, source-PR mutation, branch deletion, or `main` modification was performed.
