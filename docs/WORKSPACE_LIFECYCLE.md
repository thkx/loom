# Workspace Lifecycle and Physical Cleanup

Status: design proposal only. No physical Child workspace cleanup is implemented by this document.

## 1. Current behavior

Each delegated Child Job receives a durable execution directory below the SQLite database-derived `job-workspaces` root:

`<db-dir>/job-workspaces/<sha256(job-id)>/workspace`

The allocator also uses a sibling `workspace.staging` directory while materializing a pending allocation. The snapshot record persists absolute `SourceRoot` and `ExecutionPath` values. Relocating the database/allocation tree is not transparently supported.

The current SQLite `ApplyWorkspacePurge` operation takes a fresh ownership snapshot under `BEGIN IMMEDIATE` and deletes attributable database rows. It does not remove Child workspace directories or staging directories. A successful DB purge is therefore not a physical erasure guarantee.

V1 intentionally keeps this boundary. Filesystem deletion is not atomic with SQLite commit, and opportunistic `RemoveAll` could delete a live or recoverable workspace.

## 2. Goals and non-goals

A future lifecycle operation should:

- identify exactly which Job-owned filesystem directories may be retired;
- refuse to act while any affected Job is executing or can be resumed;
- preserve enough durable intent to recover after a crash at every transition;
- quarantine before irreversible deletion;
- make preview informational and require a separate explicit confirmation for destructive work;
- distinguish database-record deletion, workspace quarantine, and physical erasure in API/CLI output.

It must not:

- infer ownership from a directory name alone;
- treat a stale preview as deletion authority;
- delete directories inside a SQLite transaction;
- recursively delete the configured allocation root;
- silently relocate persisted absolute paths;
- claim secure media erasure or guarantee removal from filesystem snapshots, backups, SSD remapping, or external copies.

## 3. Ownership and locking requirements

The existing `coord.Locker` is keyed by Job ID. `App` acquires Job locks around durable Job execution entry points, and the production local profile uses a process-shared file lock derived from the SQLite database path. This is useful coordination, but it is not by itself a complete workspace-purge protocol:

- A Workspace can own multiple Jobs, including parent and Child Jobs. A workspace-wide operation must enumerate and coordinate every affected Job in a stable order.
- The current lock abstraction has no fencing generation/token that a filesystem cleanup worker can persist and later prove still current.
- A per-Job lock does not prevent a new Job from being created in the same Workspace while a purge is being prepared.
- A distributed lock implementation may have lease expiry and needs renewal/ownership-loss handling. The local file-lock guarantee does not extend to arbitrary network filesystems or aliased DB paths.

Before implementing Workspace-wide purge, introduce a durable Workspace lifecycle gate (for example, active → closing → purging) that is checked transactionally by every Job-creation path. The transition to closing must prevent new Jobs before the affected Job set is frozen. Then acquire the affected Job locks in deterministic Job-ID order, re-read each Job's state under the locks, and refuse if any Job is running, leased, unresolved, or otherwise recoverable. Lock acquisition failure or loss must abort without deleting anything.

A narrower per-Job cleanup operation could be implemented first, but it must still mark that Job non-resumable in durable state before quarantine and must gate every execution/resume entry point.

## 4. Proposed durable state machine

The following is a target protocol, not current behavior:

| State | Meaning | Recovery rule |
|---|---|---|
| `planned` | Explicit request and immutable target inventory persisted; no filesystem mutation started | Revalidate ownership and preconditions before proceeding |
| `quarantining` | Cleanup intent is durable; original Job directory may or may not have been renamed | Inspect both original and quarantine locations; continue only when exactly one location matches the recorded identity |
| `quarantined` | Entire per-Job allocation directory, including staging, is in an operation-owned quarantine location | Keep inaccessible to executors; revalidate identity before deletion |
| `deleting` | Explicitly confirmed physical deletion has started | Retry only against the same verified quarantine object; never fall back to the original path |
| `deleted` | The quarantine object is absent and the operation has recorded completion | Retain a minimal tombstone/audit record according to retention policy |
| `blocked` | Ownership, identity, lock, or recovery evidence is ambiguous | Fail closed and require operator inspection; never guess |

Each operation needs a stable operation ID and one durable record per Job target. The record should retain the Job ID, Workspace ID, deterministic expected source path, quarantine destination, allocation-root identity, target directory identity, protocol version, timestamps, actor/confirmation evidence, and last recoverable error. Keep the journal independent of rows that the existing Workspace purge cascades away.

The journal is authoritative for recovery. A filesystem path without a matching journal record is never a deletion target.

## 5. Proposed execution sequence

