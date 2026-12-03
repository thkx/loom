package vaultpoc

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	sqlite "gosqlite.org"
	"gosqlite.org/vfs/vault"
)

const sentinel = "LOOM_RAW_MEMORY_SENTINEL_7e9f4c2a"

func TestEncryptedVaultFTS5RoundTripAndPlaintextAbsence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memory.vault")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	opts := vault.Options{Key: key, Authenticate: true}

	db, err := vault.Open(sqlite.Config{Path: path, MaxOpenConns: 1}, opts)
	if err != nil {
		t.Fatalf("open encrypted vault: %v", err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		_ = db.Close()
		t.Fatalf("select rollback journal: %v", err)
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if journalMode != "delete" {
		_ = db.Close()
		t.Fatalf("vault POC must use rollback journal, got journal_mode=%q", journalMode)
	}

	schema := []string{
		`CREATE TABLE projection (
			rowid INTEGER PRIMARY KEY,
			event_id TEXT NOT NULL UNIQUE,
			session_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			payload TEXT NOT NULL
		)`,
		`CREATE VIRTUAL TABLE projection_fts USING fts5(
			session_id UNINDEXED, kind UNINDEXED, payload,
			content='projection', content_rowid='rowid', tokenize='trigram'
		)`,
		`CREATE TRIGGER projection_ai AFTER INSERT ON projection BEGIN
			INSERT INTO projection_fts(rowid, session_id, kind, payload)
			VALUES (new.rowid, new.session_id, new.kind, new.payload);
		END`,
		`CREATE TRIGGER projection_ad AFTER DELETE ON projection BEGIN
			INSERT INTO projection_fts(projection_fts, rowid, session_id, kind, payload)
			VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
		END`,
		`CREATE TRIGGER projection_au AFTER UPDATE ON projection BEGIN
			INSERT INTO projection_fts(projection_fts, rowid, session_id, kind, payload)
			VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
			INSERT INTO projection_fts(rowid, session_id, kind, payload)
			VALUES (new.rowid, new.session_id, new.kind, new.payload);
		END`,
	}
	for _, stmt := range schema {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("create FTS5 external-content schema: %v", err)
		}
	}
	if _, err := db.Exec(
		"INSERT INTO projection(event_id,session_id,kind,payload) VALUES (?,?,?,?)",
		"event-1", "session-1", "tool_call", sentinel,
	); err != nil {
		_ = db.Close()
		t.Fatalf("insert sentinel: %v", err)
	}
	var matches int
	if err := db.QueryRow(
		"SELECT count(*) FROM projection_fts WHERE projection_fts MATCH ?",
		"RAW_MEMORY_SENTINEL",
	).Scan(&matches); err != nil {
		_ = db.Close()
		t.Fatalf("query trigram FTS5: %v", err)
	}
	if matches != 1 {
		_ = db.Close()
		t.Fatalf("FTS5 returned %d rows, want 1", matches)
	}

	if _, err := db.Exec("UPDATE projection SET payload=? WHERE event_id='event-1'", "LOOM_TEMPORARY_UPDATE_MARKER"); err != nil {
		_ = db.Close()
		t.Fatalf("update FTS projection: %v", err)
	}
	if err := db.QueryRow(
		"SELECT count(*) FROM projection_fts WHERE projection_fts MATCH ?",
		"TEMPORARY_UPDATE_MARKER",
	).Scan(&matches); err != nil || matches != 1 {
		_ = db.Close()
		t.Fatalf("FTS5 update trigger returned (%d, %v), want 1", matches, err)
	}
	if _, err := db.Exec("UPDATE projection SET payload=? WHERE event_id='event-1'", sentinel); err != nil {
		_ = db.Close()
		t.Fatalf("restore FTS projection payload: %v", err)
	}
	if _, err := db.Exec("INSERT INTO projection_fts(projection_fts) VALUES('rebuild')"); err != nil {
		_ = db.Close()
		t.Fatalf("rebuild external-content FTS index: %v", err)
	}
	if err := db.QueryRow(
		"SELECT count(*) FROM projection_fts WHERE projection_fts MATCH ?",
		"RAW_MEMORY_SENTINEL",
	).Scan(&matches); err != nil || matches != 1 {
		_ = db.Close()
		t.Fatalf("FTS5 rebuild returned (%d, %v), want 1", matches, err)
	}
	if _, err := db.Exec("DELETE FROM projection WHERE event_id='event-1'"); err != nil {
		_ = db.Close()
		t.Fatalf("delete FTS projection: %v", err)
	}
	if err := db.QueryRow(
		"SELECT count(*) FROM projection_fts WHERE projection_fts MATCH ?",
		"RAW_MEMORY_SENTINEL",
	).Scan(&matches); err != nil || matches != 0 {
		_ = db.Close()
		t.Fatalf("FTS5 delete trigger returned (%d, %v), want 0", matches, err)
	}
	if _, err := db.Exec(
		"INSERT INTO projection(event_id,session_id,kind,payload) VALUES (?,?,?,?)",
		"event-1", "session-1", "tool_call", sentinel,
	); err != nil {
		_ = db.Close()
		t.Fatalf("reinsert FTS projection: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close encrypted vault: %v", err)
	}

	assertNoPlaintext(t, dir)

	reopened, err := vault.Open(sqlite.Config{Path: path, MaxOpenConns: 1}, opts)
	if err != nil {
		t.Fatalf("reopen encrypted vault: %v", err)
	}
	var got string
	if err := reopened.QueryRow("SELECT payload FROM projection WHERE event_id='event-1'").Scan(&got); err != nil {
		_ = reopened.Close()
		t.Fatalf("read raw projection after reopen: %v", err)
	}
	if got != sentinel {
		_ = reopened.Close()
		t.Fatalf("round-trip payload mismatch: got %q", got)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened vault: %v", err)
	}

	wrongKey := make([]byte, 32)
	if _, err := rand.Read(wrongKey); err != nil {
		t.Fatal(err)
	}
	if wrong, err := vault.Open(
		sqlite.Config{Path: path, MaxOpenConns: 1},
		vault.Options{Key: wrongKey, Authenticate: true},
	); err == nil {
		_ = wrong.Close()
		t.Fatal("opening encrypted vault with a wrong key unexpectedly succeeded")
	}
	if missing, err := vault.Open(
		sqlite.Config{Path: path, MaxOpenConns: 1},
		vault.Options{Authenticate: true},
	); err == nil {
		_ = missing.Close()
		t.Fatal("opening encrypted vault without a key unexpectedly succeeded")
	}
}

