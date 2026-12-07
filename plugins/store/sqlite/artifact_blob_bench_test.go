package sqlite

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

type artifactBenchmarkRecord struct {
	ID      string `json:"id"`
	SHA256  string `json:"sha256"`
	Content []byte `json:"content"`
}

// repeatArtifactText creates an exact-size text fixture without relying on
// assumptions about the length of the repeated pattern.
func repeatArtifactText(pattern string, size int) []byte {
	repeats := (size + len(pattern) - 1) / len(pattern)
	return []byte(strings.Repeat(pattern, repeats))[:size]
}

// artifactBenchmarkPayloads creates deterministic synthetic payload shapes.
// These are for relative measurements, not a substitute for real artifacts.
func artifactBenchmarkPayloads() map[string][]byte {
	payloads := make(map[string][]byte)
	for _, size := range []int{16 << 10, 256 << 10, 1 << 20} {
		payloads[fmt.Sprintf("source-%dKiB", size/1024)] = repeatArtifactText(
			"package example\n\nfunc Process(input string) (string, error) {\n\treturn input, nil\n}\n", size)
		payloads[fmt.Sprintf("patch-%dKiB", size/1024)] = repeatArtifactText(
			"diff --git a/file.go b/file.go\n--- a/file.go\n+++ b/file.go\n@@ -1,2 +1,3 @@\n+// benchmark fixture\n", size)
		payloads[fmt.Sprintf("report-%dKiB", size/1024)] = repeatArtifactText(
			"{\"suite\":\"unit\",\"test\":\"TestExample\",\"status\":\"passed\"}\n", size)
		binary := make([]byte, size)
		_, _ = rand.New(rand.NewSource(int64(size))).Read(binary)
		payloads[fmt.Sprintf("binary-%dKiB", size/1024)] = binary
	}
	return payloads
}

