package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type artifactGatedWriter struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
	bytes   int
}

func (w *artifactGatedWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.started)
		<-w.release
	})
	w.bytes += len(p)
	return len(p), nil
}

// TestArtifactWALSlowExportSinkAllowsConcurrentWriters models the actual
// export lifetime: a read transaction streams rows to a blocked destination
// while another connection continues committing artifact-shaped payloads.
func TestArtifactWALSlowExportSinkAllowsConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-wal-slow-export.db")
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

	if _, err := reader.DB.Exec(`CREATE TABLE artifact_export_probe (
		id INTEGER PRIMARY KEY,
		payload BLOB NOT NULL
	)`); err != nil {
		t.Fatalf("create export probe: %v", err)
	}
	payload := make([]byte, 64<<10)
	for i := range payload {
		payload[i] = byte(i)
	}
	if _, err := reader.DB.Exec("INSERT INTO artifact_export_probe(id, payload) VALUES(1, ?)", payload); err != nil {
		t.Fatalf("insert export baseline: %v", err)
	}

	sink := &artifactGatedWriter{started: make(chan struct{}), release: make(chan struct{})}
	exportDone := make(chan error, 1)
	go func() {
		tx, err := reader.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			exportDone <- err
			return
		}
		rows, err := tx.Query("SELECT payload FROM artifact_export_probe ORDER BY id")
		if err != nil {
			_ = tx.Rollback()
			exportDone <- err
			return
		}
		for rows.Next() {
			var blob []byte
			if err := rows.Scan(&blob); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				exportDone <- err
				return
			}
			if _, err := io.Copy(sink, bytes.NewReader(blob)); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				exportDone <- err
				return
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			exportDone <- err
			return
		}
		if err := rows.Close(); err != nil {
			_ = tx.Rollback()
			exportDone <- err
			return
		}
		exportDone <- tx.Commit()
	}()

	select {
	case <-sink.started:
	case err := <-exportDone:
		t.Fatalf("export failed before reaching blocked destination: %v", err)
	}
	const writes = 64
	for i := 0; i < writes; i++ {
		if _, err := writer.DB.Exec(
			"INSERT INTO artifact_export_probe(id, payload) VALUES(?, ?)", i+2, payload,
		); err != nil {
			close(sink.release)
			t.Fatalf("writer commit %d while export sink is blocked: %v", i, err)
		}
	}

	walPath := path + "-wal"
	walInfo, err := os.Stat(walPath)
	if err != nil {
		close(sink.release)
		t.Fatalf("stat WAL during blocked export: %v", err)
	}
	if walInfo.Size() == 0 {
		close(sink.release)
		t.Fatal("expected WAL growth while export transaction is blocked on destination")
	}
	t.Logf("blocked export WAL size: %d bytes after %d concurrent 64 KiB commits", walInfo.Size(), writes)

	// Use a dedicated connection with no busy wait: the active read
	// snapshot is expected to block TRUNCATE, so waiting for the default
	// five-second busy timeout adds no coverage and makes repeated runs slow.
	checkpointConn, err := writer.DB.Conn(context.Background())
	if err != nil {
		close(sink.release)
		t.Fatalf("get checkpoint connection: %v", err)
	}
	defer checkpointConn.Close()
	if _, err := checkpointConn.ExecContext(context.Background(), "PRAGMA busy_timeout=0"); err != nil {
		close(sink.release)
		t.Fatalf("disable checkpoint busy wait: %v", err)
	}

	var busy, logFrames, checkpointedFrames int
	if err := checkpointConn.QueryRowContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(
		&busy, &logFrames, &checkpointedFrames,
	); err != nil {
		close(sink.release)
		t.Fatalf("checkpoint during blocked export: %v", err)
	}
	if busy == 0 {
		close(sink.release)
		t.Fatalf("checkpoint unexpectedly completed during blocked export: log=%d checkpointed=%d",
			logFrames, checkpointedFrames)
	}
	t.Logf("blocked export checkpoint: busy=%d log_frames=%d checkpointed_frames=%d", busy, logFrames, checkpointedFrames)

	close(sink.release)
	if err := <-exportDone; err != nil {
		t.Fatalf("complete export after releasing sink: %v", err)
	}
	if sink.bytes != len(payload) {
		t.Fatalf("exported %d bytes, want original snapshot payload size %d", sink.bytes, len(payload))
	}
	if err := checkpointConn.QueryRowContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(
		&busy, &logFrames, &checkpointedFrames,
	); err != nil {
		t.Fatalf("checkpoint after export completion: %v", err)
	}
	if busy != 0 || logFrames != checkpointedFrames {
		t.Fatalf("checkpoint did not recover after export: busy=%d log=%d checkpointed=%d",
			busy, logFrames, checkpointedFrames)
	}
}
