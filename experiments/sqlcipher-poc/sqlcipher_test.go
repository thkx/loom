package sqlcipherpoc

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	sqlcipher "github.com/0xCarbon/go-sqlite3"
)

const (
	testKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	sentinel   = "LOOM_SQLCIPHER_RAW_MEMORY_SENTINEL_3c4d8a1f"
)

func keyBytes(t *testing.T) []byte {
	t.Helper()
	key, err := hex.DecodeString(testKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func openKeyed(t *testing.T, name, path string, key []byte) *sql.DB {
	t.Helper()
	sql.Register(name, &sqlcipher.SQLiteDriver{EncryptionKeyBytes: key})
	db, err := sql.Open(name, path)
	if err != nil {
		t.Fatalf("open SQLCipher database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestSQLCipherEncryptedWALFTSRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memory.db")
	key := keyBytes(t)
	db := openKeyed(t, "loom-sqlcipher-roundtrip", path, key)

	var cipherVersion string
	if err := db.QueryRow("PRAGMA cipher_version").Scan(&cipherVersion); err != nil {
		t.Fatalf("SQLCipher codec unavailable: %v", err)
	}
	if cipherVersion == "" {
		t.Fatal("PRAGMA cipher_version returned an empty version")
	}
	t.Logf("SQLCipher version: %s", cipherVersion)

	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode=%q, want wal", journalMode)
	}
	if _, err := db.Exec("PRAGMA synchronous=NORMAL"); err != nil {
		t.Fatal(err)
	}

	statements := []string{
		`CREATE TABLE projection (
			rowid INTEGER PRIMARY KEY, event_id TEXT NOT NULL UNIQUE,
			session_id TEXT NOT NULL, kind TEXT NOT NULL, payload TEXT NOT NULL
		)`,
		`CREATE VIRTUAL TABLE projection_fts USING fts5(
			session_id UNINDEXED, kind UNINDEXED, payload,
			content='projection', content_rowid='rowid', tokenize='trigram'
		)`,
		`CREATE TRIGGER projection_ai AFTER INSERT ON projection BEGIN
			INSERT INTO projection_fts(rowid,session_id,kind,payload)
			VALUES(new.rowid,new.session_id,new.kind,new.payload);
		END`,
		`CREATE TRIGGER projection_ad AFTER DELETE ON projection BEGIN
			INSERT INTO projection_fts(projection_fts,rowid,session_id,kind,payload)
			VALUES('delete',old.rowid,old.session_id,old.kind,old.payload);
		END`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("create RAW-RAG FTS schema: %v", err)
		}
	}
	if _, err := db.Exec(
		"INSERT INTO projection(event_id,session_id,kind,payload) VALUES (?,?,?,?)",
		"event-1", "session-1", "tool_call", sentinel,
	); err != nil {
		t.Fatal(err)
	}
	var matches int
	if err := db.QueryRow(
		"SELECT count(*) FROM projection_fts WHERE projection_fts MATCH ?",
		"SQLCIPHER_RAW_MEMORY_SENTINEL",
	).Scan(&matches); err != nil || matches != 1 {
		t.Fatalf("FTS5 trigram result = (%d, %v), want 1", matches, err)
	}
	assertNoPlaintext(t, dir)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openKeyed(t, "loom-sqlcipher-reopen", path, key)
	var got string
	if err := reopened.QueryRow("SELECT payload FROM projection WHERE event_id='event-1'").Scan(&got); err != nil {
		t.Fatalf("read after encrypted WAL reopen: %v", err)
	}
	if got != sentinel {
		t.Fatalf("payload mismatch after reopen: %q", got)
	}
	var integrity string
	if err := reopened.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check=(%q,%v)", integrity, err)
	}

	wrong := make([]byte, 32)
	copy(wrong, []byte("xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"))
	wrongDB := openKeyed(t, "loom-sqlcipher-wrong-key", path, wrong)
	if err := wrongDB.QueryRow("SELECT payload FROM projection WHERE event_id='event-1'").Scan(&got); err == nil {
		t.Fatal("wrong key unexpectedly read encrypted database")
	}
	missing := openKeyed(t, "loom-sqlcipher-missing-key", path, nil)
	if err := missing.QueryRow("SELECT payload FROM projection WHERE event_id='event-1'").Scan(&got); err == nil {
		t.Fatal("missing key unexpectedly read encrypted database")
	}
}

