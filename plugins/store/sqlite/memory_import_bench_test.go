package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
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
