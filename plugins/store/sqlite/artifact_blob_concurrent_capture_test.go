package sqlite

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// TestArtifactConcurrentCapturesShareOneBlob models two independent capture
// transactions publishing the same workspace-scoped content concurrently.
// The immutable blob is stored once while each capture retains its own ref.
func TestArtifactConcurrentCapturesShareOneBlob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-concurrent-capture.db")
	storeA, err := Open(path)
	if err != nil {
		t.Fatalf("open capture store A: %v", err)
	}
	defer storeA.Close()

	storeB, err := Open(path)
	if err != nil {
		t.Fatalf("open capture store B: %v", err)
	}
	defer storeB.Close()

	if _, err := storeA.DB.Exec(`CREATE TABLE artifact_capture_probe_blobs (
		workspace_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		payload BLOB NOT NULL,
		PRIMARY KEY(workspace_id, digest)
	)`); err != nil {
		t.Fatalf("create blob probe: %v", err)
	}
	if _, err := storeA.DB.Exec(`CREATE TABLE artifact_capture_probe_refs (
		workspace_id TEXT NOT NULL,
		ref_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		PRIMARY KEY(workspace_id, ref_id)
	)`); err != nil {
		t.Fatalf("create ref probe: %v", err)
	}

	payload := bytes.Repeat([]byte("immutable-artifact-payload/"), 4096)
	type capture struct {
		store *Store
		refID string
	}
	captures := []capture{
		{store: storeA, refID: "capture-a"},
		{store: storeB, refID: "capture-b"},
	}

	start := make(chan struct{})
	results := make(chan error, len(captures))
	for _, item := range captures {
		item := item
		go func() {
			<-start
			tx, err := item.store.DB.BeginTx(context.Background(), nil)
			if err != nil {
				results <- fmt.Errorf("%s begin: %w", item.refID, err)
				return
			}
			rollback := func(err error) {
				_ = tx.Rollback()
				results <- err
			}

			if _, err := tx.Exec(`INSERT INTO artifact_capture_probe_blobs(
				workspace_id, digest, payload
			) VALUES(?, ?, ?) ON CONFLICT(workspace_id, digest) DO NOTHING`,
				"workspace-a", "sha256:shared-payload", payload,
			); err != nil {
				rollback(fmt.Errorf("%s insert blob: %w", item.refID, err))
				return
			}

			var storedPayload []byte
			if err := tx.QueryRow(
				"SELECT payload FROM artifact_capture_probe_blobs WHERE workspace_id=? AND digest=?",
				"workspace-a", "sha256:shared-payload",
			).Scan(&storedPayload); err != nil {
				rollback(fmt.Errorf("%s verify blob: %w", item.refID, err))
				return
			}
			if !bytes.Equal(storedPayload, payload) {
				rollback(fmt.Errorf("%s found different bytes for an existing digest", item.refID))
				return
			}

			if _, err := tx.Exec(
				"INSERT INTO artifact_capture_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
				"workspace-a", item.refID, "sha256:shared-payload",
			); err != nil {
				rollback(fmt.Errorf("%s insert ref: %w", item.refID, err))
				return
			}
			if err := tx.Commit(); err != nil {
				results <- fmt.Errorf("%s commit: %w", item.refID, err)
				return
			}
			results <- nil
		}()
	}
	close(start)

	for range captures {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	var blobCount, refCount, joinedCount int
	if err := storeA.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_capture_probe_blobs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:shared-payload",
	).Scan(&blobCount); err != nil {
		t.Fatalf("count shared blob: %v", err)
	}
	if err := storeA.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_capture_probe_refs WHERE workspace_id=? AND digest=?",
		"workspace-a", "sha256:shared-payload",
	).Scan(&refCount); err != nil {
		t.Fatalf("count capture refs: %v", err)
	}
	if err := storeA.DB.QueryRow(`SELECT COUNT(*)
		FROM artifact_capture_probe_refs r
		JOIN artifact_capture_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=? AND r.digest=?`,
		"workspace-a", "sha256:shared-payload",
	).Scan(&joinedCount); err != nil {
		t.Fatalf("count complete ref/blob pairs: %v", err)
	}

	if blobCount != 1 || refCount != 2 || joinedCount != 2 {
		t.Fatalf("concurrent captures produced blobs=%d refs=%d complete_pairs=%d, want 1/2/2",
			blobCount, refCount, joinedCount)
	}
}
