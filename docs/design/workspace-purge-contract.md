# Workspace Purge Contract

Status: Preview and Apply are implemented in the SQLite Store. This document defines their ownership, transaction, and deletion boundaries; it does not expose a user-facing destructive command or authorize deletion of user data.

## Scope and identity

- A purge targets one exact, non-empty stored `workspace_id`. Never infer identity from a path, path hash, similar contents, or a caller's current working directory.
- The current schema has no workspace registry. A workspace can exist only through Artifact refs/blobs, including an artifact-only workspace with no Job rows.
- Empty legacy `jobs.workspace_id` values are not attributable to a named workspace and remain untouched.
- Path-derived workspace IDs change when the resolved path changes. Imported archives may remap IDs; purge uses the persisted destination ID.
- This is a one-time logical cleanup operation, not permanent workspace retirement. Without a durable tombstone and checks in every write path, later writes can recreate data under the same ID.

## Implemented Store APIs

- `PreviewWorkspacePurge(ctx, workspaceID)` is read-only. It reports exact workspace-owned counts and separately diagnoses NULL, orphan, and empty-prefix records that cannot be safely attributed.
- `ApplyWorkspacePurge(ctx, workspaceID)` takes a fresh ownership snapshot under a SQLite writer reservation and deletes only proven-owned rows. It does not accept a prior Preview result as deletion authority.
- Both APIs reject empty or whitespace-only workspace IDs and handle artifact-only workspaces.
- Apply is a Store-level API only. No CLI, HTTP endpoint, or interactive confirmation flow currently exposes this destructive operation.

## Ownership inventory

| Data | Ownership rule |
|---|---|
| `jobs` | Exact `workspace_id` |
| `steps` | Through the captured exact Job IDs |
| `facts` | Through the captured exact Job IDs; orphan rows remain possible |
| `usage` | Through captured Job IDs; NULL and orphan Job values are unattributable |
| `decisions` | Through captured Job IDs; NULL and orphan Job values are unattributable |
| legacy `events` | Through captured Job IDs; distinct from `session_events` |
| `session_events` | Through the Job prefix before the first colon in `session_id`; empty prefixes are excluded |
| Artifact refs/blobs | Exact `workspace_id`, independently of Jobs |

Global tables (`users`, `policy_state`, `memory_index_meta`) are outside workspace ownership and are not purged. NULL/orphan/empty-prefix rows are reported by Preview where applicable and preserved by Apply.

## Apply transaction and concurrency

- `plugins/store/sqlite/immediate_tx.go` acquires one `*sql.Conn`, executes `BEGIN IMMEDIATE`, passes that same connection to the callback, and explicitly commits or rolls back. It does not change the Store-wide DSN or ordinary `BeginTx` behavior.
- Apply creates a connection-local temporary table containing the exact Job ID set while holding the writer reservation. It performs counts and all deletes through that same connection and transaction. The temporary snapshot avoids SQLite host-parameter limits for large workspaces.
- A normal `database/sql` `BeginTx(ctx, nil)` on the current driver starts a deferred transaction; reading first does not reserve the writer lock. Applying `_txlock=immediate` to the existing Store DSN would change every transaction, so the purge path uses the dedicated connection-scoped helper instead.
- The SQLite writer reservation serializes writers across Store instances/processes while Apply is active. `SetMaxOpenConns(1)` only serializes calls through one Store pool.
- Apply deletes dependent rows before Jobs. Raw `session_events` are deleted so existing triggers remove the redacted projection and FTS entries in the same transaction. Artifact refs are deleted before workspace-scoped blobs.
- Callback errors, delete errors, cancellation before commit, or commit errors trigger a rollback attempt on the held connection. Apply-level failure-injection coverage verifies that a late delete failure restores earlier deletes and the searchable event projection.
- This provides atomicity during Apply, not permanent retirement. A write after commit may recreate data under the same workspace ID; preventing that requires a separate tombstone and validation in every write path.

## Deletion boundary

- `DeleteArtifactRef(ctx, workspaceID, refID)` removes one artifact reference and collects its blob only when no other reference in that same workspace remains.
- `DeleteWorkspaceArtifacts(ctx, workspaceID)` is the narrower artifact-only operation: it deletes that workspace's refs and blobs, but deliberately leaves Jobs, Steps, legacy Events, and Session Events untouched. It is suitable when artifact bytes/provenance alone must be removed while execution history remains.
- `ApplyWorkspacePurge(ctx, workspaceID)` is the broader Store cleanup: it removes all proven workspace-owned execution/history rows as well as artifact refs/blobs in one transaction. It should not be substituted for artifact-only deletion.
- These APIs have distinct scopes; callers should select the narrowest operation that matches the requested data lifecycle. None of them deletes source files in the workspace or external exports/backups.
- Delete only records whose ownership is proven by the exact workspace ID or captured Job IDs.
- Do not delete global state, source files in the user's workspace, successful exports, backups, snapshots, or copies outside the Store. Their lifecycle is not currently tracked, and their deletion policy has not been decided.
- Describe the operation as logical deletion only. Do not claim secure erasure of SQLite free pages, WAL/SHM, snapshots, backups, filesystem history, or temporary storage.

## Acceptance coverage

- Preview is read-only and includes artifact-only workspaces.
- NULL, empty-prefix, and orphan ownership rows are diagnosed and preserved.
- Same Job IDs and workspace IDs in other workspaces remain untouched.
- Apply success coverage verifies dependent deletion, artifact isolation, idempotence, and FTS cleanup.
- Apply failure-injection coverage verifies rollback after earlier deletes have executed, including preservation of raw events, search results, and artifact rows.
- Immediate transaction tests verify callback-error rollback and writer reservation against a second independent `*sql.DB` handle.
- A write after commit may recreate workspace data until tombstone enforcement exists.
