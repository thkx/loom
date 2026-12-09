# Interview Story Bank

Use these stories to explain engineering judgment. Keep the scope tied to the current personal-profile implementation; do not imply multi-tenant production deployment.

## 1. Plan Mode was too coarse

**Problem.** The original permission behavior treated every tool as deny in Plan Mode. That prevented harmless inspection and made planning less useful.

**Investigation.** A tool's default action and whether it is read-only are different properties. A tool can default to Allow and still mutate shared state; using the default action as a read-only signal would silently permit unsafe operations.

**Decision.** Add an explicit `ReadOnly` declaration to the tool contract. The permission gateway lets declared read-only tools operate in Plan Mode while preserving confirmation/deny behavior for mutating tools. Audit existing tools individually instead of inferring safety from their names or default action.

**Engineering lesson.** Security policy should use explicit capability metadata, not heuristics or an overloaded field.

**Interview wording.** “I found that the permission model conflated ‘allowed by default’ with ‘safe to run during planning’. I separated those concepts in the tool contract and made the gateway enforce the explicit read-only declaration. That preserved useful inspection while preventing a state-writing tool from being accidentally treated as read-only.”

## 2. A persistence error could create a false success

**Problem.** The DAG executor previously ignored the error returned by `SaveStep`. The in-memory DAG could mark a step complete even though the persisted record remained stale. The job could then appear successful while a later resume reconstructed a different state.

**Decision.** Propagate the persistence error. On a failed success-state write, downgrade the in-memory step to Failed so the executor's failure path stops the job; report the error and attempt to persist the failure state as well.

**Verification.** Add focused tests for in-memory downgrade, error callback, second persistence attempt, and unchanged behavior when the store is healthy.

**Engineering lesson.** Persistence is part of the state transition, not a best-effort side effect after the transition.

**Interview wording.** “I treated the database write as part of committing a DAG state transition. If the state cannot be durably recorded, the in-memory scheduler must not continue as though the step were committed.”

## 3. Recovery needed a clear replay boundary

**Problem.** A tool call can have an external side effect and then be interrupted before its result is recorded. Replaying only part of that tool round can produce an inconsistent conversation or duplicate an effect.

**Decision.** Persist session events and define replay around complete tool-call rounds. An incomplete side-effecting round is discarded back to the last complete state rather than being treated as a successful tool result.

**Boundary.** This improves reconstruction but cannot provide exactly-once behavior for arbitrary external tools. Resume also requires the same database/workspace and the operator to re-supply relevant runtime settings.

**Engineering lesson.** Recovery guarantees must be stated at the boundary the system can actually observe and persist.

**Interview wording.** “I chose a conservative replay boundary and explicitly avoided promising exactly-once effects. The runtime can reconstruct persisted execution state, but it cannot roll back or deduplicate every external system side effect.”

## 4. RAW-RAG separates evidence from its search projection

**Problem.** Session events are useful as historical evidence, but indexing raw content directly can expose secrets through retrieval and context injection.

**Decision.** Keep raw events as the evidence source and index a redacted derived projection in workspace-scoped SQLite FTS5. Retrieval returns source IDs and bounded adjacent context; the raw event itself is not mutated to make the index safe.

**Trade-off.** This version favors deterministic local full-text retrieval and traceability over embedding/vector infrastructure. Retrieval quality evaluation and broader sensitive-data governance remain active work.

**Engineering lesson.** Separate source-of-truth data from derived retrieval views, and preserve provenance.

**Interview wording.** “I did not want retrieval indexing to become a second, less-governed copy of raw execution history. I separated raw evidence from a redacted search projection and kept workspace scope and source provenance explicit.”

## 5. Self-heal was narrowed to signals the runtime can prove

**Problem.** A broad ‘self-healing’ design can easily promise diagnosis or rollback without having reliable evidence or a way to reverse side effects.

**Decision.** Implement rules backed by session events: consecutive tool failures, token spikes, and slow steps. Keep automatic action scope conservative (recording and limited same-agent retry). Exclude speculative goal-drift diagnosis and general rollback where the runtime has no complete workspace snapshot or control over external effects.

**Engineering lesson.** Reliability automation should be constrained by observability and reversibility.

**Interview wording.** “I narrowed self-heal to anomalies that can be derived from persisted events. I deliberately did not implement a generic rollback claim because most command side effects happen outside the workspace snapshot boundary.”

## Architecture questions to prepare for

### Why a DAG instead of only a single ReAct loop?

A single Agent loop is sufficient for bounded interactive work. A DAG makes dependencies and independently executable steps explicit for larger tasks, enabling dependency-aware scheduling, persisted step state, and targeted re-planning. It adds planning and recovery complexity, so the runtime retains a direct Agent path and should only claim DAG use when the actual task trace shows it.

### Why SQLite and FTS5 rather than Postgres and a vector database?

The current target is a personal, local-first runtime. SQLite gives one local persistence boundary for jobs, steps, and events; FTS5 provides inspectable full-text retrieval with no embedding service or vector index lifecycle. Postgres is relevant to a genuine shared multi-user deployment, not merely because multiple Agents run. Vector retrieval should be justified by measured retrieval failures, not added as a default dependency.

### Is approval the same as sandboxing?

No. Approval is a human authorization decision. The default local executor still runs with the Loom process's OS permissions. Use a supported isolated executor only after its host prerequisites and runtime self-check pass, and explain its specific limitations.

### Does resume guarantee exactly-once execution?

No. Resume reconstructs persisted job/step/session state and uses a conservative replay boundary. A side effect can happen before its completion is durably recorded; arbitrary tools and external services are not transactional with Loom's SQLite database.

### Is this an enterprise multi-tenant Agent platform?

Not yet. The demonstrated path is personal-profile and local-first. Team identity/tenant isolation, PostgreSQL shared storage, distributed runners, Kubernetes orchestration, and a publicly exposed authenticated control plane are not current verified capabilities.
