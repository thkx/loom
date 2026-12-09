# Loom baseline audit (2026-12-09)

Status: initial evidence-backed baseline, not a final architecture verdict.

This document records repository facts checked on 2026-12-09 before further implementation. It deliberately separates verified facts from questions that still require source-level review. It does not authorize merging any pull request.

## 1. Repository and integration state

- Default branch: `main`.
- `main` HEAD at inspection: `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` (`feat: separate redacted RAW-RAG search projection from raw events`).
- The repository had 18 open pull requests at the latest re-check on 2026-12-09 (the initial count of 19 was stale). Most are Draft and several form stacked branches rather than independent changes.
- PR #29 is based on `feature/memory-import-apply` (the current head of PR #14), not directly on `main`. It contains 205 commits and changes 40 files (+5,511/-216).
- PR #31 is based on `feature/raw-artifact-store-v1` / PR #29. PR #30 is an earlier alternative read-API line based on the same artifact branch.
- PR #28 is an earlier artifact-capture line. PR #29 is the newer artifact-store line.
- PR #23 and PR #27 are overlapping memory-import CLI lines; PR #27 is based on the current PR #14 head.
- PRs #10–#14 form the archive/import sequence: archived-job execution mode, retention, V3 provenance, archive validation, and transactional import.
- PR #25 (stacked-PR CI) is open and non-Draft; PR #26 (independent validation runner) remains Draft.
- No PR was merged or modified as part of this audit.

### Exact-head CI evidence

The following GitHub Actions runs were checked against the exact PR head SHA, not inferred from a branch's general status:

| PR | Head SHA | Run | Result |
|---|---|---:|---|
| #14 | `596820b041fc2aeec3c3f0c6f03f51436779f064` | 47978349130 | success |
| #29 | `2da24671b818fb6233dd7136aa3a950c5065b9fe` | 48195650173 | success |
| #31 | `1c25ad8fcb22d0a560cded742a0949f8ccf1ae4f` | 48185891555 | success |

Passing CI proves the tested commit passed the configured jobs. It does not establish that the design is still necessary, that stacked changes are ready to integrate, or that the user's local acceptance is complete.

## 2. Confirmed architecture facts

### 2.1 RAW memory

- `session_events` is the raw append-only session/execution record used for replay.
- The FTS5 search path uses a separate derived redacted projection; raw payloads are not rewritten by search redaction.
- The current SQLite database is restricted to owner-only file permissions on Unix-like systems, but raw session payloads are not encrypted at rest.
- Memory export preserves raw event payloads. A checksum detects accidental corruption/truncation; it is not encryption or access control.
- Embeddings/vector storage are not currently required by the implemented retrieval path. The RAW-RAG design explicitly makes embeddings optional pending retrieval-quality evidence.

### 2.2 Team / identity foundation versus usable Team Profile

Verified implementation:
- `kernel/api` contains `User` and `IdentityProvider`.
- `kernel/perm.ImplicitIdentity` exists for personal mode.
- `plugins/auth/basic.Provider` exists and uses PBKDF2-HMAC-SHA256 (600,000 default iterations) for password verification.
- SQLite schema contains a `users` table.
- `plugins/frontend/ctl.Server` supports an optional `IdentityProvider` and checks identity on its five control routes when one is supplied.

Verified integration gaps on `main`:
- `cmd/loom/main.go` does not import or construct `plugins/auth/basic`.
- `configureControlServer` constructs `ctl.Server` without setting `Identity`; the CLI therefore does not activate the Team identity provider.
- `main.go` does not select an implementation from `LOOM_AUTH_PROFILE`.
- `ctl.listenLoopback` rejects non-loopback bind addresses. This is appropriate for the unauthenticated local control endpoint, but it is not a remote Team API.
- The SQLite `jobs` schema has no `owner_id`; `JobStart` does not persist an owner. Session-event reads are not owner-filtered.
- `basic.Provider.CanApprove` currently distinguishes only admin/approver from member; it does not implement per-tool or risk-level policy.
- The shared Store abstraction and PostgreSQL backend described in Team Profile design are not implemented as a complete backend seam.

Conclusion: there are useful identity/authentication building blocks, but the current `main` branch does not provide a usable multi-user Team Profile or tenant data isolation. Do not describe Team Profile as complete. Conversely, do not rebuild the identity primitives without first reconciling the existing code and design.

### 2.3 Artifact branch

PR #29 is a substantial SQLite-first implementation covering artifact blobs/refs, capture, archive lifecycle, import/export, and workspace purge. PR #31 adds bounded workspace-scoped read and metadata-only search. Both exact heads passed CI.