func TestAuthenticatedVaultRejectsTampering(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "original.vault")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	opts := vault.Options{Key: key, Authenticate: true}

	db, err := vault.Open(sqlite.Config{Path: path, MaxOpenConns: 1}, opts)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE evidence (body TEXT NOT NULL)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	for i := range 30 {
		value := sentinel
		if i > 0 {
			value = sentinel + "-" + string(rune('a'+i))
		}
		if _, err := db.Exec("INSERT INTO evidence(body) VALUES (?)", value); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 128 {
		t.Fatalf("unexpectedly short vault file: %d bytes", len(raw))
	}

	// The format keeps two superblocks in the first two physical blocks.
	// Locate the newest valid-looking copy and corrupt its authoritative
	// directory, matching the upstream authenticated-tamper acceptance test.
	blockSize := int(binary.LittleEndian.Uint32(raw[10:14]))
	if blockSize < 164 || len(raw) < 2*blockSize {
		t.Fatalf("invalid vault block size %d for file length %d", blockSize, len(raw))
	}
	slotOffset := 0
	generationA := binary.LittleEndian.Uint64(raw[38:46])
	generationB := binary.LittleEndian.Uint64(raw[blockSize+38 : blockSize+46])
	if generationB > generationA {
		slotOffset = blockSize
	}
	authenticated := raw[slotOffset+60] == 1
	dirOffset := binary.LittleEndian.Uint64(raw[slotOffset+26 : slotOffset+34])
	if !authenticated || dirOffset == 0 || dirOffset >= uint64(len(raw)) {
		t.Fatalf("expected authenticated container directory, auth=%v dirOffset=%d", authenticated, dirOffset)
	}
	tampered := append([]byte(nil), raw...)
	tampered[int(dirOffset)] ^= 0xff
	tamperedPath := filepath.Join(dir, "tampered.vault")
	if err := os.WriteFile(tamperedPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}

	opened, openErr := vault.Open(sqlite.Config{Path: tamperedPath, MaxOpenConns: 1}, opts)
	if openErr == nil {
		var count int
		queryErr := opened.QueryRow("SELECT count(*) FROM evidence").Scan(&count)
		closeErr := opened.Close()
		if queryErr == nil && closeErr == nil {
			t.Fatal("tampered authenticated vault was readable")
		}
	}
}

