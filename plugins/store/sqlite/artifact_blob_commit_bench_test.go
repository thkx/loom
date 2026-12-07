package sqlite

import (
	"crypto/sha256"
	"fmt"
	"math/rand"
	"os"
	"testing"
)

// BenchmarkArtifactBlobSQLiteAggregateWriteCommit measures a bounded,
// multi-BLOB SQLite transaction that commits successfully. Existing row IDs
// are updated on each iteration so benchmark calibration does not grow the
// database without bound. WAL size is sampled immediately after each commit;
// this is not a measurement of the transient in-transaction WAL peak.
func BenchmarkArtifactBlobSQLiteAggregateWriteCommit(b *testing.B) {
	for _, count := range []int{4, 16} {
		const payloadSize = 16 << 20
		b.Run(fmt.Sprintf("%d-blobs-%dMiB-each", count, payloadSize>>20), func(b *testing.B) {
			store, path := openArtifactBenchmarkStore(b)
			defer store.Close()

			payloads := make([][]byte, count)
			digests := make([][sha256.Size]byte, count)
			for i := range payloads {
				payloads[i] = make([]byte, payloadSize)
				if _, err := rand.New(rand.NewSource(int64(i + count))).Read(payloads[i]); err != nil {
					b.Fatal(err)
				}
				digests[i] = sha256.Sum256(payloads[i])
			}

			totalBytes := int64(count * payloadSize)
			b.SetBytes(totalBytes)
			b.ReportMetric(float64(count), "blobs/op")
			b.ReportMetric(float64(totalBytes), "payload-B/op")
			b.ReportAllocs()
			b.ResetTimer()

			var maxWALBytes int64
			for i := 0; i < b.N; i++ {
				tx, err := store.DB.Begin()
				if err != nil {
					b.Fatal(err)
				}
				for blob := range payloads {
					if _, err := tx.Exec(
						"INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET sha256=excluded.sha256, content=excluded.content",
						fmt.Sprintf("commit-%02d", blob), digests[blob][:], payloads[blob],
					); err != nil {
						_ = tx.Rollback()
						b.Fatalf("write blob %d: %v", blob, err)
					}
				}
				if err := tx.Commit(); err != nil {
					b.Fatalf("commit aggregate blob transaction: %v", err)
				}
				if info, err := os.Stat(path + "-wal"); err == nil {
					if size := info.Size(); size > maxWALBytes {
						maxWALBytes = size
					}
				} else if !os.IsNotExist(err) {
					b.Fatalf("stat WAL after commit: %v", err)
				}
			}

			b.StopTimer()
			var rows int
			if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_bench").Scan(&rows); err != nil {
				b.Fatalf("count rows after commit: %v", err)
			}
			if rows != count {
				b.Fatalf("committed %d rows, want %d", rows, count)
			}
			for blob := range payloads {
				var gotDigest []byte
				if err := store.DB.QueryRow(
					"SELECT sha256 FROM artifact_bench WHERE id=?",
					fmt.Sprintf("commit-%02d", blob),
				).Scan(&gotDigest); err != nil {
					b.Fatalf("read committed blob digest %d: %v", blob, err)
				}
				if string(gotDigest) != string(digests[blob][:]) {
					b.Fatalf("committed blob %d digest mismatch", blob)
				}
			}
			b.ReportMetric(float64(maxWALBytes), "max-wal-file-after-commit-B")
			reportArtifactDatabaseSize(b, store, path)
		})
	}
}
