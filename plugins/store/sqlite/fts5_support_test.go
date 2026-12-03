package sqlite

import (
	"database/sql"
	"testing"
)

func TestSQLiteBuildIncludesFTS5(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory SQLite: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec("CREATE VIRTUAL TABLE memory_fts_probe USING fts5(content, tokenize='trigram')"); err != nil {
		t.Fatalf("SQLite build must include FTS5 before RAW-RAG indexing can be implemented: %v", err)
	}
	if _, err := db.Exec("INSERT INTO memory_fts_probe(content) VALUES(?)", "workspace engineering memory"); err != nil {
		t.Fatalf("insert FTS5 probe row: %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM memory_fts_probe WHERE memory_fts_probe MATCH ?", "workspace").Scan(&count); err != nil {
		t.Fatalf("query FTS5 probe: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected FTS5 to find the probe row, got %d", count)
	}
}
