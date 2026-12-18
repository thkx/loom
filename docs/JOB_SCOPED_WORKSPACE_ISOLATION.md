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

- The CLI now has `executorForRoot` and `buildJobScopedTools` helpers. They create fresh Local/Docker/Bubblewrap/Seatbelt executor instances and fresh Code/Files tool closures rooted at one supplied directory. Tests verify sandbox configuration preservation, independent mutable Env slices, fail-closed handling of unknown executor types, and that file operations stay under the supplied root.
- This is a tested construction helper only. It is not injected into `App`, `RunChild` still calls the ordinary `buildAgent`, and no Child directory is allocated or consumed. It does not yet satisfy runtime integration.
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

## Result handoff: reuse the existing Artifact store

Source inspection found that the result contract and durable storage primitives already exist, but are not yet connected to Child execution:

- `delegation.Report` already supports `Artifacts []Artifact`, where each entry contains a `kind` and durable `ref`. The parent report can therefore carry Artifact references without embedding file bytes in the delegation record.
- SQLite already stores workspace-scoped, content-addressed Artifact blobs and immutable refs. `CaptureArtifactFromWorkspace` opens a normalized relative path through `os.Root`, bounds the payload size, and verifies its digest. `ReadArtifact` verifies the stored size and SHA-256 before returning bytes to a caller that supplies the logical Workspace ID.
- This is a better fit than introducing a second child-result blob store: keep the logical `workspace_id` as the ownership boundary, store child outputs as Artifact refs in that Workspace, and let the Parent inspect those refs before any explicit integration.

One concrete integration blocker has now been addressed in the store layer. When an Artifact capture includes a Job ID, the capture transaction now selects the authorized physical root from the Job row: a non-empty `execution_path` takes precedence; otherwise legacy/top-level Jobs continue to use `workspace_path`. The opened capture root is compared to that persisted directory by filesystem identity (`os.SameFile`), while the Artifact remains owned by the same logical `workspace_id`. A regression test verifies that a Child can capture from its assigned execution root, cannot capture from the Parent root after assignment, and the Parent can read the result by logical Workspace ID.

The remaining integration is:

1. Expose a bounded Child-only Artifact capture capability using the Child's trusted Job ID and execution root. Do not let the model choose Workspace IDs, arbitrary roots, or provenance IDs.
2. Put only the resulting Artifact `ref` in `delegation.Report.Artifacts`. The Parent reads the ref under its logical Workspace ID and explicitly reviews/applies the payload; no automatic overwrite, merge, or parent-workspace write is implied.
3. Retain/add tests for cross-workspace denial, wrong-Job denial, execution-root mismatch, symlink/path traversal denial, size limits, digest verification, restart durability, and Parent read access after Child completion.

This reuses the existing Artifact storage and report shape, but Child tool exposure and end-to-end report wiring are not implemented yet. Artifact refs are durable handoff objects, not a complete source-tree patch protocol: the initial supported output should be explicit files, with a later diff/patch format only if real tasks require it.

## Snapshot and integration decision still required

The initial implementation will not use Git Worktree as-is.

Source inspection found a concrete incompatibility with the current executor security boundary:

- A linked Git Worktree uses a small `.git` file that points into the source repository's shared Git metadata directory. The worktree therefore does not own independent refs/index/object metadata.
- Docker and Bubblewrap deliberately expose the workspace's `.git` entry read-only. Seatbelt explicitly denies writes below `.git`.
- For a linked worktree, the referenced common Git metadata also lives outside the child worktree root. The current executor mounts/policies are designed around one workspace root and do not grant a child a separate writable Git metadata directory.
- Making shared Git metadata writable would let concurrent children mutate common repository state and would weaken an existing security boundary. We will not do that.

Therefore, a plain `git worktree add` is not an acceptable isolation implementation. Before choosing a Git-backed child workspace, Loom needs either an independently owned Git metadata directory per child (with a reviewed object-sharing/copy policy) or a non-Git child snapshot with an explicit Artifact/diff handoff. The first option has more lifecycle and security complexity; the second is currently the safer candidate.

