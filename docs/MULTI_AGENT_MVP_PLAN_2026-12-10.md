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
