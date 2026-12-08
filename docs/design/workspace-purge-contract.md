# Workspace Purge Contract

Status: implementation constraints derived from the current SQLite schema and write paths. This document does not add a purge API or authorize deletion of user data.

## Scope and identity

- A purge targets one exact, non-empty stored `workspace_id`. Never infer identity from a path, path hash, similar contents, or a caller's current working directory.
- The current schema has no workspace registry. A workspace can exist only through Artifact refs/blobs, including an artifact-only workspace with no Job rows.
- Empty legacy `jobs.workspace_id` values are not attributable to a named workspace and must remain untouched.
- Path-derived workspace IDs change when the resolved path changes. Imported archives may remap IDs; purge must use the persisted destination ID.
- This is a one-time logical cleanup operation, not permanent workspace retirement. Without a durable tombstone and checks in every write path, later writes can recreate data under the same ID.

## Preview inventory

Preview must be read-only and report per-table counts before any mutation:

| Data | Ownership rule |
|---|---|
| `jobs` | Exact `workspace_id` |
| `steps` | Through the captured exact Job IDs |
| `facts` | Through the captured exact Job IDs; schema requires a non-null Job value, but orphan rows remain possible |
| `usage` | Through captured Job IDs; NULL and orphan Job values are unattributable |
| `decisions` | Through captured Job IDs; NULL and orphan Job values are unattributable |
| legacy `events` | Through captured Job IDs; this is a distinct legacy table with no current INSERT/SELECT code path |
| `session_events` | Through the Job prefix before the first colon in `session_id`, using the same empty-prefix exclusion as memory search/retention |
| Artifact refs/blobs | Exact `workspace_id`; inspect independently of Jobs |

The preview must report unattributable NULL/orphan records separately and never include them in the deletion set. It must distinguish a workspace with no Jobs from a workspace with no data. Global tables (`users`, `policy_state`, `memory_index_meta`) are outside workspace ownership and are never purged by this operation.

## Apply transaction and concurrency

- A connection-scoped helper now exists in `plugins/store/sqlite/immediate_tx.go`: it acquires one `*sql.Conn`, executes `BEGIN IMMEDIATE`, passes that same connection to the callback, and explicitly commits or rolls back. It deliberately does not alter the Store-wide DSN or ordinary `BeginTx` behavior. The helper is infrastructure only; no purge API calls it yet.
- Tests in `immediate_tx_test.go` cover callback-error rollback and writer reservation against a second independent `*sql.DB` handle. These tests are committed but have not yet been run by CI; do not treat the concurrency guarantee as validated until they pass on the repository workflow.

- Apply must acquire SQLite's writer reservation before taking its ownership snapshot. A normal `database/sql` `BeginTx(ctx, nil)` on the current driver starts a deferred transaction; reading first does not reserve the writer lock.
- The pinned `modernc.org/sqlite v1.33.1` supports the DSN `_txlock=immediate` option. Applying it to Loom's existing Store DSN would change the begin mode for every transaction on that pool, not just purge. Do not make that global behavior change solely to support purge.
- Prefer a dedicated `*sql.Conn` from the existing pool and issue `BEGIN IMMEDIATE` on that connection, then perform every preview re-check and delete through that same connection, followed by explicit `COMMIT`. On every error/cancellation path, attempt `ROLLBACK` on the held connection before returning it to the pool. Do not mix this manual transaction with `*sql.Tx` or use `*sql.DB` for statements inside it.
- This reservation serializes SQLite writers across Store instances/processes while the transaction is active. Loom's current `SetMaxOpenConns(1)` only serializes calls through one Store pool; it is not a cross-process lifecycle lock.
- Capture the exact Job ID set and perform all related-row counts/deletes inside the same immediate transaction. Re-check ownership in that transaction; do not rely on a preview captured earlier.
- This gives atomicity relative to database writes during Apply. It does not prevent a new Job or artifact capture from writing under the same workspace ID after commit. Permanent retirement requires a separate durable lifecycle/tombstone design and validation in every write path.

## Deletion boundary

- Delete only records whose ownership is proven by the exact workspace ID or captured Job IDs.
- Delete dependent rows explicitly; the current related tables do not provide a complete declared FK cascade contract.
- Remove session events through the raw table so existing triggers remove the redacted projection and FTS entries transactionally.
- Delete Artifact refs before blobs, preserving workspace isolation and shared-blob reference semantics.
- Do not delete global state, source files in the user's workspace, successful exports, backups, snapshots, or copies outside the Store. Their lifecycle is not currently tracked, and their deletion policy has not been decided.
- Describe the operation as logical deletion only. Do not claim secure erasure of SQLite free pages, WAL/SHM, snapshots, backups, filesystem history, or temporary storage.

## Required acceptance coverage

- Preview is read-only and includes artifact-only workspaces.
- NULL, empty-prefix, and orphan ownership rows are reported but preserved.
- Same Job IDs and workspace IDs in other workspaces remain untouched.
- Apply rollback leaves all tables and derived search indexes unchanged on injected failure.
- Two independent Store handles contend correctly: a writer cannot slip between ownership snapshot and deletion; a second Apply is safe and idempotent.
- A write after commit may recreate workspace data; this limitation is explicit until tombstone enforcement exists.
