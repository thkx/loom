# SQLCipher driver POC

This is an isolated CGo proof of concept for the SQLCipher-backed
`github.com/0xCarbon/go-sqlite3` driver. It does not change Loom's production
SQLite driver or build configuration.

The module checks:

- SQLCipher codec availability and version;
- raw-key encrypted database creation/reopen and wrong/missing-key failure;
- RAW-RAG FTS5 external-content table with trigram tokenizer;
- plaintext sentinel absence from the main database and live WAL;
- encrypted-page and WAL-frame tampering rejection;
- WAL recovery after an abruptly exiting writer process;
- the rollback boundary: deleting an uncheckpointed WAL can roll back a
  committed transaction without an external monotonic anchor;
- WAL-mode key rotation and a cold backup/restore after checkpointing;
- plain-vs-keyed append performance under `synchronous=NORMAL` and
  `synchronous=FULL`.

## Build requirements and CI scope

This POC requires CGo, a C compiler, OpenSSL development headers/libraries,
and the `sqlite_fts5` build tag. The dedicated workflow defines native Linux,
macOS, and Windows CGo jobs. This is separate from Loom's six-platform
CGO-free production build matrix; it does not establish that a SQLCipher
production binary can be packaged or released on every target architecture.

The driver links OpenSSL's `libcrypto`. Release binaries therefore need a
verified OpenSSL runtime packaging or static-linking strategy. The Windows
job uses the MSYS2 MinGW toolchain; macOS uses Homebrew OpenSSL.

The latest three-platform workflow attempt (`47038375191`) passed the macOS and
Windows CGo race-test, vet, and OpenSSL-linkage jobs. Its Linux job failed before
any step started and produced no job log; the earlier Linux POC run
(`47035302162`) did complete tests, vet, and benchmarks successfully. Linux
runner provisioning remains to be rechecked separately.

Run on Linux:

```sh
sudo apt-get install -y libssl-dev
cd experiments/sqlcipher-poc
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./...
CGO_ENABLED=1 go vet -tags sqlite_fts5 ./...
CGO_ENABLED=1 go test -tags sqlite_fts5 -run '^$' -bench '^BenchmarkSQLCipherAppendEvent' -benchmem -benchtime=2s -count=3
```

## Benchmark observations

The Linux SQLCipher POC run `47035302162` passed its race tests and vet. The
append-event + FTS5 benchmarks used the same driver and workload for plain
and keyed databases. Results below are the three samples from that run, not a
cross-machine performance claim:

| Mode | Plain WAL (ns/op) | Encrypted WAL (ns/op) | Median overhead |
|---|---:|---:|---:|
| `synchronous=NORMAL` | 484,999 / 611,353 / 490,958 | 634,270 / 628,894 / 626,891 | ~28% |
| `synchronous=FULL` | 544,191 / 803,353 / 500,530 | 621,251 / 589,230 / 1,510,317 | ~14% |

All samples reported 35 allocs/op and approximately 1,301–1,303 B/op. The
FULL-sync encrypted samples include a large outlier, so the median is only a
rough observation. The NORMAL and FULL medians must not be compared as if
they were controlled durability measurements across machines; runner I/O
variance is material. These results justify continued investigation, not a
production performance guarantee.

The crash-recovery test simulates an abruptly exiting process. It is not a
power-loss, filesystem-failure, or hardware durability test. WAL recovery
success does not eliminate the documented rollback boundary when the entire
uncheckpointed WAL is removed.

## Remaining production blockers

The tested driver tag currently bundles SQLCipher 4.17.0. A newer upstream
SQLCipher release must be pinned and reviewed before production consideration.
CGo and OpenSSL packaging, supported architecture coverage, key-provider
selection, fail-closed key lifecycle, plaintext migration, and backup/restore
operations are not production-ready decisions.

This POC is exploratory only. It does not introduce a production key provider,
migration path, or database format change.
