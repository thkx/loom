package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

// BenchmarkValidateMemoryExportScales measures the complete preflight pass
// against disk-backed archives. Each fixture contains jobs, steps, and events
// so all four identity indexes are populated. The largest case reaches the
// one-million-record ceiling (including the header).
func BenchmarkValidateMemoryExportScales(b *testing.B) {
	for _, jobsPerKind := range []int{10_000, 100_000, 333_333} {
		recordCount := 1 + 3*jobsPerKind // header + jobs + steps + events
		b.Run(fmt.Sprintf("records_%d", recordCount), func(b *testing.B) {
			b.StopTimer()
			path, size := writeMemoryImportBenchmarkArchive(b, jobsPerKind)
			file, err := os.Open(path)
			if err != nil {
				b.Fatal(err)
			}
			defer file.Close()

			b.SetBytes(size)
			b.ReportAllocs()
			b.ResetTimer()
			b.StartTimer()
			for i := 0; i < b.N; i++ {
				if _, err := file.Seek(0, io.SeekStart); err != nil {
					b.Fatal(err)
				}
				if _, err := validateMemoryExport(file); err != nil {
					b.Fatalf("validate %d-record archive: %v", recordCount, err)
				}
			}
		})
	}
}

// BenchmarkValidateMemoryExportHeapScales samples retained heap while the
// validator's identity indexes are live. It is separate from the throughput
// benchmark because runtime.MemStats sampling perturbs validation timings.
// The reported value is approximate: sampling every 4096 records can miss
// short-lived peaks and includes runtime overhead beyond the identity maps.
func BenchmarkValidateMemoryExportHeapScales(b *testing.B) {
	for _, jobsPerKind := range []int{10_000, 100_000, 333_333} {
		recordCount := 1 + 3*jobsPerKind
		b.Run(fmt.Sprintf("records_%d", recordCount), func(b *testing.B) {
			b.StopTimer()
			path, size := writeMemoryImportBenchmarkArchive(b, jobsPerKind)
			file, err := os.Open(path)
			if err != nil {
				b.Fatal(err)
			}
			defer file.Close()

			b.SetBytes(size)
			b.ReportAllocs()
			var peakHeapBytes uint64
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				runtime.GC()
				var baseline runtime.MemStats
				runtime.ReadMemStats(&baseline)
				b.StartTimer()

				if _, err := file.Seek(0, io.SeekStart); err != nil {
					b.Fatal(err)
				}
				validatedRecords := 0
				_, err := walkMemoryExport(file, func(memoryExportRecord) error {
					validatedRecords++
					if validatedRecords%4096 == 0 {
						b.StopTimer()
						var current runtime.MemStats
						runtime.ReadMemStats(&current)
						if current.HeapAlloc > baseline.HeapAlloc {
							if delta := current.HeapAlloc - baseline.HeapAlloc; delta > peakHeapBytes {
								peakHeapBytes = delta
							}
						}
						b.StartTimer()
					}
					return nil
				})
				if err != nil {
					b.Fatalf("validate %d-record archive: %v", recordCount, err)
				}
			}
			b.ReportMetric(float64(peakHeapBytes), "peak_heap_sampled_B")
		})
	}
}
func writeMemoryImportBenchmarkArchive(b *testing.B, jobsPerKind int) (string, int64) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "memory-import-benchmark.jsonl")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}

	hasher := sha256.New()
	encoder := json.NewEncoder(io.MultiWriter(file, hasher))
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(memoryExportHeader{
		Type: "header", Version: 3, WorkspaceID: "benchmark-workspace",
		ExportedAt: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		file.Close()
		b.Fatal(err)
	}

	for i := 0; i < jobsPerKind; i++ {
		jobID := fmt.Sprintf("job-%06d", i)
		record := memoryExportRecord{Type: "job", Job: &memoryExportJob{
			ID: jobID, Task: "benchmark task", Status: "done", ExecutionMode: "live",
			WorkspaceID: "benchmark-workspace", CreatedAt: int64(i + 1),
		}}
		if err := encoder.Encode(record); err != nil {
			file.Close()
			b.Fatal(err)
		}
	}
	for i := 0; i < jobsPerKind; i++ {
		jobID := fmt.Sprintf("job-%06d", i)
		record := memoryExportRecord{Type: "step", Step: &memoryExportStep{
			Job: jobID, ID: "step-0", Input: "benchmark input", Status: "done",
			UpdatedAt: int64(i + 1),
		}}
		if err := encoder.Encode(record); err != nil {
			file.Close()
			b.Fatal(err)
		}
	}
	for i := 0; i < jobsPerKind; i++ {
		jobID := fmt.Sprintf("job-%06d", i)
		record := memoryExportRecord{Type: "session_event", Event: &memoryExportEvent{
			ID: fmt.Sprintf("event-%06d", i), SessionID: jobID + ":step-0",
			Seq: 0, Kind: "benchmark", Time: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
			Payload: `{"benchmark":true}`,
		}}
		if err := encoder.Encode(record); err != nil {
			file.Close()
			b.Fatal(err)
		}
	}

	trailer := json.NewEncoder(file)
	trailer.SetEscapeHTML(false)
	if err := trailer.Encode(memoryExportRecord{Type: "checksum", Checksum: &memoryExportChecksum{
		Algorithm: "sha256", Digest: hex.EncodeToString(hasher.Sum(nil)), Records: 1 + 3*jobsPerKind,
	}}); err != nil {
		file.Close()
		b.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		b.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		b.Fatal(err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	return path, info.Size()
}

// BenchmarkImportWorkspaceScales measures the complete spool, preflight, and
// transactional SQLite import path. Archive generation is excluded from the
// timer; each iteration imports from the same disk-backed source into a fresh DB.
func BenchmarkImportWorkspaceScales(b *testing.B) {
	for _, jobsPerKind := range []int{10_000, 100_000} {
		recordCount := 1 + 3*jobsPerKind
		b.Run(fmt.Sprintf("records_%d", recordCount), func(b *testing.B) {
			b.StopTimer()
			archivePath, size := writeMemoryImportBenchmarkArchive(b, jobsPerKind)
			destinationDir := b.TempDir()
			b.SetBytes(size)
			b.ReportAllocs()
			b.ResetTimer()
			b.StartTimer()

			for i := 0; i < b.N; i++ {
				dbPath := filepath.Join(destinationDir, fmt.Sprintf("destination-%d.db", i))
				store, err := Open(dbPath)
				if err != nil {
					b.Fatalf("open destination store: %v", err)
				}
				source, err := os.Open(archivePath)
				if err != nil {
					store.Close()
					b.Fatalf("open source archive: %v", err)
				}
				summary, importErr := store.ImportWorkspace(
					context.Background(), source, "benchmark-destination", "/benchmark/destination",
				)
				sourceCloseErr := source.Close()
				storeCloseErr := store.Close()
				if importErr != nil {
					b.Fatalf("import %d-record archive: %v", recordCount, importErr)
				}
				if sourceCloseErr != nil {
					b.Fatalf("close source archive: %v", sourceCloseErr)
				}
				if storeCloseErr != nil {
					b.Fatalf("close destination store: %v", storeCloseErr)
				}
				for _, suffix := range []string{"", "-wal", "-shm"} {
					if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
						b.Fatalf("remove benchmark database %s: %v", dbPath+suffix, err)
					}
				}
				want := ExportSummary{Jobs: jobsPerKind, Steps: jobsPerKind, Events: jobsPerKind}
				if summary != want {
					b.Fatalf("unexpected import summary: got %+v want %+v", summary, want)
				}
			}
		})
	}
}

// BenchmarkAppendEventInsertStrategies compares the same raw+projection writes
// inside one SQLite transaction, with and without transaction-scoped prepared
// INSERT statements. It isolates the repeated event-write portion; it is not a
// substitute for the end-to-end archive import benchmark above.
func BenchmarkAppendEventInsertStrategies(b *testing.B) {
	for _, prepared := range []bool{false, true} {
		name := "exec"
		if prepared {
			name = "prepared"
		}
		b.Run(name, func(b *testing.B) {
			b.StopTimer()
			store, err := Open(filepath.Join(b.TempDir(), "events.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer store.Close()
			const eventsPerTransaction = 1000
			b.ReportAllocs()
			b.ResetTimer()
			b.StartTimer()
			for iteration := 0; iteration < b.N; iteration++ {
				if iteration > 0 {
					b.StopTimer()
					if _, err := store.DB.Exec("DELETE FROM session_events"); err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
				}
				tx, err := store.DB.BeginTx(context.Background(), nil)
				if err != nil {
					b.Fatal(err)
				}
				var rawInsert, projectionInsert *sql.Stmt
				if prepared {
					rawInsert, err = tx.PrepareContext(context.Background(), `INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES(?,?,?,?,?,?)`)
					if err == nil {
						projectionInsert, err = tx.PrepareContext(context.Background(), `INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload) VALUES(?,?,?,?,?)`)
					}
					if err != nil {
						tx.Rollback()
						b.Fatal(err)
					}
				}
				for i := 0; i < eventsPerTransaction; i++ {
					event := eventlog.Row{
						ID:        fmt.Sprintf("event-%d", i),
						SessionID: "benchmark-job",
						Seq:       i, Kind: "benchmark", Time: time.UnixMilli(int64(i + 1)),
						Payload: `{"benchmark":true}`,
					}
					if prepared {
						err = appendEventTxPrepared(context.Background(), rawInsert, projectionInsert, event)
					} else {
						err = appendEventTx(tx, event)
					}
					if err != nil {
						if rawInsert != nil {
							rawInsert.Close()
						}
						if projectionInsert != nil {
							projectionInsert.Close()
						}
						tx.Rollback()
						b.Fatal(err)
					}
				}
				if rawInsert != nil {
					if err := rawInsert.Close(); err != nil {
						tx.Rollback()
						b.Fatal(err)
					}
				}
				if projectionInsert != nil {
					if err := projectionInsert.Close(); err != nil {
						tx.Rollback()
						b.Fatal(err)
					}
				}
				if err := tx.Commit(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(eventsPerTransaction), "events/op")
		})
	}
}

// BenchmarkImportWorkspaceHeapScales samples retained heap during the complete
// transactional import. Sampling is intentionally separate from the throughput
// benchmark because polling and MemStats reads perturb timings. The result is
// approximate and can miss short-lived peaks.
func BenchmarkImportWorkspaceHeapScales(b *testing.B) {
	for _, jobsPerKind := range []int{10_000, 100_000, 333_333} {
		recordCount := 1 + 3*jobsPerKind
		b.Run(fmt.Sprintf("records_%d", recordCount), func(b *testing.B) {
			b.StopTimer()
			archivePath, size := writeMemoryImportBenchmarkArchive(b, jobsPerKind)
			destinationDir := b.TempDir()
			b.SetBytes(size)
			b.ReportAllocs()
			var peakHeapBytes uint64
			b.ResetTimer()

			for i := 0; i < b.N; i++ {
				b.StopTimer()
				dbPath := filepath.Join(destinationDir, fmt.Sprintf("destination-%d.db", i))
				store, err := Open(dbPath)
				if err != nil {
					b.Fatalf("open destination store: %v", err)
				}
				source, err := os.Open(archivePath)
				if err != nil {
					store.Close()
					b.Fatalf("open source archive: %v", err)
				}
				runtime.GC()
				var baseline runtime.MemStats
				runtime.ReadMemStats(&baseline)

				stopSampling := make(chan struct{})
				samplingDone := make(chan uint64, 1)
				go func() {
					ticker := time.NewTicker(time.Millisecond)
					defer ticker.Stop()
					var peak uint64
					sample := func() {
						var current runtime.MemStats
						runtime.ReadMemStats(&current)
						if current.HeapAlloc > baseline.HeapAlloc {
							if delta := current.HeapAlloc - baseline.HeapAlloc; delta > peak {
								peak = delta
							}
						}
					}
					sample()
					for {
						select {
						case <-ticker.C:
							sample()
						case <-stopSampling:
							sample()
							samplingDone <- peak
							return
						}
					}
				}()

				b.StartTimer()
				summary, importErr := store.ImportWorkspace(
					context.Background(), source, "benchmark-destination", "/benchmark/destination",
				)
				b.StopTimer()
				close(stopSampling)
				if sampled := <-samplingDone; sampled > peakHeapBytes {
					peakHeapBytes = sampled
				}

				sourceCloseErr := source.Close()
				storeCloseErr := store.Close()
				if importErr != nil {
					b.Fatalf("import %d-record archive: %v", recordCount, importErr)
				}
				if sourceCloseErr != nil {
					b.Fatalf("close source archive: %v", sourceCloseErr)
				}
				if storeCloseErr != nil {
					b.Fatalf("close destination store: %v", storeCloseErr)
				}
				for _, suffix := range []string{"", "-wal", "-shm"} {
					if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
						b.Fatalf("remove benchmark database %s: %v", dbPath+suffix, err)
					}
				}
				want := ExportSummary{Jobs: jobsPerKind, Steps: jobsPerKind, Events: jobsPerKind}
				if summary != want {
					b.Fatalf("unexpected import summary: got %+v want %+v", summary, want)
				}
			}
			b.ReportMetric(float64(peakHeapBytes), "peak_heap_sampled_B")
		})
	}
}
