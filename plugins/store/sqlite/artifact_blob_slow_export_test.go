package sqlite

import (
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
			if _, err := io.Copy(sink, &singleReadBuffer{data: blob}); err != nil {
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

	<-sink.started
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

	var busy, logFrames, checkpointedFrames int
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(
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

	close(sink.release)
	if err := <-exportDone; err != nil {
		t.Fatalf("complete export after releasing sink: %v", err)
	}
	if sink.bytes != len(payload) {
		t.Fatalf("exported %d bytes, want original snapshot payload size %d", sink.bytes, len(payload))
	}
	if err := writer.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(
		&busy, &logFrames, &checkpointedFrames,
	); err != nil {
		t.Fatalf("checkpoint after export completion: %v", err)
	}
	if busy != 0 || logFrames != checkpointedFrames {
		t.Fatalf("checkpoint did not recover after export: busy=%d log=%d checkpointed=%d",
			busy, logFrames, checkpointedFrames)
	}
}

// singleReadBuffer is a tiny Reader that exposes one payload without copying it.
type singleReadBuffer struct {
	data []byte
	done bool
}

func (r *singleReadBuffer) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		r.done = true
	}
	return n, nil
}
