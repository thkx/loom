# Architecture Boundary Audit: Runtime, Memory, Artifact, and Multi-Agent

Date: 2026-12-16
Reviewed candidate baseline: fa816660ea05bbb81fa151ce637f0eb0e1f2d96f
Ownership-matrix follow-up validated against cumulative candidate code head: 65d3268e917de139aa6ff8205a7b64065a33b25d (retention test-only correction; no production behavior changed)

## Executive conclusion

The implementation is not four unrelated systems, and the number of packages is not itself an architectural defect. The code has meaningful domain boundaries and shares durable identity and execution foundations. The actual condition is:

- **Domain boundaries are mostly present.** Job lifecycle, session event logging/replay, DAG execution, delegation, worker dispatch, artifact storage, memory retrieval, and read-only execution projection each have identifiable responsibilities.
- **Cross-cutting integration is incomplete.** In particular, Artifact is not yet a first-class content source in the Agent memory retrieval path; the runtime has several related but distinct execution structures; and some orchestration responsibilities remain concentrated in a large App.
- **Documentation is materially fragmented and stale.** Several documents describe different snapshots or use overlapping terms without a single current architecture map and status ledger.

This calls for boundary clarification and targeted integration, not a wholesale rewrite or a new generic framework.

## 1. What is actually shared

The candidate has a common durable foundation:

- Job identity and workspace ownership are represented in the Job store.
- Session Event Log is the durable record for Agent conversations, model calls, tool attempts, and tool outcomes.
- The same SQLite Store implements several narrow consumer-facing interfaces rather than requiring every consumer to depend on one large API.
- Parent and child Agents use the same Job/session lifecycle; delegated children have durable Job IDs and their own event histories.
- DAG, delegation, and Worker paths use the existing Job lock and lifecycle safeguards.
- ExecutionView reconstructs a read-only projection from Jobs, parent events, delegation records, and child Jobs.

This is a coherent shared runtime substrate. The existence of separate packages for these concerns is generally healthy.

## 2. Where implementation is spread across boundaries

### 2.1 Runtime and orchestration

Responsibilities are distributed across:

- kernel/session: Agent ReAct loop, tool execution, permissions, and event logging.
- kernel/eventlog: append-only event contract, replay, and recovery evidence.
- plugins/orchestrate/loop: top-level task entry, Agent construction, Resume, reconciliation, steering, and delegation integration.
- plugins/orchestrate/dag: explicit DAG planning/execution and step-level recovery.
- plugins/orchestrate/delegation: versioned parent-to-child plan and dependency graph.
- plugins/orchestrate/worker: durable queue claiming, bounded dispatch, and process lifecycle.
- plugins/orchestrate/executionview: read-only aggregation of parent/child execution evidence.

These are not duplicates: they represent different layers and execution modes. The important distinction is that a Job is the durable goal/execution root; a DAG is an optional step structure; a delegation invocation is one parent tool-call-scoped child-task graph; and a Worker is a dispatcher, not another orchestration authority.

The risk is that this distinction is currently spread across implementation comments and multiple design documents. The top-level loop App is also large and carries many integration responsibilities. That is a maintainability/concentration concern, but it does not by itself justify splitting packages mechanically. Any extraction should follow stable responsibility seams and preserve one lifecycle owner.

### 2.2 Memory and Artifact

The code deliberately separates:

- raw session_events as replay/provenance source;
- redacted session_event_search_projection plus FTS as rebuildable search derivatives;
- Jobs and DAG steps as mutable execution state/checkpoints;
- Facts as a job-scoped scratch blackboard, not long-term memory;
- Artifact blobs and refs as immutable, content-hash-addressed retained bytes with workspace and Job/Step/Event provenance.

That separation is sound and avoids copying every source into a second generic memory table.

However, the current integration is incomplete:

- Agent memory_search uses the MemorySearcher path backed by SearchEvents over redacted session-event projections.
- Artifact Search searches provenance metadata (file name, source path, IDs, hash), not artifact body content.
- Artifact reads require an explicit bounded ReadArtifact call.
- The current memory_search response is therefore not a unified retrieval surface over both event evidence and retained artifact contents.

This is a genuine capability seam to address. It does not mean Artifact should be merged into session_events or that every artifact should automatically be indexed. The right next step is to define which artifact types are eligible for content extraction/indexing, how redaction and provenance work, and how retention/deletion stays consistent. Until those policies are defined, metadata-only artifact search is a defensible safety boundary.

### 2.3 Multi-Agent

The implementation is a single-parent, single-level durable delegation MVP:

- the parent remains the goal owner and acceptance authority;
- each delegation invocation is keyed by parent Job + model ToolCallID;
- child Jobs have stable identities, independent event histories, and durable reports;
- child dependencies are represented within each invocation;
- parent execution view aggregates the available records read-only.

It is not recursive delegation, a global cross-invocation DAG, multi-user collaboration, or a distributed runner. Those are explicit scope boundaries, not missing pieces to silently infer.

