package sqlite

import (
	"path/filepath"
	"testing"
)

func TestOpenEnablesForeignKeyEnforcement(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "foreign-keys.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	var enabled int
	if err := store.DB.QueryRow("PRAGMA foreign_keys").Scan(&enabled); err != nil {
		t.Fatalf("read foreign_keys pragma: %v", err)
	}
	if enabled != 1 {
		t.Fatalf("foreign key enforcement is disabled (PRAGMA foreign_keys=%d)", enabled)
	}

	if _, err := store.DB.Exec("CREATE TABLE fk_parent (id TEXT PRIMARY KEY)"); err != nil {
		t.Fatalf("create foreign-key parent table: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TABLE fk_child (
		parent_id TEXT NOT NULL REFERENCES fk_parent(id)
	)`); err != nil {
		t.Fatalf("create foreign-key child table: %v", err)
	}
	if _, err := store.DB.Exec("INSERT INTO fk_child(parent_id) VALUES(?)", "missing-parent"); err == nil {
		t.Fatal("expected invalid foreign-key reference to be rejected")
	}
}
