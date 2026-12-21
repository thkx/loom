# Workspace data lifecycle and purge boundaries

## Workspace identity

The CLI resolves a workspace to an absolute path, resolves symlinks when possible, cleans the path, and derives the workspace ID as the SHA-256 hex digest of that canonical path.

Consequences:

- A symlink alias to the same resolved directory uses the same workspace identity.
- Moving or renaming a directory changes its path-derived identity. Loom does not silently rebind old records to the new path.
- To carry history across a move, use the explicit workspace memory export/import flow and review the destination identity before importing.
- This identity is a local path namespace, not an authenticated user or tenant identity. It must not be treated as multi-user authorization.

## Data held by the SQLite store

Workspace-attributed records currently include Jobs, Steps, Facts, Usage, Decisions, legacy Events, Session Events, DAG plans/generations, Delegation plans/tasks, Artifact references/blobs, and Child workspace snapshot metadata.

Additional boundaries:

- Raw Session Events are the source of truth. Redacted search projections and FTS entries are derived and are removed by the existing event deletion trigger.
- Artifact references and blobs are workspace-scoped in SQLite.
- `job_workspace_snapshots` stores an immutable Child workspace origin manifest and execution path. Its row is deleted by the Job foreign-key cascade when a Job is purged.
- Immutable verification reconciliation records intentionally prevent purging a workspace that would erase their audit lineage. Preview reports their count; Apply fails closed and preserves the transaction.
- Rows with missing or orphan ownership are reported separately and are not guessed into a workspace purge.
- Global policy/configuration rows are not workspace data and are not deleted by workspace purge.

## Child execution files are outside the database transaction

The Child workspace allocator creates private execution directories under a separate root, normally `<directory-containing-the-database>/job-workspaces`. Each per-Job directory name is derived from the Job ID. The allocator persists the execution path and immutable origin manifest in SQLite, but the working directory itself is ordinary filesystem data.

Deleting a Job and its snapshot row does **not** delete that Child execution directory. The current `loom memory purge-workspace` command is therefore a **database-scoped purge**, not complete disk erasure. It does not remove:

- Child execution directories under `job-workspaces`;
- the user's original workspace files;
- user-created exports or copied database files;
- SQLite backups, filesystem snapshots, or external backups.

Do not manually remove Child directories based only on a guessed path. A future filesystem cleanup must prove that each candidate path is beneath the configured allocator root, matches the persisted Job-to-path assignment, is not a symlink or shared path, and is no longer in use. It also needs a recoverable two-phase lifecycle so a database failure cannot leave data loss or dangling references. That cleanup is not implemented yet.

## Current deletion operations

### Session-event retention

`loom memory prune-events` defaults to preview. With explicit `-apply`, it deletes eligible older Session Events for one workspace and the corresponding derived search projection/FTS entries. Eligibility excludes live Jobs and Jobs with unfinished DAG steps. It does not delete Jobs, Steps, Facts, Usage, user exports, or external copies.

### Workspace database purge

`loom memory purge-workspace` defaults to a read-only preview. Apply requires stopping all Loom processes using the database; the command does not stop active agents or prevent another process from writing concurrently. The Store takes a fresh Job ownership snapshot under SQLite's writer reservation and deletes only rows it can attribute to the requested workspace.

The operation is transactional. Immutable verification reconciliation history blocks it. A Child Artifact acceptance still in `publishing` also blocks Apply; finish or recover that publication before retrying the purge. This check is repeated inside the writer transaction, so a committed publication intent cannot be deleted between intent creation and filesystem publication. It deletes SQLite Child snapshot metadata through the Job foreign-key cascade, but does not remove the associated filesystem directory.

## Backups and portable exports are separate data copies

The Store exposes `BackupTo`, which uses SQLite's online-backup API to create a consistent, standalone database snapshot. It validates the completed destination with SQLite integrity and foreign-key checks, syncs it, and publishes it without replacing an existing path. The temporary file is created beside the destination so publication can use a same-filesystem no-replace hard link. This is a copy of the database at backup time; deleting rows from the active database does not update or revoke an earlier backup.

