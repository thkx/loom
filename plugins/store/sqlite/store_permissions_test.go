package sqlite

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpenKeepsSQLiteDatabaseAndWALSidecarsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows permissions are governed by inherited ACLs")
	}

	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.DB.Exec(`INSERT INTO jobs(id,task,status,workspace_id,workspace_path,created_at)
		VALUES('permission-check','permission check','done','workspace','/workspace',1)`); err != nil {
		t.Fatalf("write database to create WAL sidecars: %v", err)
	}

	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat SQLite file %s: %v", path, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("SQLite file %s permissions = %04o, want 0600", path, got)
		}
	}
}
