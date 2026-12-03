package sqlite

import (
	"crypto/sha256"
	"database/sql"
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

// artifactBenchmarkPayloads creates deterministic, representative payload shapes.
// These are synthetic fixtures for relative storage/encoding measurements, not
// substitutes for measuring real project artifacts before selecting a limit.
func artifactBenchmarkPayloads() map[string][]byte {
	payloads := make(map[string][]byte)
	for _, size := range []int{16 << 10, 256 << 10, 1 << 20} {
		payloads[fmt.Sprintf("source-%dKiB", size/1024)] = []byte(strings.Repeat(
			"package example\n\nfunc Process(input string) (string, error) {\n\treturn input, nil\n}\n", (size/96)+1,
		))[:size]
		payloads[fmt.Sprintf("patch-%dKiB", size/1024)] = []byte(strings.Repeat(
			"diff --git a/file.go b/file.go\n--- a/file.go\n+++ b/file.go\n@@ -1,2 +1,3 @@\n+// benchmark fixture\n", (size/100)+1,
		))[:size]
		payloads[fmt.Sprintf("report-%dKiB", size/1024)] = []byte(strings.Repeat(
			"{\"suite\":\"unit\",\"test\":\"TestExample\",\"status\":\"passed\"}\n", (size/60)+1,
		))[:size]
		binary := make([]byte, size)
		rand.New(rand.NewSource(int64(size))).Read(binary)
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
		store.Close()
		b.Fatalf("create benchmark table: %v", err)
	}
	return store, path
}

func reportArtifactDatabaseSize(b *testing.B, dbPath string) {
	b.Helper()
	b.StopTimer()
	for _, suffix := range []string{"", "-wal"} {
		info, err := os.Stat(dbPath + suffix)
		if err == nil {
			b.ReportMetric(float64(info.Size()), strings.TrimPrefix(suffix, "-")+"file-B")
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
				_, err = tx.Exec("INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)",
					fmt.Sprintf("artifact-%d", i), digest[:], payload)
				if err != nil {
					tx.Rollback()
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
			record := artifactBenchmarkRecord{ID: "artifact", SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Content: payload}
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

// Keep database/sql imported explicitly in this benchmark file so future
// transaction benchmark variants can share the same helper without changing
// production package dependencies.
var _ *sql.DB