func TestReplayAnchorRejectsRollbackOfContainerGeneration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "anchored.vault")
	backupPath := filepath.Join(dir, "older-generation.vault")
	anchorPath := filepath.Join(dir, "replay-anchor")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	opts := vault.Options{
		Key: key, Authenticate: true, Anchor: vault.FileAnchor(anchorPath),
	}
	cfg := sqlite.Config{Path: path, MaxOpenConns: 1}

	db, err := vault.Open(cfg, opts)
	if err != nil {
		t.Fatalf("create anchored vault: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE anchor_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO anchor_probe(id,payload) VALUES (1,'first')"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	copyFile(t, path, backupPath)

	db, err = vault.Open(cfg, opts)
	if err != nil {
		t.Fatalf("reopen anchored vault: %v", err)
	}
	if _, err := db.Exec("INSERT INTO anchor_probe(id,payload) VALUES (2,'second')"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Prove the backup is a valid authenticated database without an anchor.
	unanchoredPath := filepath.Join(dir, "unanchored-check.vault")
	copyFile(t, backupPath, unanchoredPath)
	unanchored, err := vault.Open(sqlite.Config{Path: unanchoredPath, MaxOpenConns: 1}, vault.Options{
		Key: key, Authenticate: true,
	})
	if err != nil {
		t.Fatalf("older backup should be valid without replay anchor: %v", err)
	}
	var oldCount int
	if err := unanchored.QueryRow("SELECT count(*) FROM anchor_probe").Scan(&oldCount); err != nil || oldCount != 1 {
		_ = unanchored.Close()
		t.Fatalf("older backup content = (%d, %v), want one row", oldCount, err)
	}
	if err := unanchored.Close(); err != nil {
		t.Fatal(err)
	}

	// Restore a valid, authenticated but older main-container generation.
	copyFile(t, backupPath, path)
	if stale, err := vault.Open(cfg, opts); err == nil {
		_ = stale.Close()
		t.Fatal("replay anchor accepted an older authenticated container generation")
	} else {
		t.Logf("replay anchor rejected older generation (SQLite open path: %v)", err)
	}
}

func TestWALFramesDoNotExposePlaintext(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wal.vault")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	db, err := vault.Open(sqlite.Config{
		Path: path, MaxOpenConns: 1,
		Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalWAL},
	}, vault.Options{
		Key: key, Authenticate: true,
	})
	if err != nil {
		t.Fatalf("open encrypted vault: %v", err)
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if journalMode != "wal" {
		_ = db.Close()
		t.Fatalf("WAL mode was not enabled, got %q", journalMode)
	}
	if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE wal_probe (payload TEXT NOT NULL)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO wal_probe(payload) VALUES (?)", sentinel); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}

	walPath := path + "-wal"
	wal, err := os.ReadFile(walPath)
	if err != nil {
		_ = db.Close()
		t.Fatalf("read live WAL file: %v", err)
	}
	if len(wal) == 0 {
		_ = db.Close()
		t.Fatal("WAL file is empty before checkpoint")
	}
	if bytes.Contains(wal, []byte(sentinel)) {
		_ = db.Close()
		t.Fatalf("plaintext sentinel leaked into encrypted WAL file %q", walPath)
	}
	t.Log("WAL mode confirmed; the raw-memory sentinel is absent from the live WAL file")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestVaultWALCrashRecoveryAndBackupRestore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crash.vault")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestVaultCrashWriterProcess$")
	cmd.Env = append(os.Environ(),
		"LOOM_VAULT_CRASH_WRITER=1",
		"LOOM_VAULT_CRASH_PATH="+path,
		"LOOM_VAULT_CRASH_KEY="+hex.EncodeToString(key),
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("crash-writer subprocess: %v\n%s", err, output)
	}

	// The child intentionally exited without closing SQLite. Its committed WAL
	// must remain encrypted and be replayable by a fresh process/connection.
	assertNoPlaintext(t, dir)
	db, err := vault.Open(sqlite.Config{
		Path: path, MaxOpenConns: 1,
		Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalWAL},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		t.Fatalf("reopen after unclean process exit: %v", err)
	}
	var got string
	if err := db.QueryRow("SELECT payload FROM crash_probe WHERE id=1").Scan(&got); err != nil {
		_ = db.Close()
		t.Fatalf("read committed WAL record after recovery: %v", err)
	}
	if got != sentinel {
		_ = db.Close()
		t.Fatalf("recovered payload mismatch: got %q", got)
	}
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		_ = db.Close()
		t.Fatalf("integrity_check after WAL recovery = (%q, %v)", integrity, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close recovered vault: %v", err)
	}

	// A closed encrypted container can be copied as a cold backup and restored
	// byte-for-byte, provided the separately held key is restored too.
	backupPath := filepath.Join(dir, "crash.backup")
	copyFile(t, path, backupPath)
	restoredPath := filepath.Join(dir, "restored.vault")
	copyFile(t, backupPath, restoredPath)
	restored, err := vault.Open(sqlite.Config{Path: restoredPath, MaxOpenConns: 1}, vault.Options{
		Key: key, Authenticate: true,
	})
	if err != nil {
		t.Fatalf("open restored backup: %v", err)
	}
	if err := restored.QueryRow("SELECT payload FROM crash_probe WHERE id=1").Scan(&got); err != nil {
		_ = restored.Close()
		t.Fatalf("read restored backup: %v", err)
	}
	if got != sentinel {
		_ = restored.Close()
		t.Fatalf("restored backup payload mismatch: got %q", got)
	}
	if err := restored.Close(); err != nil {
		t.Fatalf("close restored backup: %v", err)
	}
}

