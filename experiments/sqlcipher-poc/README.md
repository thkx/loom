# SQLCipher driver POC

This is an isolated CGo proof of concept for the SQLCipher-backed
`github.com/0xCarbon/go-sqlite3` driver. It does not change Loom's production
SQLite driver or build configuration.

The module checks:

- SQLCipher codec is present and reports its version;
- raw-key encrypted database creation, wrong/missing key failure, and reopen;
- RAW-RAG FTS5 external-content table with trigram tokenizer;
- plaintext sentinel absence from the main database and live WAL;
- encrypted-page tampering rejection;
- committed WAL recovery after an unclean process exit;
- the rollback boundary: deleting an uncheckpointed WAL can still roll back a
  committed transaction without an external monotonic anchor;
- plain-vs-keyed WAL append performance.

## Build requirements

This POC requires CGo, a C compiler, OpenSSL development headers/libraries,
and the `sqlite_fts5` build tag. CI currently passes on Linux, macOS, and
Windows native runners, but it does not yet cover every OS/architecture pair
in Loom's six-platform CGO-free matrix. It remains isolated from the production
Store and does not change Loom's existing CGO-free build contract. The driver
links `libcrypto` via `-lcrypto`; release binaries therefore need a verified
OpenSSL runtime packaging or static-linking strategy.

Run on Linux (macOS/Windows require their native OpenSSL and CGo toolchains):

```sh
sudo apt-get install -y libssl-dev
cd experiments/sqlcipher-poc
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./...
CGO_ENABLED=1 go test -tags sqlite_fts5 -run '^$' -bench '^BenchmarkSQLCipherAppendEvent' -benchmem -benchtime=2s -count=3
```

The tested driver tag currently bundles SQLCipher 4.17.0. The Linux, macOS, and Windows native-runner POCs passed race tests and vet.
The tests include WAL-mode key rotation and cold backup restore. Its append-event
+ FTS5 benchmark measured SQLCipher WAL in both
synchronous modes. With `synchronous=FULL`, plain WAL measured 0.414–0.445
ms/op and keyed WAL 0.465–0.471 ms/op (about 12% median overhead), with
unchanged 1,302 B/op and 35 allocs/op. With `synchronous=NORMAL`, the plain
and keyed medians were about 0.342 and 0.437 ms/op. The current modernc WAL baseline measured 0.464–0.473 ms/op with
`synchronous=NORMAL` and 0.420–0.425 ms/op with `synchronous=FULL`; keyed
SQLCipher WAL/FULL is about 11% slower than the modernc WAL/FULL baseline.

SQLCipher upstream released 4.21.0 on 2026-12-01 as a maintenance release and
marks 5.0.0-rc as not suitable for production. The driver tag's bundled 4.17.0
must be updated to 4.21.0 with a reviewed source pin before production
consideration. The current POC validates Linux only; macOS/Windows CGo builds
and OpenSSL packaging remain unverified.

This POC is exploratory only. It does not introduce a production key provider,
migration path, or database format change.
