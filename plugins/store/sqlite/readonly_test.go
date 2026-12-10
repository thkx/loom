package sqlite

import (
	"path/filepath"
	"testing"
)

func TestOpenReadOnlyRequiresExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if _, err := OpenReadOnly(path); err == nil {
		t.Fatal("expected missing database to fail without creating a file")
	}
	if _, err := OpenReadOnly(":memory:"); err == nil {
		t.Fatal("expected in-memory database to be rejected")
	}
}

func TestOpenReadOnlyDoesNotAllowWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "readonly.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("create database: %v", err)
	}
	if err := store.Close(); err != nil {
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