This audit does not yet conclude that all of this scope is required. The next review must map each capability to a concrete invariant or user-facing workflow, inspect concurrency and lifecycle interactions, and compare it with simpler filesystem/workspace-based alternatives.

## 3. Initial findings and priority

### Finding A — Integration backlog is currently harder to reason about than the mainline itself

There are 18 open PRs, multiple stacked branches, and overlapping alternatives in memory-import CLI and artifact capture/read work. The default branch remains at the RAW-RAG projection commit while newer work sits in stacked branches.

Risk: it is easy to mistake a passing leaf PR for an integrated project capability, or continue extending a branch whose base has not been accepted.

Action: create a dependency map for open PRs and classify each as canonical, superseded, prerequisite, experiment, or obsolete. Do not merge or close anything during this classification.

### Finding B — Team Profile is a design and integration gap, not merely a missing PostgreSQL driver

The authentication primitives exist, but the CLI does not wire them; current job/session data has no owner boundary; and the local control server is loopback-only.

Risk: adding PostgreSQL alone would not make multi-user use safe. Identity must be propagated through task creation, storage reads, event logs, artifacts, approvals, and tool execution.

Action: review the complete identity/ownership flow before implementing the Postgres backend or exposing a remote API.

### Finding C — Raw-memory confidentiality is not solved by search redaction

The derived search projection is redacted, but raw session events and exports intentionally retain original content. File permissions are not at-rest encryption.

Risk: users may assume that search redaction protects the underlying database or exported archives.

Action: define the threat model, key ownership/lifecycle, backup/export handling, and retention requirements before choosing SQLCipher, application-level encryption, or another approach. Do not add encryption dependencies without a reproducible build/CI path.

### Finding D — Artifact work needs a necessity and lifecycle review before further expansion

Artifact APIs and archive/purge logic are substantial, but their relationship to ordinary workspace files, Git history, task recovery, and user-visible artifact retention must be justified.

Action: review the artifact model, archive semantics, purge concurrency, and read/search APIs together. Avoid adding another artifact feature until the review identifies a concrete missing invariant.

## 4. Next audit sequence

1. Build the open-PR dependency/supersession map and identify the canonical integration path.
2. Review the runtime execution lifecycle: Session, Planner, DAG, Executor, resume/replay, cancellation, and side effects.
3. Review data lifecycle end-to-end: raw events, derived projections, workspace identity, memory import/export, artifacts, purge, and encryption.
4. Review Team Profile end-to-end: identity, owner propagation, authorization, approval, job locking, storage isolation, and remote transport.
5. Reconcile README/PLAN/TODO/design docs so they distinguish implemented, CI-verified, locally accepted, designed-only, and superseded work.
6. Only then publish the revised architecture decisions and choose the next implementation slice.

## 5. Guardrails

- No pull request merge without explicit user authorization.
- No force push, destructive branch operation, or real-user database purge.
- Do not call a feature complete based solely on type declarations, design documents, or passing tests.
- Do not add distributed infrastructure, vector databases, encryption dependencies, or new UI surfaces without a demonstrated requirement and verification path.
- Prefer the smallest change that closes a verified gap.


## 3.1 Open-PR dependency and supersession map (re-check 2026-12-09)

| PR | Classification | Relationship / current assessment |
|---|---|---|
| #5 | Design investigation | At-rest encryption threat model and options; no production implementation selected. Keep as a design reference, not a delivery prerequisite. |
| #6 | Alternative experiment | Isolated Vault POC using rollback-journal mode; explicitly not compatible evidence for the current WAL production configuration. |
| #7 | Alternative experiment | Isolated SQLCipher POC with CGo/OpenSSL; parallel candidate to #6, not a production decision. Compare evidence before selecting either; neither authorizes a driver change. |
| #9 | Design reference | Artifact capture design; the later #29 implementation has materially advanced beyond this proposal. Preserve as rationale, but reconcile status/docs before calling it current implementation guidance. |
| #10–#14 | Stacked memory-history sequence | Execution-mode boundary, retention/provenance, validation, then transactional import. #14 is the current import-apply base used by later work. #12's body says it carries #11's retention work even though branch base metadata points at #10; verify actual ancestry/diff before treating PR base fields as the complete dependency graph. |
| #23 | Superseded CLI candidate | Older memory-import CLI line. #27 is the later synchronized CLI line based on current #14 head. Do not continue both implementations. |
| #24 | Independent correctness fix | Atomic publication of workspace memory exports; separate from import stack and potentially valuable on mainline, subject to review of filesystem portability/durability limits documented in the PR. |
| #25 | Independent CI fix | Removes pull-request base-branch allowlist that can silently exclude future stacked PRs. Non-Draft; runtime CI validation remains its stated gate. |
| #26 | Supplementary validation tooling | Local validation runner; does not repair GitHub runner provisioning and does not replace exact-SHA CI evidence. |
| #27 | Current CLI candidate | Later Memory Import CLI implementation stacked on #14; its body records synchronization to the current #14 SHA. Prefer this line over #23 for review, not automatic merge. |
| #28 | Superseded capture candidate | Earlier parallel artifact capture implementation on the memory-import base. #29 is the more complete successor line. |
| #29 | Canonical current artifact implementation candidate | Workspace-scoped Blob/Ref capture plus V4 archive/export/import and CLI, stacked on #14. Large scope; review necessity and lifecycle before integration. |
| #30 | Superseded read-API candidate | Stale read API branch on the artifact base. |
| #31 | Canonical current read-API candidate | Rebased read/search API on current #29 head; latest of the two read API alternatives. |

