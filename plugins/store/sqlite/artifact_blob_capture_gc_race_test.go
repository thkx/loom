package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestArtifactCaptureRacingLastReferenceGC models the dangerous ordering for
// a future Artifact implementation without pretending the probe tables are
// the production schema.
//
// GC first observes the last reference in a deferred read transaction.
// Capture then commits a new reference to the same workspace-scoped blob.
// SQLite must reject GC's stale read-to-write upgrade; retrying the entire GC
// operation from a fresh transaction must preserve the newly referenced blob.
func TestArtifactCaptureRacingLastReferenceGC(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-capture-gc-race.db")
	gcStore, err := Open(path)
	if err != nil {
		t.Fatalf("open GC store: %v", err)
	}
	defer gcStore.Close()

	captureStore, err := Open(path)
	if err != nil {
		t.Fatalf("open capture store: %v", err)
	}
	defer captureStore.Close()

	if _, err := gcStore.DB.Exec(`CREATE TABLE artifact_gc_probe_blobs (
		workspace_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		payload BLOB NOT NULL,
		PRIMARY KEY(workspace_id, digest)
	)`); err != nil {
		t.Fatalf("create blob probe: %v", err)
	}
	if _, err := gcStore.DB.Exec(`CREATE TABLE artifact_gc_probe_refs (
		workspace_id TEXT NOT NULL,
		ref_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		PRIMARY KEY(workspace_id, ref_id)
	)`); err != nil {
		t.Fatalf("create ref probe: %v", err)
	}
	if _, err := gcStore.DB.Exec(
		"INSERT INTO artifact_gc_probe_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
		"workspace-a", "sha256:payload", []byte("immutable payload"),
	); err != nil {
		t.Fatalf("insert initial blob: %v", err)
	}
	if _, err := gcStore.DB.Exec(
		"INSERT INTO artifact_gc_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-a", "old-ref", "sha256:payload",
	); err != nil {
		t.Fatalf("insert initial ref: %v", err)
	}

	// Establish GC's read snapshot and its stale belief that old-ref is the
	// only reference. No sleeps or scheduler assumptions are involved.
	gcTx, err := gcStore.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin initial GC transaction: %v", err)
	}
	var refsBefore int
	if err := gcTx.QueryRow(
		"SELECT COUNT(*) FROM artifact_gc_probe_refs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:payload",
	).Scan(&refsBefore); err != nil {
		_ = gcTx.Rollback()
		t.Fatalf("establish GC snapshot: %v", err)
	}
	if refsBefore != 1 {
		_ = gcTx.Rollback()
		t.Fatalf("initial ref count = %d, want 1", refsBefore)
	}

	// Capture inserts the new reference and commits after GC's snapshot.
	captureTx, err := captureStore.DB.BeginTx(context.Background(), nil)
	if err != nil {
		_ = gcTx.Rollback()
		t.Fatalf("begin capture transaction: %v", err)
	}
	if _, err := captureTx.Exec(
		"INSERT INTO artifact_gc_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-a", "new-ref", "sha256:payload",
	); err != nil {
		_ = captureTx.Rollback()
		_ = gcTx.Rollback()
		t.Fatalf("insert concurrent capture ref: %v", err)
	}
	if err := captureTx.Commit(); err != nil {
		_ = gcTx.Rollback()
		t.Fatalf("commit concurrent capture: %v", err)
	}

	// A deferred transaction cannot safely upgrade its obsolete snapshot.
	// Any write error is treated as a failed GC attempt; never continue with
	// the stale count or retry only the final blob DELETE.
	_, gcWriteErr := gcTx.Exec(
		"DELETE FROM artifact_gc_probe_refs WHERE workspace_id=? AND ref_id=?",
		"workspace-a", "old-ref",
	)
	if gcWriteErr == nil {
		_ = gcTx.Rollback()
		t.Fatal("stale GC transaction unexpectedly wrote after concurrent capture")
	}
	if err := gcTx.Rollback(); err != nil && err != sql.ErrTxDone {
		t.Fatalf("rollback stale GC transaction: %v", err)
	}

	// Retry the complete GC operation from a fresh transaction. Delete the
	// requested ref, then delete only a workspace-scoped blob with no refs.
	retryTx, err := gcStore.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin whole-operation GC retry: %v", err)
	}
	if _, err := retryTx.Exec(
		"DELETE FROM artifact_gc_probe_refs WHERE workspace_id=? AND ref_id=?",
		"workspace-a", "old-ref",
	); err != nil {
		_ = retryTx.Rollback()
		t.Fatalf("delete old ref on retry: %v", err)
	}
	if _, err := retryTx.Exec(`DELETE FROM artifact_gc_probe_blobs
		WHERE workspace_id=? AND digest=?
		AND NOT EXISTS (
			SELECT 1 FROM artifact_gc_probe_refs
			WHERE workspace_id=? AND digest=?
		)`,
		"workspace-a", "sha256:payload", "workspace-a", "sha256:payload",
	); err != nil {
		_ = retryTx.Rollback()
		t.Fatalf("delete unreferenced blob on retry: %v", err)
	}
	if err := retryTx.Commit(); err != nil {
		t.Fatalf("commit whole-operation GC retry: %v", err)
	}

	var blobCount, refCount int
	if err := gcStore.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_gc_probe_blobs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:payload",
	).Scan(&blobCount); err != nil {
		t.Fatalf("count retained blob: %v", err)
	}
	if err := gcStore.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_gc_probe_refs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:payload",
	).Scan(&refCount); err != nil {
		t.Fatalf("count retained refs: %v", err)
	}
	if blobCount != 1 || refCount != 1 {
		t.Fatalf("after GC retry: blobs=%d refs=%d, want one blob and the new capture ref", blobCount, refCount)
	}
	var remainingRef string
	if err := gcStore.DB.QueryRow(
		"SELECT ref_id FROM artifact_gc_probe_refs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:payload",
	).Scan(&remainingRef); err != nil {
		t.Fatalf("read remaining ref: %v", err)
	}
	if remainingRef != "new-ref" {
		t.Fatalf("remaining ref = %q, want new-ref", remainingRef)
	}

	// The same digest in another workspace is not a GC target.
	if _, err := gcStore.DB.Exec(
		"INSERT INTO artifact_gc_probe_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
		"workspace-b", "sha256:payload", []byte("other workspace payload"),
	); err != nil {
		t.Fatalf("insert other-workspace blob: %v", err)
	}
	if _, err := gcStore.DB.Exec(
		"INSERT INTO artifact_gc_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-b", "other-ref", "sha256:payload",
	); err != nil {
		t.Fatalf("insert other-workspace ref: %v", err)
	}
	if _, err := gcStore.DB.Exec(`DELETE FROM artifact_gc_probe_blobs
		WHERE workspace_id=? AND digest=?
		AND NOT EXISTS (
			SELECT 1 FROM artifact_gc_probe_refs
			WHERE workspace_id=? AND digest=?
		)`,
		"workspace-a", "sha256:payload", "workspace-a", "sha256:payload",
	); err != nil {
		t.Fatalf("workspace-scoped no-op GC: %v", err)
	}
	var otherWorkspaceBlobCount int
	if err := gcStore.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_gc_probe_blobs WHERE workspace_id=? AND digest=?",
		"workspace-b", "sha256:payload",
	).Scan(&otherWorkspaceBlobCount); err != nil {
		t.Fatalf("count other-workspace blob: %v", err)
	}
	if otherWorkspaceBlobCount != 1 {
		t.Fatalf("other-workspace blob count = %d, want 1", otherWorkspaceBlobCount)
	}
}
