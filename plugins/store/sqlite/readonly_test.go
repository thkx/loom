package sqlite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenReadOnlyRequiresExistingRegularFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.db")
	if _, err := OpenReadOnly(missing); err == nil {
		t.Fatal("expected missing database to fail without creating a file")
	}
	if _, err := OpenReadOnly(":memory:"); err == nil {
		t.Fatal("expected in-memory database to be rejected")
	}
	dir := t.TempDir()
	if _, err := OpenReadOnly(dir); err == nil {
		t.Fatal("expected directory path to be rejected")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("read-only open unexpectedly created database: %v", err)
	}
}

func TestOpenReadOnlyDoesNotAllowWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "readonly.db")
	writable, err := Open(path)
	if err != nil {
		t.Fatalf("create database: %v", err)
	}
	if err := writable.Close(); err != nil {
		t.Fatalf("close writable database: %v", err)
	}

	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("open database read-only: %v", err)
	}
	defer readOnly.Close()
	if err := readOnly.JobStart("must-not-write", "task", "", ""); err == nil {
		t.Fatal("expected write through read-only store to fail")
	}
}

func TestReadOnlyStoreCanCreateConsistentBackupWithoutSourceWrites(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.db")
	writable, err := Open(sourcePath)
	if err != nil {
		t.Fatalf("create source database: %v", err)
	}
	if err := writable.JobStart("backup-readonly", "snapshot source", "workspace-a", dir); err != nil {
		t.Fatalf("seed source database: %v", err)
	}
	if err := writable.Close(); err != nil {
		t.Fatalf("close source database: %v", err)
	}
	before, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source before backup: %v", err)
	}

	source, err := OpenReadOnly(sourcePath)
	if err != nil {
		t.Fatalf("open source read-only: %v", err)
	}
	backupPath := filepath.Join(dir, "snapshot.db")
	if err := source.BackupTo(context.Background(), backupPath); err != nil {
		_ = source.Close()
		t.Fatalf("backup from read-only source: %v", err)
	}
	if err := source.Close(); err != nil {
		t.Fatalf("close read-only source: %v", err)
	}
	after, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source after backup: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("online backup from read-only source changed the main database file")
	}

	snapshot, err := OpenReadOnly(backupPath)
	if err != nil {
		t.Fatalf("open read-only snapshot: %v", err)
	}
	defer snapshot.Close()
	var jobs int
	if err := snapshot.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id='backup-readonly'").Scan(&jobs); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if jobs != 1 {
		t.Fatalf("snapshot lost source Job: got %d", jobs)
	}
}