Recommended review order (not merge authorization): verify #10–#14 ancestry and safety contracts; review #27 against #23; review #29 as the sole artifact implementation candidate against #28; review #31 against #30; then assess independent #24/#25 and keep #6/#7 as competing experiments. No branch has been closed, rebased, or merged by this audit.

## 3.2 Runtime execution lifecycle — source-level findings on main

Reviewed source paths on `main`: `plugins/orchestrate/loop/app.go`, `plugins/orchestrate/dag/dag.go`, `kernel/session/loop.go`, `kernel/eventlog/logger.go`, `kernel/eventlog/replay.go`, and `plugins/store/sqlite/session_events.go`.

Confirmed positive foundations:
- A DAG plan is persisted before agents execute; step status writes are checked on the ordinary success path, and a failed save downgrades the in-memory step rather than allowing the executor to report a false success.
- Resume is workspace-aware when the App has a WorkspaceID, and an injected JobLock can prevent concurrent Resume of the same job.
- Session event writes atomically append the raw event and its redacted search projection in one SQLite transaction.
- Replay only restores complete model/tool rounds, and the tool event explicitly distinguishes an executed empty result from a denied/non-executed call.

High-priority correctness risks requiring a focused regression test and fix:
1. **External side-effect ambiguity on crash.** In `kernel/session/loop.go`, `execTool` invokes `t.Fn` before its deferred `LogToolCall` append. If the process exits after the external side effect but before the event is durably appended, `kernel/eventlog/replay.go` sees an incomplete tool round and discards it, assuming the tool did not execute. That assumption is not guaranteed by the actual ordering. Resume may issue the model/tool call again and duplicate an external side effect. Event logging failure after a successful `t.Fn` also returns an error, but cannot undo the side effect. This is the most important execution-reliability gap found so far. A safe design needs explicit intent/start/result states and a tool-specific idempotency or reconciliation contract; a generic exactly-once claim is not realistic for arbitrary external tools.
2. **Replay-complete persistence failure is ignored.** In `plugins/orchestrate/dag/dag.go`, `tryReplay` calls `d.SetDone` and then `saveOrWarn`; it returns `handled=true` even if persisting Done fails. The normal `runOne` success path explicitly downgrades the in-memory step when SaveStep fails. The replay-complete path should follow the same fail-closed rule, otherwise downstream steps can execute on an unpersisted completion.
3. **Plan persistence is incremental, not atomic.** `persistPlan` inserts missing steps one by one before execution. A crash during this loop can leave a partial persisted DAG. `Resume` reconstructs its plan from whatever rows exist, but the reviewed path does not compare the persisted step set against an immutable plan manifest/hash. A partial plan could therefore be mistaken for the whole plan. Need a crash-injection test and either atomic plan publication or an explicit plan-completeness marker/hash before resume is trusted.
4. **Job-level terminal writes are not consistently checked.** `App.runSingleAgent`, `runDAG`, and `Resume` call `JobEnd` while discarding its error. This can return a successful result while durable job status remains stale (or hide failure-state persistence). The step-level save handling is stronger than the job-level lifecycle handling.

Scope/qualification:
- These are source-level findings, not claims that a production incident has occurred.
- A JobLock is optional in `App`; the default single-process personal profile may be safe without a distributed lock, but multi-process/multi-device Resume must not silently rely on a nil lock.
- Tier0 direct-answer path does not create a persisted Job/session in the reviewed `runDirect` implementation. Confirm whether this is an intentional ephemeral interaction or a history/continuity gap before changing it.
- This audit has not yet established that all four issues are untested; the next step is to inspect existing regression coverage and add narrow crash/failure-injection tests before refactoring.

## 3.3 Revised immediate priorities