func TestSQLCipherRejectsTamperedWALFrame(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wal-source.db")
	key := keyBytes(t)

	cmd := exec.Command(os.Args[0], "-test.run=^TestSQLCipherWALTamperWriterProcess$")
	cmd.Env = append(os.Environ(),
		"LOOM_SQLCIPHER_WAL_TAMPER_WRITER=1",
		"LOOM_SQLCIPHER_WAL_TAMPER_PATH="+path,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("WAL tamper-writer subprocess: %v\n%s", err, output)
	}
	walPath := path + "-wal"
	if _, err := os.Stat(walPath); err != nil {
		t.Fatalf("expected committed WAL after child exit: %v", err)
	}
	assertNoPlaintext(t, dir)

	validPath := filepath.Join(dir, "wal-valid-copy.db")
	copyFile(t, path, validPath)
	copyFile(t, walPath, validPath+"-wal")
	valid := openKeyed(t, "loom-sqlcipher-wal-valid-copy", validPath, key)
	var got string
	if err := valid.QueryRow("SELECT payload FROM wal_tamper_probe WHERE id=1").Scan(&got); err != nil {
		t.Fatalf("valid copied WAL did not recover: %v", err)
	}
	if got != sentinel {
		t.Fatalf("valid copied WAL payload mismatch: %q", got)
	}
	if err := valid.Close(); err != nil {
		t.Fatal(err)
	}

	tamperedPath := filepath.Join(dir, "wal-tampered-copy.db")
	copyFile(t, path, tamperedPath)
	tamperedWALPath := tamperedPath + "-wal"
	copyFile(t, walPath, tamperedWALPath)
	wal, err := os.ReadFile(tamperedWALPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(wal) < 32+24+512 {
		t.Fatalf("WAL is too short to contain a page frame: %d bytes", len(wal))
	}
	magic := binary.BigEndian.Uint32(wal[:4])
	var checksumBigEndian bool
	switch magic {
	case 0x377f0682:
		checksumBigEndian = false
	case 0x377f0683:
		checksumBigEndian = true
	default:
		t.Fatalf("unexpected WAL magic 0x%08x", magic)
	}
	pageSize := int(binary.BigEndian.Uint32(wal[8:12]))
	if pageSize < 512 || pageSize&(pageSize-1) != 0 {
		t.Fatalf("invalid WAL page size %d", pageSize)
	}
	frameSize := 24 + pageSize
	if (len(wal)-32)%frameSize != 0 {
		t.Fatalf("WAL length %d is not aligned to frame size %d", len(wal), frameSize)
	}
	frameCount := (len(wal) - 32) / frameSize
	if frameCount == 0 {
		t.Fatal("WAL contains no committed frames")
	}
	frameOffset := 32 + (frameCount-1)*frameSize
	if binary.BigEndian.Uint32(wal[frameOffset+4:frameOffset+8]) == 0 {
		t.Fatal("last WAL frame is not a commit frame")
	}

	var seed0, seed1 uint32
	if frameCount == 1 {
		seed0 = binary.BigEndian.Uint32(wal[24:28])
		seed1 = binary.BigEndian.Uint32(wal[28:32])
	} else {
		previousOffset := frameOffset - frameSize
		seed0 = binary.BigEndian.Uint32(wal[previousOffset+16 : previousOffset+20])
		seed1 = binary.BigEndian.Uint32(wal[previousOffset+20 : previousOffset+24])
	}
	checksumInput := make([]byte, 0, 8+pageSize)
	checksumInput = append(checksumInput, wal[frameOffset:frameOffset+8]...)
	checksumInput = append(checksumInput, wal[frameOffset+24:frameOffset+24+pageSize]...)
	original0, original1 := sqliteWALChecksum(checksumInput, checksumBigEndian, seed0, seed1)
	stored0 := binary.BigEndian.Uint32(wal[frameOffset+16 : frameOffset+20])
	stored1 := binary.BigEndian.Uint32(wal[frameOffset+20 : frameOffset+24])
	if original0 != stored0 || original1 != stored1 {
		t.Fatalf("WAL checksum helper mismatch: calculated=(%08x,%08x) stored=(%08x,%08x)", original0, original1, stored0, stored1)
	}

	// Change encrypted page bytes, then recompute SQLite's unkeyed WAL frame
	// checksum. SQLite should accept the frame checksum and SQLCipher's page
	// HMAC should be the layer that rejects the modified page.
	wal[frameOffset+24+100] ^= 0x40
	checksumInput = checksumInput[:0]
	checksumInput = append(checksumInput, wal[frameOffset:frameOffset+8]...)
	checksumInput = append(checksumInput, wal[frameOffset+24:frameOffset+24+pageSize]...)
	checksum0, checksum1 := sqliteWALChecksum(checksumInput, checksumBigEndian, seed0, seed1)
	binary.BigEndian.PutUint32(wal[frameOffset+16:frameOffset+20], checksum0)
	binary.BigEndian.PutUint32(wal[frameOffset+20:frameOffset+24], checksum1)
	if err := os.WriteFile(tamperedWALPath, wal, 0o600); err != nil {
		t.Fatal(err)
	}

	damaged := openKeyed(t, "loom-sqlcipher-wal-tampered-copy", tamperedPath, key)
	if err := damaged.QueryRow("SELECT payload FROM wal_tamper_probe WHERE id=1").Scan(&got); err == nil {
		t.Fatalf("tampered WAL page passed SQLCipher authentication: %q", got)
	} else if errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SQLite ignored the tampered WAL frame instead of SQLCipher rejecting its page HMAC: %v", err)
	}
}

