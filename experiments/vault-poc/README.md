# SQLite vault encryption POC

This is an isolated Go module so the candidate driver is never imported into the
Loom production binary alongside `modernc.org/sqlite`. Both drivers register
the `sqlite` database/sql name, so combining them in one process is not a valid
migration strategy.

The initial probe checks:

- encrypted live-container creation and close/reopen;
- authenticated mode on both create and reopen;
- wrong-key rejection and tamper detection;
- SQLite FTS5 with the trigram tokenizer and an external-content table;
- absence of a unique raw-memory sentinel in files left on disk after close.

Run:

```sh
cd experiments/vault-poc
go test -race ./...
```

## Known incompatibility: WAL

Loom's current production Store explicitly enables SQLite WAL. The upstream
`gosqlite.org/vfs/vault` documentation states that, in WAL mode, transient
`-wal` frames are written plainly and folded back into encrypted container
slots at checkpoint. Therefore this POC deliberately selects rollback-journal
mode and does **not** claim to protect WAL files.

This is a material product constraint, not a minor configuration detail. The
candidate cannot replace Loom's current Store while WAL remains a requirement.
Before any production decision, the project must either establish a supported
encrypted-WAL design with a byte-level test or decide, based on crash/recovery
and concurrency benchmarks, whether rollback-journal mode is acceptable. Do not
silently switch the production Store's journal mode.

The POC is exploratory only. It does not change Loom's production database,
schema, driver, backup format, or key-management behavior.
