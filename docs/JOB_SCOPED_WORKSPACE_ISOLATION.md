# Current status — 2026-12-19 (PR #128 head 2193153)

This section supersedes older status and acceptance statements in the historical notes below.

- Current PR #128 head: `2193153c158a26137ec5d7da78e1f5f787085312`.
- Exact-head Standard CI run `50444553287`: **SUCCESS**. Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. Merge-tree audit was skipped.
- Exact-head Host Runtime run `50444553279`: **SUCCESS**. Real Linux Bubblewrap and macOS Seatbelt descendant-process cancellation/isolation tests both passed.
- The exact-head workflow runs were triggered after the workspace-root symlink hardening and its regression tests landed. No Go-source changes occurred after the tested head.
- Artifact capture now Lstats the requested root, rejects a final-component symlink, opens it with `os.OpenRoot`, and compares the opened directory identity with the pre-open identity. Job-root ownership validation also Lstats the persisted workspace/execution root and rejects a final-component symlink before comparing file identity.
- Parent artifact acceptance uses the same verified-root open helper, rejecting a final-component symlink and checking the opened directory identity before staging or publishing.
- Regression tests cover a symlinked capture root and a symlinked Parent acceptance root. These checks protect the final root component; they do not claim that every ancestor component in an absolute path is free of symlinks.
- The Child workspace Host Runtime automation gap is closed for this feature head. PR #126 integration workflow includes `integration/**` PR filters and PR-head checkout; PR #128 feature workflow includes `design/**` pushes and PR-head checkout.
- Production Child Artifact callbacks are wired in `cmd/loom/main.go` and extracted into `cmd/loom/child_artifacts.go`. Callback/storage coverage verifies durable report refs across SQLite reopen, direct-Child authorization/read, explicit create-only acceptance, repeat/existing-target rejection, and unrelated-Job rejection.
- That test remains callback/storage integration coverage, not one Orchestrator-runtime E2E that invokes the actual Child capture tool, persists its report, then performs Parent read and accept/reject in one runtime flow.
- Workspace durability ordering is implemented: snapshot files are synced before directories (deepest-first); the Job directory is synced before SQLite marks allocation ready; Unix-like accepted-artifact publication syncs the Parent directory. Windows directory-entry crash durability is explicitly not claimed.
- Remaining acceptance: one Orchestrator-runtime Artifact capture-to-accept/reject E2E; deterministic injected crash-window tests around publication/receipt; ancestor-path and broader pathguard/TOCTOU review; absolute source-root relocation and workspace retention/cleanup policy.
- Local executor remains a working-directory/tool boundary, not an OS sandbox. Stronger process isolation requires Docker/Bubblewrap/Seatbelt.
- PR #128 remains Draft/Open/unmerged. No merge to `main` is implied.

Historical implementation and validation notes follow; their statements describe the branch state at the time each note was written and should not override this current-status section.

---

# Job-Scoped Child Workspace Isolation

Status: implementation is present in PR #128. Exact code head `36eeef54dab5f3a87b62375b2b213a247898302c` passed Standard CI run `50435068534`: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six OS/architecture cross-builds. Merge-tree audit was skipped. This run validates compilation and test suites, but does not constitute dedicated Executor Host Runtime acceptance.

## Purpose and identity model

Each delegated Child Job receives a private physical execution directory. The logical Workspace identity remains the ownership and authorization boundary; the physical directory is separate Job-scoped execution metadata.

- `workspace_id` / `workspace_path`: logical Workspace ownership and legacy/top-level location.
- `jobs.execution_path`: immutable physical execution directory for a Job.
- `job_workspace_snapshots`: immutable origin identity and allocation state for a Child snapshot.
- Child outputs remain workspace-owned Artifacts and are reported by durable refs. Parent integration is explicit; no automatic merge or overwrite occurs.

## Implemented runtime path

