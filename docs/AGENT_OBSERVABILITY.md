# Agent Observability — foundation and implementation plan

Status: architecture baseline for the next runtime capability slice. This document audits existing Loom primitives and defines the minimum useful observability contract. It does not introduce a second execution state store or require an external telemetry service.

## 1. Product requirement

Loom must make autonomous execution understandable and diagnosable without requiring users to inspect raw prompts, model transcripts, tool arguments, or internal chain-of-thought.

Observability is a Runtime capability, not merely an Insights dashboard feature. It must answer, for each Job:

- What was the Agent trying to accomplish at this stage?
- Which Agent/session/task performed the work, and who delegated it?
- What decisions changed the execution plan, and what concise user-safe reason was recorded?
- Which model/provider/route was used, how long did it take, and what usage did the provider actually report?
- Which tools were requested, authorized, started, completed, denied, or left with an unknown outcome?
- Which dependencies blocked progress? What failed, timed out, was cancelled, retried, resumed, or reconciled?
- Which evidence and child reports contributed to the final result?

The interface must distinguish observed facts, derived summaries, estimates, and unavailable data.

## 2. Existing foundations (do not duplicate)

The repository already contains meaningful parts of this capability:

1. `kernel/api.SessionEvent` and `kernel/eventlog.Logger` persist user input, model calls, tool attempts/outcomes, and step boundaries.
2. SQLite `session_events` is append-only and writes a redacted search projection in the same transaction. The raw event log is not a safe UI/API payload.
3. `kernel/trace` creates hierarchical spans with TraceID, SpanID, ParentSpanID, duration, status, attributes, and an Exporter abstraction. It currently defaults to `NoopExporter`; a JSONL exporter exists.
4. The session ReAct loop and router already create spans; tool attempts are durably recorded before side-effecting calls.
5. `plugins/orchestrate/executionview` rebuilds a read-only projection from Job, session events, delegation records, and child Jobs. It deliberately summarizes events without copying raw prompt/arguments/output.
6. The Execution UI already shows parent/child Agents, delegation tasks, timeline, unresolved tool attempts, and per-Agent/model usage where provider data is available.

The next work must close gaps in these existing paths, not create a parallel event bus, job database, or front-end-owned execution state.

## 3. Three complementary data layers

### A. Durable execution facts (event log)

Append-only events are the audit/recovery source for facts that must survive restart: input accepted, model call completed, tool attempt started/completed/reconciled, delegation invocation, plan/task lifecycle, approval, cancellation, timeout, resume, and finalization.

Events need stable identities and correlation fields: workspace ID, parent Job ID, session/Agent ID, delegation invocation/tool-call ID, task ID, trace ID/span ID when available, event sequence, timestamp, schema version, and event kind.

Only add a new event kind when the fact is not already represented reliably by an existing event or durable Job/delegation record. Event writes that are required for recovery or correctness must fail closed; optional diagnostic enrichment must not turn an otherwise safe operation into a failure.

### B. Distributed execution traces (spans)

Spans answer where time and failures occur. Maintain parent-child relationships across:
- Job execution and classification;
- Agent turn / model request;
- tool authorization, queue wait, and execution;
- delegation scheduling and each child Job;
- dependency wait, resume/recovery, and final report.

Every span should carry bounded, low-cardinality attributes for workspace/job/agent/task/tool/provider/model/route and outcome. Correlation identifiers must link parent and child Job traces even when child execution runs concurrently or in another process. Do not put prompts, completions, API keys, tool arguments, or arbitrary user content in span attributes.

The existing trace exporter abstraction should be wired to a local, opt-in, rotation/bounded-storage sink before adding an external collector. The default must remain safe and useful without a remote telemetry service. Export failures must not corrupt Job lifecycle; durable facts remain in the event log.

### C. Derived operational metrics

Derive metrics from durable facts and provider usage, not from guessed counters:
- queue wait, execution duration, model latency, tool latency;
- model calls, input/output/cache/reasoning tokens with per-field availability;
- tool success/denial/failure/unknown-outcome counts;
- Agent/task outcomes, retries, resumes, cancellations and timeouts;
- delegation fan-out, dependency wait, critical path and parent/child contribution;
- cost only when provider/model pricing and its effective version are known.

Cache hit/miss are subsets of input, not additional tokens. Parent aggregates must not double-count child usage. Unknown or unreported values must remain unavailable, not zero.