func TestRollbackJournalCrashRecovery(t *testing.T) {
	for _, mode := range []string{"committed", "uncommitted"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "rollback-"+mode+".vault")
			key := make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestVaultRollbackJournalWriterProcess$")
			cmd.Env = append(os.Environ(),
				"LOOM_VAULT_ROLLBACK_WRITER=1",
				"LOOM_VAULT_ROLLBACK_MODE="+mode,
				"LOOM_VAULT_ROLLBACK_PATH="+path,
				"LOOM_VAULT_ROLLBACK_KEY="+hex.EncodeToString(key),
			)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("rollback-journal subprocess: %v\n%s", err, output)
			}

			journalPath := path + "-journal"
			if mode == "uncommitted" {
				if _, err := os.Stat(journalPath); err != nil {
					t.Fatalf("expected rollback journal after interrupted transaction: %v", err)
				}
				journal, err := os.ReadFile(journalPath)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(journal, []byte(sentinel)) {
					t.Fatal("plaintext sentinel leaked into rollback journal")
				}
			} else if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
				t.Fatalf("committed transaction should not leave a rollback journal, stat err=%v", err)
			}
			assertNoPlaintext(t, dir)

			db, err := vault.Open(sqlite.Config{
				Path: path, MaxOpenConns: 1,
				Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
			}, vault.Options{Key: key, Authenticate: true})
			if err != nil {
				t.Fatalf("reopen after %s process exit: %v", mode, err)
			}
			defer db.Close()

			var got string
			if err := db.QueryRow("SELECT payload FROM rollback_probe WHERE id=1").Scan(&got); err != nil {
				t.Fatalf("read row after %s recovery: %v", mode, err)
			}
			if got != sentinel {
				t.Fatalf("%s recovery payload mismatch: got %q", mode, got)
			}
			var integrity string
			if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
				t.Fatalf("%s recovery integrity_check = (%q, %v)", mode, integrity, err)
			}
		})
	}
}

