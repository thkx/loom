# Raw Data At-Rest Encryption: Decision Note

Status: investigation only; no encryption backend selected or implemented.

## Current exposure

Loom's personal profile uses `modernc.org/sqlite` through `database/sql`. The database contains raw session events, including model messages and tool arguments/results. On Unix-like systems, the main database file is restricted to owner-only permissions (`0600`). Trace files are now also restricted to `0600`. These controls reduce access by other local accounts, but they do not encrypt data against a stolen device, offline disk access, copied backups, or a user who can read the files.

Artifact V4 exports preserve raw event and artifact payloads. The archive trailer is a SHA-256 integrity check, not encryption or authenticity protection. The import spool is a private temporary file, but it is still plaintext on disk.

## Driver constraint

The current `modernc.org/sqlite` driver is a CGo-free SQLite port. Its documented API does not expose SQLCipher's codec. SQLCipher is a separate SQLite build that adds page encryption, authentication/integrity checks, and key derivation. The usual Go integration path is a CGo-based driver linked with SQLCipher and a crypto provider.

This is a material platform/build change, not a small DSN toggle:

- CGO and a working C toolchain become build requirements.
- OpenSSL or another supported crypto provider becomes a build/runtime dependency for common Go SQLCipher drivers.
- The current Linux, Windows, and macOS cross-build matrix must be rebuilt and tested with native toolchains and libraries.
- Database format compatibility, plaintext-to-encrypted migration, backup/restore, and key rotation become product responsibilities.