1. The CLI creates a durable allocator rooted beside the SQLite database (the in-memory database path is test-only).
2. `App.BuildChildTools` is injected by the production CLI. During Child execution it allocates or recovers the Child directory before constructing the Agent's tools.
3. The allocator snapshots the Parent's clean committed Git tree into a fresh directory without Git metadata, then persists immutable snapshot identity and marks the allocation ready.
4. The CLI creates a fresh executor and fresh Code/Files tool closures rooted at that Child directory. It preserves the configured executor kind and sandbox settings and fails closed for unsupported executor implementations.
5. Child resume reconstructs the scoped tools from the persisted allocation. A legacy Child without a valid Job-scoped snapshot is rejected rather than silently using the Parent's shared directory.
6. Child Artifact capture is exposed only to Agents already allowed to write files or run commands. Captures are bounded to 8 MiB and retain logical Workspace ownership while being authorized against the Child Job's persisted execution root.
7. Completed/failed/cancelled Child reports include captured Artifact refs. Parent tools can inspect a direct Child's Artifact and explicitly accept it into the Parent execution root under a plain filename, using create-only semantics (no overwrite).

Production CLI wiring: `cmd/loom/main.go`. Orchestration integration: `plugins/orchestrate/loop/app_delegation.go`. Durable metadata and Artifact authorization: `plugins/store/sqlite`.

## Snapshot contract

V1 deliberately uses a committed-tree snapshot rather than a linked Git Worktree:

- Source must be the exact configured Git repository root and have a clean tracked/untracked working tree.
- The snapshot is built from the persisted source commit, not a live directory copy.
- Child root contains no `.git`; Git CLI operations in Child V1 are unsupported.
- Ignored files are excluded. Dirty, untracked, symlink, submodule, LFS-pointer, unsupported-mode, unsafe-path, and resource-limit cases fail closed.
- Hard ceilings: 10,000 files, 32 MiB per file, 256 MiB total materialized bytes, 8 MiB tree-list metadata, 4,096 bytes per path, 255 bytes per path component. Caller limits may tighten but not raise these ceilings.
- Manifest records source commit, path/mode/blob/size entries, version, digest, and execution path.
- The immutable manifest describes origin, not the Child's mutable post-start working tree. Recovery preserves legitimate Child edits and does not regenerate from a newer Parent HEAD.
- Allocation uses pending/ready state and staging publication. A pending allocation can be recovered; a missing ready workspace fails closed.

## Current tests and evidence

Coverage added in PR #128 includes:

- Snapshot creation, committed-HEAD pinning, exact-root enforcement, dirty-tree rejection, symlink/submodule/LFS rejection, path portability/alias checks, resource bounds, manifest validation, and materialized-tree verification.
- Allocator publication, pending-state recovery, interrupted staging recovery, preservation of Child edits, missing-ready-directory fail-closed behavior, dirty-source rejection, symlink-root rejection, and independent directories for two allocated Child Jobs.
- SQLite execution-path and snapshot immutability/idempotency, concurrent assignment, restart persistence, legacy migration, and direct-parent authorization.
- Scoped executor/tool construction, Code/Files root binding, Child resume requiring scoped workspace, Child Artifact capture authorization, and collector error behavior.
- Browser dynamic-delegation E2E now initializes a clean committed Git workspace to satisfy the snapshot contract.
- Cross-process delegation recovery tests cover durable Child identity, unresolved tool outcomes, operator reconciliation, and resuming the same Child without repeating an external side effect. These are delegation recovery tests, not a full workspace-isolation/Artifact-acceptance E2E.

Historical exact-head CI run `50418792715` for `5283c01` (superseded):
- Chromium browser E2E: passed.
- Six cross-builds (Windows amd64/arm64, Linux amd64/arm64, macOS amd64/arm64): passed.
- Go checks: failed only at the changed-Go-file gofmt gate. Reported files: `cmd/loom/main.go`, `plugins/orchestrate/loop/app_delegation.go`, and `plugins/store/sqlite/delegations.go`. Vet/race/command-build steps did not run after this gate failed.
- Merge-tree audit: skipped.
- This exact head is not CI-green and no full acceptance is claimed.

## Remaining acceptance work

