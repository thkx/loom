# Multi-Agent MVP Implementation Plan

Date: 2026-12-10

## Goal

Prove one end-to-end autonomous delegation path without replacing Loom's existing session runtime or DAG executor.

A user task remains owned by one main Agent. That Agent decides whether to execute directly or delegate. Child Agents are task-scoped runtime instances created from reusable definitions or bounded temporary configurations. The main Agent integrates and verifies child reports; child completion is not equivalent to user-task completion.

## Reuse before replacement

The current main branch already provides:
- Agent definitions in plugin slots.
- Session construction and a process-local running-session registry.
- DAG task dependencies and concurrent execution of independent steps.
- Per-step AgentRunner resolution.
- Durable job/step state and event history.

The first MVP should extend these seams. Do not replace the session runtime, planner, DAG executor, or persistence model wholesale.

## Runtime integration constraint discovered during implementation

The current recovery paths are not interchangeable:

- `App.Resume` currently reconstructs a task from persisted DAG step rows. A normal single-Agent job has no step rows and is not resumable through this path.
- Reusing the parent job's `steps` rows for child delegation would make a single-Agent parent look like a DAG job. Resume would recover child steps, but would not reconstruct and continue the parent Agent conversation.
- A child delegation therefore needs a durable parent-child execution record, not just another DAG step. Child execution jobs/sessions must remain addressable from the parent task.
- The parent Agent's delegation tool call is itself a side-effect boundary. If the process stops after a child starts but before the parent tool result is recorded, replay sees an unknown tool outcome. Child creation must be keyed by a stable delegation/task ID so recovery can inspect or resume the existing child rather than create a duplicate; otherwise the operator must explicitly reconcile it.
- The current tool-reconciliation API is DAG-step scoped. Supporting a parent single-Agent session will require either a generalized session-level reconciliation path or a deliberate parent-as-DAG execution model.

The current preferred MVP shape is:

- Represent the user-facing main Agent as a single `main` step in the parent job's DAG. This lets the existing DAG Resume path reconstruct the main Agent session (`parentJobID:main`) without pretending that the child tasks are the parent DAG's own steps.
- Keep each child execution in its own durable job/session, linked to the parent by a delegation record keyed by the stable child task ID. Child jobs can also use a one-step DAG initially, so they reuse the same Resume substrate.
- Do not insert child steps into the parent's `steps` set. The parent DAG represents the main Agent's conversation/lifecycle; child jobs represent delegated execution.
- Adapt Steer for the one-step parent DAG so ordinary user input still reaches the main Agent session, while explicit step reset remains a DAG operation.
- For the first slice, an interrupted delegation tool call may require explicit reconciliation through the existing parent step session. A later slice can automate this only when durable child records prove exactly which children were created and what their outcomes were.

Implementation must choose and test this lifecycle boundary before wiring a delegation tool. In particular, add failure-injection coverage for interruption before child-record creation, after child-record creation, and after child completion but before the parent handoff result is durable. Do not assume that placing child steps in the existing `steps` table automatically provides correct parent-task recovery.

## MVP scope

### Slice A — Explicit delegation contract

Define a small, versioned contract for:
- delegation identity and parent task;
- objective and acceptance criteria;
- input/context references and constraints;
- selected Agent definition or bounded temporary Agent config;
- permitted tools/permissions;
- resource budget and deadline;
- expected deliverables.

Child result must report:
- terminal status (completed / failed / blocked / cancelled);
- concise result summary;
- artifact or output references;
- verification evidence;
- unresolved issues and retryability.

Do not persist full prompt/context copies unnecessarily; use references to existing task/session records where possible.

### Slice A2 — Durable child execution identity

The first persistence slice is now implemented in PR #46:

- A parent delegation plan is keyed by `(parent_job_id, tool_call_id)`.
- Each child task receives one stable child job ID and an ordered durable execution record.
- The entire plan and all child identities are committed in one SQLite transaction.
- Replaying the same parent/tool-call pair returns the original child IDs; reusing that identity with a different plan is rejected.
- Child execution state progresses from planned/running to one terminal status.
- A terminal report is validated against the assigned task/Agent and cannot be silently replaced.

This is intentionally not yet a complete recovery protocol: runtime launch, parent tool-call ID propagation, child-job creation/resume, and process-interruption tests still need to be wired and verified.

### Slice B — Main Agent delegation

Add one explicit delegation capability to the main Agent. The main Agent can:
1. continue directly when delegation is not worthwhile;
2. delegate two independent subtasks;
3. receive child reports;
4. verify and combine outputs;
5. report one final result to the user.

The delegation decision must remain model-driven within policy and budget boundaries, not a hard-coded role chart.

### Slice C — Bounded child execution

- Reuse registered Agent definitions first.
- Allow temporary task-scoped definitions only where a concrete task needs them.
- Run independent children concurrently using the existing DAG execution substrate.
- Isolate child sessions and enforce tool permissions and budgets.
- Start with one delegation level; nested delegation remains disabled unless explicitly enabled by policy.
- Cancel siblings when policy or task semantics require it; preserve partial results.

