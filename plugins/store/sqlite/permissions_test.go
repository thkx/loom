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
	if err := store.JobStart("permission-check", "permission check", "workspace", t.TempDir()); err != nil {
		t.Fatalf("write database: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(path + suffix)
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		if err != nil {
			t.Fatalf("stat database%s: %v", suffix, err)
		}
		if got := info.Mode().Perm() & 0o077; got != 0 {
			t.Errorf("database%s permissions expose data to group/other users: mode=%#o", suffix, info.Mode().Perm())
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
}

func TestSecureSQLiteFilePermissionsRestrictsSidecars(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file access is governed by ACLs")
	}
	path := filepath.Join(t.TempDir(), "private.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.WriteFile(path+suffix, []byte("sensitive"), 0o644); err != nil {
			t.Fatalf("create %s: %v", suffix, err)
		}
	}
	if err := secureSQLiteFilePermissions(path, false); err != nil {
		t.Fatalf("secure SQLite files: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(path + suffix)
		if err != nil {
			t.Fatalf("stat %s: %v", suffix, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s mode = %#o, want 0600", suffix, got)
		}
	}
}

func TestSecureSQLiteFilePermissionsCreatesPrivateDatabase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file access is governed by ACLs")
	}
	path := filepath.Join(t.TempDir(), "new.db")
	if err := secureSQLiteFilePermissions(path, true); err != nil {
		t.Fatalf("create private SQLite file: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat database: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("database mode = %#o, want 0600", got)
	}
}
