# RAW Memory At-Rest Encryption

> Status: design investigation; no encryption implementation is enabled yet.
> Scope: protect persisted Loom memory and execution data when the database file is copied or the device is offline.
> This document is deliberately not a claim that the current database is encrypted.

## 1. Current storage facts

The personal profile opens one SQLite database through `modernc.org/sqlite` in
`plugins/store/sqlite/store.go`. It is a CGo-free driver and the store currently
sets WAL mode, a 5-second busy timeout, NORMAL synchronous mode, and one open
connection. On Unix-like systems the main database file is chmod 0600 after
initialization; this is an access-control measure, not encryption.

The database contains more than the RAW-RAG event log:

| Data | Current location | Sensitivity |
|---|---|---|
| Raw model/user/tool events | `session_events.payload` | High: prompts, model output, tool input/output, code and possible credentials |
| Task description and result | `jobs.task/result/error` | High: user goals and generated content |
| Step input/output/error | `steps.input/output/error` | High: execution context and generated content |
| Shared task facts | `facts.value` | Potentially high |
| Agent routing state | `policy_state.data` | Variable |
| Search projection | `session_event_search_projection.payload` | Reduced by best-effort redaction, but not guaranteed secret-free |
| User authentication metadata | `users.password_hash/salt` | Sensitive authentication data |

The search projection and FTS5 index are derived data. The raw event table is the
authoritative replay source. Memory Export V2 intentionally writes raw jobs, steps,
and event payloads as plaintext JSONL and uses SHA-256 only for integrity checking.

## 2. Threat model and non-goals

The target threat is an attacker obtaining a cold copy of the SQLite database,
WAL/SHM files, or a database-only backup without also obtaining the encryption key.

Encryption at rest does **not** protect against:
- malware or an attacker running as the Loom process owner while the database is open;
- memory inspection, debugger access, or a compromised host;
- secrets already sent to model providers or external tools;
- plaintext exports, application logs, crash dumps, or filesystem snapshots;
- deletion or rollback of the database by an attacker.

The key must not be stored inside the database or in the same backup bundle as the
database. A key file next to the database is operationally convenient but is not
protection if users copy the entire directory as one unit.

## 3. Implementation options

### A. Whole-database page encryption (SQLCipher or equivalent)

**Protection:** encrypts SQLite pages, including tables, indexes, FTS shadow tables,
free pages, and WAL content handled by the encrypted SQLite build. This most closely
matches the phrase "encrypt the SQLite database".

**Cost:** Loom currently uses the pure-Go `modernc.org/sqlite` driver. The official
modernc package is a CGo-free port of SQLite; it does not expose SQLCipher's codec
interface. SQLCipher is a modified SQLite C library with a codec and cryptographic
provider. Adopting it therefore means replacing or maintaining a different SQLite
driver/build and accepting a C toolchain / native crypto dependency unless a proven
compatible alternative is demonstrated.

**Engineering risks to verify:** FTS5 availability and behavior; all six current CI
cross-build targets; reproducible release builds; Windows/macOS/Linux packaging;
WAL behavior; backup/restore; migration from existing plaintext databases; key
rotation and wrong-key failure semantics.

### B. Application-level authenticated encryption of selected columns

Use Go's standard-library AES-256-GCM to encrypt payloads before writing them and
authenticate/decrypt them after reading. A versioned envelope would carry a format
version, nonce, and ciphertext. Associated data should bind ciphertext to its
logical record identity (for example table + event ID + session ID + sequence) to
make row swapping or context confusion fail authentication.

**Protection:** only the explicitly encrypted columns. It does not encrypt SQLite
page metadata, unencrypted columns, indexes, free pages, or unrelated tables. A
partial column implementation must never be described as whole-database encryption.

**Advantages:** preserves the pure-Go build, existing SQLite driver, FTS5 and
cross-platform Go toolchain. The separate redacted search projection can remain
searchable without decrypting raw payloads.

**Costs:** every write/read/export/replay path for each protected column must be
updated consistently. Existing plaintext rows require a migration. SQLite WAL and
freelist pages can retain old plaintext until checkpoint/compaction; even VACUUM
cannot guarantee removal from SSD wear-leveling, snapshots, backups, or copies
already made. This is a substantial correctness surface, not merely adding an
AES helper.

### C. Pure-Go encrypted SQLite VFS/container (`gosqlite.org/vfs/vault`)

A newly discovered candidate keeps SQLite page storage in a pure-Go encrypted
container and exposes a normal `database/sql`-compatible database handle. Its
documented live mode supports encryption, authenticated commits (HMAC), optional
external rollback anchors, and encrypted snapshots/backups. The project also
documents FTS5 and a cross-platform matrix. This could preserve Loom's CGo-free
distribution model while encrypting the database as a whole.

