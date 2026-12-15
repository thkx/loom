# PR #126 EventLog / Replay / Trace Deep Review

> Review date: 2026-12-15
> Candidate: `integration/runtime-artifact-v1-stack`
> Reviewed code SHA: `5d8539cb647975171f171912aefc5a3008e2a375`
> Scope: static source-path review of EventLog producers, replay consumer, DAG recovery, operator reconciliation, and Trace export/privacy.
> This is a code review record, not a substitute for running the tests or live-provider acceptance.

## Reviewed paths

- `kernel/eventlog/replay.go` and replay tests
- `kernel/eventlog/logger.go` and `kernel/eventlog/store_adapter.go`
- `kernel/session/loop.go` and tool-attempt regression tests
- `kernel/eventlog/resume_context.go`
- `plugins/orchestrate/dag/dag.go` (Executor.runOne, tryReplay, generation fencing)
- `plugins/orchestrate/loop/app.go` (Resume lifecycle and dagAgentRunner history injection)
- `plugins/orchestrate/loop/app_reconcile.go` (unknown-attempt inspection and resolution)
- `kernel/trace/trace.go` and Trace regression tests

## Findings

### Event production and ordering

- Logger serializes append operations per Logger instance, reloads the durable sequence before first append, advances the sequence only after a successful append, and refreshes after an append conflict.
- The session execution path writes a durable attempt-start event before invoking a tool function. If this write fails, the tool is not invoked.
- A tool function error or panic is represented as entered-but-incomplete. Failure to persist the outcome is promoted to an unknown outcome rather than treated as success.
- Cancellation is checked again after hooks/approval and immediately before attempt-start persistence.
- Parallel tool calls can interleave start and result events; Replay tracks attempts by call ID and does not require sibling calls to complete in a fixed order.
- StoreAdapter preserves raw JSON payloads and carries sequence/trace/span identity between storage rows and API events.

### Replay and recovery

- Replay rejects sequence gaps, empty/duplicate tool-call IDs, duplicate starts/outcomes, unresolved-ID reuse, malformed reconciliation, and unsupported event kinds.
- A durable start without a durable completed outcome remains an UnknownToolAttempt. DAG recovery blocks execution and replanning while any such attempt remains unresolved.
- Partial successful tool outcomes are retained as assistant/tool message pairs; unstarted sibling calls may be reconsidered, while calls with unresolved durable starts block replay.
- DAG replay read/parse failures fail closed. A replayed final answer is committed as Done without calling the Agent again; persistence failure is itself recovery-blocked.
- Generation-fenced transitions prevent stale execution from silently committing over a newer Steer generation. Late stale errors and successful stale completions both block the newer generation pending reconciliation.
- Resume takes the Job lock, checks execution mode and workspace ownership, validates plan completeness, then performs recovery and replay.
- Operator reconciliation is lock-protected, requires explicit resolution detail, validates the matching model-call/start history, appends a durable reconciliation event, reloads and replays the history, and uses generation-fenced Step writes before reopening a current-generation Step.

### Trace privacy and export

- Start, StartWithTraceID, and SetAttr pass attributes through the same sensitive-key/value filter; End sanitizes the exported attribute map again, covering direct map mutations made before End.
- Error export stores a stable error class rather than arbitrary error text.
- Exporter panics are isolated from execution; End is idempotent and concurrent End calls export once.
- The sensitive-key denylist includes normalized api_key, access-key, and cookie variants at this candidate SHA.

## Review conclusion

No concrete EventLog/Replay/Trace correctness defect was established in this static pass. The producer/consumer contracts inspected are aligned on durable attempt-start, incomplete outcomes, sequence ordering, and fail-closed recovery. No code change was made from this review; changing safety-critical replay behavior without a demonstrated failing case would add risk rather than reduce it.

## Remaining verification / limitations

- The exact-head CI evidence currently recorded for this SHA remains standard CI 8/8 and host-runtime 2/2; this review did not rerun those workflows because no code changed.
- Live external Provider and multi-Agent acceptance remain outstanding and require a controlled provider environment/credentials.
- Reviewed-agent/refine execution is intentionally not attached to Session Replay; its distinct multi-round state machine needs separate recovery/acceptance evidence before it can be treated as covered by these Replay guarantees.
- Trace attributes are held in an exported mutable map. End sanitizes direct mutations, but concurrent SetAttr/direct map mutation racing with End is not established as supported; this pass did not claim race-safe concurrent attribute mutation.
- This review is scoped to the paths above, not a complete audit of every module or the entire 104-PR/136-branch inventory.

## Next review order

1. Artifact lifecycle: capture/ref ownership, purge, archive import/export, and restore compatibility.
2. Memory import/export compatibility and transaction/cancellation boundaries.
3. Remaining Job/Worker lifecycle and full product scenario validation.