The design intentionally keeps parent session lifecycle separate from synthetic DAG steps. This is a good simplification. The remaining product gap is to validate real-provider multi-Agent behavior and user-facing progress/acceptance, not to introduce another global workflow database preemptively.

### 2.4 Plugin and capability boundaries

The kernel API, Plugin Host, Slot registry, and pack implementations form an in-process extension seam. Tool and AgentDef registration is relatively clean. Other dependencies (Store, Router, Executor, approval, memory search, and web search) are still assembled through constructor injection or concrete startup wiring. The plugin architecture is therefore mixed: some capabilities are Slot-registered, others are explicit injected dependencies.

The existence of a process transport or an MCP child process should not be described as proof that arbitrary Loom plugins themselves are process-isolated. These are different boundaries. The current plugin isolation document needs a current implementation status at its top, because historical design prose and later implementation notes coexist.

This is not a reason to force every dependency through Slots. Constructor injection is often clearer for core infrastructure. The important requirement is to document which seams are dynamically extensible and which are intentionally fixed at composition time.

## 3. Concrete documentation drift

The reviewed candidate contains examples where documents do not describe the same current state:

- MEMORY_RAW_RAG still describes the workspace file tools as having no independent immutable artifact archive, although the candidate has artifact blobs, refs, capture, bounded read, metadata search, and archive support.
- DYNAMIC_ORCHESTRATION says list_agents still needs integration, while the current parent Agent construction already injects list_agents and delegate_tasks as invocation-scoped tools.
- PLUGIN_ISOLATION begins with historical design assumptions and labels the document as design-only, while later sections record implemented process-related code. It needs an explicit current status and scope distinction.
- MULTI_AGENT_RUNTIME_V1 correctly says its scope is a single-parent, single-level MVP, but that limitation is not consistently surfaced in the broader architecture narrative.

These discrepancies can mislead future contributors into reimplementing existing behavior or assuming a capability is complete when only one layer exists.

## 4. Recommended architecture model

Keep the current package boundaries, but establish one canonical model:

1. **Runtime core:** Job lifecycle, Session/EventLog, tool execution, permission checks, trace, and recovery invariants.
2. **Orchestration:** top-level Agent loop, optional DAG execution, durable delegation, and Worker dispatch. Job remains the root identity; DAG and delegation are subordinate structures with distinct semantics.
3. **Evidence and memory:** raw event source, retained Artifact source, rebuildable redacted/search projections, retrieval policy, and provenance-preserving context assembly.
4. **Extension surface:** Plugin Host/Slots plus explicitly injected infrastructure dependencies. Do not pretend these are all the same extension mechanism.
5. **Product surfaces:** CLI, HTTP, browser UI, and read-only execution projection. They consume runtime state; they do not become independent state authorities.

## 5. Decision and next steps

No wholesale refactor, package consolidation, new Workflow DSL, new memory microservice, vector database, or universal plugin Slot layer is recommended.

The next work should be sequenced as follows:

1. Make this architecture map the canonical reference and reconcile stale status text in the existing design documents.
2. Add an explicit boundary/ownership matrix: source of truth, derived projection, writer, reader, recovery owner, and deletion/retention owner for Job, SessionEvent, DAG step, Delegation, Artifact, and Memory projection.
3. Close the Artifact-to-Memory retrieval design gap with a small policy-first proposal. Do not index arbitrary workspace files or artifact bytes by default.
4. Keep Runtime execution authority singular. Refactor the large loop App only where a stable interface can be extracted without duplicating Job lifecycle or recovery logic.
5. Finish exact-head CI/host-runtime validation, then perform real external Provider and multi-Agent acceptance separately.
6. Defer recursive delegation, multi-user coordination, and distributed execution until a concrete acceptance requirement exists.

This audit is an architecture assessment, not a claim that all runtime, memory, artifact, or multi-Agent product gates have passed.


## 6. Boundary and ownership matrix

The matrix below distinguishes durable authority from rebuildable views. “Writer” identifies the normal mutation path; it does not grant every reader permission to mutate the record.