func TestSQLCipherWALTamperWriterProcess(t *testing.T) {
	if os.Getenv("LOOM_SQLCIPHER_WAL_TAMPER_WRITER") != "1" {
		return
	}
	path := os.Getenv("LOOM_SQLCIPHER_WAL_TAMPER_PATH")
	db := openKeyed(t, "loom-sqlcipher-wal-tamper-writer", path, keyBytes(t))
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE wal_tamper_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	var busy, logFrames, checkpointed int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatal(err)
	}
	if busy != 0 {
		t.Fatalf("checkpoint busy=%d", busy)
	}
	if _, err := db.Exec("INSERT INTO wal_tamper_probe(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func sqliteWALChecksum(data []byte, bigEndian bool, s0, s1 uint32) (uint32, uint32) {
	for offset := 0; offset+8 <= len(data); offset += 8 {
		var word0, word1 uint32
		if bigEndian {
			word0 = binary.BigEndian.Uint32(data[offset : offset+4])
			word1 = binary.BigEndian.Uint32(data[offset+4 : offset+8])
		} else {
			word0 = binary.LittleEndian.Uint32(data[offset : offset+4])
			word1 = binary.LittleEndian.Uint32(data[offset+4 : offset+8])
		}
		s0 += word0 + s1
		s1 += word1 + s0
	}
	return s0, s1
}