### Slice D — Lifecycle and recovery

Keep these concepts distinct:
- Agent Definition: reusable capability/configuration.
- Agent Instance: currently running runtime resources/session.
- Delegation Task: durable unit of work and parent-child relationship.
- Execution Record: durable state, events, reports, and deliverable references.

Child instances may be ephemeral. Stopping an instance must not delete the task, event history, or accepted artifacts. Resume/reconciliation must use durable task state, not an assumption that the original process still exists.

## Acceptance scenario

Use a bounded software task with two independent subtasks:
- Child A performs an implementation or focused analysis.
- Child B independently reviews/tests the result or produces a separate deliverable.
- Main Agent receives both reports, resolves disagreement or failure, verifies acceptance criteria, and produces one integrated response.

Acceptance requires:
1. both children actually overlap in execution when independent;
2. child sessions do not share mutable conversation state;
3. tool permissions and budgets are enforced per child;
4. each child returns a structured report;
5. main Agent does not report success when a child is blocked or required verification is missing;
6. cancellation and process interruption preserve enough durable state to inspect/recover;
7. the existing single-agent path remains unchanged for tasks that do not need delegation.

## Explicit non-goals for the first MVP

- Dynamic company/org charts or fixed departments.
- Arbitrary-depth recursion.
- Always-on child Agents.
- Multi-user/team collaboration.
- Distributed Runner or multi-machine scheduling.
- Full user-profile specialist-agent network.
- Vector database or new infrastructure without measured need.

## Implementation order

1. Inspect the existing Agent tool-call interface, session construction, DAG runner, and persistence seams in detail.
2. Add contract types and focused unit tests without changing runtime behavior.
3. Implement one bounded delegation tool/entry point for the main Agent.
4. Connect child tasks to existing DAG execution and session isolation.
5. Add durable parent-child reporting and failure/cancellation tests.
6. Run the acceptance scenario and compare against the existing single-agent path.

The reliability integration candidate in PR #44 should be reviewed and accepted before landing the Multi-Agent runtime implementation. This document is a working plan, not authorization to merge PRs or change main.


## Runtime integration decisions after source review (2026-12-10)

### Parent execution must be resumable

The parent Agent cannot remain on the current normal single-Agent path if the MVP is expected to recover after process interruption: `App.Resume` currently reconstructs DAG step rows and rejects jobs with no steps. The parent should therefore be represented by one durable `main` step in its own parent job. This is only correct if the parent runner is reconstructed identically during Resume, including its task-scoped delegation tool and policy. The existing generic `dagAgentRunner` does not yet inject that tool; implementation must add an explicit parent runner rather than assuming the generic runner is sufficient.

### Child execution remains separate

Each delegated child receives its own stable child Job ID and workspace identity. Its execution can initially be represented as a one-step DAG inside that child job, reusing existing step persistence and session replay. Child steps must not be placed in the parent's DAG: the parent DAG owns the main conversation, while delegation records and child jobs own child execution.

### Runtime storage boundary

The runtime should depend on a narrow interface containing only the delegation operations it uses. It also needs a durable child-job snapshot reader (status, result, error, task) because `JobEnd` currently writes the result but the runtime has no public getter. On recovery, terminal child jobs must be converted into validated immutable delegation reports before any unfinished child is launched. A completed child must never be rerun merely because the parent report write was interrupted.

### Parent tool and recovery semantics

The delegation tool is injected only into the main Agent. It is not registered globally and is not inherited by child Agents in the first MVP. The handler obtains parent Job ID and model-issued Tool Call ID from context, validates task count/concurrency and registered Agent/tool allowlists, then persists the plan before materializing or launching children.

The plan identity `(parent_job_id, tool_call_id)` makes retries return stable child IDs. It does not by itself prove that an arbitrary external side effect is safe to repeat. Parent session replay must preserve PR #44's fail-closed behavior for unknown tool outcomes and reconcile only from durable child-job/report evidence. If the evidence cannot establish the outcome, the task remains blocked for explicit reconciliation.

### Required failure-injection matrix

| Interruption point | Required recovery behavior |
|---|---|
| Before delegation plan commit | No child job exists; safe to retry plan creation |
| After plan commit, before child job materialization | Reuse stable child ID and materialize exactly once |
| After child job starts, before its first step is saved | Resume the same child job; do not allocate a replacement ID |
| After child JobEnd succeeds, before delegation report write | Read terminal job snapshot and reconstruct the immutable report; do not rerun child |
| After report write, before parent tool result is logged | Replay/reconcile the existing reports and return the same stable result |
| Unknown external side-effect outcome | Fail closed; require evidence-backed reconciliation rather than blind retry |

The first acceptance slice remains bounded to one parent, one delegation level, registered Agent definitions, a small task-count limit, and bounded concurrency. Temporary Agent definitions, arbitrary recursion, distributed runners, and multi-user collaboration remain deferred.