| Record / concept | Source of truth | Derived projection | Primary writer | Readers | Recovery owner | Retention / deletion owner |
|---|---|---|---|---|---|---|
| Job | `jobs` row (identity, workspace, lifecycle, result, execution mode, trace identity) | ExecutionView summaries; queue/history views | App task-entry/finalization and Worker lifecycle through Store APIs | App, Worker, Resume, CLI status, HTTP/UI projections | App Resume and Worker recovery under the canonical JobLock; SQLite conditional transitions enforce terminal/claim state | Explicit Job/archive lifecycle policy; session-event pruning must not silently delete Jobs |
| SessionEvent | `session_events` append-only rows, scoped by Session/Job | Redacted `session_event_search_projection` and FTS5 postings; execution timeline projection | Session/EventLog append path | Replay/Resume, MemorySearcher, ExecutionView | EventLog replay/reconciliation; ambiguous tool attempts fail closed rather than inferred success | Workspace-scoped explicit retention operation; protect resumable live Jobs; raw-row delete trigger removes projection/FTS transactionally |
| DAG Step | `steps` rows plus `dag_plans` and `dag_step_generations` | DAG execution state and ExecutionView step summaries | DAG planner/executor via Store atomic plan/state methods | DAG runner, Resume/replay, ExecutionView | DAG Resume/reconciliation under parent Job ownership and JobLock | No independent step pruning while the owning Job remains resumable; Job/archive retention policy governs |
| Delegation | `delegation_plans` and `delegation_tasks` keyed by parent Job + ToolCallID | Parent/child report and dependency summaries in ExecutionView | Parent Agent's invocation-scoped `delegate_tasks` flow | Parent orchestration, child task startup, ExecutionView | Parent orchestration validates durable plan/report state; child Job lifecycle remains owned by Worker/App | Parent Job retention/archive policy; no independent deletion that breaks provenance |
| Artifact | Content-addressed artifact blob plus workspace-scoped `artifact_refs` provenance | Metadata search results and bounded read response | Explicit artifact capture/import paths | Artifact metadata search and bounded read; future retrieval adapter only by policy | Artifact store integrity checks and archive import validation; no automatic re-execution | Explicit workspace artifact retention/export policy; shared blobs may be reclaimed only when no refs remain and policy permits |
| Memory projection | Not an authority; derived from redacted SessionEvent source (and future explicitly eligible Artifact sources) | Search projection + FTS5 index | Projection builder/triggers and explicit rebuild | Memory search / context assembly | Rebuild from authoritative sources; projection may be discarded and reconstructed | Follows source retention and redaction policy; never retain deleted source content in FTS |

### Ownership invariants

1. A Job is the durable execution root. DAG steps and delegation records are subordinate structures, not alternate Job authorities.
2. SessionEvent is durable evidence; search projections and ExecutionView are disposable/rebuildable derivatives and must never become replay authority.
3. Artifact bytes and provenance are separate from event history. Artifact-to-memory indexing must be opt-in by eligible type and preserve source reference, workspace boundary, redaction, and deletion lineage.
4. Recovery is performed by the owner of the corresponding execution boundary under the canonical JobLock. A projection rebuild cannot mutate Job lifecycle or fabricate successful tool outcomes.
5. Deletion follows provenance downward: deleting a source event removes its redacted projection and FTS posting atomically; deleting an Artifact reference must not remove shared blob bytes while another valid reference remains.
6. No consumer should independently invent a second durable lifecycle or retention ledger for facts already owned by Job, EventLog, DAG, delegation, or Artifact storage.


## 7. Execution recovery and artifact handoff follow-up

