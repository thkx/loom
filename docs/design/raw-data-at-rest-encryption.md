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