**Important constraints to verify before adoption:**
- It is a pre-v1.0 dependency (the current documented release is v0.14.0), so
  public API and on-disk format stability must be treated as risks. Its root
  module declares Go 1.25 and uses Apache-2.0 licensing; Loom's Go 1.27 toolchain
  satisfies the declared language baseline. The dependency tree brings a newer
  modernc SQLite/libc generation and additional cryptographic dependencies.
- It is not a drop-in VFS plugin for the currently imported
  `modernc.org/sqlite`: it uses the driver's own `gosqlite.org` VFS/runtime.
  Adopting it means replacing the SQLite driver, not just adding one import.
- The driver pins a newer modernc SQLite/libc generation than Loom currently
  uses. Existing FTS5 external-content triggers, trigram tokenizer, connection
  semantics, and all tests must be revalidated.
- **The upstream WAL documentation is internally inconsistent with its
  implementation.** The package overview says transient `-wal` frames are
  written plainly. However, the v0.14.0 source routes WAL opens through
  `passDomain(OpenWAL)`, assigns a dedicated `domainWAL`, and applies the
  resolved `PageCipher` in `passFile.ReadAt/WriteAt` using 512-byte units.
  The isolated POC confirms that a unique raw-memory sentinel is absent from a
  live WAL file with WAL mode explicitly asserted. The package-level wording
  appears stale; the implementation encrypts WAL bytes for confidentiality.
- **Authenticated WAL integrity is not established.** The transient WAL
  uses the page cipher for confidentiality, but the POC/source review does not
  establish a per-frame keyed MAC. SQLite's ordinary WAL checksum detects
  accidental corruption; it is not a keyed integrity guarantee against an
  attacker who can edit a cold database/WAL copy. This is the material
  integrity gap for the stated at-rest threat model.
- The POC also demonstrates that deleting WAL/SHM after a committed but
  uncheckpointed transaction rolls that transaction back, even though the
  main container is authenticated and anchored. This is a **known non-goal**
  in the current threat model (which explicitly excludes deletion/rollback),
  but it means backups and restores must preserve a consistent database/WAL
  state or checkpoint before copying. The external replay anchor covers main
  container generations, not every transient WAL commit.
- The isolated POC confirms that rollback-journal mode recovers both committed
  and interrupted transactions after abrupt process exit, and that the
  rollback journal does not contain the raw-memory sentinel in plaintext.
  However, authenticated rollback-journal writes are about 8 ms/op with high
  allocation pressure, so this mode is not an acceptable performance
  workaround for Loom's event workload. The POC also confirms that missing
  keys fail closed and that an external replay anchor rejects restoration of
  an older authenticated main-container generation. The anchor must live
  outside the attacker's rollback domain; a sidecar on the same disk is not
  sufficient protection. Never silently disable WAL.
- **Measured write cost is high.** In the isolated Linux/amd64 benchmark
  (three samples per case, same event + FTS projection transaction), current
  modernc WAL measured 0.464–0.473 ms/op with `synchronous=NORMAL` and
  0.420–0.425 ms/op with `FULL`; current modernc rollback journal measured
  1.347–1.452 ms/op with `NORMAL` and 1.459–1.479 ms/op with `FULL`. Plain
  gosqlite rollback journal measured 1.425–3.186 ms/op with `NORMAL` (one
  outlier) and 1.638–1.693 ms/op with `FULL`. Vault encryption without
  authentication measured 8.12–9.62 ms/op; authenticated vault measured
  7.97–8.00 ms/op with `NORMAL` and 8.06–8.25 ms/op with `FULL`. Vault
  allocated roughly 1.76–1.89 MB and 1,200+ allocations per operation, versus
  roughly 1.2–1.5 KB and 36–40 allocations for plain drivers. Authentication
  added little measurable cost; the encrypted container/write path dominates.
  Authenticated vault is about 5.5x slower than plain rollback-journal FULL
  and about 19x slower than Loom's current WAL/FULL baseline. Do not adopt
  without explaining this cost against real Loom workloads or materially
  improving it.
- The live vault format is not a raw SQLite file and cannot be opened by ordinary
  SQLite tools. All maintenance, export, and backup paths must use the vault API.
- Authenticated mode must be explicitly enabled both at creation and every reopen;
  the API documents that failing to reassert it for raw-key symmetric mode can
  permit an authentication downgrade.
- A rollback anchor is only useful when stored outside the database and outside
  the attacker's rollback domain. It is not required for confidentiality, but
  the threat model must say whether rollback resistance is needed.

### D. SQLCipher-backed SQLite driver (CGo)

