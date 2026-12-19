package sqlite

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpenKeepsSQLiteDatabaseOwnerOnlyAndCreatesWALSidecars(t *testing.T) {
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

	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat SQLite database %s: %v", dbPath, err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("SQLite database permissions = %04o, want 0600", got)
	}

	// SQLite creates WAL/SHM sidecars at runtime. Their modes currently follow
	// the process umask (0644 under the default CI umask); Open does not claim
	// these sidecars are owner-only. Their containing directory must therefore
	// be private when the database stores sensitive raw session data.
	for _, path := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("stat SQLite sidecar %s: %v", path, err)
		}
	}
}
