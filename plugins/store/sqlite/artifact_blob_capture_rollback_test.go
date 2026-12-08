package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

// TestArtifactCaptureRefFailureRollsBackBlob models a capture that inserts an
// immutable blob successfully but fails while publishing its provenance ref.
// The transaction must roll back the blob as well; no unreferenced partial
// capture may become visible.
func TestArtifactCaptureRefFailureRollsBackBlob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-capture-rollback.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.DB.Exec(`CREATE TABLE artifact_capture_rollback_blobs (
		workspace_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		payload BLOB NOT NULL,
		PRIMARY KEY(workspace_id, digest)
	)`); err != nil {
		t.Fatalf("create blob probe: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TABLE artifact_capture_rollback_refs (
		workspace_id TEXT NOT NULL,
		ref_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		PRIMARY KEY(workspace_id, ref_id)
	)`); err != nil {
		t.Fatalf("create ref probe: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_artifact_capture_ref
		BEFORE INSERT ON artifact_capture_rollback_refs
		BEGIN
			SELECT RAISE(ABORT, 'forced ref publication failure');
		END`); err != nil {
		t.Fatalf("create ref failure trigger: %v", err)
	}

	tx, err := store.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin capture transaction: %v", err)
	}
	if _, err := tx.Exec(
		"INSERT INTO artifact_capture_rollback_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
		"workspace-a", "sha256:payload", []byte("payload"),
	); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert blob before forced ref failure: %v", err)
	}
	if _, err := tx.Exec(
		"INSERT INTO artifact_capture_rollback_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-a", "artifact-ref", "sha256:payload",
	); err == nil {
		_ = tx.Rollback()
		t.Fatal("ref insert unexpectedly succeeded despite rejecting trigger")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback failed capture: %v", err)
	}

	var blobCount, refCount int
	if err := store.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_capture_rollback_blobs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:payload",
	).Scan(&blobCount); err != nil {
		t.Fatalf("count blob after rollback: %v", err)
	}
	if err := store.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_capture_rollback_refs WHERE workspace_id=? AND ref_id=?",
		"workspace-a", "artifact-ref",
	).Scan(&refCount); err != nil {
		t.Fatalf("count ref after rollback: %v", err)
	}
	if blobCount != 0 || refCount != 0 {
		t.Fatalf("failed capture left blobs=%d refs=%d, want 0/0", blobCount, refCount)
	}
}