func sortedArtifactBenchmarkPayloadNames(payloads map[string][]byte) []string {
	names := make([]string, 0, len(payloads))
	for name := range payloads {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func openArtifactBenchmarkStore(b *testing.B) (*Store, string) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "artifact-bench.db")
	store, err := Open(path)
	if err != nil {
		b.Fatalf("open benchmark store: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE artifact_bench (
		id TEXT PRIMARY KEY,
		sha256 BLOB NOT NULL,
		content BLOB NOT NULL
	)`); err != nil {
		_ = store.Close()
		b.Fatalf("create benchmark table: %v", err)
	}
	return store, path
}

func reportArtifactDatabaseSize(b *testing.B, store *Store, dbPath string) {
	b.Helper()
	b.StopTimer()
	var busy, logFrames, checkpointedFrames int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		b.Fatalf("checkpoint benchmark database before measuring size: %v", err)
	}
	if busy != 0 {
		b.Fatalf("WAL checkpoint remained busy: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}
	for _, item := range []struct{ suffix, metric string }{
		{"", "db-file-B"},
		{"-wal", "wal-file-B"},
	} {
		if info, err := os.Stat(dbPath + item.suffix); err == nil {
			b.ReportMetric(float64(info.Size()), item.metric)
		}
	}
}

func BenchmarkArtifactBlobSQLiteWrite(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			store, path := openArtifactBenchmarkStore(b)
			defer store.Close()
			digest := sha256.Sum256(payload)
			b.SetBytes(int64(len(payload)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tx, err := store.DB.Begin()
				if err != nil {
					b.Fatal(err)
				}
				// Reuse a bounded row so benchmark calibration (b.N) does not
				// create an unbounded database proportional to the benchmark duration.
				// This measures repeated BLOB write cost, not archive growth.
				_, err = tx.Exec(`INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)
					ON CONFLICT(id) DO UPDATE SET sha256=excluded.sha256, content=excluded.content`,
					"artifact", digest[:], payload)
				if err != nil {
					_ = tx.Rollback()
					b.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					b.Fatal(err)
				}
			}
			reportArtifactDatabaseSize(b, store, path)
		})
	}
}
func BenchmarkArtifactBlobSQLiteRead(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			store, path := openArtifactBenchmarkStore(b)
			defer store.Close()
			digest := sha256.Sum256(payload)
			if _, err := store.DB.Exec("INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)",
				"artifact", digest[:], payload); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(payload)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var got []byte
				if err := store.DB.QueryRow("SELECT content FROM artifact_bench WHERE id=?", "artifact").Scan(&got); err != nil {
					b.Fatal(err)
				}
				if len(got) != len(payload) {
					b.Fatalf("read %d bytes, want %d", len(got), len(payload))
				}
			}
			reportArtifactDatabaseSize(b, store, path)
		})
	}
}
func BenchmarkArtifactBlobJSONLBase64(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			record := artifactBenchmarkRecord{
				ID: "artifact", SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Content: payload,
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := json.Marshal(record); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkArtifactBlobSQLiteCorpusFootprint keeps a fixed set of distinct
// payloads in SQLite and reports the resulting database/WAL footprint. Repeated
// iterations upsert the same content-addressed rows, so calibration does not
// grow the database. This is a payload-only fixture, not the proposed
// production artifact/reference schema or a filesystem-CAS comparison.
func BenchmarkArtifactBlobSQLiteCorpusFootprint(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	names := sortedArtifactBenchmarkPayloadNames(payloads)

	store, path := openArtifactBenchmarkStore(b)
	defer store.Close()
	if _, err := store.DB.Exec(`CREATE TABLE artifact_corpus (
		sha256 BLOB PRIMARY KEY,
		content BLOB NOT NULL
	)`); err != nil {
		b.Fatalf("create corpus table: %v", err)
	}

	var logicalBytes int64
	for _, name := range names {
		logicalBytes += int64(len(payloads[name]))
	}
	b.SetBytes(logicalBytes)
	b.ReportMetric(float64(len(names)), "unique-blobs")
	b.ReportMetric(float64(logicalBytes), "logical-corpus-B")
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		tx, err := store.DB.Begin()
		if err != nil {
			b.Fatal(err)
		}
		for _, name := range names {
			payload := payloads[name]
			digest := sha256.Sum256(payload)
			if _, err := tx.Exec(`INSERT INTO artifact_corpus(sha256, content) VALUES(?,?)
				ON CONFLICT(sha256) DO UPDATE SET content=excluded.content`, digest[:], payload); err != nil {
				_ = tx.Rollback()
				b.Fatalf("write corpus item %q: %v", name, err)
			}
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}

	b.StopTimer()
	var storedBlobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_corpus").Scan(&storedBlobs); err != nil {
		b.Fatalf("count stored corpus blobs: %v", err)
	}
	if storedBlobs != len(names) {
		b.Fatalf("stored %d unique blobs, want %d", storedBlobs, len(names))
	}
	b.ReportMetric(float64(storedBlobs), "stored-blobs")
	reportArtifactDatabaseSize(b, store, path)
}
func openArtifactCASBenchmarkDB(b *testing.B, synchronous string) (*sql.DB, string) {
	b.Helper()
	if synchronous != "NORMAL" && synchronous != "FULL" {
		b.Fatalf("unsupported SQLite synchronous mode %q", synchronous)
	}
	path := filepath.Join(b.TempDir(), "artifact-cas.db")
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(" + synchronous + ")&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		b.Fatalf("open isolated SQLite CAS benchmark database: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE artifact_cas (
		sha256 BLOB PRIMARY KEY,
		content BLOB NOT NULL
	)`); err != nil {
		_ = db.Close()
		b.Fatalf("create isolated CAS benchmark table: %v", err)
	}
	return db, path
}

