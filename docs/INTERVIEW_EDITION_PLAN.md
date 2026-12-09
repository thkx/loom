# Loom Interview Edition

## Purpose

Build a reproducible, runnable demonstration of Loom for an AI Agent Architect interview. This branch is an interview-focused release track; it does not redefine or block the ongoing `main` development line.

Target role emphasis:
- Agent runtime and lifecycle
- Planning and DAG orchestration
- Execution reliability and recovery
- Tool policy, approval, and safety boundaries
- Model provider, routing, and budget controls
- Engineering verification and operational clarity

## Branch policy

- Branch: `release/interview-mvp`
- Starting point: `main` at `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`
- Do not merge or retarget existing Draft PRs as part of this effort.
- Do not merge this branch into `main` without explicit user approval.
- Keep claims tied to code and reproducible verification on this branch.
- Prefer small, reviewable commits and the existing Go architecture; avoid speculative platform expansion.

## Baseline capabilities observed

The starting README documents:
- Kernel/plugin host, Slot registry, Hook bus, permission gateway, sessions, and a ReAct loop.
- OpenAI-compatible model provider, key pool, model router, and hierarchical budgets.
- SQLite personal-profile storage.
- General and code packs, including read/write/command tools.
- Planner, DAG dependency execution, Replan, resume, and loopback-only control API.
- Session event logging and DAG recovery.
- Workspace-scoped FTS5 RAW-RAG memory search with redacted derived search projections.

Important limitations explicitly documented:
- The local executor is not an isolation sandbox.
- Team profile/Postgres and several enterprise multi-user capabilities are incomplete.
- Memory evaluation, artifact archival, and some governance capabilities remain in progress.
- README describes Docker/bwrap/Seatbelt executors, but each must be checked for actual runtime availability and platform prerequisites before being presented as a demo guarantee.

## Delivery strategy

### P0 — runnable interview path
1. Verify clean build, tests, vet, and CLI help on the exact branch head.
2. Establish a clean setup/configuration path using a documented OpenAI-compatible endpoint.
3. Demonstrate a real workspace task end-to-end: inspect files, plan work, request approval for writes/commands, execute, test, and report results.
4. Demonstrate interruption/resume and explain the persisted state boundary.
5. Ensure safety defaults and failure behavior are visible, not hidden behind a scripted success path.

### P1 — architecture evidence
1. Produce an architecture overview grounded in the current implementation.
2. Document the task lifecycle and data/state transitions.
3. Document permission/approval decisions and tool risk boundaries.
4. Document failure modes, recovery guarantees, and known non-guarantees.
5. Capture exact CI/test evidence and reproducible demo commands.

### P2 — optional only when justified
- More complete telemetry/operational metrics.
- Enterprise multi-tenant deployment.
- Kubernetes / distributed runner integration.
- Additional memory/artifact features.

## Acceptance criteria

- A new user can build and run the version from a clean checkout using documented steps.
- At least one end-to-end task uses a real configured model endpoint and a real temporary/local workspace.
- Approval behavior is demonstrated for a mutating operation.
- Resume behavior is demonstrated after an actual interruption or controlled process stop.
- Automated tests cover critical safety/reliability claims.
- CI evidence is recorded against the exact final commit SHA.
- Documentation distinguishes implemented, tested, platform-dependent, and planned capabilities.
- Resume/recovery demo does not claim exactly-once external side effects where the system cannot prove them.

## Resume and interview evidence

Maintain evidence as work proceeds:
- Commit SHA and change summary
- Test commands and outcomes
- CI run IDs and conclusions
- Reproducible demo transcript/steps
- Architecture decisions and rejected alternatives
- Known limitations and honest interview boundaries

The final resume summary must be generated from the verified implementation and evidence ledger, not from this plan alone.
