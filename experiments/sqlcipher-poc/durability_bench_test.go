package sqlcipherpoc

import (
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"sync"
	"testing"

	sqlcipher "github.com/0xCarbon/go-sqlite3"
)

var fullPlainOnce sync.Once
var fullEncryptedOnce sync.Once

func BenchmarkSQLCipherAppendEventPlainWALFullSync(b *testing.B) {
	benchmarkSQLCipherAppendEventFullSync(b, "loom-sqlcipher-bench-plain-full", nil, &fullPlainOnce)
}

func BenchmarkSQLCipherAppendEventEncryptedWALFullSync(b *testing.B) {
	key, err := hex.DecodeString(testKeyHex)
	if err != nil {
		b.Fatal(err)
	}
	benchmarkSQLCipherAppendEventFullSync(b, "loom-sqlcipher-bench-keyed-full", key, &fullEncryptedOnce)
}

func benchmarkSQLCipherAppendEventFullSync(b *testing.B, name string, key []byte, once *sync.Once) {
	b.Helper()
	once.Do(func() {
		driver := &sqlcipher.SQLiteDriver{}
		if key != nil {
			driver.EncryptionKeyBytes = key
		}
		sql.Register(name, driver)
	})

	db, err := sql.Open(name, filepath.Join(b.TempDir(), "benchmark.db"))
	if err != nil {
		b.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	b.Cleanup(func() { _ = db.Close() })

	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		b.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA synchronous=FULL"); err != nil {
		b.Fatal(err)
	}
	var synchronous int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		b.Fatal(err)
	}
	if synchronous != 2 {
		b.Fatalf("synchronous=%d, want FULL (2)", synchronous)
	}
	if err := createBenchmarkSchema(db); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		eventID := "event-" + hex.EncodeToString([]byte{byte(i >> 8), byte(i)})
		payload := "RAW-RAG full synchronous durability benchmark event"
		if _, err := tx.Exec(
			"INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES (?,?,?,?,?,?)",
			eventID, "job-1:benchmark", i, "tool_call", i, payload,
		); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if _, err := tx.Exec(
			"INSERT INTO session_event_search_projection(event_id,session_id,kind,payload) VALUES (?,?,?,?)",
			eventID, "job-1:benchmark", "tool_call", payload,
		); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}