## 4. Decision visibility without chain-of-thought capture

Loom should expose concise structured decision records, not hidden reasoning transcripts.

Examples:
- classification: `tier=dynamic_plan`, confidence/source if actually available, concise reason code;
- delegation: why delegation was useful, selected capability/Agent, task count and dependency rationale;
- replanning: triggering event, affected tasks, concise reason, previous/new plan version;
- recovery: detected state, safety decision, whether execution resumed or was blocked.

A decision record must contain a short, bounded summary or reason code authored for observability. Never persist or display private chain-of-thought, full internal scratchpads, or unrestricted model reasoning. A model's self-reported explanation is untrusted descriptive data, not proof that the action was correct.

## 5. User-facing surfaces

### Execution (one Job)

The Execution page is the live operational view:
- overall Job lifecycle and current phase;
- parent Agent and dynamically created child Agents;
- task graph/dependencies and actual state transitions;
- chronological events with actor, action, duration, and outcome;
- model/provider calls and per-Agent usage with data provenance;
- tool lifecycle, approval/denial and unresolved side-effect outcomes;
- replan/recovery history and final report/evidence.

Use a timeline plus a compact task graph/list. Do not require users to understand trace IDs. Provide expandable technical details for diagnosis without exposing secrets or raw payloads.

### Insights (across Jobs)

Insights is an aggregate view for trends: latency, token/cache use, cost with pricing provenance, reliability, Agent performance, tool failure patterns, and workflow bottlenecks. It must be built from the same durable source and projections; it is not a second source of truth.

### Diagnostics (local operator detail)

A local diagnostic export may include trace IDs, event IDs, sanitized error classifications, and bounded technical attributes. It must be explicit, scoped to a workspace/Job, and redact secrets and raw user content by default.

## 6. Privacy, security, and retention

- Never expose raw SessionEvent payloads through public APIs or HTML.
- Trace attributes are filtered at the `kernel/trace` API boundary: payload-like keys (prompts, completions, requests, arguments, results, etc.) and non-scalar values are dropped; scalar strings are secret-redacted and capped at 256 bytes. Error spans record only a stable error class (including cancellation/deadline/permission classes), never arbitrary `err.Error()` text.
- Event-log raw payload access remains a privileged internal recovery/debug operation; UI consumes sanitized projections.
- Keep workspace authorization checks before reading or recovering any Job.
- Local trace files, if enabled, use mode `0600`, rotate at 10 MiB, and retain at most three numbered backups. A single JSONL span record is capped at 64 KiB; oversized error text and attributes are omitted while trace/span IDs and outcome remain. The default remains opt-in, and `stderr` is an explicit unbounded operator-selected destination.
- Telemetry export is opt-in; no default remote upload.
- Redaction must be tested with sentinel secrets across event projections, trace exports, HTML, logs, and diagnostic bundles.
- Observability must not weaken loopback authentication or create a new network listener.

## 7. Delivery sequence

1. **Audit and correlation contract** — map current span/event coverage, identify missing lifecycle transitions and ensure Job/Agent/task/delegation correlation survives concurrent child execution.
2. **Persisted semantic lifecycle** — add only missing structured events for classification, plan creation/revision, task state transitions, recovery and finalization; version payload schemas and test replay compatibility.
3. **Trace export wiring** — configure opt-in local JSONL export with rotation/size limits, safe attributes, and parent/child trace propagation; preserve Noop default.
4. **Execution UI observability** — show phase/decision/outcome/duration and task dependencies using the existing read model; no raw transcript.
5. **Metrics and Insights** — derive reliable latency/usage/reliability metrics and add pricing only with versioned data.
6. **Real workload validation** — exercise dynamic replan, partial failure, timeout, cancellation, resume, unknown tool outcomes and concurrent children; verify every visible state can be traced to durable evidence.

## 8. Acceptance principles

- A user can explain what each Agent is doing and why the execution is currently waiting or changing direction without reading raw prompts.
- A developer can trace a slow or failed Job from parent Job to Agent turn, model call, tool call, and child Job.
- A restart does not erase durable execution history; derived views can be rebuilt.
- Concurrent child spans retain correct parent/trace correlation.
- Missing telemetry never becomes fabricated success, zero usage, or a false progress percentage.
- Telemetry loss cannot silently authorize replay of an unknown side effect.
- No raw secret or unrestricted reasoning is exposed by the UI, API, logs, or trace exporter.
