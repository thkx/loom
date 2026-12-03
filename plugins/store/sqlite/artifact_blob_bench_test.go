package sqlite

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func openArtifactBenchmarkStore(b *testing.B) (*Store, string) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "artifact-bench.db")
	store, err := Open(path)
	if err != nil {
		b.Fatalf("open benchmark store: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TABLE artifact_bench (
		id TEXT PRIMARY KEY,
		sha256 BLOB NOT NULL,
		content BLOB NOT NULL
	)`); err != nil {
		_ = store.Close()
		b.Fatalf("create benchmark table: %v", err)
	}
	return store, path
}

func reportArtifactDatabaseSize(b *testing.B, dbPath string) {
	b.Helper()
	b.StopTimer()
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
	for name, payload := range artifactBenchmarkPayloads() {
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
			reportArtifactDatabaseSize(b, path)
		})
	}
}

func BenchmarkArtifactBlobSQLiteRead(b *testing.B) {
	for name, payload := range artifactBenchmarkPayloads() {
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
			reportArtifactDatabaseSize(b, path)
		})
	}
}

func BenchmarkArtifactBlobJSONLBase64(b *testing.B) {
	for name, payload := range artifactBenchmarkPayloads() {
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
