package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestArtifactWALLongSnapshotBoundsCheckpointProgress models a slow archive
// destination: the exporter holds a read snapshot while a writer commits
// multiple payload-sized rows. The test verifies WAL growth and that a
// truncating checkpoint cannot finish until the snapshot is released.
func TestArtifactWALLongSnapshotBoundsCheckpointProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-wal-pressure.db")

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

	if _, err := reader.DB.Exec(`CREATE TABLE artifact_wal_pressure (
		id INTEGER PRIMARY KEY,
		payload BLOB NOT NULL
	)`); err != nil {
		t.Fatalf("create probe table: %v", err)
	}
	payload := make([]byte, 64<<10)
	for i := range payload {
		payload[i] = byte(i)
	}
	if _, err := reader.DB.Exec(
		"INSERT INTO artifact_wal_pressure(id, payload) VALUES(1, ?)", payload,
	); err != nil {
		t.Fatalf("insert baseline row: %v", err)
	}

	tx, err := reader.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read snapshot: %v", err)
	}
	defer tx.Rollback()

	var snapshotCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM artifact_wal_pressure").Scan(&snapshotCount); err != nil {
		t.Fatalf("establish read snapshot: %v", err)
	}
	if snapshotCount != 1 {
		t.Fatalf("snapshot count = %d, want 1", snapshotCount)
	}

	const writes = 64
	for i := 0; i < writes; i++ {
		if _, err := writer.DB.Exec(
			"INSERT INTO artifact_wal_pressure(id, payload) VALUES(?, ?)",
			i+2, payload,
		); err != nil {
			t.Fatalf("writer commit %d while snapshot is held: %v", i, err)
		}
	}

	walPath := path + "-wal"
	walInfo, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat WAL while snapshot is held: %v", err)
	}
	if walInfo.Size() == 0 {
		t.Fatal("expected WAL growth while read snapshot prevents checkpoint completion")
	}

	var busy, logFrames, checkpointedFrames int
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(
		&busy, &logFrames, &checkpointedFrames,
	); err != nil {
		t.Fatalf("checkpoint while snapshot is held: %v", err)
	}
	if busy == 0 {
		t.Fatalf("TRUNCATE checkpoint unexpectedly completed with active reader: log=%d checkpointed=%d",
			logFrames, checkpointedFrames)
	}

	var stillSnapshotCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM artifact_wal_pressure").Scan(&stillSnapshotCount); err != nil {
		t.Fatalf("re-read held snapshot: %v", err)
	}
	if stillSnapshotCount != snapshotCount {
		t.Fatalf("snapshot count changed from %d to %d during writer commits", snapshotCount, stillSnapshotCount)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("release read snapshot: %v", err)
	}
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(
		&busy, &logFrames, &checkpointedFrames,
	); err != nil {
		t.Fatalf("checkpoint after snapshot release: %v", err)
	}
	if busy != 0 {
		t.Fatalf("checkpoint remained busy after snapshot release: busy=%d log=%d checkpointed=%d",
			busy, logFrames, checkpointedFrames)
	}
	if logFrames != checkpointedFrames {
		t.Fatalf("checkpointed %d of %d WAL frames after reader release", checkpointedFrames, logFrames)
	}
	if info, err := os.Stat(walPath); err == nil && info.Size() != 0 {
		t.Fatalf("WAL remains %d bytes after TRUNCATE checkpoint", info.Size())
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat WAL after checkpoint: %v", err)
	}

	var finalCount int
	if err := writer.DB.QueryRow("SELECT COUNT(*) FROM artifact_wal_pressure").Scan(&finalCount); err != nil {
		t.Fatalf("read final row count: %v", err)
	}
	if finalCount != writes+1 {
		t.Fatalf("final row count = %d, want %d (%s)", finalCount, writes+1, fmt.Sprintf("%d writer commits", writes))
	}
}