The workspace memory JSONL export is not the redacted search projection. It serializes raw Session Event payloads together with workspace Jobs and Steps. The artifact V4 archive similarly carries artifact blob contents. Treat both formats as potentially sensitive data exports, not as sanitized reports. The CLI memory export writes through a same-directory temporary file and no-replace publication; on POSIX the temporary export is owner-only (0600), while Windows access follows the parent directory's inherited ACL.

SQLite WAL behavior matters for operations and retention: a long-running read transaction (including a slow export) can hold an older read snapshot and prevent a PASSIVE checkpoint from advancing through all WAL frames. Concurrent writes may therefore grow the WAL until the reader finishes. A checkpoint is not an erasure operation, and deleting rows from the live database does not erase already-created backups or exports. Operators should manage backup/export destinations, access controls, retention, and disposal independently.

## Security and governance limits

- Memory redaction is heuristic and is not a complete DLP guarantee.
- SQLite data is not currently covered by a documented at-rest encryption/key lifecycle.
- Purging the active database does not erase copies in backups, exports, OS snapshots, logs, or remote services.
- Retention and erasure policies for external copies remain the responsibility of the system/operator that created those copies.
- A successful database purge must not be described as complete user-data erasure.

These limits are explicit acceptance gaps, not claims that the current Store purge is broken. Any future erasure feature must inventory and verify each storage surface independently.

## Child Artifact publication recovery and audit

Child Artifact acceptance uses a durable SQLite `publishing` intent before it creates a no-replace hard link in the Parent execution directory. A retry can finish the ledger transition when the target file matches the intent's Artifact digest. A different target file is never overwritten.

Recovery by matching digest is safe only under the current workspace trust boundary: the Parent execution directory must not be writable by an unrelated process while Loom is publishing. The digest proves byte equality, not who created the directory entry. An external writer that can race a matching file into the target name after the durable intent is recorded is indistinguishable from a Loom process that crashed after linking. Keep Parent execution directories private to Loom; if that isolation cannot be guaranteed, treat a matching target with a pending intent as ambiguous and require operator reconciliation rather than assuming Loom published it. The `accepted` state records successful publication at that time; it is not continuous monitoring or a guarantee that another process has not modified the file afterward.

A process crash after the temporary file has been linked but before its temporary name is removed can leave a `.loom-artifact-accept-*.tmp` entry beside the published target. This is an expected recoverable filesystem remnant, not evidence that the target is incomplete. The current implementation deliberately does not sweep these names automatically: another publication may still be using a temporary file, and age or filename alone does not prove that a file is abandoned. Inspect the matching `publishing` ledger row and target before any manual cleanup; preserve the target and ledger provenance. A crash before the link can also leave a staged temporary file without a target, which requires operator inspection rather than blind deletion.

The current SQLite target-name claim prevents new distinct Child artifacts from concurrently claiming the same Parent target. It does not rewrite historical rows created before that guard existed. To inspect possible historical duplicate active claims, run this read-only query against a copy or read-only connection to the Loom database:

```sql
SELECT workspace_id, parent_job, target_name, COUNT(*) AS active_claims
FROM child_artifact_acceptances
WHERE status IN ('publishing', 'accepted')
GROUP BY workspace_id, parent_job, target_name
HAVING COUNT(*) > 1
ORDER BY workspace_id, parent_job, target_name;
```

For each reported group, inspect the individual rows (including `tool_call_id`, `task_id`, `child_job`, `artifact_ref`, `artifact_sha256`, `status`, and timestamps) and compare them with the actual target file. Do not automatically select a winner, change historical statuses, or overwrite the file: the ledger records intent and outcome, but a historical duplicate does not establish which process created the current filesystem entry. New claims are blocked against existing `publishing` or `accepted` rows; a conflict report is an audit finding requiring explicit reconciliation.

The same historical-claim check is available through the read-only CLI command:

```sh
loom artifact audit-acceptances [-db loom.db] [-workdir .]
```

It reports JSON groups scoped to the resolved workspace. An empty result is `[]`; reported groups are findings only. The command opens SQLite in read-only mode and never changes acceptance rows or workspace files.