SQLCipher is a mature SQLite fork with page encryption and per-page
authentication. Its stable 4.x line is preferable to the newly published 5.0
release candidate for production evaluation. A Go integration requires CGo and
OpenSSL; it cannot preserve Loom's current CGO-free cross-build contract without
a separate build strategy.

The first Go driver candidate is `github.com/0xCarbon/go-sqlite3@v1.15.1`.
It uses a custom `database/sql` driver and raw-key configuration, but the tag
currently bundles SQLCipher 4.17.0 rather than the latest upstream stable 4.x
release. The driver documents WAL write overhead of about 56% in its own
benchmark, substantially below the vault POC's observed write overhead; this
must be independently reproduced with Loom's event + FTS workload. The fork
also has very low public adoption and its current master branch's last commit
was 2026-08-17, so its security review, CI, source provenance, and update
cadence need scrutiny before adoption.

A separate SQLCipher POC under PR #7 passed CGo/race/vet checks on native
Linux, macOS, and Windows runners in run 47037590189. A later three-platform
attempt also passed macOS and Windows; its Linux job and the root CI jobs
failed before runner assignment (zero steps/no runner), so those latest
failures provide no code-test signal. The POC confirms encrypted WAL sentinel
absence, FTS5/trigram behavior, wrong/missing-key rejection, main-page HMAC
tamper rejection, and WAL-frame HMAC tamper rejection (the test recomputes
SQLite's unkeyed WAL checksum so the rejection is attributable to SQLCipher's
page authentication), committed-WAL recovery after an unclean process exit,
WAL-mode key rotation after checkpoint, and cold backup restore with the
rotated key. It also confirms the expected WAL rollback boundary: deleting a
committed-but-not-checkpointed WAL still rolls back that transaction, so
SQLCipher alone does not provide freshness or anti-rollback protection.

Same-run append-event + FTS5 benchmarks show SQLCipher is in the same
general performance class as Loom's current WAL store, but results vary by
runner and sync mode. On one native macOS runner (three 2-second samples),
modernc WAL/NORMAL had a 0.283 ms/op median; plain/keyed SQLCipher WAL/NORMAL
had 0.235/0.406 ms/op medians. With FULL sync, modernc WAL had a 0.469 ms/op
median and plain/keyed SQLCipher WAL had 0.514/0.548 ms/op medians. SQLCipher
used roughly 1.3 KB/op and 35 allocs/op. These samples include notable
outliers, so they are directional, not a stable performance claim. A separate
Linux SQLCipher run measured keyed WAL at 0.275–0.280 ms/op with NORMAL and
0.400–0.405 ms/op with FULL; the matching same-run Linux baseline could not
complete because GitHub's Ubuntu jobs failed before runner allocation.
Authenticated vault rollback-journal writes remain about 8.0–8.3 ms/op with
roughly 1.8 MB allocated per event. SQLCipher is still the stronger candidate
by a wide margin, but its performance must be re-measured on the target
workload before adoption.

The tested `0xCarbon/go-sqlite3@v1.15.1` bundles SQLCipher 4.17.0. Upstream
released SQLCipher 4.21.0 on 2026-12-01 as a maintenance release and explicitly
marks 5.0.0-rc as unsuitable for production. The intervening 4.x releases
include a Windows memory-allocation fix (4.18), rekey error-handling fixes
(4.19), and 4.21 fixes for rare schema-rollback cache corruption, concurrent
connection initialization, and page-size mismatch handling. The POC must be
upgraded to 4.21.0 before any production decision. The current 0xCarbon upgrade
script has a pinned source entry only for 4.17.0, so updating it requires a
reviewed, reproducible source pin. The SQLCipher POC now passes CGo/race/vet checks on Linux, macOS, and
Windows (native amd64/arm64 runner coverage is not exhaustive). The upstream
0xCarbon driver workflow still marks its Windows MinGW build as
known-red/continue-on-error because SQLCipher 4.17.0's `splitmix64` assembly
immediate failed under its historical toolchain; our current MSYS2/MinGW
Windows runner did not reproduce that failure and completed the test suite.
This is encouraging, but Loom still needs a full release build matrix and
runtime OpenSSL packaging validation before claiming six-platform support.
The driver declares `#cgo LDFLAGS: -lcrypto`; the POC CI installs OpenSSL on
each OS, so production binaries will need a deliberate `libcrypto` packaging
or static-linking strategy rather than assuming a stock Go binary is
self-contained.

A pure-Go SQLCipher page-format port was also reviewed. It is a codec, not a
SQLite driver, and its own documentation explains that SQLCipher's codec hook
lives inside SQLite's pager above the VFS; a VFS-level codec cannot reproduce
the full SQLCipher WAL/journal format. It is therefore not a drop-in way to add
SQLCipher to `modernc.org/sqlite`.