func TestVaultRollbackJournalWriterProcess(t *testing.T) {
	if os.Getenv("LOOM_VAULT_ROLLBACK_WRITER") != "1" {
		return
	}
	path := os.Getenv("LOOM_VAULT_ROLLBACK_PATH")
	mode := os.Getenv("LOOM_VAULT_ROLLBACK_MODE")
	key, err := hex.DecodeString(os.Getenv("LOOM_VAULT_ROLLBACK_KEY"))
	if err != nil {
		t.Fatalf("decode rollback-writer key: %v", err)
	}
	db, err := vault.Open(sqlite.Config{
		Path: path, MaxOpenConns: 1,
		Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		t.Fatalf("open rollback-writer vault: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE rollback_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatalf("create rollback table: %v", err)
	}
	if _, err := db.Exec("INSERT INTO rollback_probe(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatalf("insert initial rollback row: %v", err)
	}
	if mode == "uncommitted" {
		if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
			t.Fatalf("begin interrupted transaction: %v", err)
		}
		if _, err := db.Exec("UPDATE rollback_probe SET payload='uncommitted' WHERE id=1"); err != nil {
			t.Fatalf("update in interrupted transaction: %v", err)
		}
		if _, err := os.Stat(path + "-journal"); err != nil {
			t.Fatalf("rollback journal was not materialized before process exit: %v", err)
		}
	}

	// Deliberately bypass database/sql Close and let SQLite recover on reopen.
	os.Exit(0)
}

func TestAuthenticatedVaultDoesNotAnchorUncheckpointedWALCommit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wal-rollback.vault")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestVaultWALRollbackWriterProcess$")
	cmd.Env = append(os.Environ(),
		"LOOM_VAULT_WAL_ROLLBACK_WRITER=1",
		"LOOM_VAULT_WAL_ROLLBACK_PATH="+path,
		"LOOM_VAULT_WAL_ROLLBACK_KEY="+hex.EncodeToString(key),
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("WAL rollback-writer subprocess: %v\n%s", err, output)
	}

	walPath := path + "-wal"
	if _, err := os.Stat(walPath); err != nil {
		t.Fatalf("expected committed WAL to remain after unclean exit: %v", err)
	}
	wal, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wal, []byte(sentinel)) {
		t.Fatal("plaintext sentinel leaked into WAL before rollback test")
	}

	// The table schema was checkpointed into the authenticated main container
	// before the row was committed to WAL. Removing WAL/SHM therefore simulates
	// an attacker rolling back only the most recent, not-yet-checkpointed commit.
	if err := os.Remove(walPath); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path + "-shm")

	db, err := vault.Open(sqlite.Config{
		Path: path, MaxOpenConns: 1,
		Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalWAL},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		t.Fatalf("open main container after WAL removal: %v", err)
	}
	defer db.Close()

	var count int
	if err := db.QueryRow("SELECT count(*) FROM wal_rollback_probe").Scan(&count); err != nil {
		t.Fatalf("read checkpointed table after WAL removal: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected WAL-only commit to be rolled back after WAL removal, got %d rows", count)
	}
	t.Log("SECURITY LIMITATION CONFIRMED: authenticated main-container state does not anchor a committed transaction that exists only in the WAL")
}

func TestVaultWALRollbackWriterProcess(t *testing.T) {
	if os.Getenv("LOOM_VAULT_WAL_ROLLBACK_WRITER") != "1" {
		return
	}
	path := os.Getenv("LOOM_VAULT_WAL_ROLLBACK_PATH")
	key, err := hex.DecodeString(os.Getenv("LOOM_VAULT_WAL_ROLLBACK_KEY"))
	if err != nil {
		t.Fatalf("decode WAL rollback-writer key: %v", err)
	}
	db, err := vault.Open(sqlite.Config{
		Path: path, MaxOpenConns: 1,
		Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalWAL},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		t.Fatalf("open WAL rollback-writer vault: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE wal_rollback_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatalf("create WAL rollback table: %v", err)
	}
	var busy, logFrames, checkpointed int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatalf("checkpoint schema before WAL-only row: %v", err)
	}
	if busy != 0 {
		t.Fatalf("schema checkpoint reported busy=%d", busy)
	}
	if _, err := db.Exec("INSERT INTO wal_rollback_probe(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatalf("commit WAL-only row: %v", err)
	}

	// Leave the row committed in WAL but not checkpointed into the main vault.
	os.Exit(0)
}

func TestVaultCrashWriterProcess(t *testing.T) {
	if os.Getenv("LOOM_VAULT_CRASH_WRITER") != "1" {
		return
	}
	path := os.Getenv("LOOM_VAULT_CRASH_PATH")
	key, err := hex.DecodeString(os.Getenv("LOOM_VAULT_CRASH_KEY"))
	if err != nil {
		t.Fatalf("decode crash-writer key: %v", err)
	}
	db, err := vault.Open(sqlite.Config{
		Path: path, MaxOpenConns: 1,
		Pragmas: sqlite.Pragmas{JournalMode: sqlite.JournalWAL},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		t.Fatalf("open crash-writer vault: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE crash_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatalf("create crash probe table: %v", err)
	}
	if _, err := db.Exec("INSERT INTO crash_probe(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatalf("commit crash probe row: %v", err)
	}

	// Deliberately bypass database/sql Close and SQLite checkpointing to model
	// abrupt process termination after a successful commit.
	os.Exit(0)
}

func copyFile(t *testing.T, source, destination string) {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read %q: %v", source, err)
	}
	if err := os.WriteFile(destination, data, 0o600); err != nil {
		t.Fatalf("write %q: %v", destination, err)
	}
}

func assertNoPlaintext(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(sentinel)) {
			t.Errorf("plaintext sentinel leaked into on-disk file %q", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
