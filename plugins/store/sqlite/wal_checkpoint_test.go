package sqlite

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// A read snapshot established before later WAL writes prevents PASSIVE
// checkpointing past that reader's end mark. Releasing the reader allows the
// remaining frames to be checkpointed without forcing a RESTART/TRUNCATE.
func TestLongReadTransactionDefersWALCheckpointProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal-checkpoint.db")
	reader, err := Open(path)
	if err != nil {
		t.Fatalf("open reader store: %v", err)
	}
	defer reader.Close()

	writer, err := Open(path)
	if err != nil {
		t.Fatalf("open writer store: %v", err)
	}
	defer writer.Close()

	if _, err := writer.DB.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatalf("disable automatic checkpoint for controlled test: %v", err)
	}
	if _, err := reader.DB.Exec("CREATE TABLE checkpoint_probe (id INTEGER PRIMARY KEY, payload TEXT NOT NULL)"); err != nil {
		t.Fatalf("create checkpoint probe: %v", err)
	}

	readTx, err := reader.DB.Begin()
	if err != nil {
		t.Fatalf("begin long read transaction: %v", err)
	}
	defer readTx.Rollback()

	var initialCount int
	if err := readTx.QueryRow("SELECT COUNT(*) FROM checkpoint_probe").Scan(&initialCount); err != nil {
		t.Fatalf("establish reader snapshot: %v", err)
	}
	if initialCount != 0 {
		t.Fatalf("initial probe count = %d, want 0", initialCount)
	}

	writeTx, err := writer.DB.Begin()
	if err != nil {
		t.Fatalf("begin WAL writer transaction: %v", err)
	}
	payload := strings.Repeat("w", 16*1024)
	const rows = 256
	for i := 0; i < rows; i++ {
		if _, err := writeTx.Exec("INSERT INTO checkpoint_probe(id, payload) VALUES(?,?)", i+1, payload); err != nil {
			_ = writeTx.Rollback()
			t.Fatalf("insert checkpoint probe row %d: %v", i, err)
		}
	}
	if err := writeTx.Commit(); err != nil {
		t.Fatalf("commit WAL writer transaction: %v", err)
	}

	// The original read transaction must continue to see its original snapshot.
	var snapshotCount int
	if err := readTx.QueryRow("SELECT COUNT(*) FROM checkpoint_probe").Scan(&snapshotCount); err != nil {
		t.Fatalf("read from established snapshot: %v", err)
	}
	if snapshotCount != 0 {
		t.Fatalf("long reader observed %d rows, want its original snapshot count 0", snapshotCount)
	}

	var busy, logFrames, checkpointedFrames int
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		t.Fatalf("passive checkpoint with active reader: %v", err)
	}
	if logFrames <= checkpointedFrames {
		t.Fatalf("expected active reader to retain WAL frames: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}

	if err := readTx.Commit(); err != nil {
		t.Fatalf("release long read transaction: %v", err)
	}
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		t.Fatalf("passive checkpoint after reader release: %v", err)
	}
	if logFrames < 0 || checkpointedFrames < 0 || checkpointedFrames != logFrames {
		t.Fatalf("expected all WAL frames to be checkpointed after reader release: busy=%d log=%d checkpointed=%d (%s)",
			busy, logFrames, checkpointedFrames, fmt.Sprintf("rows=%d", rows))
	}

	var finalCount int
	if err := writer.DB.QueryRow("SELECT COUNT(*) FROM checkpoint_probe").Scan(&finalCount); err != nil {
		t.Fatalf("read final probe count: %v", err)
	}
	if finalCount != rows {
		t.Fatalf("final probe count = %d, want %d", finalCount, rows)
	}
}
