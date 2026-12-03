package vaultpoc

import (
	"bytes"
	"crypto/rand"
	"os"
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
		`CREATE TABLE projection (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)`,
		`CREATE VIRTUAL TABLE projection_fts USING fts5(
			payload, content='projection', content_rowid='id', tokenize='trigram'
		)`,
		`CREATE TRIGGER projection_ai AFTER INSERT ON projection BEGIN
			INSERT INTO projection_fts(rowid, payload) VALUES (new.id, new.payload);
		END`,
		`CREATE TRIGGER projection_ad AFTER DELETE ON projection BEGIN
			INSERT INTO projection_fts(projection_fts, rowid, payload)
			VALUES ('delete', old.id, old.payload);
		END`,
	}
	for _, stmt := range schema {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("create FTS5 external-content schema: %v", err)
		}
	}
	if _, err := db.Exec("INSERT INTO projection(payload) VALUES (?)", sentinel); err != nil {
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
	if err := db.Close(); err != nil {
		t.Fatalf("close encrypted vault: %v", err)
	}

	assertNoPlaintext(t, dir)

	reopened, err := vault.Open(sqlite.Config{Path: path, MaxOpenConns: 1}, opts)
	if err != nil {
		t.Fatalf("reopen encrypted vault: %v", err)
	}
	var got string
	if err := reopened.QueryRow("SELECT payload FROM projection WHERE id=1").Scan(&got); err != nil {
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
	if _, err := db.Exec("INSERT INTO evidence(body) VALUES (?)", sentinel); err != nil {
		_ = db.Close()
		t.Fatal(err)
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
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)/2] ^= 0x5a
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
