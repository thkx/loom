package vaultpoc

import (
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	sqlite "gosqlite.org"
	"gosqlite.org/vfs/vault"
)

type benchmarkSQLDB interface {
	Begin() (*sql.Tx, error)
	Exec(string, ...any) (sql.Result, error)
	QueryRow(string, ...any) *sql.Row
}

func BenchmarkAppendEventGosqlitePlainRollbackJournal(b *testing.B) {
	db, err := sqlite.Open(sqlite.Config{
		Path:         filepath.Join(b.TempDir(), "gosqlite-plain.db"),
		MaxOpenConns: 1,
		Pragmas:      sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	benchmarkAppendEvent(b, db, "NORMAL")
}

func BenchmarkAppendEventGosqlitePlainRollbackJournalFullSync(b *testing.B) {
	db, err := sqlite.Open(sqlite.Config{
		Path:         filepath.Join(b.TempDir(), "gosqlite-plain-full.db"),
		MaxOpenConns: 1,
		Pragmas:      sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	benchmarkAppendEvent(b, db, "FULL")
}

func BenchmarkAppendEventVaultEncryptedRollbackJournal(b *testing.B) {
	key := randomBenchmarkKey(b)
	db, err := vault.Open(sqlite.Config{
		Path:         filepath.Join(b.TempDir(), "vault-encrypted.db"),
		MaxOpenConns: 1,
		Pragmas:      sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
	}, vault.Options{Key: key})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	benchmarkAppendEvent(b, db, "NORMAL")
}

func BenchmarkAppendEventVaultAuthenticatedRollbackJournal(b *testing.B) {
	key := randomBenchmarkKey(b)
	db, err := vault.Open(sqlite.Config{
		Path:         filepath.Join(b.TempDir(), "vault-authenticated.db"),
		MaxOpenConns: 1,
		Pragmas:      sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	benchmarkAppendEvent(b, db, "NORMAL")
}

func BenchmarkAppendEventVaultAuthenticatedRollbackJournalFullSync(b *testing.B) {
	key := randomBenchmarkKey(b)
	db, err := vault.Open(sqlite.Config{
		Path:         filepath.Join(b.TempDir(), "vault-authenticated-full.db"),
		MaxOpenConns: 1,
		Pragmas:      sqlite.Pragmas{JournalMode: sqlite.JournalDelete},
	}, vault.Options{Key: key, Authenticate: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	benchmarkAppendEvent(b, db, "FULL")
}

func randomBenchmarkKey(b *testing.B) []byte {
	b.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		b.Fatal(err)
	}
	return key
}

func benchmarkAppendEvent(b *testing.B, db benchmarkSQLDB, synchronous string) {
	b.Helper()
	if _, err := db.Exec("PRAGMA synchronous=" + synchronous); err != nil {
		b.Fatal(err)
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
	if err := createVaultBenchmarkSchema(db); err != nil {
		b.Fatal(err)
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		b.Fatal(err)
	}
	if journalMode != "delete" {
		b.Fatalf("journal_mode=%q, want delete", journalMode)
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

func createVaultBenchmarkSchema(db benchmarkSQLDB) error {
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
