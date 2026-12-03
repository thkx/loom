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
and the `sqlite_fts5` build tag. The CI job currently validates Linux only.
It is intentionally separate from Loom's six-platform CGO-free build matrix.

Run on Linux:

```sh
sudo apt-get install -y libssl-dev
cd experiments/sqlcipher-poc
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./...
CGO_ENABLED=1 go test -tags sqlite_fts5 -run '^$' -bench '^BenchmarkSQLCipherAppendEvent' -benchmem -benchtime=2s -count=3
```

The tested driver tag currently bundles SQLCipher 4.17.0. SQLCipher upstream
has newer 4.x releases; do not treat this driver tag as current upstream
SQLCipher without checking/updating the bundled amalgamation.

This POC is exploratory only. It does not introduce a production key provider,
migration path, or database format change.
