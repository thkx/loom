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

Several recent three-platform workflow attempts (including
`47039947537`) failed before their jobs started and produced no job steps or
downloadable logs. The most recent attempt with executed jobs
(`47039064246`) passed the macOS and Windows CGo race-test, vet,
OpenSSL-linkage, and same-runner benchmark steps; its Linux job failed before
starting any step. An earlier Linux-only run (`47035302162`) completed tests,
vet, and benchmarks successfully. These runner-start failures are not test
failures, but they leave the current three-platform workflow without a fully
green run.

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

A separate same-runner macOS sample (`47039064246`, three samples per case)
shows why results must be recorded per platform. The modernc WAL baseline
median was 238,935 ns/op in NORMAL mode and 441,039 ns/op in FULL mode.
SQLCipher plain/keyed medians were 286,543 / 462,543 ns/op in NORMAL mode
(about 61% keyed overhead) and 393,153 / 571,797 ns/op in FULL mode
(about 45% keyed overhead). The keyed SQLCipher result was about 94% slower
than the modernc NORMAL baseline and about 30% slower than the modernc FULL
baseline on that runner. Allocation counts remained close (35 for SQLCipher,
36 for modernc). These are single-run observations, not portable performance
promises; the Windows benchmark job was added later and has not yet completed
a successful run.

## Remaining production blockers

The tested driver tag currently bundles SQLCipher 4.17.0. A newer upstream
SQLCipher release must be pinned and reviewed before production consideration.
CGo and OpenSSL packaging, supported architecture coverage, key-provider
selection, fail-closed key lifecycle, plaintext migration, and backup/restore
operations are not production-ready decisions.

This POC is exploratory only. It does not introduce a production key provider,
migration path, or database format change.
