package sqlite

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// OpenReadOnly opens an existing SQLite database without schema setup,
// migrations, chmod, or any write-capable initialization.
func OpenReadOnly(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.HasPrefix(path, "file:") {
		return nil, fmt.Errorf("read-only SQLite access requires an existing file path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat read-only SQLite database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("read-only SQLite database path must be a regular file")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve read-only SQLite database path: %w", err)
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}
	query := url.Values{}
	query.Set("mode", "ro")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "query_only(1)")
	u.RawQuery = query.Encode()

	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite database read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open existing SQLite database read-only: %w", err)
	}
	var queryOnly int
	if err := db.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("verify SQLite query-only mode: %w", err)
	}
	if queryOnly != 1 {
		_ = db.Close()
		return nil, fmt.Errorf("SQLite query-only mode was not enabled")
	}
	return &Store{DB: db}, nil
}