1. Run gofmt on the three reported files, commit the correction, then rerun all exact-head CI and Host Runtime workflows. Do not reuse prior-head results.
2. Add a real orchestration-level two-Child test proving concurrent Children cannot read or mutate Parent/peer files, not merely that the allocator returns different directories.
3. Add an end-to-end Child capture -> report Artifact ref -> Parent authorized read -> explicit accept/reject test, including no-overwrite and failure/restart boundaries. Current tests establish capture/collector pieces, but do not prove the entire handoff.
4. Verify allocation and recovery under the actual Child Job lock across process restart, including pending/ready crash windows and source-root relocation/unavailability.
5. Review durability details for accepted-file publication (including parent-directory sync semantics) and pathguard TOCTOU limits. Local executor is not an OS sandbox; a Local shell can access host paths outside the Child root. Stronger host isolation requires the configured Docker/Bubblewrap/Seatbelt executor.
6. Review operational handling of absolute source-root paths persisted in SQLite and cleanup/retention policy. Child directories are intentionally not deleted merely because a report is terminal.

## Explicit boundaries

- This is per-Job filesystem working-directory isolation for the tools/executor wired to the Child root, not a hostile-process security boundary.
- Local executor does not confine arbitrary shell access to the Child root.
- Child V1 has no Git metadata, Git operations, automatic merge, or automatic copy-back.
- Parent must explicitly inspect and accept selected Artifacts; acceptance writes a new file and refuses to overwrite an existing name.
- A successful allocator unit test, browser scenario, or cross-build is not a substitute for outstanding cross-Child and Artifact-handoff acceptance tests.


## Formatting follow-up (2026-12-19)

The first two formatting-only follow-ups did not pass the CI formatting gate; this is explicitly recorded rather than treated as fixed. The latest correction rewrote the complete `capture_artifact` tool closure to match gofmt's indentation and is committed as `9287ecd0a1c1d5ce7bd5689765f90d3669e953b6`. The prior run on `0786a144` was cancelled after the formatting failure. Exact-head CI run `50420799422` for `9287ecd` is queued; no result is claimed yet. Vet, race tests, and command builds remain unverified until the formatting gate passes.


## Exact-head validation follow-up (2026-12-19)

- Commit `0232b8a` corrected the malformed `capture_artifact` tool closure. Its exact-head CI run `50422406797` passed Chromium browser E2E and all six cross-builds, but the changed-Go-file formatting gate failed on `plugins/orchestrate/loop/app_delegation.go`; Vet, race tests, and command builds were not reached.
- Commit `5f9d0b3` applied the exact `gofmt -d` field-alignment changes. On exact-head run `50422868187`, the formatting gate passed, then Vet found an outdated test call in `plugins/orchestrate/loop/app_delegation_cancellation_test.go` missing the new context argument. Vet failed, so race tests and command builds were skipped. Several cross-builds and browser E2E were still running when this note was written.
- Commit `5089742` fixes that test call by passing `t.Context()`. New exact-head run `50422978537` was pending when this note was written. No result is claimed for that head; re-check all jobs before acceptance.
- The lock review confirms `delegation.Runtime.executeOne` acquires the stable Child Job lock before `EnsureDelegatedJob` and holds it across `RecoverChild` / `RunChild`; the CLI allocator is invoked inside `RunChild`. This supports the allocator's documented caller-lock precondition for the current production delegation path. It does not replace restart/failure-window tests.
- Outstanding: orchestration-level concurrent Parent/two-Child isolation; complete capture -> report -> Parent direct-child read -> explicit accept/reject E2E; directory durability/pathguard review; absolute source-root relocation and cleanup policy. Keep #128 Draft/Open/unmerged.

## Exact-head CI and follow-up review (2026-12-19, head 386c322)