References:
- [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite)
- [SQLCipher project](https://github.com/sqlcipher/sqlcipher)
- [SQLCipher Go driver example](https://github.com/omnilium/go-sqlcipher)

## Scope that encryption must cover

A future implementation must explicitly account for all copies of raw data, not only the main database file:

1. SQLite main database, WAL, SHM, journals, and temporary database files.
2. Artifact export archives and memory export JSONL files.
3. Import spools and any future backup/restore staging files.
4. Trace output and diagnostic logs.
5. Existing plaintext databases during migration and failed/interrupted migrations.

Encrypting SQLite pages does not automatically encrypt exports, temporary files, or arbitrary workspace artifacts.

## Key lifecycle requirements before implementation

Do not ship encryption until these decisions are testable and documented:

- Key creation and first-run behavior, including non-interactive CLI/service startup.
- Key storage and retrieval per supported OS; no hard-coded key and no plaintext key in the database.
- Behavior when the key is missing, wrong, inaccessible, or rotated.
- Atomic plaintext-to-encrypted migration with an untouched recoverable source until verification succeeds.
- Backup/restore compatibility and a documented recovery procedure.
- Key rotation and explicit data-loss warnings when the key is lost.
- Cross-platform native build and runtime acceptance, including WAL/reopen/crash-recovery tests.

## Current decision

Keep the current `0600` file-permission baseline and do not silently add SQLCipher, Vault, or a custom encryption layer.

The first viable implementation candidate is a separately tested SQLCipher-backed SQLite driver, behind the existing Store boundary, only if Loom accepts the CGo/toolchain/runtime cost across all target platforms. Before selecting it, prototype a minimal compatibility spike that proves:

- existing schema migrations and FTS5 work;
- WAL mode, busy timeout, foreign keys, transactions, and crash recovery work;
- encrypted DB reopen succeeds with the correct key and fails closed with a wrong key;
- plaintext migration and encrypted backup/restore are reliable;
- Linux, Windows, and macOS native builds and tests are supportable.

If that spike cannot preserve Loom's current cross-platform distribution goals, prefer documented OS full-disk encryption plus strict file permissions over a bespoke cryptographic storage layer. This is a deployment mitigation, not application-level database encryption.

## Loom-managed file inventory

The current CLI and Store code expose the following file lifecycle. “Managed” here means Loom creates or opens the file through a known code path; it does not mean Loom maintains a global registry of every copy.

| File class | Creation / access behavior | Current cleanup and ownership boundary |
|---|---|---|
| SQLite database | The configured `-db` path (default `loom.db`). On Unix-like systems Loom creates/restricts the main file to mode `0600` before opening it. | Store close closes the DB handle; it is not a workspace purge. The database remains at the configured path. |
| SQLite WAL / SHM | SQLite creates sidecars as needed in WAL mode. Loom attempts to chmod existing sidecars to `0600` on Unix-like systems after schema initialization. | SQLite manages their runtime lifecycle. Loom has no workspace-level sidecar deletion API. Windows skips the Unix chmod path and relies on platform file ACLs. |
| Trace JSONL | Optional `LOOM_TRACE` path; opened append-only/create with mode `0600`, then chmodded to `0600` on supported platforms. | Closed on CLI process exit. No rotation, retention, or automatic deletion is implemented; the configured path remains user/operator-managed. `stderr` output is outside Loom file ownership. |
| Memory JSONL export | Caller-selected `-out` path; created exclusively with mode `0600`, refusing overwrite. | On export/sync/close failure, the command attempts to remove the file it created. On success, it remains at the chosen path and is not tracked by the Store. |
| Artifact V4 archive | Caller-selected `-out` path; created exclusively with mode `0600`, refusing overwrite. | On export/sync/close failure, the command attempts to remove the file it created. On success, it remains at the chosen path and is not tracked by the Store. |
| Artifact import spool | A system-temp-directory file created with `os.CreateTemp`; bounded by the required archive byte limit. | Closed and unlinked on failure, and explicitly closed/unlinked before the destination transaction commits on success. This is lifecycle cleanup, not secure erasure. |
| Workspace source files | Artifact capture opens a caller-selected file beneath the workspace root and copies its bytes into the Artifact Store. | The original workspace file is not created or owned by the Artifact Store and is not deleted when an artifact ref/blob is deleted. |

The export commands only know the exact output path they create during that invocation. Loom does not maintain an inventory of previously exported archives/JSONL files, copies made by users, filesystem snapshots, or backups. A successful export therefore becomes an independently managed file outside the database lifecycle. Likewise, a captured workspace file remains the user's workspace file; deleting its stored artifact copy does not delete the source.

This inventory is intentionally limited to verified CLI/Store paths. It is not a promise that arbitrary plugins, user tools, or external processes never create additional sensitive files.

## Workspace-to-record ownership map

The current schema does not have a first-class `workspaces` table. A workspace is represented indirectly by the `jobs.workspace_id` and `jobs.workspace_path` values. The related records are not protected by declared foreign-key cascades, so a future purge must enumerate and delete them explicitly in one transaction.

| Record set | How workspace ownership is established | Purge consideration |
|---|---|---|
| `jobs` | Direct `workspace_id` column | This is the current ownership anchor. Capture the exact job IDs before deleting anything. |
| `steps` | `steps.job = jobs.id` | Delete by the captured job IDs; there is no declared FK cascade. |
| `facts` | `facts.job = jobs.id` (non-null) | Delete by captured job IDs. Rows whose job ID has no matching Job are orphans and must be reported/preserved. |
| `usage` | `usage.job = jobs.id` (nullable) | Delete rows for captured job IDs; NULL and orphan job IDs cannot be attributed safely. `RecordUsage` currently ignores insert errors, so it is not a reliable purge/audit signal. |
| Legacy `events` | `events.job = jobs.id` | The schema comment records that no code path inserts or reads this table; it is a dead legacy schema, not an active event source. Confirm it remains unused before any purge implementation; do not confuse it with `session_events`. If historical rows exist, direct job-ID matches are attributable, while NULL/orphan job IDs remain unknown. |
| `decisions` | `decisions.job = jobs.id` (nullable) | Delete rows for captured job IDs; preserve NULL/orphan ownership unless a separate policy establishes ownership. |
| `session_events` and search projection/FTS | The job ID is encoded as the prefix of `session_events.session_id` before the first `:`; the delete trigger removes the matching projection row, and the projection trigger removes its FTS entry. | Use the same exact ownership expression as memory search/retention. Preserve events whose job cannot be matched to a workspace. |
| `artifact_refs` and `artifact_blobs` | Direct `workspace_id` on both tables | Delete refs before blobs, in the same transaction; do not infer ownership from source paths or job IDs. |
| `users`, `policy_state`, `memory_index_meta` | No workspace ownership key | These are currently global Store records; a workspace purge must not delete them by assumption. |

The schema details matter for counting and preservation: `facts.job` is NOT NULL but can still reference a missing Job; `usage.job` and `decisions.job` are nullable and can also be orphaned. A NULL or unmatched value is not evidence that a row belongs to the requested workspace. The old `events` table is distinct from `session_events`; the schema comment says the repository has no INSERT/SELECT use for it. A purge should include a read-only inventory count for any rows found there, but must not treat it as the active session-event log.

This mapping exposes several design constraints:

- Workspace identity is not independently registered in a dedicated table. A workspace with no jobs cannot be discovered through the job ownership anchor alone, although artifact rows may still exist under that workspace ID; any preview must inspect both sources and must not equate “no jobs” with “no workspace data.”
- Job-linked tables permit orphan or NULL ownership because the schema does not declare cascading foreign keys. A safe purge should preserve unattributable rows and report them, rather than broad-delete by a guessed path or session prefix.
- Session-event ownership must use the established session-ID parsing rule exactly; matching arbitrary text prefixes could cross job boundaries.
- The search projection and FTS index are derived data. Deleting raw events through the existing trigger path keeps them synchronized; direct FTS manipulation should not be a separate purge step.
- The legacy `events` table, nullable usage/decision rows, and records with missing jobs need explicit treatment in the acceptance tests.

A future logical workspace purge should therefore be designed as a dry-run/preview plus an explicit apply operation. The apply phase should capture the target job IDs, report per-table counts and unattributable records, delete only records whose workspace ownership is proven, and commit atomically. It should leave global records and user-created files untouched. This is a logical database purge only; it must not claim secure erasure of SQLite pages, WAL history, exports, backups, or filesystem snapshots.

## Workspace identity and purge lifecycle constraints

The current Store treats `workspace_id` as a caller-supplied grouping key, not as a registered lifecycle object. The CLI's current workspace resolver does define how its own caller-supplied ID is produced: it obtains an absolute path, resolves symlinks when `filepath.EvalSymlinks` succeeds, cleans the resulting path, and computes the lowercase hex SHA-256 of that path. This makes the ID stable for repeated launches against the same resolved path, but a move/rename (or a different resolved path) produces a different ID even if the directory contents are unchanged. The database itself does not enforce this derivation: lower-level Store methods still accept arbitrary non-empty IDs, and imported archive data can carry remapped workspace identities. Purge must therefore target the exact stored ID; it must not infer ownership from `workspace_path` or attempt to merge IDs based on similar paths.

- `JobStart` writes the supplied workspace ID and path onto each Job. There is no unique workspace row, canonical path, or database constraint requiring all jobs with one workspace ID to use the same path.
- Legacy jobs may retain the empty-string workspace ID because the column was added with an empty default. Such rows are not safely attributable to a named workspace and must not be swept into an arbitrary purge.
- Artifact capture requires a non-empty workspace ID, but permits artifact refs without a Job ID. This is why artifact-only workspaces must be discovered directly from artifact tables.
- A successful purge transaction cannot prevent a later `JobStart` or artifact capture from writing new data under the same workspace ID. The current schema has no retired/deleted workspace state or tombstone.

Consequently, a future API must distinguish two different intentions:

1. **Clear existing workspace data:** remove the currently attributable rows atomically, while allowing later writes to the same workspace ID. This is a one-time data cleanup, not permanent workspace retirement.
2. **Retire a workspace identity:** prevent future jobs and artifact captures from reusing the ID. This requires a durable workspace lifecycle/tombstone and coordinated write-path validation; it cannot be guaranteed by a one-off DELETE transaction against the current schema.

Do not silently implement the second behavior as part of the first. It changes the write contract for `JobStart` and artifact capture and needs an explicit product decision.

The current write paths do not provide a workspace lifecycle lock or tombstone. `JobStart` is a standalone INSERT; `JobEnd`, `SaveStep`, usage/fact/decision writes, and `AppendEvent` are independent writes. Artifact capture reads and hashes the caller's payload before opening its transaction, then checks optional Job/Step/Event provenance and inserts the blob/ref in that transaction. A capture without a Job ID is allowed, so deleting all existing Job rows cannot prevent a later artifact-only write for the same workspace ID. Likewise, a later JobStart can reuse that ID.

SQLite serializes actual writers, but the current `BeginTx(ctx, nil)` calls use the driver's default deferred transaction behavior. A purge that first reads ownership and only later attempts its first write can race another writer; it must not assume that an earlier read reserves the database for the purge. The future apply path needs a deliberate write-lock acquisition before taking its ownership snapshot, then must re-check and delete within that same transaction. This can make the purge atomic relative to concurrent database writes, but it still cannot stop new writes after commit. Preventing re-creation requires a persistent workspace tombstone/registry and write-path enforcement across JobStart, artifact capture, and other workspace-associated writes. That is a separate lifecycle feature, not something the current schema supplies.

The current Store configures `database/sql` with at most one open connection per Store instance. This serializes calls through that handle, but it is not a process-wide or cross-process lock: another Store instance or Loom process can still write the same database. The lock guarantee for Purge must therefore come from SQLite itself, not from the pool setting. A write transaction must acquire its writer reservation before reading the ownership snapshot; a plain deferred `BeginTx(ctx, nil)` does not establish that reservation merely by beginning the transaction.

The canonical Go owner helper and the existing SQL prefix expression both split at the first ASCII colon, including the empty-prefix case. The helper's edge-case tests cover root IDs, child IDs, colons inside step IDs, empty session IDs, and an empty job prefix. However, `JobStart` itself does not reject an empty Job ID even though the normal orchestrator generates IDs with `session.NewID()`; therefore a malformed session such as `:step` could join to a manually-created empty-ID job in SQL. Purge ownership must explicitly reject empty derived Job IDs rather than treating that join as proof. Keep this conservative rule even if a future runtime validator is added, because persisted/imported history can predate it.

Session-event ownership also has a representation constraint. The canonical Go helper `eventlog.JobIDFromSessionID` is used by artifact provenance validation, while memory search and retention derive the Job ID in SQL by taking the substring before the first colon. Before a purge relies on this SQL expression, tests must prove that it matches the canonical helper for all accepted session-ID forms, including malformed IDs and IDs containing delimiters. If the formats cannot be guaranteed equivalent, persist an explicit `job_id` on new session-event rows and migrate legacy rows conservatively rather than broadening the SQL prefix match.

The current DAG constructor narrows the valid runtime format: it rejects an empty Job ID and any Job ID containing `:` or NUL, then creates child session IDs as `<job-id>:<step-id>`. Step IDs may contain `:` but cannot contain NUL, so taking the prefix before the first colon still identifies the Job for these DAG sessions. The single-Agent path uses the Job ID itself as its session ID. However, `AppendEvent` accepts caller-supplied session IDs without applying this runtime validation, and legacy/imported rows may therefore be outside the runtime-generated domain. This is not sufficient evidence to purge every malformed or ambiguous historical row; those must remain unattributed unless the canonical helper and SQL expression are explicitly tested against the same edge-case table.

## Deletion and erasure semantics

The current deletion APIs provide logical deletion, not a forensic-erasure guarantee:

- `DeleteArtifactRef` removes one reference and collects its workspace-scoped blob when no references remain.
- `DeleteWorkspaceArtifacts` transactionally removes all refs and blobs for one workspace. It does not remove Jobs, Steps, Session Events, exports, or backups.
- `PruneSessionEventsBefore` removes eligible raw events and their derived search projection/FTS entries in one transaction. It is a retention operation, not workspace erasure.
- Artifact import closes and removes its private spool before committing destination mutations. This provides failure cleanup and import atomicity; unlinking a temporary file does not prove that its previous contents are unrecoverable from the underlying storage.
- Artifact archives and memory JSONL exports are independent files. Database deletion does not locate or remove copies created elsewhere.

SQLite uses WAL mode. A committed DELETE changes the logical database state, but this alone does not establish that prior bytes are absent from the WAL, free database pages, filesystem snapshots, backups, or storage-device history. The current Store does not expose a documented secure-erasure operation or an end-to-end purge contract. File mode `0600` is an access-control measure, not encryption or secure deletion.

Therefore, current API and CLI messages must describe their exact logical scope. They must not claim that data has been physically or forensically erased. A future workspace purge needs a separately specified inventory of managed database rows, sidecar/checkpoint handling, export and backup ownership, temporary-file cleanup, and failure reporting. It must also distinguish files Loom owns from arbitrary user-created copies that Loom cannot discover or revoke.

No automatic `VACUUM`, WAL truncation, or storage overwrite is added by this decision note. Such operations have operational and platform-specific limits and must not be presented as a universal secure-erasure guarantee.

