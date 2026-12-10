package sqlite

import (
	"database/sql"
	"fmt"
	"strings"
)

// OpenReadOnly opens an existing SQLite database without running schema setup,
// migrations, chmod, or any write-capable initialization. It is intended for
// inspection/export paths that must not create or mutate the database.
func OpenReadOnly(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.HasPrefix(path, "file:") {
		return nil, fmt.Errorf("read-only SQLite access requires an existing file path")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open SQLite database read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open existing SQLite database read-only: %w", err)
	}
	return &Store{DB: db}, nil
}
