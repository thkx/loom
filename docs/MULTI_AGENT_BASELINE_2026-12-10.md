# Multi-Agent Baseline Review

Date: 2026-12-10

## Purpose

Record what the current main branch already provides for multi-agent execution, what is still missing for the intended Loom interaction model, and the next architectural investigation boundary. This is a source-level review, not an implementation proposal or authorization to redesign the runtime.

## Current foundations on main

- `kernel/api.AgentDef` describes a named agent definition with route, step budget, tool names, approval behavior, system prompt, and temperature.
- `plugins/orchestrate/planner.Planner` asks a model for a JSON task plan. The plan assigns each step an agent name from a pre-supplied list.
- `plugins/orchestrate/dag` represents tasks as a dependency graph. Ready steps without dependencies can execute concurrently.
- `dag.Executor` resolves each step's agent through a prebuilt `map[string]AgentRunner`.
- `loop.App.buildAgent` loads definitions from `plugin.Host.Slots`, binds declared tools, model routing, permission gate, hooks, approvals, and an event logger.
- `dagAgentRunner` constructs a session agent for each DAG step. This is already a useful short-lived execution pattern.
- `kernel/session.Registry` tracks currently running sessions in process, with pause, cancel, and inbox controls.
- The job store and event log persist job/step state and execution history separately from the in-memory session registry.

## Important gaps against the intended model

The current implementation is a useful static-agent DAG executor, but it is not yet the intended dynamic main-agent orchestration model:

1. The top-level `RunTask` currently classifies work into direct, single-agent, or planner-generated DAG paths. The planner is a separate model call, not yet a main Agent that owns the task conversation and delegates through an explicit contract.
2. Planning selects only from agent definitions already registered in plugin slots. There is no explicit runtime path for creating an ad-hoc AgentDef from a bounded task-specific configuration or resolving a reusable agent catalog with lifecycle policy.
3. `AgentDef`, `AgentRunner`, and `session.Registry` do not yet model the distinction between a reusable definition, a running instance, and an individual execution record as first-class orchestration concepts.
4. DAG steps provide dependency and result flow, but there is no explicit parent-child delegation relationship, child-task reporting contract, or nested delegation policy.
5. Current job persistence is task/step oriented. It should be evaluated for representing a delegation tree, partial reports, cancellation propagation, and resumption without conflating agent instances with tasks.
6. The current session registry is process-local runtime state. It should remain distinct from durable task and event records; ephemeral execution must not imply ephemeral evidence or deliverables.

## Architectural direction to investigate

Do not replace the DAG executor or session runtime wholesale. First test whether they can serve as the execution substrate for a thin orchestration layer with these responsibilities:

- A main Agent owns the user-facing task, planning decisions, delegation, verification, and final response.
- It can invoke a reusable agent definition, instantiate a temporary task-scoped agent, or execute directly when delegation is not worthwhile.
- Agent definition, agent runtime instance, task/delegation node, and durable execution record remain distinct concepts.
- Child work receives an explicit task contract: objective, constraints, relevant context, permitted tools/resources, budget/deadline, and expected deliverables.
- Child results return structured status, summary, artifacts/references, and unresolved issues. The main Agent remains responsible for integration and acceptance.
- Child agents may delegate only when policy permits; the MVP should initially support one delegation level and bounded parallelism.
- Ending an ephemeral instance releases runtime resources but preserves task state, event history, and accepted deliverables.
- User-profile and other specialist capabilities are invoked on demand; they are not assumed to be permanently running agents.

## Recommended MVP boundary

The first Multi-Agent MVP should prove one complete vertical slice:

1. A main Agent receives a task.
2. It chooses direct execution or delegates two independent subtasks.
3. The runtime starts two short-lived child instances from reusable definitions or temporary task configs.
4. Both execute concurrently with isolated sessions and bounded resources.
5. The main Agent receives structured reports and verifies/combines the outputs.
6. Failure, cancellation, and process interruption do not erase the durable delegation/task record.

Do not include dynamic organization charts, arbitrary-depth recursion, multi-user collaboration, distributed runners, or a full user-profile agent network in this MVP.

## Source files reviewed

- `kernel/api/types.go` — `AgentDef`
- `kernel/session/control.go` — `Session`, `Registry`, lifecycle and inbox
- `kernel/session/loop.go` — ReAct execution
- `plugins/orchestrate/planner/planner.go` — static agent-name planning
- `plugins/orchestrate/dag/dag.go` — DAG and concurrent ready-step execution
- `plugins/orchestrate/loop/app.go` — task entry, agent construction, DAG runner
- `cmd/loom/main.go` — composition and plugin/agent registration

No production code was changed as part of this review. No local Go tests or real-model acceptance are claimed.
