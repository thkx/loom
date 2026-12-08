package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestArtifactExportSnapshotExcludesConcurrentCapture models an export that
// establishes its read snapshot before a second capture commits. The export
// must see only the original complete state; a fresh export sees both pairs.
func TestArtifactExportSnapshotExcludesConcurrentCapture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-export-capture-snapshot.db")
	exportStore, err := Open(path)
	if err != nil {
		t.Fatalf("open export store: %v", err)
	}
	defer exportStore.Close()

	captureStore, err := Open(path)
	if err != nil {
		t.Fatalf("open capture store: %v", err)
	}
	defer captureStore.Close()

	if _, err := exportStore.DB.Exec(`CREATE TABLE artifact_export_capture_probe_blobs (
		workspace_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		payload BLOB NOT NULL,
		PRIMARY KEY(workspace_id, digest)
	)`); err != nil {
		t.Fatalf("create blob probe: %v", err)
	}
	if _, err := exportStore.DB.Exec(`CREATE TABLE artifact_export_capture_probe_refs (
		workspace_id TEXT NOT NULL,
		ref_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		PRIMARY KEY(workspace_id, ref_id)
	)`); err != nil {
		t.Fatalf("create ref probe: %v", err)
	}
	if _, err := exportStore.DB.Exec(
		"INSERT INTO artifact_export_capture_probe_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
		"workspace-a", "sha256:initial", []byte("initial payload"),
	); err != nil {
		t.Fatalf("insert initial blob: %v", err)
	}
	if _, err := exportStore.DB.Exec(
		"INSERT INTO artifact_export_capture_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-a", "initial-ref", "sha256:initial",
	); err != nil {
		t.Fatalf("insert initial ref: %v", err)
	}

	exportTx, err := exportStore.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin export snapshot: %v", err)
	}
	defer exportTx.Rollback()

	var exportCount int
	if err := exportTx.QueryRow(`SELECT COUNT(*)
		FROM artifact_export_capture_probe_refs r
		JOIN artifact_export_capture_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=?`, "workspace-a").Scan(&exportCount); err != nil {
		t.Fatalf("establish export snapshot: %v", err)
	}
	if exportCount != 1 {
		t.Fatalf("initial export pair count = %d, want 1", exportCount)
	}

	captureTx, err := captureStore.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin concurrent capture: %v", err)
	}
	if _, err := captureTx.Exec(
		"INSERT INTO artifact_export_capture_probe_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
		"workspace-a", "sha256:captured", []byte("concurrent payload"),
	); err != nil {
		_ = captureTx.Rollback()
		t.Fatalf("insert concurrent blob: %v", err)
	}
	if _, err := captureTx.Exec(
		"INSERT INTO artifact_export_capture_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-a", "captured-ref", "sha256:captured",
	); err != nil {
		_ = captureTx.Rollback()
		t.Fatalf("insert concurrent ref: %v", err)
	}
	if err := captureTx.Commit(); err != nil {
		t.Fatalf("commit concurrent capture: %v", err)
	}

	var snapshotCount int
	if err := exportTx.QueryRow(`SELECT COUNT(*)
		FROM artifact_export_capture_probe_refs r
		JOIN artifact_export_capture_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=?`, "workspace-a").Scan(&snapshotCount); err != nil {
		t.Fatalf("re-read export snapshot: %v", err)
	}
	if snapshotCount != 1 {
		t.Fatalf("export snapshot changed to %d pairs after concurrent capture, want 1", snapshotCount)
	}
	if err := exportTx.Commit(); err != nil {
		t.Fatalf("finish export snapshot: %v", err)
	}

	freshTx, err := exportStore.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin fresh export: %v", err)
	}
	defer freshTx.Rollback()
	var freshCount int
	if err := freshTx.QueryRow(`SELECT COUNT(*)
		FROM artifact_export_capture_probe_refs r
		JOIN artifact_export_capture_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=?`, "workspace-a").Scan(&freshCount); err != nil {
		t.Fatalf("count fresh export pairs: %v", err)
	}
	if freshCount != 2 {
		t.Fatalf("fresh export pair count = %d, want 2", freshCount)
	}
}
