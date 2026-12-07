package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

// TestArtifactWorkspaceScopedBlobsAndConcurrentGC verifies identical content
// is stored independently per workspace and concurrent retries of the same
// last-reference collection are idempotent and workspace-scoped.
func TestArtifactWorkspaceScopedBlobsAndConcurrentGC(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-workspace-gc.db")
	storeA, err := Open(path)
	if err != nil {
		t.Fatalf("open store A: %v", err)
	}
	defer storeA.Close()

	storeB, err := Open(path)
	if err != nil {
		t.Fatalf("open store B: %v", err)
	}
	defer storeB.Close()

	if _, err := storeA.DB.Exec(`CREATE TABLE artifact_workspace_probe_blobs (
		workspace_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		payload BLOB NOT NULL,
		PRIMARY KEY(workspace_id, digest)
	)`); err != nil {
		t.Fatalf("create blob probe: %v", err)
	}
	if _, err := storeA.DB.Exec(`CREATE TABLE artifact_workspace_probe_refs (
		workspace_id TEXT NOT NULL,
		ref_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		PRIMARY KEY(workspace_id, ref_id)
	)`); err != nil {
		t.Fatalf("create ref probe: %v", err)
	}

	payload := []byte("same content, independent workspace ownership")
	for _, workspace := range []string{"workspace-a", "workspace-b"} {
		if _, err := storeA.DB.Exec(
			"INSERT INTO artifact_workspace_probe_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
			workspace, "sha256:shared", payload,
		); err != nil {
			t.Fatalf("insert blob for %s: %v", workspace, err)
		}
		if _, err := storeA.DB.Exec(
			"INSERT INTO artifact_workspace_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
			workspace, "ref-"+workspace, "sha256:shared",
		); err != nil {
			t.Fatalf("insert ref for %s: %v", workspace, err)
		}
	}

	var blobCount int
	if err := storeA.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_workspace_probe_blobs WHERE digest=?",
		"sha256:shared",
	).Scan(&blobCount); err != nil {
		t.Fatalf("count workspace-scoped blobs: %v", err)
	}
	if blobCount != 2 {
		t.Fatalf("identical digest has %d blob rows, want one per workspace (2)", blobCount)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	gc := func(store *Store) {
		<-start
		tx, err := store.DB.BeginTx(context.Background(), nil)
		if err != nil {
			results <- err
			return
		}
		if _, err := tx.Exec(
			"DELETE FROM artifact_workspace_probe_refs WHERE workspace_id=? AND ref_id=?",
			"workspace-a", "ref-workspace-a",
		); err != nil {
			_ = tx.Rollback()
			results <- err
			return
		}
		if _, err := tx.Exec(`DELETE FROM artifact_workspace_probe_blobs
			WHERE workspace_id=? AND digest=?
			AND NOT EXISTS (
				SELECT 1 FROM artifact_workspace_probe_refs
				WHERE workspace_id=? AND digest=?
			)`,
			"workspace-a", "sha256:shared", "workspace-a", "sha256:shared",
		); err != nil {
			_ = tx.Rollback()
			results <- err
			return
		}
		results <- tx.Commit()
	}
	go gc(storeA)
	go gc(storeB)
	close(start)

	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("concurrent GC attempt: %v", err)
		}
	}

	var workspaceABlobs, workspaceARefs, workspaceBBlobs, workspaceBRefs int
	for _, check := range []struct {
		query string
		dest  *int
	}{
		{
			"SELECT COUNT(*) FROM artifact_workspace_probe_blobs WHERE workspace_id='workspace-a' AND digest='sha256:shared'",
			&workspaceABlobs,
		},
		{
			"SELECT COUNT(*) FROM artifact_workspace_probe_refs WHERE workspace_id='workspace-a' AND digest='sha256:shared'",
			&workspaceARefs,
		},
		{
			"SELECT COUNT(*) FROM artifact_workspace_probe_blobs WHERE workspace_id='workspace-b' AND digest='sha256:shared'",
			&workspaceBBlobs,
		},
		{
			"SELECT COUNT(*) FROM artifact_workspace_probe_refs WHERE workspace_id='workspace-b' AND digest='sha256:shared'",
			&workspaceBRefs,
		},
	} {
		if err := storeA.DB.QueryRow(check.query).Scan(check.dest); err != nil {
			t.Fatalf("query final workspace state: %v", err)
		}
	}
	if workspaceABlobs != 0 || workspaceARefs != 0 || workspaceBBlobs != 1 || workspaceBRefs != 1 {
		t.Fatalf("final state A blobs/refs=%d/%d B blobs/refs=%d/%d, want 0/0 and 1/1",
			workspaceABlobs, workspaceARefs, workspaceBBlobs, workspaceBRefs)
	}
}