func reportArtifactCASDatabaseSize(b *testing.B, db *sql.DB, dbPath string) {
	b.Helper()
	b.StopTimer()
	var busy, logFrames, checkpointedFrames int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		b.Fatalf("checkpoint isolated CAS database before measuring size: %v", err)
	}
	if busy != 0 {
		b.Fatalf("WAL checkpoint remained busy: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}
	for _, item := range []struct{ suffix, metric string }{
		{"", "db-file-B"},
		{"-wal", "wal-file-B"},
	} {
		if info, err := os.Stat(dbPath + item.suffix); err == nil {
			b.ReportMetric(float64(info.Size()), item.metric)
		}
	}
}

func BenchmarkArtifactBlobCASWrite(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			for _, synchronous := range []string{"NORMAL", "FULL"} {
				b.Run("sqlite-"+strings.ToLower(synchronous), func(b *testing.B) {
					db, _ := openArtifactCASBenchmarkDB(b, synchronous)
					defer db.Close()
					b.SetBytes(int64(len(payload)))
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						content := append([]byte(nil), payload...)
						binary.BigEndian.PutUint64(content[:8], uint64(i))
						digest := sha256.Sum256(content)
						tx, err := db.Begin()
						if err != nil {
							b.Fatal(err)
						}
						if _, err := tx.Exec("INSERT INTO artifact_cas(sha256, content) VALUES(?,?)", digest[:], content); err != nil {
							_ = tx.Rollback()
							b.Fatal(err)
						}
						if err := tx.Commit(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
			b.Run("filesystem-cas-fsync", func(b *testing.B) {
				root := filepath.Join(b.TempDir(), "cas")
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					content := append([]byte(nil), payload...)
					binary.BigEndian.PutUint64(content[:8], uint64(i))
					if err := writeArtifactCASFile(root, content); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

// BenchmarkArtifactBlobCASRead compares verified reads of identical immutable
// payloads. Both paths materialize the payload and recompute SHA-256.
func BenchmarkArtifactBlobCASRead(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			b.Run("sqlite-normal", func(b *testing.B) {
				db, _ := openArtifactCASBenchmarkDB(b, "NORMAL")
				defer db.Close()
				digest := sha256.Sum256(payload)
				if _, err := db.Exec("INSERT INTO artifact_cas(sha256, content) VALUES(?,?)", digest[:], payload); err != nil {
					b.Fatal(err)
				}
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var got []byte
					if err := db.QueryRow("SELECT content FROM artifact_cas WHERE sha256=?", digest[:]).Scan(&got); err != nil {
						b.Fatal(err)
					}
					actual := sha256.Sum256(got)
					if actual != digest {
						b.Fatal("SQLite CAS SHA-256 mismatch")
					}
				}
			})
			b.Run("filesystem-cas", func(b *testing.B) {
				root := filepath.Join(b.TempDir(), "cas")
				if err := writeArtifactCASFile(root, payload); err != nil {
					b.Fatal(err)
				}
				path, err := artifactCASPath(root, payload)
				if err != nil {
					b.Fatal(err)
				}
				expected := sha256.Sum256(payload)
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					got, err := os.ReadFile(path)
					if err != nil {
						b.Fatal(err)
					}
					actual := sha256.Sum256(got)
					if actual != expected {
						b.Fatal("filesystem CAS SHA-256 mismatch")
					}
				}
			})
		})
	}
}

// BenchmarkArtifactBlobCASCorpusFootprint stores the same 12 unique synthetic
// blobs in both backends. SQLite is checkpointed before measuring its DB file;
// filesystem metrics sum immutable payload file lengths (not allocated blocks,
// directory metadata, or filesystem journal space).
func BenchmarkArtifactBlobCASCorpusFootprint(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	names := sortedArtifactBenchmarkPayloadNames(payloads)
	var logicalBytes int64
	for _, name := range names {
		logicalBytes += int64(len(payloads[name]))
	}
	b.ReportMetric(float64(len(names)), "unique-blobs")
	b.ReportMetric(float64(logicalBytes), "logical-corpus-B")

	b.Run("sqlite-full", func(b *testing.B) {
		db, path := openArtifactCASBenchmarkDB(b, "NORMAL")
		defer db.Close()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			for _, name := range names {
				payload := payloads[name]
				digest := sha256.Sum256(payload)
				if _, err := tx.Exec("INSERT INTO artifact_cas(sha256, content) VALUES(?,?) ON CONFLICT(sha256) DO NOTHING", digest[:], payload); err != nil {
					_ = tx.Rollback()
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
		}
		reportArtifactDatabaseSize(b, store, path)
	})

	b.Run("filesystem-cas-fsync", func(b *testing.B) {
		root := filepath.Join(b.TempDir(), "cas")
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for _, name := range names {
				if err := writeArtifactCASFile(root, payloads[name]); err != nil {
					b.Fatal(err)
				}
			}
		}
		b.StopTimer()
		var fileBytes int64
		var fileCount int
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			fileCount++
			fileBytes += info.Size()
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
		if fileCount != len(names) || fileBytes != logicalBytes {
			b.Fatalf("CAS corpus mismatch: files=%d bytes=%d, want files=%d bytes=%d", fileCount, fileBytes, len(names), logicalBytes)
		}
		b.ReportMetric(float64(fileCount), "cas-files")
		b.ReportMetric(float64(fileBytes), "cas-file-B")
	})
}
