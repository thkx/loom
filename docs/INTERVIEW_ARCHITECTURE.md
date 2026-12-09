# Loom Interview Architecture

This document describes the implementation at the Interview Edition branch head. It is an implementation map, not a target-state architecture.

## 1. System shape

Loom is a Go, single-user Agent Harness. The CLI is the composition root: it loads configuration, opens the SQLite store, constructs model/provider and routing components, registers plugins and scenario packs, then wires the session and orchestration runtime.

```mermaid
flowchart TD
    U[User / CLI] --> C[cmd/loom composition root]
    C --> O[Intent classification and orchestration]
    O -->|direct task| S[Session / ReAct Agent]
    O -->|planned task| P[Planner]
    P --> D[DAG Executor]
    D --> S
    S --> G[Permission Gateway]
    G -->|read-only / allowed| T[Tool]
    G -->|confirm required| A[Approval via loopback control API]
    A --> T
    T --> E[Executor / external effect]
    S --> L[Session Event Log]
    D --> DB[(SQLite Job / Step Store)]
    L --> DB
    S --> M[Model Router]
    M --> K[OpenAI-compatible Provider / KeyPool / Budget]
    C --> X[Plugin Host / Slots / Hooks]
    X --> S
```

The diagram is intentionally logical: the runtime is assembled in-process. It is not a distributed control plane, a multi-tenant service, or a collection of independently deployed microservices.

## 2. Main runtime boundaries

| Boundary | Responsibility | Current implementation |
|---|---|---|
| Composition root | Configuration and dependency wiring | `cmd/loom` |
| Kernel | Plugin lifecycle, Slot registry, Hook bus, permissions, sessions, Agent loop | `kernel/` |
| Model infrastructure | Provider calls, model selection, key rotation/cooldown, budget-aware routing | `plugins/model` and related model packages |
| Scenario capabilities | General and coding tools/agents | `plugins/pack/general`, `plugins/pack/code` |
| Orchestration | Intent tiers, planning, DAG validation/scheduling, replan | `plugins/orchestrate/` |
| Execution | Workspace-aware local or optional isolated command execution | `plugins/exec/` |
| Persistence | Jobs, DAG steps, facts/learning state, session events | `plugins/store/sqlite` |
| Control surface | Steer, interrupt, approval and task operations | `plugins/frontend/ctl` |

The package boundaries are real Go interfaces and in-process components. They should not be described as a fully dynamic remote plugin marketplace or distributed service mesh. The repository's seam inventory records where extension points are dynamically registered versus manually assembled.

## 3. Task lifecycle

1. The CLI creates the application graph and opens the configured SQLite database.
2. Intent classification chooses a direct Agent path or a planning/orchestration path. Classification failures fall back to the conservative single-Agent tier.
3. For planned work, the Planner produces structured steps. The DAG layer validates dependencies/cycles and schedules dependency-ready work.
4. A Session runs the Agent loop. Model requests pass through the configured router/provider path.
5. Tool calls pass through the permission gateway. Tool declarations carry their own default action; mutating code tools require confirmation by default.
6. Approved tools execute through the configured executor. Workspace file tools enforce relative-path and traversal/symlink checks; these checks are not an OS sandbox.
7. Job/step state and session events are persisted to SQLite. The event log is also used by recovery and self-heal inspection.
8. On resume, Loom reloads the job and persisted step state, reconstructs the DAG and reuses completed work while continuing eligible unfinished work. Recovery is bounded by persisted state and tool side effects; it is not an exactly-once guarantee.

The exact execution path is task-dependent. Do not claim a task used a DAG, Replan, a particular executor, or a self-heal rule unless the run trace and configuration demonstrate it.

## 4. Permission and execution boundaries

- Tool risk is declared per tool. Read-only tools can be allowed in Plan Mode; write/command tools default to confirmation.
- Human approval is an authorization checkpoint, not process isolation.
- The default `local` executor runs with Loom's OS process permissions. It is explicitly not isolated.
- Docker/Podman, Linux bwrap, and macOS Seatbelt have distinct host prerequisites and isolation limits. Their availability and self-check must be demonstrated on the machine used for the interview.
- The control API is loopback-only. The current personal-profile control API has no identity authentication; do not expose it through a reverse proxy, port forwarding, or a public interface.
- File-tool workspace path checks do not constrain arbitrary effects of a command executed by the local executor.

For an interview demo, use a disposable workspace and inspect each approval request before accepting it.

## 5. Persistence, recovery, and memory

SQLite is the current personal-profile persistence backend. It stores task/job state, DAG steps, session events, and other local state. The session event log provides an auditable execution history and a recovery input; it is not a distributed event bus.

RAW-RAG memory is workspace-scoped and uses SQLite FTS5 over raw session-event evidence with a redacted derived search projection. Retrieval can return source IDs and adjacent event context. Embedding/vector search is not part of this implementation.

The current recovery contract has explicit boundaries:

- Resume needs the same database and workspace identity.
- Relevant startup settings (for example sandbox, MCP/process plugins, and self-heal flags) must be supplied consistently by the operator; the full startup configuration is not automatically persisted.
- A tool that performed an external side effect before interruption may be repeated depending on its persisted state and replay boundary.
- Exactly-once external side effects are not guaranteed.

## 6. Reliability mechanisms worth discussing

- DAG dependency validation and cycle detection before scheduling.
- Persisted job/step state and session events to support restart/recovery.
- Tool-call replay that discards an incomplete side-effecting tool round rather than treating it as a completed turn.
- Propagation of step persistence errors: a failed state write must not leave the in-memory DAG marked successful.
- Self-heal rules for consecutive tool failures, token spikes, and slow steps; current automatic action scope is deliberately limited.
- Race-enabled automated tests and cross-platform compile checks in CI.

These mechanisms improve observability and recoverability; they do not eliminate all failure windows or make arbitrary tools transactional.

## 7. Current scope and explicit non-goals

Implemented for the current personal-profile path:
- In-process plugin/kernel architecture and ReAct sessions.
- OpenAI-compatible model access and budget-aware routing.
- Direct Agent and Planner/DAG orchestration paths.
- Tool permission declarations and human approval flow.
- SQLite persistence, session events, and bounded resume behavior.
- Workspace-scoped FTS5 RAW-RAG retrieval.
- Local execution plus optional platform-dependent isolation backends.

Not currently a verified production capability:
- Multi-tenant team identity and tenant isolation.
- PostgreSQL-backed shared deployment.
- Distributed runners, Kubernetes orchestration, or horizontal control-plane scaling.
- Publicly exposed authenticated control API or built-in TLS/reverse-proxy deployment.
- Exactly-once external side effects.
- A guarantee that every executor is a strong security sandbox.

## 8. Suggested interview narrative

A useful architecture story is not “I built a fully distributed enterprise Agent platform.” It is:

> I built a Go-based personal Agent Runtime and focused on making the execution path inspectable and recoverable. The core separates the Agent/session lifecycle, model routing, tool policy, orchestration, execution, and persistence behind small interfaces. Planning can produce a dependency-aware DAG; tool calls pass through explicit permission decisions; job/step state and session events are persisted so interrupted work can be reconstructed within documented limits. During implementation I corrected real boundary failures—such as Plan Mode treating every tool identically and a failed step-state write being ignored—then added regression coverage. I keep the current single-user and local-execution limitations explicit rather than presenting planned enterprise features as shipped.

Use only the claims supported by the exact code and CI evidence for the commit being discussed.
