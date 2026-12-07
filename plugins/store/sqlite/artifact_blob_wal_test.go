package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// TestArtifactWALSnapshotAllowsConcurrentWriter exercises the exact WAL
// property required by a future artifact export: a read transaction keeps a
// stable snapshot while a second Store handle commits writes. It uses two
// independent database/sql pools so the writer cannot be queued behind the
// reader's connection.
func TestArtifactWALSnapshotAllowsConcurrentWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-wal-snapshot.db")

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

	if _, err := reader.DB.Exec(`CREATE TABLE artifact_wal_probe (
		id INTEGER PRIMARY KEY,
		payload BLOB NOT NULL
	)`); err != nil {
		t.Fatalf("create probe table: %v", err)
	}
	if _, err := reader.DB.Exec(
		"INSERT INTO artifact_wal_probe(id, payload) VALUES(1, ?)",
		[]byte("before snapshot"),
	); err != nil {
		t.Fatalf("insert initial row: %v", err)
	}

	tx, err := reader.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read snapshot: %v", err)
	}
	defer tx.Rollback()

	var initialCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM artifact_wal_probe").Scan(&initialCount); err != nil {
		t.Fatalf("establish read snapshot: %v", err)
	}
	if initialCount != 1 {
		t.Fatalf("initial snapshot count = %d, want 1", initialCount)
	}

	// This commit must complete while the reader transaction remains open.
	if _, err := writer.DB.Exec(
		"INSERT INTO artifact_wal_probe(id, payload) VALUES(2, ?)",
		[]byte("committed during export"),
	); err != nil {
		t.Fatalf("concurrent writer commit while snapshot is open: %v", err)
	}

	var snapshotCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM artifact_wal_probe").Scan(&snapshotCount); err != nil {
		t.Fatalf("read stable snapshot: %v", err)
	}
	if snapshotCount != initialCount {
		t.Fatalf("read snapshot changed from %d to %d after concurrent commit", initialCount, snapshotCount)
	}

	var currentCount int
	if err := writer.DB.QueryRow("SELECT COUNT(*) FROM artifact_wal_probe").Scan(&currentCount); err != nil {
		t.Fatalf("read latest committed state: %v", err)
	}
	if currentCount != 2 {
		t.Fatalf("latest row count = %d, want 2", currentCount)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("close read snapshot: %v", err)
	}

	// Once the reader releases its snapshot, a truncating checkpoint should
	// be able to complete. Check the result rather than relying on sleeps.
	var busy, logFrames, checkpointedFrames int
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(
		&busy, &logFrames, &checkpointedFrames,
	); err != nil {
		t.Fatalf("checkpoint after reader closes: %v", err)
	}
	if busy != 0 {
		t.Fatalf("checkpoint remained busy after reader closed: busy=%d log=%d checkpointed=%d",
			busy, logFrames, checkpointedFrames)
	}
	if logFrames != checkpointedFrames {
		t.Fatalf("checkpointed %d of %d WAL frames", checkpointedFrames, logFrames)
	}

	if info, err := os.Stat(path + "-wal"); err == nil && info.Size() != 0 {
		t.Fatalf("WAL file remains %d bytes after TRUNCATE checkpoint", info.Size())
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat WAL file: %v", err)
	}
}