func TestSQLCipherRekeyAndColdBackupRestore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rekey.db")
	oldKey := keyBytes(t)
	newKey, err := hex.DecodeString("abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789")
	if err != nil {
		t.Fatal(err)
	}

	db := openKeyed(t, "loom-sqlcipher-rekey-old", path, oldKey)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatalf("enable WAL before rekey: %v", err)
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("journal_mode before rekey=(%q,%v), want wal", journalMode, err)
	}
	if _, err := db.Exec("CREATE TABLE rekey_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO rekey_probe(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatal(err)
	}
	var busy, logFrames, checkpointed int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatalf("checkpoint WAL before rekey: %v", err)
	}
	if busy != 0 {
		t.Fatalf("WAL checkpoint before rekey busy=%d", busy)
	}
	newKeyHex := hex.EncodeToString(newKey)
	if _, err := db.Exec("PRAGMA rekey = \"x'" + newKeyHex + "'\""); err != nil {
		t.Fatalf("rotate SQLCipher key: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	rotated := openKeyed(t, "loom-sqlcipher-rekey-new", path, newKey)
	var got string
	if err := rotated.QueryRow("SELECT payload FROM rekey_probe WHERE id=1").Scan(&got); err != nil {
		t.Fatalf("read after key rotation: %v", err)
	}
	if got != sentinel {
		t.Fatalf("payload after key rotation = %q", got)
	}
	if err := rotated.Close(); err != nil {
		t.Fatal(err)
	}

	old := openKeyed(t, "loom-sqlcipher-rekey-old-rejected", path, oldKey)
	if err := old.QueryRow("SELECT payload FROM rekey_probe WHERE id=1").Scan(&got); err == nil {
		t.Fatal("old key unexpectedly read database after rekey")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	backupPath := filepath.Join(dir, "rekey.backup")
	copyFile(t, path, backupPath)
	restoredPath := filepath.Join(dir, "rekey-restored.db")
	copyFile(t, backupPath, restoredPath)
	restored := openKeyed(t, "loom-sqlcipher-rekey-restore", restoredPath, newKey)
	if err := restored.QueryRow("SELECT payload FROM rekey_probe WHERE id=1").Scan(&got); err != nil {
		t.Fatalf("read restored encrypted backup: %v", err)
	}
	if got != sentinel {
		t.Fatalf("restored payload mismatch: %q", got)
	}
	assertNoPlaintext(t, dir)
}

func TestSQLCipherRejectsPageTampering(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tamper.db")
	db := openKeyed(t, "loom-sqlcipher-tamper-create", path, keyBytes(t))
	if _, err := db.Exec("CREATE TABLE evidence (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO evidence(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 8192 {
		t.Fatalf("expected at least two encrypted pages, got %d bytes", len(raw))
	}
	// Page 2's final reserved byte is part of the per-page HMAC.
	raw[len(raw)-1] ^= 0x80
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	damaged := openKeyed(t, "loom-sqlcipher-tamper-read", path, keyBytes(t))
	var got string
	if err := damaged.QueryRow("SELECT payload FROM evidence WHERE id=1").Scan(&got); err == nil {
		t.Fatalf("tampered encrypted page was readable: %q", got)
	}
}

func TestSQLCipherWALCrashRecoveryAndRollbackBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crash.db")
	key := keyBytes(t)

	cmd := exec.Command(os.Args[0], "-test.run=^TestSQLCipherCrashWriterProcess$")
	cmd.Env = append(os.Environ(),
		"LOOM_SQLCIPHER_CRASH_WRITER=1",
		"LOOM_SQLCIPHER_CRASH_PATH="+path,
		"LOOM_SQLCIPHER_CRASH_KEY="+hex.EncodeToString(key),
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("crash-writer subprocess: %v\n%s", err, output)
	}
	walPath := path + "-wal"
	if _, err := os.Stat(walPath); err != nil {
		t.Fatalf("expected WAL after abrupt exit: %v", err)
	}
	assertNoPlaintext(t, dir)

	rollbackPath := filepath.Join(dir, "rollback.db")
	copyFile(t, path, rollbackPath)
	copyFile(t, walPath, rollbackPath+"-wal")

	recovered := openKeyed(t, "loom-sqlcipher-crash-recovery", path, key)
	var got string
	if err := recovered.QueryRow("SELECT payload FROM crash_probe WHERE id=1").Scan(&got); err != nil {
		t.Fatalf("recover committed WAL row: %v", err)
	}
	if got != sentinel {
		t.Fatalf("recovered WAL payload mismatch: %q", got)
	}
	if err := recovered.Close(); err != nil {
		t.Fatal(err)
	}

	// SQLCipher authenticates pages, but it cannot detect deletion of an entire
	// uncheckpointed WAL commit without an external monotonic anchor.
	if err := os.Remove(rollbackPath + "-wal"); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(rollbackPath + "-shm")
	rolledBack := openKeyed(t, "loom-sqlcipher-wal-removed", rollbackPath, key)
	var count int
	if err := rolledBack.QueryRow("SELECT count(*) FROM crash_probe").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected WAL-only commit to roll back after WAL removal, got %d rows", count)
	}
}