The snapshot contract is still not finalized. In particular:

- A snapshot from `HEAD` omits parent uncommitted and untracked files.
- Copying the live directory can copy ignored caches, credentials, local configuration, symlinks, and other data that should not cross the boundary.
- Git archives do not automatically materialize submodule contents and need an explicit LFS policy.
- Any snapshot must record its source identity and be reproducible after process restart.
- Parent integration must remain an explicit review/apply step; no implicit stash, commit, merge, or overwrite is allowed.

Until those rules and the result-handoff format are tested, automatic Child workspace allocation remains blocked. Do not claim filesystem isolation merely because a distinct directory path has been persisted.

### Narrow V1 snapshot prototype (implemented, not yet integrated)

The lowest-risk first slice to prototype is a **committed-tree snapshot with no Git metadata inside the Child root**:

- Require a Git repository whose resolved top-level directory is exactly the configured logical Workspace root.
- Require `git status --porcelain --untracked-files=all` to be empty. Do not silently omit staged, modified, or ordinary untracked files; the Parent must checkpoint them itself before delegation. Ignored files are not part of the snapshot.
- Resolve and persist the exact source `HEAD` commit before creating the Child directory. Generate the snapshot from that commit, not by copying the live directory.
- Exclude all Git metadata from the Child root. Child code tools can read/edit/build/test, but V1 does not promise Git CLI operations inside a Child. Result transfer remains through explicit Artifact refs and Parent review.
- Fail closed for repositories containing submodules or Git LFS-managed files until their materialization policy is implemented. Reject symlinks in the first prototype rather than risk writing through an escaping link; later support can be added with explicit target-containment tests.
- Persist both the source commit identity and a digest of the produced snapshot manifest. On recovery, verify the existing Child directory against the persisted identity; never silently regenerate from a newer Parent HEAD.
- Bound Git tree-list bytes, total materialized bytes, file count, and per-file size. Reject absolute paths, parent traversal, duplicate or platform-alias paths, invalid UTF-8, symlinks, submodules, and unsupported Git tree modes before materialization.

### Recovery identity: immutable origin, mutable execution tree

The initial snapshot manifest is an **origin identity**, not a checksum that the live Child directory must continue to match after execution begins.

- Persist the exact source commit, manifest digest, manifest version, entry list (path, Git mode, blob object ID, and materialized size), and the assigned execution path as one immutable Job snapshot assignment.
- The assignment must be written atomically. A crash between persisting the path and persisting the manifest must not leave a Job that appears fully allocated.
- Repeating the same assignment is idempotent. A different path, source commit, or manifest for the same Job is a conflict and must fail closed.
- On first allocation, verify the materialized directory against the manifest before publishing the assignment as ready.
- On process restart, do **not** compare the current Child tree byte-for-byte with the initial manifest: edits made by the Child are expected. Instead, verify the durable assignment, directory ownership/identity, and trusted allocation metadata, then apply the selected executor's filesystem policy. Never rebuild a missing Child directory from the Parent's current HEAD.
- Keep trusted allocation metadata outside the Child's writable root. A marker stored inside the Child root is not authoritative because the Child's own shell can modify it. The marker must bind the Job ID, execution path, source commit, and manifest digest.
- If the Child root or trusted metadata is missing, inconsistent, or cannot be safely verified, mark recovery as unavailable and require explicit operator intervention. Do not silently create a replacement.
- Snapshot-origin verification and runtime workspace integrity are separate checks. The former proves what the Child started from; it does not prove that subsequent Child edits are correct or safe.

This avoids the two incorrect recovery extremes: rejecting every legitimate Child edit because the initial digest changed, or accepting an arbitrary directory merely because its path is present in SQLite.

This is intentionally a constrained coding-Child mode, not a universal workspace snapshot solution. It avoids shared writable Git metadata and avoids copying ignored secrets/caches, at the cost of requiring a clean committed Parent tree and not supporting Git commands in Child V1. If that trade-off proves too restrictive in real tasks, revisit an independently owned Git directory with a separately reviewed writable-metadata policy rather than weakening the current read-only `.git` mount.

