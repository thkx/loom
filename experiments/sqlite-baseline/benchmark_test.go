package baseline

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func BenchmarkAppendEventWAL(b *testing.B) {
	benchmarkAppendEvent(b, "WAL", "NORMAL")
}

func BenchmarkAppendEventRollbackJournal(b *testing.B) {
	benchmarkAppendEvent(b, "DELETE", "NORMAL")
}

func BenchmarkAppendEventWALFullSync(b *testing.B) {
	benchmarkAppendEvent(b, "WAL", "FULL")
}

func BenchmarkAppendEventRollbackJournalFullSync(b *testing.B) {
	benchmarkAppendEvent(b, "DELETE", "FULL")
}

func benchmarkAppendEvent(b *testing.B, journalMode, synchronous string) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "baseline.db")
	dsn := "file:" + path + "?_pragma=journal_mode(" + journalMode + ")&_pragma=busy_timeout(5000)&_pragma=synchronous(" + synchronous + ")"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		b.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	b.Cleanup(func() { _ = db.Close() })

	if err := createBenchmarkSchema(db); err != nil {
		b.Fatal(err)
	}
	var actualMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&actualMode); err != nil {
		b.Fatal(err)
	}
	if !strings.EqualFold(actualMode, journalMode) {
		b.Fatalf("journal_mode=%q, want %q", actualMode, journalMode)
	}
	var actualSync int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&actualSync); err != nil {
		b.Fatal(err)
	}
	expectedSync := 1
	if synchronous == "FULL" {
		expectedSync = 2
	}
	if actualSync != expectedSync {
		b.Fatalf("synchronous=%d, want %s (%d)", actualSync, synchronous, expectedSync)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		eventID := "event-" + strconv.Itoa(i)
		sessionID := "job-1:benchmark"
		payload := "PostgreSQL connection pool benchmark event " + strconv.Itoa(i)
		if _, err := tx.Exec(
			"INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES (?,?,?,?,?,?)",
			eventID, sessionID, i, "tool_call", i, payload,
		); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if _, err := tx.Exec(
			"INSERT INTO session_event_search_projection(event_id,session_id,kind,payload) VALUES (?,?,?,?)",
			eventID, sessionID, "tool_call", payload,
		); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}

func createBenchmarkSchema(db *sql.DB) error {
	statements := []string{
		`CREATE TABLE session_events (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
			kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
		)`,
		`CREATE TABLE session_event_search_projection (
			rowid INTEGER PRIMARY KEY, event_id TEXT NOT NULL UNIQUE,
			session_id TEXT NOT NULL, kind TEXT NOT NULL, payload TEXT NOT NULL
		)`,
		`CREATE VIRTUAL TABLE session_event_search_fts USING fts5(
			session_id UNINDEXED, kind UNINDEXED, payload,
			content='session_event_search_projection', content_rowid='rowid',
			tokenize='trigram'
		)`,
		`CREATE TRIGGER session_event_search_projection_ai
			AFTER INSERT ON session_event_search_projection BEGIN
			INSERT INTO session_event_search_fts(rowid,session_id,kind,payload)
			VALUES(new.rowid,new.session_id,new.kind,new.payload);
		END`,
		`CREATE TRIGGER session_event_search_projection_ad
			AFTER DELETE ON session_event_search_projection BEGIN
			INSERT INTO session_event_search_fts(session_event_search_fts,rowid,session_id,kind,payload)
			VALUES('delete',old.rowid,old.session_id,old.kind,old.payload);
		END`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}
