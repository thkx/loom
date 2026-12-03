# SQLite vault encryption POC

This is an isolated Go module so the candidate driver is never imported into the
Loom production binary alongside `modernc.org/sqlite`. Both drivers register
the `sqlite` database/sql name, so combining them in one process is not a valid
migration strategy.

The probes check:

- encrypted live-container creation and close/reopen;
- authenticated mode on both create and reopen;
- wrong-key rejection;
- FTS5 with the trigram tokenizer and an external-content table;
- absence of a unique raw-memory sentinel in files left on disk after a
  rollback-journal-mode close;
- tampering of the authoritative authenticated directory;
- the documented WAL limitation, by verifying whether a live `-wal` file
  contains the raw-memory sentinel.

Run:

```sh
cd experiments/vault-poc
go test -race ./...
```

## Known incompatibility: WAL

The upstream vault API documentation explicitly states that, in WAL mode,
transient `-wal` frames are written plainly and folded back into encrypted
container slots at checkpoint. The POC includes a test that expects to reproduce
this exposure and logs it as a confirmed security limitation.

Loom's current production Store enables WAL. Therefore this candidate is not a
drop-in replacement for the production Store, even if its rollback-journal
encryption and authentication probes pass. Production adoption would require
either an independently verified encrypted-WAL implementation or an explicit,
benchmarked decision to change journal mode. Do not silently disable WAL.

The POC is exploratory only. It does not change Loom's production database,
schema, driver, backup format, or key-management behavior.
