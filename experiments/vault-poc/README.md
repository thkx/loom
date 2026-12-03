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
- WAL mode is actually active and a unique raw-memory sentinel is absent from
  the live `-wal` file before checkpoint;
- an unclean child-process exit after a committed WAL write can be recovered,
  and a closed encrypted container can be copied and restored with its key;
- deleting the WAL after a committed-but-not-checkpointed transaction rolls
  that transaction back even though the main container uses authenticated mode;
- missing keys fail closed, and an external replay anchor rejects restoration
  of an older authenticated main-container generation.
- rollback-journal mode recovers committed and interrupted transactions after
  an unclean process exit, while the rollback journal does not expose the raw
  memory sentinel in plaintext.

Run:

```sh
cd experiments/vault-poc
go test -race ./...
```

## WAL documentation discrepancy

The package-level documentation for `gosqlite.org/vfs/vault` says that
transient WAL frames are written plainly. However, the v0.14.0 implementation
routes WAL files through `openPass` with the resolved page cipher and applies
the cipher in `passFile.WriteAt` / `ReadAt`, using a WAL-specific domain and
512-byte units.

The POC therefore tests the actual behavior rather than relying on the stale
package-level wording: it verifies WAL mode, reads the live WAL before
checkpoint, and checks for the unique raw-memory sentinel. This establishes
confidentiality for that sentinel in the tested path. A separate subprocess
probe exercises one committed-WAL unclean-exit recovery and a closed-file copy
restore. These are bounded checks, not exhaustive power-loss testing, and they
do not prove authenticated integrity of transient WAL frames or cross-process
WAL coordination. A negative acceptance test also demonstrates that deleting
an uncheckpointed WAL can roll back a transaction that had committed to WAL but
had not yet advanced the authenticated main-container generation. This is an
important integrity/durability boundary: authenticated main-container commits
are not a tamper-proof log of every WAL commit. The POC separately verifies
that missing keys fail closed and that an external replay anchor rejects a
valid but older main-container generation. The POC also exercises
rollback-journal recovery for both a committed transaction and an interrupted
uncommitted transaction; in the latter case the on-disk rollback journal is
scanned for plaintext leakage before recovery.

## Performance result (Linux/amd64)

The same event + FTS projection transaction was benchmarked in three samples
per case. Current modernc WAL measured 0.420–0.425 ms/op with FULL sync and
0.464–0.473 ms/op with NORMAL sync. Current modernc rollback journal measured
1.459–1.479 ms/op with FULL sync. Authenticated vault rollback journal measured
7.97–8.00 ms/op with NORMAL sync and 8.06–8.25 ms/op with FULL sync. The vault
path allocated roughly 1.8 MB and 1,200+ allocations per event, versus about
1.2–1.5 KB and 36–40 allocations for plain drivers.

This makes authenticated vault writes about 5.5x slower than plain
rollback-journal FULL and about 19x slower than Loom's current WAL/FULL
baseline. Authentication itself adds little measured cost; the encrypted
container write path dominates.

Loom's production Store enables WAL. The POC verifies WAL confidentiality,
FTS compatibility, rollback-journal and WAL crash recovery, and cold backup
restore. It does **not** establish authenticated integrity for transient WAL
frames or anti-rollback protection for a committed transaction that exists
only in WAL. The high write latency and allocation pressure make this a poor
drop-in replacement for the current RAW-RAG event workload. Keep it as a
research reference; do not adopt it without a materially better performance
profile and a stronger WAL commit/rollback story.

The POC is exploratory only. It does not change Loom's production database,
schema, driver, backup format, or key-management behavior.
