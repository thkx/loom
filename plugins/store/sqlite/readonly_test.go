package sqlite

import (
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