- Exact-head Standard CI run `50423013399` completed successfully. Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six OS/architecture cross-builds passed.
- The previous exact-head run on `5089742` was cancelled when the documentation follow-up commit advanced the branch. It is superseded by the successful run above.
- The current run contains no Executor Host Runtime workflow. Do not infer that this Standard CI result proves real Bubblewrap/Seatbelt host-runtime acceptance for this feature head.
- Source review confirms the Parent artifact acceptance path uses `os.OpenRoot`, create-only `O_EXCL`, file `Sync`, and cleanup on write/close/cancellation errors. It does not currently sync the containing directory after file creation/removal; crash-durability of the directory entry remains unproven and should be addressed or explicitly bounded.
- Current artifact tests verify the collector callback and error propagation only. They do not exercise the full capture -> durable report ref -> Parent direct-child authorization -> read -> explicit accept/reject path.
- Current two-Child allocator test proves distinct roots and non-overlapping files in a sequential allocator scenario. It does not prove concurrent orchestrator execution cannot access or mutate Parent/peer paths.
- No full concurrent isolation E2E or full Artifact handoff E2E is present at this head. Keep both acceptance items open.
- The production acceptance code validates direct-child ownership and active workspace, but pathguard/TOCTOU review and absolute source-root relocation/retention behavior remain open.
- PR #128 remains Draft/Open/unmerged; no `main` changes were made.

## Concurrent allocator coverage (2026-12-19)

- Added `TestAllocateConcurrentChildrenGetIndependentWorkspaces`: four Child Job allocations are released concurrently against the same allocator and SQLite store; the test checks unique execution roots and verifies each Child's marker file is absent from every peer root.
- This raises allocator-level concurrency coverage only. It does not execute the Orchestrator's concurrent delegation path or prove that Child tool/process access is confined from Parent/peer paths. The orchestration-level isolation acceptance remains open until a test drives real Child execution with scoped tools and checks attempted cross-root access.
- Exact-head CI for this test commit is pending; no test result is claimed yet.
- The first CI attempt for the new allocator test (`50424063449`, merge head `074eca5`, PR head `9babb97`) failed only the Go formatting gate. The exact diff showed import grouping and one extra blank line in `allocator_test.go`; no Vet/race/build result was produced.
- Commit `ea4d62e63eda8a3f646e6b8e64116e90698658e1` applies that exact formatting correction. No check run is currently attached to this commit, so the new test remains unvalidated; do not infer success from the preceding CI run.

## Exact-head CI refresh (2026-12-19, head 347d396)

- Standard CI `50424143653`: all eight executed jobs passed (Go checks, Chromium browser E2E, six cross-builds); merge-tree audit skipped.
- The concurrent allocator test is included and validated by this run.
- This workflow did not run the dedicated Executor Host Runtime workflow. It provides no new Bubblewrap/Seatbelt evidence for #128.
- Outstanding acceptance remains unchanged: real concurrent Parent/two-Child orchestration isolation; complete Child capture/report/direct-child authorization/read/explicit accept-or-reject E2E; directory-entry durability; pathguard/TOCTOU; source-root relocation and retention.
- Keep PR #128 Draft/Open/unmerged. Local executor remains a working-directory boundary, not an OS sandbox.


## Concurrent scoped-tool test follow-up (2026-12-19)

- Added `TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint` in `cmd/loom/main_test.go`. It builds two independent Child tool sets from the same configured Local executor, concurrently writes into each Child root, checks each listing excludes Parent/peer files, rejects a parent-relative read, and verifies the Parent root remains unchanged.
- This validates concurrent filesystem-tool root binding, a layer between allocator tests and full Orchestrator execution. It does not drive `delegation.Runtime.Execute` or `delegatedChildExecutor.RunChild`; therefore the orchestration-level concurrent isolation acceptance remains open.
- The exact-head CI result for this new test is pending and must be checked against the current PR head before claiming validation.


## Orchestrator-level concurrent Child isolation (2026-12-19)

- Added `TestDelegatedChildrenExecuteConcurrentlyInDisjointWorkspaces` in `plugins/orchestrate/loop/app_delegation_workspace_e2e_test.go`.
- The test drives a real `App` and delegation runtime with two Child AgentDefs and a two-Child concurrency limit. Its injected Child tool factory allocates separate persisted Job execution paths and gives each Child scoped read/write tools.
- A barrier forces overlapping writes. Assertions verify both Children execute concurrently, each writes only to its own root, and Parent/peer secret-path probes are denied without changing Parent or peer markers.
- Exact-head Standard CI run `50431464771` for `e94d4373d75e2d23a7694a6077786200fab0f856` passed all eight executed jobs: Go formatting/Vet/race/command builds, Chromium browser E2E, and six cross-builds. Merge-tree audit was skipped.
- Test boundary: this exercises real orchestration and concurrent Child lifecycle, but uses test-injected scoped tools. Production CLI Code/Files root binding is covered separately by `TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint`; the two tests complement rather than duplicate each other.
- This closes the previously missing Orchestrator-level concurrent workspace-isolation test layer. It does not prove arbitrary Local shell processes are confined to the Job root; Local remains explicitly not an OS sandbox.
- Still open: complete capture -> durable report ref -> Parent direct-child authorization/read -> explicit accept/reject E2E; no-overwrite/restart/failure coverage for that flow; accepted-file parent-directory durability; pathguard/TOCTOU; source-root relocation and retention policy. No Executor Host Runtime workflow ran for this exact head, so no new Bubblewrap/Seatbelt result is claimed.