func TestSQLCipherCrashWriterProcess(t *testing.T) {
	if os.Getenv("LOOM_SQLCIPHER_CRASH_WRITER") != "1" {
		return
	}
	path := os.Getenv("LOOM_SQLCIPHER_CRASH_PATH")
	key, err := hex.DecodeString(os.Getenv("LOOM_SQLCIPHER_CRASH_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	db := openKeyed(t, "loom-sqlcipher-crash-writer", path, key)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE crash_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	var busy, logFrames, checkpointed int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatal(err)
	}
	if busy != 0 {
		t.Fatalf("checkpoint busy=%d", busy)
	}
	if _, err := db.Exec("INSERT INTO crash_probe(id,payload) VALUES (1,?)", sentinel); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

var benchmarkPlainDriverOnce sync.Once
var benchmarkKeyedDriverOnce sync.Once

func BenchmarkSQLCipherAppendEventPlainWAL(b *testing.B) {
	benchmarkSQLCipherAppendEvent(b, "loom-sqlcipher-bench-plain", nil)
}

func BenchmarkSQLCipherAppendEventEncryptedWAL(b *testing.B) {
	key, err := hex.DecodeString(testKeyHex)
	if err != nil {
		b.Fatal(err)
	}
	benchmarkSQLCipherAppendEvent(b, "loom-sqlcipher-bench-keyed", key)
}

func benchmarkSQLCipherAppendEvent(b *testing.B, name string, key []byte) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "benchmark.db")
	if key == nil {
		benchmarkPlainDriverOnce.Do(func() {
			sql.Register(name, &sqlcipher.SQLiteDriver{})
		})
	} else {
		benchmarkKeyedDriverOnce.Do(func() {
			sql.Register(name, &sqlcipher.SQLiteDriver{EncryptionKeyBytes: key})
		})
	}
	db, err := sql.Open(name, path)
	if err != nil {
		b.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	b.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		b.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA synchronous=NORMAL"); err != nil {
		b.Fatal(err)
	}
	var synchronous int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		b.Fatal(err)
	}
	if synchronous != 1 {
		b.Fatalf("synchronous=%d, want NORMAL (1)", synchronous)
	}
	if err := createBenchmarkSchema(db); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		eventID := "event-" + hex.EncodeToString([]byte{byte(i >> 8), byte(i)})
		payload := "PostgreSQL connection pool benchmark event"
		if _, err := tx.Exec(
			"INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES (?,?,?,?,?,?)",
			eventID, "job-1:benchmark", i, "tool_call", i, payload,
		); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if _, err := tx.Exec(
			"INSERT INTO session_event_search_projection(event_id,session_id,kind,payload) VALUES (?,?,?,?)",
			eventID, "job-1:benchmark", "tool_call", payload,
		); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}

func createBenchmarkSchema(db *sql.DB) error {
	statements := []string{
		`CREATE TABLE session_events (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
			kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
		)`,
		`CREATE TABLE session_event_search_projection (
			rowid INTEGER PRIMARY KEY, event_id TEXT NOT NULL UNIQUE,
			session_id TEXT NOT NULL, kind TEXT NOT NULL, payload TEXT NOT NULL
		)`,
		`CREATE VIRTUAL TABLE session_event_search_fts USING fts5(
			session_id UNINDEXED, kind UNINDEXED, payload,
			content='session_event_search_projection', content_rowid='rowid',
			tokenize='trigram'
		)`,
		`CREATE TRIGGER session_event_search_projection_ai
			AFTER INSERT ON session_event_search_projection BEGIN
			INSERT INTO session_event_search_fts(rowid,session_id,kind,payload)
			VALUES(new.rowid,new.session_id,new.kind,new.payload);
		END`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}
	return nil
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
