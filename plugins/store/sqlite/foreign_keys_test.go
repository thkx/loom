package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenEnablesForeignKeyEnforcement(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "foreign-keys.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// Open currently limits the production pool to one connection. Expand it
	// here and hold several connections simultaneously so database/sql cannot
	// satisfy every check by reusing the same underlying SQLite connection.
	store.DB.SetMaxOpenConns(4)
	connections := make([]*sql.Conn, 0, 4)
	defer func() {
		for _, conn := range connections {
			_ = conn.Close()
		}
	}()
	for i := 0; i < 4; i++ {
		conn, err := store.DB.Conn(context.Background())
		if err != nil {
			t.Fatalf("acquire connection %d: %v", i, err)
		}
		connections = append(connections, conn)
	}
	for i, conn := range connections {
		var enabled int
		if err := conn.QueryRowContext(context.Background(), "PRAGMA foreign_keys").Scan(&enabled); err != nil {
			t.Fatalf("read foreign_keys pragma on connection %d: %v", i, err)
		}
		if enabled != 1 {
			t.Fatalf("foreign key enforcement is disabled on connection %d (PRAGMA foreign_keys=%d)", i, enabled)
		}
	}
	for _, conn := range connections {
		if err := conn.Close(); err != nil {
			t.Fatalf("release pooled connection: %v", err)
		}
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