## Artifact handoff implementation update (2026-12-19, head 36eeef5)

- Production Artifact callbacks were extracted into `cmd/loom/child_artifacts.go` so authorization and publication behavior can be tested independently of CLI startup.
- Parent inspection requires the current Parent Job identity and verifies that the referenced Artifact belongs to a direct delegated Child in the active Workspace. It rejects unassociated artifacts and non-UTF-8 payloads for text inspection.
- Parent acceptance applies the same direct-Child authorization, validates a plain filename, resolves the Parent Job's execution root, and publishes through an `os.Root`-relative temporary file. The payload is fully written and file-synced before an atomic hard-link publication; the link fails rather than overwriting an existing target. Temporary files are removed on handled failures.
- On Unix-like systems, the containing directory is synced before success is reported. The current Windows implementation syncs file contents but does not claim equivalent directory-entry crash durability.
- `TestChildArtifactHandoffSurvivesRestartAndRequiresExplicitAcceptance` exercises persisted report refs across a SQLite reopen, collection, Parent direct-Child read, explicit publication, no-overwrite/repeat rejection, and rejection of an unrelated same-Workspace Job.
- This is callback/storage integration coverage, not yet a single Orchestrator-runtime end-to-end test of the entire capture -> report -> Parent read -> accept/reject flow. Crash interruption between publication and receipt, durable idempotent retry, and stale temporary-file recovery remain open.
- Exact-head Standard CI run `50435068534` completed successfully: Go formatting, Vet, race tests, command builds, Chromium browser E2E, and six cross-builds passed. Merge-tree audit was skipped. No dedicated Executor Host Runtime workflow ran.
- PR #128 remains Draft/Open/unmerged. Local executor remains a working-directory/tool boundary, not an OS sandbox.


### Acceptance crash-recovery policy

Artifact acceptance deliberately remains create-only and fail-closed. If the process dies after the atomic hard-link publication but before the caller receives the JSON receipt, the final target may already contain the complete, synced payload; a retry will reject the existing target rather than overwrite it. Recovery is an explicit reconciliation: inspect the target and compare its content digest with the referenced Artifact before deciding whether to continue. No automatic idempotent receipt/journal is introduced in V1. A crash before publication may leave a hidden `.loom-artifact-accept-*.tmp` staging file; V1 does not delete such files automatically because age-only cleanup cannot prove that a staging operation is inactive. These limitations are operationally fail-closed, not transparent retry guarantees.


## Workspace durability ordering and exact-head CI (2026-12-19)

- Exact-head Standard CI run `50435811566` for `4198ba8393db2506d1791a34b5e809cc95278eae` passed all eight executed jobs: Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and six Windows/Linux/macOS amd64/arm64 cross-builds. Merge-tree audit was skipped.
- Snapshot materialization now syncs every created file after writing, then syncs created directories deepest-first (including the snapshot root) before returning. On Windows, portable directory-entry fsync is not claimed.
- Job workspace allocation now syncs the per-Job directory's parent before proceeding; after atomic publication it syncs the Job directory before SQLite transitions the snapshot to ready. Pending-state recovery also syncs the Job directory before marking ready.
- Reusing an existing ready execution path now rejects group/other permission bits. A regression test covers a deliberately relaxed directory mode (skipped on Windows where POSIX permission semantics are not portable).
- These changes close the identified ordering gap between filesystem durability and the SQLite ready marker on Unix-like systems. They do not establish equivalent Windows directory-entry crash durability or OS-level confinement for Local shell execution.

