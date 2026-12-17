package sqlite

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type blockingMemoryExportWriter struct {
	buffer  bytes.Buffer
	blockAt int
	writes  int
	blocked chan struct{}
	release chan struct{}
}

func (w *blockingMemoryExportWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.blockAt {
		close(w.blocked)
		<-w.release
	}
	return w.buffer.Write(p)
}

func TestSlowMemoryExportWriterExtendsWALReadSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slow-memory-export.db")
	exportStore, err := Open(path)
	if err != nil {
		t.Fatalf("open export store: %v", err)
	}
	defer exportStore.Close()

	writerStore, err := Open(path)
	if err != nil {
		t.Fatalf("open writer store: %v", err)
	}
	defer writerStore.Close()

	if _, err := writerStore.DB.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatalf("disable automatic checkpoint for controlled test: %v", err)
	}
	if err := exportStore.JobStart("job-before-export", "initial job", "workspace-slow-export", "/work/slow-export"); err != nil {
		t.Fatalf("create initial job: %v", err)
	}

	slowWriter := &blockingMemoryExportWriter{
		blockAt: 2, // Header is written first; block on the first Job record.
		blocked: make(chan struct{}),
		release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseWriter := func() { releaseOnce.Do(func() { close(slowWriter.release) }) }
	defer releaseWriter()

	type exportResult struct {
		output ExportSummary
		err    error
	}
	done := make(chan exportResult, 1)
	go func() {
		summary, err := exportStore.ExportWorkspace(
			context.Background(), "workspace-slow-export", "/work/slow-export", slowWriter,
		)
		done <- exportResult{output: summary, err: err}
	}()

	select {
	case <-slowWriter.blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("export did not reach the deliberately blocked Job record")
	}

	// The exporter has already started iterating its Jobs query. A concurrent
	// commit must not appear in this export's snapshot, and the active snapshot
	// must prevent PASSIVE checkpointing from advancing through every frame.
	if err := writerStore.JobStart("job-during-export", "concurrent job", "workspace-slow-export", "/work/slow-export"); err != nil {
		close(slowWriter.release)
		t.Fatalf("create concurrent job: %v", err)
	}

	var busy, logFrames, checkpointedFrames int
	if err := writerStore.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		close(slowWriter.release)
		t.Fatalf("passive checkpoint during slow export: %v", err)
	}
	if logFrames <= checkpointedFrames {
		close(slowWriter.release)
		t.Fatalf("expected slow export reader to retain WAL frames: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}

	close(slowWriter.release)
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("export workspace: %v", result.err)
		}
		if result.output.Jobs != 1 {
			t.Fatalf("exported %d jobs, want snapshot containing only the initial job", result.output.Jobs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("export did not finish after the slow writer was released")
	}

	if strings.Contains(slowWriter.buffer.String(), "job-during-export") {
		t.Fatal("export included a Job committed after its read snapshot was established")
	}

	if err := writerStore.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		t.Fatalf("passive checkpoint after slow export: %v", err)
	}
	if logFrames < 0 || checkpointedFrames < 0 || checkpointedFrames != logFrames {
		t.Fatalf("expected all WAL frames to be checkpointed after export completes: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}
}
