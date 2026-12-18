# Job-Scoped Workspace Isolation

Status: incremental implementation; isolated execution is not yet wired into Child Job execution.

## Current behavior

At the runtime integration baseline, delegated Child Jobs have durable, distinct Job IDs and Session/EventLog identities, but they do not have distinct filesystem execution roots.

The current path is:

1. Application setup constructs one `code.Pack` and one `files.Pack` against the configured `workDir`.
2. `code.Pack` tool closures capture that pack’s `Root` and `Exec`; `files.Pack` tool closures capture its `Root`.
3. `App.buildAgentWithExtraTools` resolves Agent tool names from the Host registry and places the registered `*api.Tool` pointers into each Agent’s tool map. This copies references, not implementations.
4. `delegatedChildExecutor.RunChild` calls `buildAgent` for each Child Job, so each child receives the globally registered file/code tools.
5. `Store.EnsureDelegatedJob` copies the parent’s `workspace_id` and `workspace_path` to the Child Job row.
6. Delegation can run up to four children concurrently by default.

Consequently, distinct Job locks, Sessions, and EventLogs do not isolate filesystem reads or writes. Two children can concurrently write the same path. This is a known limitation, not a guarantee that every task will collide.

## Implemented foundation

- `jobs.execution_path` stores the physical Job execution directory separately from logical `workspace_id` / `workspace_path`.
- Existing SQLite databases gain the column through the existing additive schema-upgrade path.
- `SetJobExecutionPath` accepts only absolute, clean paths, is idempotent for the same assignment, and rejects reassignment to a different path. `JobExecutionPath` reads the durable value.
- This is persistence plumbing only: no allocator creates the directory yet, and Child Jobs do not yet use this field to construct Code/Files tools or an executor. Empty assignments must therefore fail closed at the eventual execution integration point.

## Required invariants

- **Identity:** Workspace identity (`workspace_id`) remains the logical ownership/security boundary. A physical execution directory is separate metadata and must never be substituted for the logical workspace identity.
- **Determinism:** A Child Job always resolves to the same assigned execution directory after process restart. Recovery must not silently allocate a second directory.
- **Tool coverage:** `read_file`, `write_file`, `list_dir`, `stat_path`, and `run_command` must all resolve against the same Job-scoped root. Scoping only the shell executor is insufficient.
- **Instance isolation:** Child Agent tool closures must be constructed for that Child Job; copying the global `*api.Tool` pointers is not isolation.
- **Fail closed:** If the persisted assignment is missing, inconsistent, or cannot be safely recovered, do not silently execute against the shared workspace.
- **Lifecycle safety:** Cleanup must verify ownership and terminal state. It must not remove a workspace that another active Job uses.
- **Concurrency:** Parallel children may write identical relative paths without observing or overwriting one another’s uncommitted files.
- **Result handoff:** A child report must identify the produced revision/artifacts sufficiently for the parent to inspect and deliberately integrate the result.

## Snapshot and integration decision still required

Git Worktree is a candidate implementation, not yet a settled contract. Before creating one automatically, Loom must define the source snapshot:

- A worktree created from `HEAD` does not include uncommitted parent workspace changes.
- A copy of the live directory includes uncommitted files but is not automatically a Git branch/revision.
- A shared writable parent directory defeats isolation.
- Automatically merging child branches can create conflicts or overwrite parent work and is not acceptable as an implicit side effect.

The initial implementation must choose and persist an explicit base snapshot, and must not silently discard or auto-merge changes. Until this is defined, creating worktrees would give a misleading sense of isolation.

## Additional implementation constraints confirmed from source

- `code.Pack` has a narrow command-execution interface (`Run`) and captures its `Root` in file-tool closures. `files.Pack` independently captures its `Root`. Both packs need fresh per-Job instances; changing only the command executor is incomplete.
- The application currently creates one executor from the top-level `workDir` and registers one code/files pack pair. A per-Job executor factory must preserve the configured executor mode and its security settings rather than silently substituting the local executor.
- Docker and Bubblewrap mount the executor's entire `Root` read-write as the command workspace while mounting that root's `.git` metadata read-only. Seatbelt policies also derive their writable workspace and protected data paths from the executor root. A Job root therefore has to be supplied consistently to both direct file I/O and the selected executor.
- `pathguard.Resolve` checks lexical traversal and existing symlinks, but explicitly documents a time-of-check/time-of-use race if an untrusted concurrent process can replace path components. Separate Job roots prevent sibling Jobs from sharing writable paths; they do not by themselves establish a hostile-process security boundary.

These constraints mean the first implementation should introduce and test a single per-Job workspace/tool construction seam before wiring automatic allocation into delegation. It must not weaken the configured sandbox or claim stronger isolation than the selected executor actually provides.

## Incremental implementation and acceptance

1. [x] Add durable Job execution-workspace assignment metadata, with additive schema upgrade and immutable assignment checks. Preserve logical `workspace_id` / `workspace_path`.
2. [ ] Introduce a narrow factory for constructing Code/Files tools and an executor rooted at the assigned directory. Keep existing global tools for top-level Jobs.
3. [ ] Allocate/recover the Child Job execution root before exposing the Job to execution. The operation must be idempotent and protected by the Child Job lock.
4. [ ] Add tests for same-path concurrent writes, process restart, repeated allocation, missing/corrupt assignment, and cleanup ownership.
5. [ ] Add an explicit result handoff contract (revision or Artifact references). Parent integration remains an explicit action.
6. [ ] Only after these pass, consider raising the default Child concurrency above one for isolated workspaces.


## Non-goals for the first increment

- No automatic conflict resolution or branch merge.
- No recursive delegation.
- No vector database or unrelated memory redesign.
- No claim that local process isolation provides network/filesystem security.
- No deletion of a Child Job’s working directory merely because its report is terminal; retention/cleanup needs a separate safe policy.