The vault candidate remains the CGo-free alternative, but its WAL rollback
boundary and measured write/allocation overhead make it a weak fit for the current
RAW-RAG event-store workload unless those constraints can be changed. SQLCipher
is now the competing candidate, subject to CGo/OpenSSL build and integration
validation.

### D. Rely on OS / volume encryption

FileVault, BitLocker, or LUKS can protect a powered-off device or encrypted volume
without changing Loom. This is useful defense in depth and should be recommended
for local installations, but it does not protect a copied database file when the
volume is mounted, nor does it provide portable per-database key separation.

## 4. Current direction

Do not silently switch the project from pure-Go SQLite to a CGo driver, and do not
ship a narrow encrypted event column while calling the whole database encrypted.

The next engineering step is a bounded proof-of-concept comparison:

1. Verify whether a maintained SQLCipher Go driver can preserve Loom's current
   FTS5 behavior and build matrix (darwin/linux/windows, amd64/arm64), with
   `CGO_ENABLED=0` and `CGO_ENABLED=1` outcomes recorded explicitly.
2. Measure the actual integration surface: open/init, FTS migration, event append,
   replay, workspace export, WAL checkpoint, backup/restore, wrong-key behavior,
   and key rotation.
3. If whole-database encryption imposes an unacceptable build/release burden,
   define a precise application-encryption scope and enumerate every persisted
   content field plus every read/write path before implementing it.
4. Keep OS volume encryption as defense in depth, not as a substitute for an
   explicitly selected Loom data-protection guarantee.

No production database format or key lifecycle should change until this comparison
is complete and an upgrade/recovery path is tested against a copy of a real legacy
database.

## 5. Key lifecycle requirements (applies to either encrypted design)

- Generate a cryptographically random 256-bit data-encryption key using
  `crypto/rand`; never derive it from a hostname, workspace path, or database name.
- Keep key material outside SQLite and outside database-only backups. Define a
  supported key location/provider per platform before implementation.
- On Unix-like systems, create key files atomically with owner-only permissions;
  reject overly permissive existing key files rather than silently weakening
  protection. Windows needs explicit ACL handling.
- Distinguish a new database from an encrypted database with a missing key. The
  latter must fail closed with an actionable recovery error; never create a new
  key and make existing data appear corrupt or empty.
- Persist an encryption format/key identifier and support authenticated key
  rotation. Rotation must be resumable or atomic, and must not lose access if the
  process exits midway.
- Document that losing the key means losing access to encrypted raw data. There
  must be no hidden recovery key.
- Define how users securely back up and restore the database and key as separate
  artifacts. A database-only backup is intentionally insufficient for recovery.
- Exports remain plaintext unless an encrypted export format is separately
  designed. Keep restrictive output permissions, refuse overwrite, and print a
  clear warning that the exported JSONL contains raw sensitive content.

## 6. Migration and SQLite operational requirements

A migration must run with exclusive application ownership: no other Loom process
may write the database while its storage format changes.

For an existing plaintext database:
1. Make a verified backup before modifying it.
2. Create or provision the key independently and durably.
3. Migrate in a transaction with an explicit schema/format marker and deterministic
   per-row progress or a fully atomic all-or-nothing operation.
4. Verify every migrated record by decrypting and comparing it with its original
   plaintext before marking migration complete.
5. Close the database, checkpoint WAL with a truncate checkpoint, and compact the
   database where appropriate. Explain that this reduces stale plaintext in the
   active database files but cannot revoke prior copies, snapshots, backups, or
   guarantee physical erasure on SSDs.
6. Reopen with the key and run integrity, replay, search, and export tests.

A failed or missing key must not trigger fallback to plaintext writes or an empty
database. Search projection contents must be considered separately: best-effort
redaction is not encryption and can leave sensitive text undiscovered.

## 7. Acceptance criteria before release

- The chosen encryption boundary is stated precisely and matches the implementation.
- No key is present in the SQLite database, WAL, export, logs, or ordinary database
  backup.
- Wrong key, missing key, damaged ciphertext, and unsupported format all fail
  closed with actionable errors.
- Existing plaintext database migration is tested on a copied fixture and survives
  injected interruption at each durable step.
- Raw event replay, RAW-RAG search, adjacent-context assembly, workspace export,
  and FTS rebuild continue to work.
- Key rotation and restore from separately stored database/key backups are tested.
- CI verifies the supported OS/architecture matrix and documents whether CGo is
  required.
- Documentation distinguishes encrypted database content, redacted search
  projection, plaintext exports, and host-level disk encryption.