1. Close the execution-reliability review with targeted tests for tool side-effect crash windows, replay completion save failures, partial plan persistence, and JobEnd failures.
2. Complete the PR ancestry/diff comparison for the stacked memory and artifact lines; do not equate PR base metadata with full commit ancestry.
3. Review the artifact lifecycle and RAW data lifecycle together, especially archive/purge semantics and the difference between local personal-mode protection and remote/team threat models.
4. Only after those findings are validated, select the smallest implementation slice. Do not introduce a distributed queue, external database, vector store, or generic exactly-once framework as a speculative fix.

### Existing test coverage checked after the source review

- `plugins/orchestrate/dag/resume_replay_test.go` covers partial-history replay and the complete-answer fast path, but the complete-answer test uses no failing StepSaver.
- `plugins/orchestrate/dag/save_error_test.go` covers persistence failure after an ordinary successful AgentRunner run, but not the `tryReplay` complete-answer branch.
- `kernel/eventlog/replay_test.go` explicitly encodes the assumption that an incomplete tool event means the tool never ran. `kernel/session/loop_eventlog_test.go` covers allowed/denied logging and failure to write the initial user-input event, but does not inject a failure/crash between successful tool execution and tool-result event append.
- The reviewed test set does not establish crash-atomic publication of a whole DAG plan or a persisted plan completeness marker.
- The inspected App lifecycle tests cover workspace mismatch and Resume locking, but do not demonstrate that JobEnd persistence errors are surfaced to callers.

These are coverage gaps in the inspected tests, not proof that no related test exists elsewhere in the repository. They define the next narrow search/test tasks.

### 3.4 Tool side-effect metadata and documented recovery contract

A follow-up comparison of `kernel/api/types.go`, `kernel/session/loop.go`, `kernel/eventlog/logger.go`, `kernel/eventlog/replay.go`, and `docs/SESSION_LOG.md` sharpens finding #1:

- `api.Tool` already declares `Idempotent` and `Irreversible` metadata. The current `execTool` path does not consult either field when recording or recovering a tool call.
- The session-log design explicitly says that an executed tool with an empty result must not be invoked again, while an unexecuted/denied call may be safely retried. The implementation records `executed=true` only in the deferred `LogToolCall`, after `t.Fn` has returned.
- Consequently, the documented `executed=true` contract protects only calls whose result event made it to durable storage. A crash after the external side effect but before the deferred append leaves no durable evidence of execution; Replay discards the incomplete tool round and the next model run may request the same operation again.
- Merely appending a `started` event before calling the tool would narrow the blind spot but would not establish whether the external operation committed. Recovery needs a first-class `outcome unknown` state. The safe action depends on tool capability: retry only when the operation is explicitly idempotent (ideally with a stable idempotency key understood by the external system); otherwise stop for reconciliation or explicit human decision. `Irreversible` should prohibit automatic retry, not be treated as equivalent to `Idempotent=false` without a policy.
- The event schema currently has only `EventToolCall` and a single result-shaped payload. A minimal next design should determine whether to evolve that payload compatibly (attempt/state fields) or add narrowly scoped tool-attempt events. It must preserve old-event replay behavior and must not claim exactly-once execution for arbitrary external tools.

This confirms a mismatch between an existing documented invariant and the actual crash window; it is not a request to introduce a generic workflow engine.

### 3.5 Resume reconstruction and terminal job-state persistence

A direct read of `App.Resume` confirms two additional details:

- Resume reconstructs the DAG from every row returned by `LoadSteps(jobID)`; it rejects an empty set and rows without Agent metadata, but there is no persisted plan manifest/count/hash to prove that the loaded rows are the complete originally planned step set. This makes the incremental `persistPlan` crash window materially relevant: a non-empty partial set can pass the current structural checks.
- Resume converts persisted `Running` steps to `Pending` in memory, relying on SQLite's startup recovery path for normal local recovery. That is a reasonable single-process/local-store fallback, but it is not a substitute for resolving whether an external tool side effect happened before the process stopped.
- `runSingleAgent`, `runDAG`, and `Resume` ignore the return value from terminal `JobEnd` writes. A successful agent/DAG result can therefore be returned to the caller even when the durable job status/result update failed. Failure-path JobEnd errors are also discarded, potentially hiding the original terminal persistence failure.
- `Resume` also defers `JobLock.Release` without observing its error. This is a secondary observability/recovery concern; lease expiry may mitigate some implementations, but callers currently cannot distinguish a clean release from a failed release.

The next implementation slice should remain narrow: first add regression tests with injected StepSaver/JobStore failures and a partial-plan fixture; then decide the smallest fail-closed changes. For tool side effects, design the event/state contract separately because it changes persisted event semantics and requires backward-compatible replay.