A standalone prototype now exists in `internal/workspacesnapshot`. It reads committed Git blobs directly (rather than extracting a tar archive), creates a fresh destination without `.git`, records the source commit and deterministic manifest digest, and applies hard ceilings of 10,000 files, 32 MiB per file, 256 MiB total materialized bytes, 8 MiB of Git tree-list metadata, 4,096 bytes per path, and 255 bytes per path component. Caller-supplied limits may tighten these ceilings but cannot raise them. The SQLite persistence boundary also bounds the encoded manifest to 16 MiB before storing or decoding it. It rejects dirty worktrees, symlinks, submodules, LFS pointer files, unsupported Git modes, unsafe paths, and destinations inside/overlapping the source workspace. It rechecks source status and HEAD after materialization and removes a partial destination on failure. Tests cover clean/dirty trees, ignored files, symlinks, submodules, LFS pointers, size limits, destination boundaries, malformed/unsafe tree entries, case-fold and canonical-Unicode path aliases, invalid UTF-8, and valid non-ASCII names.

The latest prototype/path-validation commit `3ea3abb` passed GitHub CI run `50263046747`: Go checks, Chromium E2E, and all six configured cross-build jobs succeeded. This is CI evidence, not a local test run or a complete security approval. The prototype is still not wired into Child allocation or recovery. Durable manifest persistence, trusted allocation metadata, process-restart verification, and adversarial same-user filesystem races remain unimplemented. Because this implementation reads Git objects directly, archive-format corruption and archive hardlink/device entries are not applicable; Git tree modes are allowlisted to regular files only.

## Additional implementation constraints confirmed from source

- `code.Pack` has a narrow command-execution interface (`Run`) and captures its `Root` in file-tool closures. `files.Pack` independently captures its `Root`. Both packs need fresh per-Job instances; changing only the command executor is incomplete.
- The application currently creates one executor from the top-level `workDir` and registers one code/files pack pair. A per-Job executor factory must preserve the configured executor mode and its security settings rather than silently substituting the local executor.
- Docker and Bubblewrap mount the executor's entire `Root` read-write as the command workspace while mounting that root's `.git` metadata read-only. Seatbelt policies also derive their writable workspace and protected data paths from the executor root. A Job root therefore has to be supplied consistently to both direct file I/O and the selected executor.
- `pathguard.Resolve` checks lexical traversal and existing symlinks, but explicitly documents a time-of-check/time-of-use race if an untrusted concurrent process can replace path components. Separate Job roots prevent sibling Jobs from sharing writable paths; they do not by themselves establish a hostile-process security boundary.

These constraints mean the first implementation should introduce and test a single per-Job workspace/tool construction seam before wiring automatic allocation into delegation. It must not weaken the configured sandbox or claim stronger isolation than the selected executor actually provides.

## Incremental implementation and acceptance

1. [x] Add durable Job execution-workspace assignment metadata, with additive schema upgrade and immutable assignment checks. Preserve logical `workspace_id` / `workspace_path`.
2. [~] Add and test the CLI-local Code/Files/Executor construction helper. Remaining: inject a narrow factory into the orchestration App and use it only for Child Jobs; top-level Jobs must keep the existing global tools.
3. [ ] Allocate/recover the Child Job execution root before exposing the Job to execution. The operation must be idempotent and protected by the Child Job lock.
4. [ ] Add tests for same-path concurrent writes, process restart, repeated allocation, missing/corrupt assignment, and cleanup ownership.
5. [~] Reuse the existing Report.Artifacts and workspace-scoped Artifact store as the handoff shape. Remaining: authorize capture against Child execution_path, expose a bounded Child capture tool, and test Parent read/review flow.
6. [ ] Only after these pass, consider raising the default Child concurrency above one for isolated workspaces.


## Non-goals for the first increment

- No automatic conflict resolution or branch merge.
- No recursive delegation.
- No vector database or unrelated memory redesign.
- No claim that local process isolation provides network/filesystem security.
- No deletion of a Child Job’s working directory merely because its report is terminal; retention/cleanup needs a separate safe policy.
