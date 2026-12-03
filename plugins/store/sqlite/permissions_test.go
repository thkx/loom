package sqlite

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpenRestrictsDatabaseFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file access is governed by ACLs")
	}
	path := filepath.Join(t.TempDir(), "private.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat database: %v", err)
	}
	if got := info.Mode().Perm() & 0o077; got != 0 {
		t.Fatalf("database permissions expose data to group/other users: mode=%#o", info.Mode().Perm())
	}
}