Reviewed against the cumulative code candidate at `4ac8b5243e1e3cd003c6434841257879bc687172` (PR #126), including:

- `plugins/orchestrate/dag`: Step generation fencing, persistence-failure blocking, SessionEvent replay, and explicit recovery-blocked outcomes.
- `plugins/orchestrate/delegation/runtime.go`: durable plan creation before child launch, stable child Job IDs, child JobLock acquisition before exposing/ensuring the child Job, recovery before a fresh child run, and validation of persisted terminal reports.
- `plugins/orchestrate/loop/app_reconcile.go`: operator reconciliation is appended to the EventLog and replayed; it does not impersonate the original tool result. Reopening a Step is generation-fenced.
- `internal/jobworkspace/verification.go` and `cmd/loom/child_artifacts.go`: verification uses an immutable Child source snapshot plus an exact bounded artifact overlay; artifact publication uses a durable acceptance intent and safe recovery checks.

### Findings

1. **The ordinary recovery path is conservative.** Unknown tool-attempt outcomes block ordinary replay/replanning. Operator reconciliation is a separate, attributable decision; it does not create an exactly-once guarantee for arbitrary external side effects.
2. **Delegation has a stable recovery identity.** A persisted plan binds each task to a stable Child Job ID. Resume first attempts to recover a durable child result/report; it does not casually allocate a replacement Child Job.
3. **Child reports are not Parent acceptance.** The Parent policy explicitly requires inspection of relevant artifacts and independent verification of the overall user goal. A child report or passing verification command is evidence, not automatic acceptance.
4. **Artifact handoff is explicit.** Child artifacts are read under direct-child ownership checks; acceptance is a separate confirmed operation, does not overwrite an existing Parent target, and has durable intent/status handling for interrupted publication.
5. **Verification is bounded and provenance-bound.** It reconstructs the immutable Child source snapshot, overlays only the selected captured artifacts, checks per-artifact and aggregate limits/digests, and binds the attempt to the source snapshot and artifact set. Interrupted verification attempts remain unresolved rather than being silently retried.

### Remaining limits / acceptance gaps

- These safeguards establish durable orchestration and conservative recovery, not universal exactly-once execution for external systems.
- The Reviewed/Refine Agent path has a distinct state machine and is not covered by ordinary Session Replay; its interruption/recovery semantics require a separate focused review.
- The existence of delegation, DAG, verification, and artifact handoff does not by itself prove a general autonomous Agent Harness. End-to-end acceptance still needs evidence that a user goal can be understood, planned, executed, verified, repaired when necessary, and delivered with honest blocker reporting, without hidden manual orchestration.
- Real-provider quality and real-world multi-Agent acceptance remain separate from mock/synthetic CI evidence.

No code change is proposed by this review. Preserve the current fail-closed behavior; do not weaken recovery gates to improve apparent automation.


## 8. Reviewed/Refine loop interruption and recovery review

Reviewed `plugins/refine/refine.go`, `plugins/refine/runner.go`, and the scripted unit tests at the current PR #126 candidate.

### Confirmed behavior

- The loop is a bounded in-process generate → verify → revise sequence, defaulting to three rounds.
- It preserves the best-scoring output only in local variables and returns it on ordinary exhaustion/failure.
- It propagates `context.Canceled` and `session.ErrInterrupted` from generation, and propagates verifier cancellation when the verifier returns an error matching `context.Canceled`.
- The DAG Runner adapts the loop to the ordinary AgentRunner signature, but this adapter does not add a durable refine checkpoint or replay protocol.
- Existing tests exercise pass/retry/stale-stop/best-output behavior and selected cancellation/error paths using scripted in-process collaborators.

### Recovery gap

The loop's round history, best result, stale counter, and current revision prompt are process-local variables. The inspected implementation does not persist a refine-specific round/checkpoint record or reconstruct those variables from SessionEvent history after process restart. Ordinary Session Replay therefore cannot be treated as sufficient to resume this loop at its previous round boundary.

A process interruption may leave durable generator SessionEvents while losing the refine loop's verifier verdict and orchestration state. Restarting the enclosing DAG step must not be assumed to continue at the next refine round; depending on the outer step recovery contract, it may be blocked or require a fresh bounded run. This is not an exactly-once continuation guarantee.

### Decision

- Treat Refine as a bounded in-process retry/verification helper, not a durable resumable sub-workflow.
- Do not add a second checkpoint ledger solely to make Refine independently resumable without a concrete product acceptance requirement.
- Before claiming Refine supports interruption-safe resume, define and test durable round identity, generator output binding, verifier verdict persistence, best-output/staleness restoration, and behavior for interruption between generation and verification.
- Keep cancellation/deadline propagation conservative; do not convert an interrupted verification into a normal negative verdict or silently proceed to another generation round.

No code change is proposed in this review. The current limitation is recorded as an explicit recovery boundary rather than hidden behind ordinary Session Replay.


## 9. Refine cancellation acceptance hardening

A focused follow-up found a cancellation race in the in-process Refine loop: both the generator and verifier are caller-supplied boundaries. A callback could ignore its canceled context and return a plausible response/verdict normally. Before this fix, the loop checked selected returned errors but did not independently check `ctx.Err()` after each callback; a verifier that canceled the context and returned an approved verdict could therefore cause the round to be accepted.

The code candidate now checks cancellation immediately after generation (before invoking verification) and immediately after verification (before scoring, `OnRound`, history mutation, or success). Tests cover both late generator responses and late approved verifier verdicts. This preserves the existing rule that interrupted work is not promoted to accepted output.

The cancellation hardening and subsequent deadline-propagation fixes are included in PR #126 code head `ba7115ee61c1ef98947bb2a6051f2bac2581e458`. Exact-head Standard CI run `51761442270` passed all jobs (Go checks/race tests, command builds, Chromium E2E, six cross-builds, and merge-tree audit); Host Runtime run `51761442291` passed real Linux Bubblewrap and macOS Seatbelt. The exact-head code validation gate is closed.


The same race also existed inside `LLMVerifier`'s JSON-parse retry loop: a caller could return a malformed response after cancellation, and the verifier could issue a second provider request. The verifier now checks `ctx.Err()` immediately after the caller and after durable call logging, before parsing or retrying. A regression test asserts that a canceled malformed response causes exactly one provider call. This avoids an unnecessary post-cancellation provider request; it does not change the rule that external provider billing cannot be rolled back once a request has already been sent.


## 10. Session Registry Send/Done concurrency boundary

The process-local `session.Registry.Send` previously called `Get`, released the Registry mutex, and only then enqueued input / canceled an Interrupt. A concurrent `Done` could remove and cancel that Session between lookup and enqueue, while `Send` still returned nil. That made a late input appear accepted after the Session had already been unregistered.

The implementation now holds the Registry mutex across lookup, bounded Inbox enqueue (including the existing drop-oldest behavior), and Interrupt cancellation. `Done` uses the same mutex, so the operation has a clear in-process ordering: Send wins before Done, or Send observes `ErrNotFound` after Done. Tests cover post-Done rejection and concurrent Send/Done under the race-enabled suite.

This does not make Inbox durable. A successful Send only means the process-local Inbox accepted the input; it does not prove the Agent consumed it, and queued inputs are not restored after process restart. Current event logging occurs when the Agent polls/processes an input, not at the Registry enqueue boundary. A durable command-acceptance ledger is not being added in this audit.

Code commits: `32e7ad3a0d7e00e4c80a50d517922b3ffadd070a` and `bf4a060c388ff1d8d83bc453b5ae08f7fff354a4`. These fixes are included in PR #126 code head `ba7115ee61c1ef98947bb2a6051f2bac2581e458`; exact-head Standard CI run `51761442270` and Host Runtime run `51761442291` both passed.


## 11. Refine deadline propagation

The Refine audit also confirmed that `context.DeadlineExceeded` was not treated like cancellation in the orchestration loop. In particular, a custom verifier could return a deadline error while its parent context remained active; the loop would append it as a review issue and start another generation round. A generator deadline error was terminal but was wrapped as an ordinary generation failure.

The loop now propagates both `context.Canceled` and `context.DeadlineExceeded` immediately from generator/verifier boundaries. Regression tests verify that neither a verifier deadline nor a generator deadline advances to another stage. This is distinct from the post-callback `ctx.Err()` checks: both returned control errors and the parent context state must be honored.


## 12. Steer sampling point and in-flight work

The current `Agent.RunHistory` polls the Session Inbox only at the beginning of each ReAct iteration. It does not poll again after a model response returns and before accepting a final answer or dispatching that response's tool calls. Therefore a Steer/Queue input arriving during an in-flight model call is not applied to that response: the response may still be accepted, and its tool calls may still execute. If the response is final, the newly queued input can remain unconsumed when the run exits. Interrupt is different: `Registry.Send` cancels the session context immediately, and the post-call checkpoint rejects a late response.

This is a confirmed semantic boundary, not a demonstrated data race. The current implementation provides next-iteration steering, not preemption of an in-flight model response or a guarantee that every successful Inbox enqueue is consumed before Job completion. A stronger contract would need an explicit post-call arbitration point, treatment of unexecuted model tool calls in replay, and a closing/acceptance state that prevents late enqueue at completion. No change is made here because those semantics should be designed together rather than patched by polling the channel at an arbitrary extra location.


## 13. Session Registry identity and construction boundary

A follow-up review of `kernel/session/control.go`, `plugins/orchestrate/loop/app.go`, and production CLI composition found a separate lifecycle hazard that is not covered by the Send/Done mutex fix:

- The original `Registry.Start(parent, id)` unconditionally assigned `jobs[id] = s`. Starting the same ID twice silently replaced the first Session; a later ID-based `Done(id)` could then cancel/remove the replacement while leaving the original execution detached from Registry control. The implementation status below records the hardening that closes this path.
- Production CLI composition creates one Registry per App and configures a canonical database-derived `coord.FileLock`. New Job execution, Resume, Worker entry, and child execution acquire that Job lock before creating the Session, so duplicate active execution of the same durable Job is rejected on the normal production path.
- `App.acquireJobLock` deliberately preserves optional-lock behavior when `JobLock == nil`. Tests and embedders can construct an App without the lock; before the hardening below, duplicate-ID replacement was reachable in that configuration.
- The lock and Registry are separate protection layers: the JobLock coordinates durable Job execution across App/process entry points; the Registry mutex serializes process-local session registration, input delivery, and cleanup. Neither makes the Inbox durable.

### Decision and implementation status

This was a real API hardening gap and has now been addressed on PR #126:

- Added `Registry.StartUnique(parent, id)`, which validates the ID and atomically rejects an already-active ID with `ErrAlreadyExists`; it never returns or shares the existing Session.
- Migrated all five App-level Session creation paths—fresh single-Agent Job, fresh DAG Job, DAG Resume, delegated Child Job, and Parent Resume—to `StartUnique` and identity-bound `DoneSession(sess)`.
- A follow-up found DAG Step Sessions were created separately inside `Executor.sessionFor` and were never unregistered after a Step finished. `sessionFor` now uses `StartUnique`; `runOne` defers `DoneSession(sess)` immediately after successful registration, covering normal completion, Agent failure, replay-complete, and recovery-blocked returns.
- Added `DoneSession`, which cancels the supplied Session but removes the registry entry only when that exact Session pointer is still current. A stale deferred cleanup therefore cannot unregister a newer Session reusing the same ID. DAG Step sessions are now also scoped to one `runOne` execution and cleaned up on every exit path.
- Retained the old two-result `Start` signature for source compatibility, marked it deprecated, and made duplicate use fail loudly with a panic rather than silently replacing the active Session. New code must use `StartUnique`.
- Added tests for duplicate rejection without replacement, concurrent duplicate starts, empty IDs, and stale cleanup after an ID is reused.

The canonical CLI path remains protected by the database-derived JobLock. The Registry uniqueness check is an independent process-local defense, so custom App composition with a nil JobLock now also rejects duplicate active Session IDs at registration. This does not make the Inbox durable and does not replace JobLock coordination across processes. The latest implementation head is PR #126 commit `9fb387eb4f1f72a2524ce96a09173e4a3081f9db`; its exact-head Standard CI and Host Runtime acceptance are pending. Do not mark this change accepted until both applicable runs pass.

## 14. Inbox acceptance, completion, and replay arbitration boundary

A follow-up review of `kernel/session/control.go`, `kernel/session/loop.go`, and `kernel/eventlog/replay.go` confirms three related semantics that must be treated as one lifecycle contract:

- The process-local Inbox is bounded to 16 entries. When full, `Registry.Send` drops the oldest queued input and accepts the newest one. The caller receives no indication that an earlier queued input was evicted; a nil return means only that this particular input entered the in-memory queue.
- `Agent.RunHistory` polls at the beginning of each ReAct iteration. After a model call returns, it checks cancellation and records whether the response was accepted, but it does not arbitrate newly queued Steer/Queue inputs before accepting a final answer or dispatching the response's tool calls. A Steer/Queue arriving during the model call therefore does not affect that response; if it is final, the input may remain unconsumed.
- The current Send/Done mutex ordering does not by itself close the execution-completion race. An Agent can decide to return, then a concurrent Send can enqueue successfully before the caller's deferred `DoneSession` obtains the Registry mutex. That input is accepted into a Session whose Agent has already stopped and will never poll it. The current registry has no explicit closing/accepting state.

Replay imposes an additional constraint on any future post-call arbitration: `eventlog.Replay` rejects a `user_input` event that appears while a model tool round is unfinished. If a newly arrived Steer/Queue input wins arbitration after a model response containing tool calls, Loom must durably represent every call that was not dispatched as not-executed before appending the new user input. Otherwise the replay history is ambiguous and must fail closed. Already-started tool calls remain subject to the existing unknown-outcome reconciliation rule; they must not be relabelled not-executed merely because a new input arrived.

### Decision

Do not patch this by adding an isolated extra `Poll`. A correct stronger contract needs one coordinated design covering:

1. an explicit Session accepting/closing transition serialized with `Send`;
2. a documented overflow policy, including whether eviction is acceptable or must return a visible overflow result;
3. a post-model-call arbitration point before final-answer acceptance and before tool dispatch;
4. durable not-executed outcomes for tool calls skipped by arbitration, compatible with Replay's pending-round rules;
5. a clear rule for final-answer-versus-late-input ordering and for whether a successful Send guarantees consumption, durable recording, or merely queue admission.

Until that design is implemented, retain the current bounded next-iteration behavior and describe its limits accurately. This is a post-P7 architecture review item; it does not change P7-E retrieval scope, does not imply durable Inbox delivery, and does not authorize exactly-once claims.

## 15. Interrupt input is control-delivered but not event-logged

A focused trace from `App.Steer` through `Registry.Send` and `Agent.RunHistory` found that Interrupt currently has different persistence semantics from Queue/Steer:

- `App.Steer(..., Interrupt: true)` calls `Registry.Send` with an Interrupt input.
- `Registry.Send` enqueues the input and immediately cancels the Session context with `ErrInterrupted`.
- `RunHistory` checks `Checkpoint(ctx)` before polling the Inbox at the top of each iteration. If Interrupt arrives during a model or tool call, the post-call/tool checkpoint returns the cancellation before the next Inbox poll.
- Even if the Interrupt branch in the Inbox switch is reached, it returns `ErrInterrupted` without calling `LogUserInput`.

Consequently, Interrupt reliably acts as an in-process cancellation signal, but its text/mode is not guaranteed to appear in the durable SessionEvent history. The schema and session log documentation allow `user_input.mode = interrupt`, so the implementation and documented event contract are not fully aligned. Existing tests verify context cancellation, not durable recording of the interrupt request.

### Decision

Treat this as an audit finding for the coordinated Session input protocol, not as a standalone logging patch. A fix must define how the control request is durably recorded when cancellation is already active, how logging failure affects cancellation (cancellation must not be delayed or lost), and how the event is ordered relative to any in-flight model/tool outcome. The eventual implementation should add tests for Interrupt during a model call, Interrupt during a tool call, and Replay of the resulting event sequence. Until then, describe Interrupt as immediate process-local cancellation, not as a durable user-input event.

## 16. PauseGate is a cooperative primitive, not a wired Job control feature

The current control implementation contains `PauseGate` and `Checkpoint`, and `StartUnique` attaches a gate to each process-local Session context. The Agent calls `Checkpoint` before each ReAct iteration and before tool execution. This gives the primitive cooperative semantics only:

- Pausing cannot preempt a model/provider call or a tool function already in flight; the current operation must return before a later checkpoint can observe the paused gate.
- A pause that arrives during an operation may therefore allow that operation's response or side effect to complete before the next checkpoint blocks.
- The current App/CLI/control HTTP surface exposes Steer and Interrupt, but no corresponding Pause/Resume operation that looks up the active Session and changes its Gate. The CLI command switch likewise has no pause/resume command.
- The current `kernel/session/control_test.go` covers Registry start/send/done races, but does not exercise PauseGate behavior or pause interaction with model/tool calls.

### Decision

Do not describe Loom as currently offering an operational pause/resume control feature. Keep PauseGate as an internal cooperative checkpoint primitive until a concrete product requirement justifies wiring it through App and control surfaces. Any future implementation should define whether pause takes effect before or after the in-flight model/tool operation, how pause state behaves across process restart (currently it is process-local), and how pause/resume races with Session completion. Add tests for pause before a model call, pause during a model call, pause before tool dispatch, and cancellation while paused. This is distinct from durable Job Resume, which reconstructs execution from persisted Job/DAG/SessionEvent state.

## 17. Replay currently treats every user_input mode as conversational content

A further read of `kernel/eventlog/replay.go` shows that the replay reducer decodes both `text` and `mode` from `user_input`, but currently appends the text as a user message without branching on the mode. Thus:

- Queue and Steer are reconstructed as conversational user messages.
- An `interrupt` event, if newly persisted without changing Replay, would also be reconstructed as a conversational user message rather than a control/cancellation event.
- The current runtime does not reliably persist Interrupt in the first place, so this is a latent compatibility boundary, not evidence that existing histories are currently replaying Interrupt as text.

### Decision

The coordinated Interrupt persistence change must also define replay semantics by mode. Do not simply start logging Interrupt with the existing `LogUserInput` method and assume recovery will be correct. Decide whether an interrupt event is (a) audit-only and excluded from reconstructed messages, (b) a durable terminal/cancellation marker that blocks automatic resume, or (c) a user message with explicit intent to continue after restart. The choice must be represented in `ReplayResult` and covered by ordering tests alongside in-flight model/tool outcomes. Until then, keep the current process-local cancellation behavior and do not claim durable interrupt replay.


## Session input mode validation (2026-12-25)

The process-local Registry accepted arbitrary integer values for `session.InputMode`. The consumer handled only Queue, Steer, and Interrupt, with no default branch; an unknown value could therefore be removed from the Inbox and silently discarded. The string conversion helper also defaulted unknown values to the Queue label, which could misclassify invalid input if reached outside the normal Registry path.

PR #126 now rejects unknown modes in `Registry.Send` before enqueue or cancellation, and the Agent Inbox consumer fails closed if an invalid value is injected through the exported channel directly. Regression coverage checks negative and out-of-range values, verifies no enqueue, and verifies no accidental session cancellation. This is input-contract validation only; it does not change the existing Queue/Steer/Interrupt timing or persistence semantics.

Code commits: `a8eeae9454a0de1c6b5b5e9efa608bfeb5597a48`, `96a7292dff6672b3b41fc4252b0cb95b84e98e12`, and `1c72c5794f8da8b7bd6cdd74022af4bc2d45180a`. The formatting-only follow-ups are `cba826f17590a6f0a7264c11faf2058b0293eae6` and `7c634e5bc29c711b610525a6469f8303ac50ca02`. Exact-head Standard CI passed. Linux Bubblewrap passed; the macOS Seatbelt job was cancelled before starting and has been re-queued for a job-level rerun. Do not interpret that cancellation as a code failure or as a completed host acceptance.


## 18. Step-limit final-summary call does not arbitrate pending Inbox input

A focused read of the tail of `Agent.RunHistory` found that the normal ReAct loop polls the Inbox only at the beginning of its bounded iterations. When the loop exhausts `MaxSteps`, it appends an internal progress-summary prompt and performs one additional model call with tools disabled. That final-summary path performs cancellation checkpoints and persists model-call acceptance, but it does not poll or arbitrate Queue/Steer input before accepting the summary response.

Therefore a Queue/Steer input arriving during the last regular model/tool iteration, or during the final-summary model call, can remain pending while `RunHistory` returns a progress summary. This is consistent with the existing next-iteration-only contract, but it is an additional concrete exit path where successful Inbox admission does not imply consumption. Interrupt remains different because cancellation is observed by the checkpoints.

### Decision

Do not add a one-off Inbox poll to the final-summary path. It must be handled by the same coordinated post-call arbitration and Session closing protocol described in Section 14, including the durable treatment of any unexecuted tool calls and the final-answer-versus-late-input ordering. Until that protocol exists, document the final summary as a bounded progress response that may leave late Queue/Steer input unconsumed.



## 19. Session input target is reserved, and Inbox admission is not durable delivery

A focused review of `kernel/session/control.go`, `kernel/session/loop.go`, and the current `App.Steer` path found two related boundaries:

- `session.Input` exposes a `Target` field whose comment describes optional delivery to one Step or child Agent. The current `App.Steer` API does not populate it, and `Agent.RunHistory` does not inspect it: Queue/Steer inputs are appended to the current Agent's conversation without target filtering. A non-empty Target passed directly to `Registry.Send` is therefore not a targeted delivery contract and must not be presented as one.
- `Registry.Send` returning nil means only that the in-memory bounded Inbox accepted the input (and, when full, may have evicted its oldest pending item). `Agent.RunHistory` removes an input with `Poll` before it appends the corresponding `user_input` event. If that event append fails, the Agent returns an error; the polled input is no longer in the Inbox, and no durable event proves it was delivered. The in-memory conversation append and steer hook happen before the logging error is returned, but the model call is not started after that error.

### Decision

Keep targeted Step/child delivery explicitly unsupported until a real routing contract exists; do not silently imply that the current `Target` field routes input. PR #126 now preserves the field for source compatibility but marks it reserved and rejects every non-empty Target in `Registry.Send` before queue admission or cancellation. This prevents callers from mistaking an ignored target for successful targeted delivery. A regression test verifies rejection leaves both Inbox and Session context unchanged. Actual Step/child routing remains unimplemented.

Treat successful `Send` as process-local queue admission only, not durable acceptance or guaranteed consumption. The unified protocol must define how dequeue and event persistence are ordered, what happens on log failure, whether a failed input is restored/retried or reported as undelivered, and how overflow is surfaced. Do not add an isolated requeue that can duplicate or reorder inputs under concurrent Send/Interrupt/Done; solve it with the same Session lifecycle and event-ordering design as Section 14.


## 20. Mixed Step reset and conversational Steer options are now rejected

The `SteerOptions` contract defines Step reset and Queue/Steer/Interrupt input as mutually exclusive control paths. The CLI accepts both `-step` and `-interrupt` flags, however, and the App previously selected the Step path while silently ignoring the accompanying text or interrupt intent.

PR #126 now rejects a request that combines a non-empty Step with either text or Interrupt before looking up or mutating the target Job. Step-only reset remains unchanged; Tier1 text/Interrupt and DAG Step reset continue through their existing separate paths. A regression test covers both mixed combinations.

Implementation: PR #126 commits `5a30181ebd236fc2efd7abb13be6ec9be2467e07`, `2bc6ec5799fe86aaedaebb15fa609abb8ebafc20`, `235568111275049f9679570a57d4176613a867cc`, and `f48bb4bc4f27de9b5de3ea7efcbdc18acb643a15`. Exact-head Standard CI and Host Runtime acceptance for the final PR #126 head are required before these guards are considered validated.


## 21. Replay now rejects unknown user-input modes

The replay decoder previously read the `mode` field but ignored its value, treating every value—including an unknown future or malformed mode—as an ordinary user message. The runtime producer validates `session.InputMode`, but persisted event data and direct `eventlog.Logger.LogUserInput` callers are separate trust boundaries.

PR #126 now accepts the known modes `queue`, `steer`, and `interrupt`, plus an empty mode for legacy compatibility, and rejects any other value with the event sequence in the error. This is schema validation only: it does not solve the already documented semantic issue that replay currently reconstructs a known `interrupt` event as an ordinary user message. Distinct Interrupt replay semantics remain deferred to the unified Session protocol.

Implementation: PR #126 commits `a3e04562a34e427401419c458627f539b498b527` and `5afa6035a7fda752bc0531d2f64f23f64e318301`. Exact-head Standard CI and Host Runtime acceptance are required.


## 22. User-input mode write/read contract

Follow-up reviewed against PR #126 code head `fb6208768fe3c31bfaa3f9e6a05e62c61a1bb4cd`.

- `Logger.LogUserInput` now validates non-empty modes before appending. The accepted values are `queue`, `steer`, and `interrupt`; empty mode remains accepted for compatibility with legacy callers/events.
- `Replay` independently validates persisted mode values and rejects unknown values rather than silently converting them into ordinary user messages.
- Logger tests cover rejection without append, all accepted values, and preservation of the nil-Logger no-op contract. Replay tests cover unknown persisted values.
- This closes the malformed-mode producer/consumer gap only. It does **not** define distinct replay semantics for `interrupt`, make Inbox delivery durable, or solve late-input arbitration. Those remain separate lifecycle/protocol work and must not be inferred from validation alone.
- Exact-head CI and Host Runtime checks for code head `fb6208768fe3c31bfaa3f9e6a05e62c61a1bb4cd` are pending at the time of this documentation commit.


## 23. Replay fail-closed tool-round boundary clarification

Reviewed against PR #126 code head `9ee4d75e9a6ee5225c90753863cecfe5419fd3dd`.

- Replay rejects a `user_input` event while a tool round or tool attempt remains unresolved. This is intentional fail-closed behavior: accepting the new input could pair it with an incomplete set of tool results and produce an invalid continuation history.
- A comment that described returning partial history was stale and contradicted the implementation. It has been corrected; runtime behavior and existing regression test `TestReplayRejectsUserInputInsideUnfinishedToolRound` are unchanged.
- This does not implement late-input arbitration or make Inbox delivery durable. Those remain separate session lifecycle protocol work.