### Allocation-root durability follow-up

The allocator now also syncs the allocation root's parent directory after ensuring the root exists, so creation of the configured allocation root is persisted before child Job directories rely on it. This uses the same Unix-like directory-sync helper; Windows directory-entry durability remains unclaimed.


## Exact-head crash-window validation refresh (2026-12-19)

- Current PR #128 source head: `fecead84304fe2ef87038bb30eb29df393ccdfba`.
- Exact-head Standard CI run `50445679070`: SUCCESS. Go formatting, Vet, race-enabled tests, command builds, Chromium browser E2E, and all six Windows/Linux/macOS amd64/arm64 cross-builds passed. Merge-tree audit was skipped.
- Exact-head Executor Host Runtime run `50445679061`: SUCCESS. Real Linux Bubblewrap and macOS Seatbelt jobs both passed.
- Added deterministic publication interruption tests for a crash after staging but before link publication, a crash after atomic link publication but before receipt completion, and cancellation after staging. The post-link retry test confirms that an existing target is not overwritten; the pre-link test records the possible stale staging-file outcome.
- The publication helper retains the context-cancellation check immediately before publication. A dedicated regression test verifies cancellation prevents the final target from appearing and cleans the staged temporary file.
- These checks validate the publication helper's crash windows and cancellation behavior; they do not establish a durable acceptance journal, idempotent retry, or automatic stale-temp cleanup. V1 remains fail-closed and requires manual digest reconciliation for an ambiguous post-publication interruption.
- Earlier #128 head results are superseded; the two run IDs above are tied to the current exact source head. PR #128 remains Draft/Open/unmerged.


## Pathguard security review boundary (2026-12-19)

A follow-up review confirms that `plugins/pack/internal/pathguard.Resolve` validates a pathname using `EvalSymlinks` and then returns the string for a later filesystem operation. Because validation and use are separate, a concurrent process with permission to mutate workspace path components can create a symlink/component-swap TOCTOU window. Existing tests cover static lexical and symlink escapes, not a deterministic race. Treat this helper as best-effort path validation, not race-resistant confinement.

The next security slice is to convert in-process file read/write/list/stat operations to descriptor/root-relative `os.Root` operations, add race-oriented regression coverage where deterministic testing is possible, and re-review the remaining command-execution path separately. Local shell execution remains outside the hostile-process security boundary; Bubblewrap/Seatbelt isolation is a distinct boundary. This finding is not resolved by the current green CI and the #128 security review remains open.


## Root-relative file tools and Local workdir symlink preflight (2026-12-19)

- Code and Files in-process operations now use `os.OpenRoot` and root-relative operations: Code `read_file` opens and reads through the opened root; `write_file` creates parent directories and opens the target through that root; Files `list_dir` opens the directory through the root before reading entries; `stat_path` uses `Root.Stat`. The previous path-string check-then-use pattern is removed from these four operations.
- `pathguard.CleanRelative` performs lexical relative-path validation only. The actual `os.Root` operation is the confinement boundary; `Resolve` remains only for compatibility and is explicitly documented as legacy best-effort validation.
- Regression tests cover lexical escape rejection and static symlink escapes for Code read/write and Files list/stat. These are static symlink tests, not a deterministic component-swap stress test; the race resistance relies on the documented `os.Root` contract.
- Local Executor now canonicalizes the configured Root and requested workdir and rejects static symlink-resolved workdirs outside Root. A regression test covers this. This remains check-then-use before `exec.Cmd` changes directory and does not defend against an actively hostile concurrent process swapping components. Local shell execution is not a hostile-process sandbox.
- Exact current PR #128 head: `54a58f8e68ca65653719f0206d4eadaa2d95c5a1`. Standard CI run `50449801614` and Host Runtime run `50449801558` have been triggered; at documentation time, Standard CI is pending and Host Runtime is in progress. Do not claim these runs passed until their conclusions are available.
- PR #128 remains Draft/Open/unmerged. Security review remains open pending exact-head CI, review of all root-relative operations and platform behavior, and separate Artifact Orchestrator E2E/source-root lifecycle acceptance.