1. **Preview.** Read-only inventory of affected Jobs, execution paths, allocation states, Job terminal/recovery status, directory presence, and unattributable/orphaned directories. Preview never authorizes deletion.
2. **Close the Workspace.** In one SQLite transaction, transition the Workspace lifecycle gate from active to closing. Every Job-creation path must reject a closing Workspace in that same transaction boundary.
3. **Freeze and lock.** Capture the exact affected Job IDs and paths. Acquire Job locks in deterministic order; re-read Job/lease/delegation state. If any target is active, ambiguous, or cannot be locked, release acquired locks and stop.
4. **Persist intent.** Insert the complete cleanup journal and mark affected Jobs non-resumable/cleanup-pending in a transaction. Do not delete Job or snapshot rows yet.
5. **Verify filesystem identity.** Verify allocation-root containment, non-symlink directory components, expected ownership metadata, and a platform-supported stable directory identity. A lexical prefix check is insufficient. Mount/bind-mount traversal and ancestor-path assumptions must be explicitly handled.
6. **Quarantine.** Atomically rename the entire per-Job allocation directory (not only `workspace`; include interrupted staging) into a unique quarantine location on the same filesystem. Require an absent destination; never overwrite. Sync affected parent directories where supported, then persist `quarantined`.
7. **Commit logical purge.** Only after all requested targets are durably quarantined should a separate DB transaction remove the intended Workspace-owned records and record that logical purge completed. A failure leaves the journal and quarantine recoverable.
8. **Physical deletion.** Require a separate explicit confirmation after showing the exact quarantined targets and byte/file estimates. Revalidate journal state and directory identity, persist `deleting`, remove only the operation-owned quarantine directory, sync its parent where supported, then persist `deleted`.
9. **Finalize.** Release locks and transition the Workspace to its terminal lifecycle state. Keep an audit tombstone; do not silently recycle the Workspace ID or deterministic Job paths.

The sequence deliberately separates logical DB purge from physical deletion. It does not claim the two can be one atomic transaction.

## 6. Crash-window handling

- Crash before the journal commit: no filesystem mutation is permitted.
- Crash after `planned` / before rename: recovery revalidates state and locks, then may retry.
- Crash after rename / before recording `quarantined`: recovery checks both locations against the recorded identity. Exactly one verified location is required. Both, neither, or mismatched identities become `blocked`.
- Crash after `quarantined` / before DB purge: quarantine remains durable and unavailable to execution; recovery can finish or explicitly abort according to the recorded operation.
- Crash during physical deletion: the quarantine directory may be partially removed. Retry is allowed only if the journal proves deletion had started and the remaining object is still the same operation-owned target. Otherwise block.
- Crash after physical removal / before `deleted`: absence is accepted only when the durable `deleting` state and prior identity record prove this operation owned the deletion.
- Lock loss at any point before quarantine must abort. Lock loss after quarantine must not restore the path automatically; durable cleanup state continues to block execution until recovery resolves it.

## 7. Identity, path, and platform constraints

The allocator's current deterministic Job directory name is SHA-256(Job ID), but this is a locator, not proof of ownership. Before cleanup, verify:

- the configured allocation root is the expected root for this database identity;
- the Job directory and its `workspace` / `workspace.staging` children are real directories, not symlinks;
- the target is contained under the verified allocation root using root-relative operations;
- the durable journal's Job/Workspace/path identity matches the current database record;
- a stable directory identity is available and remains consistent through quarantine and recovery.

A portable stable directory identity across process restart is not currently provided by the allocator. This must be designed per supported OS (for example, device/inode on Unix and an appropriate volume/file ID on Windows), with explicit behavior when the platform cannot supply the required guarantee. Do not substitute path strings, timestamps, or directory names as identity.

The existing `os.Root` path operations prevent symlink traversal for supported root-relative operations, but do not prevent mount-point or bind-mount traversal. The cleanup design must decide whether mount crossings are rejected or explicitly trusted. Windows directory-entry durability also needs its own verified contract; do not inherit Unix fsync claims.

## 8. Retention and user-facing semantics

Expose distinct outcomes:

- **DB purge complete:** database-owned rows were removed; filesystem directories may remain.
- **Quarantined:** execution is blocked and files are retained in a controlled quarantine.
- **Physical deletion complete:** the operation-owned quarantine target was removed according to the supported platform contract.
- **Blocked / manual review:** the system could not prove safe ownership or recovery.

Report retained/orphaned byte and file estimates where measurable. Define quarantine retention, expiry, and operator access before automatic deletion. Avoid promising secure erasure; ordinary filesystem deletion is not cryptographic erasure.

## 9. Implementation gates

Do not implement physical cleanup until all of these are true:

1. Workspace lifecycle gate covers every Job creation and resume path.
2. Job terminality and unresolved delegation/lease state have explicit authoritative queries.
3. Lock ownership/renewal/loss semantics are sufficient for long-running cleanup, or a durable fencing mechanism is added.
4. Cleanup journal migrations and crash recovery are tested at every state transition.
5. Platform-specific stable directory identity and safe quarantine rename are implemented.
6. Path ancestor and mount-crossing policies are explicit and tested.
7. Preview, explicit confirmation, audit history, and cancellation semantics are defined.
8. A fault-injection test suite proves no live, recoverable, unrelated, or ambiguous directory is deleted.

Until then, retain Child workspace files. Current Workspace Purge remains a database-record operation only.
