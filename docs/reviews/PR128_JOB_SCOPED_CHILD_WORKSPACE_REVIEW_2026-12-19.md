# PR #128 Job-Scoped Child Workspace — implementation review

Date: 2026-12-19  
PR: [#128](https://github.com/thkx/loom/pull/128)  
Branch: `design/job-scoped-worktree-boundary`  
Reviewed head: `5283c01ca9cbc8fbe82b6d7cfec1f3725cb6e564`  
Base: `integration/runtime-artifact-v1-stack` at `b39ff2a5fe654c367a01ce8d3c1f4b158c6c297c`

## Status

The implementation is materially beyond the earlier design note. Job-scoped allocation is wired into the production CLI's Child tool factory; the old statement that Child execution still uses globally registered tools is obsolete. The design note on the feature branch has been rewritten to reflect the current implementation and its remaining acceptance gaps.

This review is a source/test/CI evidence reconciliation, not a merge approval or full security sign-off. PR #128 remains Draft/Open/unmerged.

## Implemented slices

- Durable `jobs.execution_path` and `job_workspace_snapshots` schema, additive migration, immutable/idempotent assignment, and pending/ready allocation state.
- Committed Git tree snapshot without `.git`, with source identity, bounded manifest, unsafe-entry rejection, and materialized snapshot verification.
- Child workspace allocator with staged publication, pending recovery, preservation of post-allocation edits, and fail-closed behavior for missing ready roots.
- Production CLI `BuildChildTools` integration: allocate first, construct fresh executor + Code/Files tool closures at the Child root, and retain the configured executor/sandbox mode.
- Child resume requires the persisted isolated workspace instead of falling back to the Parent root.
- Child Artifact capture from the persisted execution root, Child Artifact collection into the delegation report, direct-Child authorization for Parent reads/acceptance, and explicit no-overwrite acceptance into the Parent execution root.
- Browser dynamic-delegation setup now creates a clean committed Git source tree.

## Test inventory

- Snapshot: creation, source HEAD pinning, clean-tree requirement, exact Git root, symlink/submodule/LFS rejection, resource limits, path safety/alias handling, manifest checks, and materialized-tree verification.
- Allocator: ready publication, pending recovery, interrupted staging, Child edit preservation, missing-ready fail-closed, dirty-source rejection, symlink root rejection, and distinct roots for two allocated Children.
- Store: execution-path immutability/idempotency, restart persistence, legacy migration, snapshot identity/manifest checks, concurrent same-assignment, and direct Parent/Child relationship checks.
- Tool wiring: executor configuration preservation, unknown executor rejection, Code/Files root binding, fresh tool instances, and Child Resume workspace requirement.
- Artifact: Child-root capture ownership and Child Artifact collector success/failure/no-collector behavior.
- Cross-process delegation tests cover durable Job identity and unknown-tool-outcome reconciliation/resume; they do not constitute end-to-end proof of workspace isolation or Artifact acceptance.

## Exact-head CI

Workflow run `50418792715`, head `5283c01`:
- Browser E2E: success.
- Six configured cross-builds: success.
- Go checks: failed at gofmt gate for `cmd/loom/main.go`, `plugins/orchestrate/loop/app_delegation.go`, and `plugins/store/sqlite/delegations.go`.
- Vet/race/command-build gates were not reached after formatting failed.
- Merge-tree audit was skipped.
- No exact-head Host Runtime success is recorded in this review.

The failure is a formatting gate, not evidence of a behavioral test failure. It still makes the exact head non-green.

## Acceptance gaps / risks

1. Add orchestration-level concurrent two-Child isolation tests covering Parent and peer read/write boundaries; current allocator test only proves independent allocated directories.
2. Add full Child Artifact handoff tests: capture, report ref, Parent direct-child authorization, read, explicit accept/reject, no-overwrite, and restart/failure behavior.
3. Re-run exact-head Standard CI and Host Runtime after formatting correction; never carry over prior-head evidence.
4. Verify allocator/recovery lock ownership in the real execution path and test process interruption at every persistence/filesystem boundary.
5. Review parent-directory durability for accepted Artifact publication and the remaining `pathguard` TOCTOU exposure.
6. Treat Local executor as a working-directory convention, not an OS sandbox; shell access can escape the Child root. Stronger confinement depends on the selected OS/container sandbox.
7. Review persisted absolute source-root path behavior on relocation and define safe cleanup/retention separately.

## Decision

Keep PR #128 open and unmerged. Fix formatting first, then require exact-head CI/Host Runtime, concurrent Child isolation, and complete Artifact handoff acceptance before calling this feature complete. Do not broaden scope into Git Worktrees, recursive delegation, or unrelated memory/vector infrastructure.


## Formatting correction follow-up

The first exact-head CI run after the review, `50419935473` on `367ad0b`, again failed only the changed-Go-file gofmt gate. The gate identified `cmd/loom/main.go`, `plugins/orchestrate/loop/app_delegation.go`, and `plugins/store/sqlite/delegations.go`. Applied formatting-only corrections in three commits:
- `23373e248963409f5dd0fe34db7ac07c8b21ecd5` — `cmd/loom/main.go`
- `2167ce55da48a424548589e5c28937b43205c520` — `plugins/orchestrate/loop/app_delegation.go`
- `00db517f225bd5a866413ce1b053e3e2fcdad7b1` — `plugins/store/sqlite/delegations.go`

New exact-head code SHA: `00db517f225bd5a866413ce1b053e3e2fcdad7b1`. Its Standard CI checks have been created and are queued (Go checks, Chromium browser E2E, six cross-builds); no result is claimed yet. The previous gofmt failure is superseded but not considered fixed until the new Go formatting gate passes. PR #126 base remains unchanged at `b39ff2a5fe654c367a01ce8d3c1f4b158c6c297c`.


## Formatting correction attempt 3 (2026-12-19)

The CI run `50420706428` on `0786a144` again failed gofmt in `cmd/loom/main.go`; its diff pinpointed mis-indented closing braces and the final JSON-marshal error branch in the Child artifact capture closure. Rewrote that complete closure in commit `9287ecd0a1c1d5ce7bd5689765f90d3669e953b6`. New exact-head run `50420799422` is queued. The earlier run was cancelled; do not infer a pass. `plugins/orchestrate/loop/app_delegation.go` was also reported by the gate, but the log did not emit a separate diff for it; if the new gate still flags it, obtain a direct gofmt diff before editing.


## PR #128 exact-head validation update (2026-12-19)

The syntax correction `0232b8a` restored the Child artifact closure: its run `50422406797` passed browser E2E and all six cross-builds, but failed the formatting gate on `app_delegation.go`. Commit `5f9d0b3` corrected the exact gofmt diff; run `50422868187` then passed formatting and exposed a stale `finishChild` test call missing its context argument during Vet. Commit `5089742` fixes that call. Exact-head run `50422978537` was pending at note time; no result is claimed. Runtime lock inspection confirms the Child lock is held before Job creation and across Child recovery/execution, including the CLI workspace allocator call. Remaining acceptance gaps are still the orchestration-level concurrent Parent/peer isolation test, full Artifact handoff E2E, durability/pathguard review, and source-root lifecycle policy. PR #128 remains Draft/Open/unmerged; #126 and main are unchanged.

## Exact-head validation and code review refresh (2026-12-19)

PR #128 current code head `386c322dd1dc6c772e7b09cfa3f445317c5ddbc0` passed Standard CI run `50423013399`: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six cross-builds succeeded. The PR54/PR106 merge-tree job was skipped. The preceding run on `5089742` was cancelled after the docs commit advanced the head.

No Executor Host Runtime workflow is associated with `386c322`; Standard CI success must not be represented as real Bubblewrap/Seatbelt host-runtime acceptance.

### Fresh source review findings

- `cmd/loom/main.go` uses `os.OpenRoot`, `O_EXCL`, file `Sync`, and best-effort removal on write/close/cancellation errors for accepted artifacts. It does not sync the parent directory after creating or removing the entry, so directory-entry crash durability is not yet established.
- `app_delegation_artifact_test.go` tests collector wiring, collection errors, and absent collectors; it does not exercise capture -> report -> authorized Parent read -> explicit accept/reject.
- `TestAllocateCreatesIndependentWorkspacesForTwoChildren` verifies distinct roots and non-overlapping files sequentially. It is not a concurrent orchestrator-level Parent/peer isolation test.
- Direct-child authorization and workspace identity checks exist in the production read/accept closures. The remaining pathguard/TOCTOU and source-root relocation/retention review is still open.

### Decision

Keep PR #128 Draft/Open/unmerged. The current implementation is Standard-CI validated, not fully acceptance validated or security signed off. Next engineering slice should prioritize the missing concurrent orchestration isolation and complete Artifact handoff tests, then resolve directory durability and pathguard findings. Local executor remains explicitly outside the hostile-process security boundary.
## Concurrent allocator test added (2026-12-19)

PR #128 adds `TestAllocateConcurrentChildrenGetIndependentWorkspaces` in commit `bd0f8a8851d1c12f8bba33ee912f2aff4559fcbb`. It concurrently allocates four Child Jobs through one allocator/SQLite store, asserts unique roots, and checks marker files are not present in peer roots. The follow-up feature-doc commit is `9babb9797d6155ed797b3da2b3de6c387d84245a`.

This is allocator-level concurrency coverage, not the required Orchestrator-level concurrent execution/tool-boundary acceptance. No CI run was found for the new code commit at review time; the preceding run `50423602844` passed on `66df8ca`, before the test was added. Treat the new test as unvalidated until exact-head CI executes.

Remaining: real concurrent Parent/two-Child tool/process isolation E2E; full Artifact capture/report/Parent-read/explicit-accept/reject E2E; directory-entry durability; pathguard/TOCTOU; source-root relocation and retention policy.
## Allocator test formatting correction

CI run `50424063449` for PR #128 head `9babb97` failed the changed-Go-file gofmt gate on `internal/jobworkspace/allocator_test.go`; the emitted diff identified only import ordering and an extra blank line. Commit `ea4d62e63eda8a3f646e6b8e64116e90698658e1` applies that exact correction. No check run is currently attached to `ea4d62e`, so Vet/race/build and test behavior remain unverified for the new test. Feature docs were updated in `347d396`.

## Concurrent scoped-tool isolation test added (2026-12-19)

Commit `db62cee` adds `TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint` in `cmd/loom/main_test.go`. The test concurrently exercises two independently constructed Child Code/Files tool sets against distinct roots, checks listings do not expose Parent/peer files, rejects a parent-relative read, and verifies writes remain in the owning Child root. It is an intermediate tool-binding test, not an Orchestrator `Runtime.Execute` / `RunChild` E2E. Exact-head CI for the latest PR head is pending; do not claim it passed yet.

The preceding documentation-only update had Standard CI run `50425891700`: Go checks, Chromium E2E, Linux/Windows cross-builds, and macOS amd64 passed; macOS arm64 was cancelled after the branch advanced. This run is superseded by the newer code head and is not evidence for `db62cee`.


## Orchestrator-level concurrent isolation test and exact-head CI (2026-12-19)

Added `TestDelegatedChildrenExecuteConcurrentlyInDisjointWorkspaces` in `plugins/orchestrate/loop/app_delegation_workspace_e2e_test.go`. It drives the real `App` and delegation runtime with two Child AgentDefs, persisted per-Job execution paths, injected scoped read/write tools, and a barrier that forces overlapping writes. Assertions prove concurrent execution, per-Child write separation, and denial of Parent/peer secret-path probes without marker mutation.

Exact-head Standard CI run `50431464771` for `e94d4373d75e2d23a7694a6077786200fab0f856` passed all eight executed jobs: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and six OS/architecture cross-builds. Merge-tree audit was skipped. This closes the missing orchestration-level concurrent Child isolation test layer.

Test boundary: scoped tools in this orchestration E2E are injected by the test factory. Production CLI Code/Files root binding has separate concurrent coverage in `TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint`. Together they cover orchestration scheduling and production tool-root binding, but neither makes Local shell execution an OS sandbox.

Remaining acceptance: full Child capture -> durable delegation report ref -> Parent direct-child authorization/read -> explicit accept/reject E2E, including no-overwrite and restart/failure; parent-directory sync durability; pathguard/TOCTOU; source-root relocation and retention. No dedicated Executor Host Runtime workflow ran for this exact head; no new Bubblewrap/Seatbelt pass is claimed. PR #128 remains Draft/Open/unmerged.


## PR #128 Artifact handoff and exact-head CI refresh (2026-12-19)

- Code commit `36eeef54dab5f3a87b62375b2b213a247898302c` removes the unused CLI delegation import and fixes gofmt alignment in Child Artifact IO wiring.
- Exact-head Standard CI run `50435068534` completed successfully: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. The merge-tree audit was skipped.
- Production artifact callbacks were extracted to `cmd/loom/child_artifacts.go`. The restart/explicit-acceptance test persists the Child report ref across SQLite reopen, checks Parent direct-Child authorization/read, explicit no-overwrite publication, repeated-accept rejection, and unrelated-Job rejection.
- Publication now stages and syncs a temporary file before atomic hard-link publication, then removes the staging name and syncs the containing directory on Unix-like systems. Windows file-content sync is retained, but equivalent directory-entry crash durability is not claimed.
- This test is callback/storage integration coverage, not a single Orchestrator-runtime end-to-end test spanning capture tool execution through Parent acceptance. Crash interruption between publication and receipt, retry/idempotency semantics, and stale staging-file recovery remain open.
- PR #128 remains Draft/Open/unmerged. No dedicated Executor Host Runtime workflow ran for this exact head; no new Bubblewrap/Seatbelt acceptance is claimed. Local executor remains outside the OS sandbox boundary.


### Acceptance crash-window decision (2026-12-19)

The implementation has two deliberate fail-closed crash outcomes: (1) before hard-link publication, a hidden temporary staging file may remain; no automatic age-based cleanup is performed because it cannot establish that an operation is inactive; (2) after publication but before the caller receives its receipt, the complete target may exist while the caller sees an interrupted operation, and retry rejects the existing name. V1 recovery is manual target inspection plus digest comparison with the Artifact ref. This avoids accidental overwrite but is not idempotent retry or automated crash reconciliation. A durable acceptance journal can be reconsidered if real usage demonstrates that this recovery burden is unacceptable.


## Child workspace durability ordering and exact-head CI (2026-12-19)

- The latest PR #128 head `4198ba8393db2506d1791a34b5e809cc95278eae` passed exact-head Standard CI run `50435811566`: formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds. Merge-tree audit was skipped.
- Snapshot files are synced after writes, followed by deepest-first directory sync (including the snapshot root) before materialization completes. Windows directory-entry durability remains explicitly unclaimed.
- Job workspace allocation syncs its parent directory before allocation proceeds, syncs the Job directory after publication and before SQLite marks the snapshot ready, and applies the same ordering when recovering a pending published workspace.
- Reuse of an existing ready execution path now rejects relaxed group/other permissions, with a regression test on platforms where POSIX permission bits are meaningful.
- This narrows the filesystem/SQLite durability ordering gap on Unix-like systems; it is not a claim of identical Windows crash durability or an OS sandbox for Local shell execution.

Allocation-root follow-up: `ensurePrivateRoot` now syncs the allocation root's parent directory after creation, before Child Job directories depend on it. This persists the configured root directory entry on Unix-like systems; equivalent Windows directory-entry durability is not claimed. The follow-up code head is awaiting exact-head CI.


## Exact-head validation and pathguard review (2026-12-19)

The #128 documentation follow-up is recorded at feature head `371e48c1d9999d65579cb7cb58f67263a80ae043`. Exact-head workflows both passed:

- Standard CI `50446159977`: SUCCESS — Go checks, Chromium browser E2E, and six cross-builds passed; merge-tree audit skipped.
- Executor Host Runtime `50446160006`: SUCCESS — Linux Bubblewrap and macOS Seatbelt passed.

### Confirmed remaining pathguard limitation

Review of `plugins/pack/internal/pathguard/pathguard.go` confirms that `Resolve` performs a check-then-use sequence: it resolves the nearest existing path component with `EvalSymlinks`, returns a pathname string, and callers subsequently perform `os.ReadFile`, `os.WriteFile`, `os.ReadDir`, or `os.Stat`. A concurrent process able to mutate path components inside the workspace can replace a checked component between validation and the later filesystem operation. The source comment already documents this limitation; current tests cover lexical traversal and static symlink escapes, not a deterministic component-swap race.

This is a concrete residual TOCTOU exposure for in-process filesystem tools when an untrusted concurrent process can mutate the same workspace. It is not proof of escape in the current isolated Child-vs-Child allocation tests, and it must not be generalized into a claim that OS-sandboxed Bubblewrap/Seatbelt jobs are affected identically. However, it means the pathguard is not a race-resistant security boundary.

### Required remediation / acceptance boundary

- Prefer descriptor/root-relative operations (`os.Root` APIs) for read, write, list, and stat so each operation is anchored to an opened root and cannot follow a symlink outside it.
- Keep arbitrary Local shell execution explicitly outside the hostile-process boundary; a working-directory path check cannot confine a shell process.
- Add deterministic regression coverage for symlink/component replacement where the API permits it, and retain static traversal/symlink tests.
- Until the file-tool path is converted and reviewed, describe pathguard as best-effort path validation rather than race-resistant confinement. Do not mark the #128 security review complete.

The feature PR remains Draft/Open/unmerged. The exact-head CI pass does not close this code-review finding or the separate full Orchestrator Artifact handoff E2E and source-root lifecycle items.


## Root-relative file tools and Local workdir symlink preflight (2026-12-19)

- Code and Files in-process operations now use `os.OpenRoot` and root-relative operations: Code `read_file` opens and reads through the opened root; `write_file` creates parent directories and opens the target through that root; Files `list_dir` opens the directory through the root before reading entries; `stat_path` uses `Root.Stat`. The previous path-string check-then-use pattern is removed from these four operations.
- `pathguard.CleanRelative` performs lexical relative-path validation only. The actual `os.Root` operation is the confinement boundary; `Resolve` remains only for compatibility and is explicitly documented as legacy best-effort validation.
- Regression tests cover lexical escape rejection and static symlink escapes for Code read/write and Files list/stat. These are static symlink tests, not a deterministic component-swap stress test; the race resistance relies on the documented `os.Root` contract.
- Local Executor now canonicalizes the configured Root and requested workdir and rejects static symlink-resolved workdirs outside Root. A regression test covers this. This remains check-then-use before `exec.Cmd` changes directory and does not defend against an actively hostile concurrent process swapping components. Local shell execution is not a hostile-process sandbox.
- Exact current PR #128 head: `f305a085f9c87bd8bd168455903af9477fac6b86`. Standard CI run `50449974242` is queued and Host Runtime run `50449974250` is pending. The Local Executor containment check uses `filepath.Rel` rather than string-prefix comparison so filesystem-root configurations are handled correctly. The `os.Root` guarantee does not prevent traversal through mount points or bind mounts; deployment mount topology remains part of the workspace trust boundary. Do not claim these runs passed until their conclusions are available.
- PR #128 remains Draft/Open/unmerged. Security review remains open pending exact-head CI, review of all root-relative operations and platform behavior, and separate Artifact Orchestrator E2E/source-root lifecycle acceptance.

## Exact-head validation completion — 2026-12-19

The current PR #128 source/test head is `f305a085f9c87bd8bd168455903af9477fac6b86`. Both exact-head workflows have now completed successfully:

- Standard CI run `50449974242`: **SUCCESS**. Go checks passed (changed-file formatting, Vet, race-enabled tests, command builds); Chromium browser E2E passed; all six Windows/Linux/macOS amd64/arm64 cross-builds passed. The PR54/PR106 merge-tree audit job was skipped.
- Executor Host Runtime run `50449974250`: **SUCCESS**. Real Linux Bubblewrap and macOS Seatbelt isolation/cancellation jobs both passed.

This closes the automation gate for the current head, including the root-relative Code/Files operations and Local workdir symlink preflight. It does not close the security review or remaining product acceptance.

### Remaining acceptance, kept separate from CI

1. Complete one Orchestrator-runtime flow that invokes Child `capture_artifact`, persists the report ref, authorizes Parent direct-Child read, and performs explicit accept/reject.
2. Review ancestor path components and remaining pathguard callers. `os.Root` protects root-relative operations against symlink traversal outside the opened root, but does not prevent mount/bind-mount traversal.
3. Keep Local shell explicitly outside the hostile-process boundary; its workdir canonicalization is a pre-exec check, not a sandbox.
4. Define source-root relocation, workspace retention, and cleanup policy.

PR #128 remains Draft/Open/unmerged. PR #126 and `main` were not changed by this validation refresh.

## Follow-up root-path normalization and runtime artifact E2E — 2026-12-19

Current PR #128 source/test head: `511d0ea47c95bb6563c2ceac16235c094013898e`.

A further path review found that a trailing path separator can cause `Lstat` to follow a final symlink on supported filesystems. Root checks now apply `filepath.Clean` before `Lstat` and `OpenRoot` in:
- Code/Files workspace root opening (`pathguard.OpenVerifiedRoot`);
- SQLite Artifact source capture (`CaptureArtifactFromWorkspace`);
- Parent Artifact acceptance (`openVerifiedDirectoryRoot`).

Regression coverage exercises trailing-separator symlink roots for pathguard, Code/Files, Artifact capture, and Parent acceptance. This closes the final-component trailing-separator bypass; it does not establish that all ancestor path components are symlink-free, and it does not change the mount/bind-mount limitation of `os.Root`.

A new Orchestrator-runtime E2E test, `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E`, drives a Parent through delegation, a Child's actual write/capture tool calls, artifact collection into the persisted Child report, Parent direct-Child read, and explicit Parent acceptance. The production host callbacks remain covered by the separate CLI callback/storage restart and authorization tests.

Exact-head workflows for `511d0ea...`:
- Standard CI run `50452882119`: **in progress** at last check. Changed-file gofmt and Vet passed; race-enabled tests were still running. All six cross-builds and Chromium browser E2E had completed successfully. Merge-tree audit skipped.
- Executor Host Runtime run `50452882118`: Linux Bubblewrap and macOS Seatbelt runtime acceptance both completed successfully.

Do not treat the current head as fully green until Standard CI completes. PR #128 remains Draft/Open/unmerged.

## Exact-head validation completion and acceptance reconciliation (2026-12-19)

Current PR #128 head: `c0d0b0de3e60e2a3be56b8fa96d4640142910c91`.

- Standard CI run `50456011153`: **SUCCESS**. Changed-Go formatting, Vet, `go test -race ./...`, command builds, Chromium browser E2E, and all six OS/architecture cross-builds passed. Merge-tree audit skipped.
- Executor Host Runtime run `50456011183`: **SUCCESS**. Real Linux Bubblewrap and macOS Seatbelt isolation/cancellation passed.
- The full Orchestrator-runtime Artifact flow test `TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E` is included in the race-enabled package tests. It drives Parent delegation, Child write/capture, persisted report ref, Parent authorized read, and explicit acceptance. Separate callback/storage tests cover restart durability, direct-child authorization, no-overwrite, unrelated-Job rejection, crash windows, and cancellation.
- A follow-up exact-head CI failure on `079edcb` was only a changed-Go-file formatting gate: one extra blank line in `cmd/loom/child_artifacts_test.go`; Vet/race/build did not run on that SHA. Commit `c0d0b0d` removes that blank line, and both exact-head workflows above pass.

### Remaining review boundary

The green workflows close the current automation gate, not the entire security or operational review. `os.Root` anchors Code/Files operations and blocks symlink traversal outside the opened root, but mount/bind-mount traversal remains a deployment trust-boundary concern. Local shell remains outside hostile-process confinement. Final-component symlink roots with trailing separators are covered after path normalization; ancestor-component and mount-topology assumptions still need review. Source-root relocation and safe workspace retention/cleanup policy remain undefined. Artifact acceptance has no durable idempotent receipt journal or automatic stale-temp cleanup; V1 deliberately fails closed and requires manual digest reconciliation after ambiguous post-publication interruption.

PR #128 remains Draft/Open/unmerged. PR #126 and `main` were not modified by this validation refresh.

## Workspace lifecycle and purge boundary finding (2026-12-19)

A focused review of the allocator and SQLite workspace purge path found two operational constraints that must be explicit before defining retention automation:

1. The allocator persists absolute `SourceRoot` and `ExecutionPath` values in `job_workspace_snapshots` / `jobs.execution_path`. The allocation root is derived from the database path (`<db-dir>/job-workspaces`). A ready Child workspace can be resumed without rereading the source tree, but a pending allocation recovery depends on the persisted source repository path. Moving the database or allocation directory to a different absolute location is not transparently supported; current behavior is fail-closed when the recorded ready path is absent or does not match the deterministic allocation path. No automatic relocation/rebinding is implemented.
2. `ApplyWorkspacePurge` deletes attributable SQLite rows (including Jobs, snapshots via cascade, Artifact refs/blobs, and delegation records) but does not remove the corresponding filesystem directories under `job-workspaces`. Thus a database workspace purge is not a physical erasure of Child workspace files; those directories can remain orphaned on disk after the DB ownership records are removed.

Decision: do not add opportunistic `RemoveAll` cleanup to the SQLite transaction or allocator. Filesystem deletion cannot be made atomic with the DB transaction, and an unsafe cleanup could remove a live Job workspace or data needed for recovery. V1 must state that relocation is unsupported and that workspace purge currently covers database-owned records, not physical Child workspace contents. A future explicit lifecycle operation needs Job-lock coordination, a durable cleanup/quarantine journal, path identity verification, crash recovery, and a clear dry-run/confirmation boundary before deleting directories. Until then, retain the files rather than guessing.

These are operational/data-retention limitations, not failures of the passing exact-head CI. PR #128 remains Draft/Open/unmerged.


## Exact-head validation refresh — 2026-12-19 16:43 +0800

PR #128 current head `0088cfce924c11a9c2c18af96e2c353d0f995f77` has completed both exact-head workflows:

- Standard CI run `50456533437`: SUCCESS. Go checks (including formatting, Vet, and race-enabled tests), command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. Merge-tree audit was skipped.
- Executor Host Runtime run `50456533451`: SUCCESS. Real Linux Bubblewrap and macOS Seatbelt runtime isolation/cancellation jobs both passed.
- The current head includes the feature-branch documentation/workflow changes after the previously validated source head `c0d0b0d`; the exact-head runs above supersede prior-head evidence for this current candidate.

The Orchestrator-runtime Artifact handoff E2E and deterministic publication crash-window tests are now implemented and covered by the exact-head race-enabled suite. Remaining review is operational/security-boundary work: ancestor path and mount/bind-mount assumptions, absolute-root relocation, workspace retention/physical cleanup, Local shell's non-sandbox boundary, and Windows directory-entry durability limitations. Workspace Purge still removes DB-owned records but not Child workspace directories. Do not add blind filesystem deletion; any future cleanup requires coordinated locking, durable quarantine/journal, path identity checks, crash recovery, and explicit dry-run/confirmation.

PR #128 remains Draft/Open/unmerged. No merge or `main` modification occurred.


## Workspace lifecycle / physical cleanup design proposal (2026-12-19)

Added `docs/WORKSPACE_LIFECYCLE.md` on the documentation branch as a design-only proposal. It records the current DB-only purge semantics and defines the prerequisites for any future filesystem cleanup: a transactional Workspace lifecycle gate to stop new Jobs, deterministic acquisition/revalidation of all affected Job locks, durable per-Job cleanup journal, stable platform-specific directory identity, same-filesystem quarantine before irreversible deletion, explicit confirmation, and crash recovery for every state transition. It also records why the current per-Job `coord.Locker` alone is insufficient for Workspace-wide purge (no Workspace creation gate and no fencing generation), and why path strings / deterministic directory names are not identity proof.

No physical cleanup implementation was added. Current behavior remains DB-only purge with Child directories retained. The proposal is intentionally a gate/checklist, not a claim that the workflow exists.


## Integration conflict diagnosis and branch synchronization (2026-12-19)

A read-only `git merge-tree --write-tree` audit was added to the PR #128 CI workflow. Against integration head `a1772dd727ab2c5dfad9eac64f5edb54313761fb`, the audit identified exactly two content-conflict paths: `.github/workflows/ci.yml` and `.github/workflows/executor-host-runtime.yml`. No Go source path was reported as a merge conflict. The integration-only commits since PR #128's original base changed only these workflow files.

Resolved the workflow behavior in both branches: retain integration push/PR triggers, add the feature branch push trigger, preserve the PR-head checkout semantics, and explicitly check out source in the macOS Seatbelt job. PR #126 head `a1772dd727ab2c5dfad9eac64f5edb54313761fb` now reports `mergeable=true`; its exact-head Host Runtime run `50467272955` passed and Standard CI `50467272923` was still completing Go checks at last check.

For PR #128, created a two-parent branch-sync commit `9c6bfcf77b883a43e11f14baa143ca8b50fb8596` with parents (feature head `2201dfe...`, integration head `a1772dd...`) and the already-reviewed combined feature tree. This is a merge commit from the integration base into the feature branch only; it does not merge the PR or touch `main`. GitHub now reports PR #128 `mergeable=true`, and compare reports `behind_by=0`. Exact-head Standard CI `50467536697` and Host Runtime `50467536724` are pending/running; no prior SHA's green checks are reused.


## EventLog verified-completion provenance fix (2026-12-19)

A review of the additional open PR #127 found a safety gap in the cumulative integration candidate: `ResolveToolAttempt` writes `resolved_by=operator`, while the delegation runtime writes `resolved_by=delegation_runtime`, but `kernel/eventlog.Replay` previously replayed both `detail` values as if they were the original tool result. This could let operator verification prose impersonate structured tool output in resumed model context.

Ported the tested PR #127 change into the integration candidate as commit `fb146a049e764ce35886f09a414db17905d0ffaf` (three files: replay implementation, reconciliation tests, replay tests). Replay now preserves the exact result only for `delegation_runtime`; operator reconciliation becomes an explicit message that the external side effect was verified but original tool output is unavailable, with the operator detail labeled as verification context. This matches the existing event producers in `app_delegation.go` and `app_reconcile.go`. PR #127's exact-head Standard CI run `50217216446` passed on source head `39f1158...`; ported #126 head `fb146a0...` has its own Standard CI `50467696024` in progress and Host Runtime `50467696032` success. The new integration head is not marked fully green until its Standard CI finishes.

PR #128 was synchronized with #126 head `fb146a0...` in two-parent commit `6af91d3551d79ecb6934b1b361760aa0dc229dbd`; the three EventLog files are carried into the Child-workspace branch. That merge head's PR-level CI exposed two trailing-blank-line gofmt failures in `plugins/pack/code/pack.go` and `plugins/pack/files/pack.go`. Both were normalized in feature commit `e0a9500a1ee5d5c93376d411d3caf86097f9ee4f`; its exact-head Standard CI `50467795105` and Host Runtime `50467795119` are pending. Do not reuse the failed predecessor's checks as current-head validation.


## Delegation-runtime replay regression and latest branch sync (2026-12-19)

Added `TestReplayDelegationRuntimeReconciliationPreservesExactToolResult` to cover the second provenance branch: a `resolved_by=delegation_runtime` reconciliation must replay the exact structured result reconstructed from durable Child Job outcomes. Integration commit: `74d0812a84c26de8b590fa9269969583afaa6d87`. PR #126 exact-head Standard CI `50467921743` and Host Runtime `50467921765` are queued; the previous head's checks are not reused.

PR #128 has been synchronized with this integration head in two-parent commit `661ad8f7baab2f13abf4859c1841f687861bb6c5`; the new replay regression test is carried into the Child-workspace branch. Compare reports `behind_by=0` and GitHub reports `mergeable=true`. Current exact-head Standard CI `50467939507` is pending and Host Runtime `50467939509` is running. No prior-head result is claimed for this SHA.


## Exact-head validation superseding earlier pending notes — 2026-12-19

The current PR #128 head is `9fcb20a33eb2c98acce9c98f641f77249d50e8ee`. Its exact-head Standard CI run `50468679142` completed **SUCCESS**, and Executor Host Runtime run `50468679134` completed **SUCCESS**. The Standard CI run includes formatting, Vet, race-enabled Go tests, command builds, Chromium browser E2E, six configured cross-builds, and the applicable PR #128 integration merge-tree audit. Host Runtime passed the configured Linux Bubblewrap and macOS Seatbelt acceptance jobs.

The current integration base candidate, PR #126 head `52ee9c5ed5bf923f7eb8d25e09f7da2643ff277e`, independently passed Standard CI run `50468648320` and Host Runtime run `50468648335`. PR #128 is synchronized with that integration head; the exact feature-head workflows above validate the combined tree rather than relying on the base branch's checks.

The current EventLog replay guard additionally requires a durable started tool identity of `delegate_tasks` before accepting `resolved_by=delegation_runtime`. Cross-tool misuse is covered by a regression test and included in the green exact-head race suite.

This closes the pending exact-head automation gate recorded in earlier sections. It does **not** close the separate operational/security review items: Local shell is not an OS sandbox; ancestor path and mount/bind-mount topology remain trust assumptions; absolute-root relocation is unsupported; Workspace Purge does not physically remove Child directories; Artifact publication recovery is fail-closed rather than automatically idempotent; and Windows directory-entry crash durability is not claimed. No physical cleanup or relocation implementation is implied by this validation update.

PR #128 remains Draft/Open/unmerged. PR #126 and documentation PR #112 remain Draft/Open/unmerged. No merge or `main` modification occurred.


## Follow-up exact-head verification — 2026-12-19

The package comment in `plugins/pack/code/pack.go` was stale and still described shared execution roots as the current behavior. It has been corrected to describe the actual per-Job tool construction and Child execution-root binding. No runtime behavior changed in this follow-up.

The resulting exact PR #128 head is `f994af785ec9e63ab64aa346607a58b60c7a9e17`. Standard CI run `50470486772` and Executor Host Runtime run `50470486748` both completed **SUCCESS**. The equivalent push-triggered runs `50470481951` and `50470481952` also completed **SUCCESS**. The docs branch commit `a9807a9297f1a99b53adf53e3e335100aafb2f58` passed CI run `50470445409` (**SUCCESS**).

This closes validation for the comment correction only; it does not alter the security review conclusions or imply that Local execution is sandboxed, that ancestor/mount topology is hostile-process safe, or that physical workspace cleanup and relocation are implemented. PR #128 remains Draft/Open/unmerged.


## Delegation scheduler and crash-recovery boundary review (2026-12-19)

Reviewed the current PR #128 source head `f994af785ec9e63ab64aa346607a58b60c7a9e17`, including `plugins/orchestrate/delegation/runtime.go`, `plugins/orchestrate/loop/app_delegation.go`, the scheduler tests, and cross-process recovery tests.

### Verified behavior

- `Runtime.Execute` validates the complete submitted graph and Agent allowlist, enforces positive per-invocation task/concurrency budgets, persists the complete plan and stable Child Job IDs before launching work, and schedules dependency-ready tasks in bounded parallel waves.
- Terminal reports are persisted and immutable; recovery reuses the persisted Child Job identity and does not rerun a Child whose terminal report is already authoritative.
- Child Job locks close the race between exposing a delegated Job and a direct Resume claiming it. App-level durable delegation fails closed without a shared JobLock.
- Cancellation prevents later scheduling waves; in-flight children are awaited and their outcomes are persisted.
- Cross-process tests exercise recovery after Child report persistence but failed Parent EventLog reconciliation, including repeated recovery from fresh processes.
- Cross-process unknown-outcome tests exercise an external side effect that happened after the durable attempt-start event. Recovery preserves the unresolved attempt and blocks automatic replay until it is reconciled; the same Child Job identity is retained.

Relevant tests include:
- `plugins/orchestrate/delegation/runtime_test.go`: `TestRuntimeResumesPartiallyCompletedParallelWave`, `TestRuntimeReusesPersistedTerminalReportWithoutRerunningChild`, `TestRuntimeChildLockExcludesDirectResumeUntilReportIsPersisted`, `TestRuntimePersistsAllInFlightCancellationsAndDoesNotLaunchNextWave`, and related scheduler-state tests.
- `plugins/orchestrate/loop/app_delegation_cross_process_test.go`: `TestDelegationRecoveryUsesDurableChildResultAcrossProcesses`, `TestDelegationUnknownToolOutcomeFailsClosedAcrossProcesses`, and `TestDelegationUnknownToolOutcomeReconcilesAndResumesSameChildAcrossProcesses`.

### Explicit capability boundary

The scheduler executes one immutable, fully persisted plan per `delegate_tasks` invocation. It supports dynamic task counts and dependency graphs within configured per-invocation budgets, but it does not append tasks to an in-flight plan or revise that plan after intermediate reports arrive. A Parent may inspect reports and issue a later delegation invocation; this is multi-invocation orchestration, not native incremental replanning.

There is also no single durable, cross-invocation task lineage/budget object that accounts for the Parent's entire multi-stage objective. Per-invocation limits must not be described as a global objective budget. External tool attempts with unknown outcomes remain fail-closed and require explicit reconciliation; this is intentional rather than an automatic retry guarantee.

### Decision / next gate

Do not mutate an executing plan in place. Any future native replanning design must preserve immutable invocation history and Child identities, persist a new plan revision before execution, enforce a cumulative Parent-level budget and permission validation, and make prior reports/artifacts available as evidence to the next planning decision. Unknown external side effects must remain blocked until reconciled. Implement only after a concrete end-to-end contract and restart tests exist.

This is a source/test review of the stated PR head; no new code or workflow run was created in this review. PR #126/#128/#112 remain Draft/Open/unmerged, and `main` is untouched.


## Delegation depth and cumulative-budget follow-up (2026-12-19)

Source inspection at PR #128 code head `f994af785ec9e63ab64aa346607a58b60c7a9e17` confirms:

- `buildParentAgent` is the only construction path that adds `delegate_tasks`; delegated Children are built without that tool. The current runtime is therefore structurally one level deep. Recursive Child→Grandchild delegation is not implemented.
- `MaxTasks` (default 16) and `MaxConcurrent` (default 4) are enforced per `delegate_tasks` invocation, not cumulatively across repeated invocations by one Parent Job.
- Persistence records the immediate `ParentJobID` + `ToolCallID` invocation and stable Child Job IDs. It does not provide one objective-level ledger aggregating multiple invocations.
- `Task.BudgetUSD` is present in the contract but positive values are rejected; per-task budget enforcement is not supported. No cumulative token/cost ceiling was found in the reviewed delegation runtime contract.

Decision: preserve the existing one-level capability and describe budgets as per-invocation only. Do not enable recursion or claim global budget enforcement until a durable Parent-objective scope, ancestry/depth rules, cumulative resource accounting, and cross-process recovery tests are designed together. This review changed documentation only; no production code changed.

## Router budget and per-Job accounting follow-up (2026-12-19)

The existing LLM budget implementation was checked before proposing a Parent-level budget:

- `plugins/llm/budget.Budget` supports hierarchical reservations in memory, but does not persist spent/reserved state or recover it after process restart.
- CLI wiring creates a single `router.Router.Budget` with `budget.New("job", budgetUSD, nil)` and shares the Router; it is not scoped by Parent Job or delegation objective.
- SQLite usage rows include a Job key, but `App.sessionSpent()` reads the shared Router Budget total without a Job ID. `delegatedChildExecutor.finishChild` passes this shared total to `JobEnd` for each Child. Therefore `jobs.spent` is not a reliable per-Child cost measure in delegated execution.

Do not use the in-memory Router total or `jobs.spent` as the durable objective-budget ledger. Before enforcement, verify per-Job usage write coverage and attribution, then define durable reservation/settlement semantics that remain correct for concurrent Children and restart recovery. This is an accounting correctness issue, not a failing CI check. No production code changed.