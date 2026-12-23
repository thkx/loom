package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/pack/memory"
)

func saveArtifactDerivedMemory(t *testing.T, store *Store, workspaceID, refID, memoryID string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveDerivedMemory(context.Background(), memory.DerivedMemory{
		ID: memoryID, WorkspaceID: workspaceID, Kind: memory.MemoryKindFact,
		Content:  "artifact-derived private content",
		Sources:  []memory.MemorySourceRef{{WorkspaceID: workspaceID, Kind: memory.MemorySourceArtifact, ID: refID}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("save artifact-derived memory: %v", err)
	}
}

func captureArtifactForInvalidationTest(t *testing.T, store *Store, workspaceID, refID string) {
	t.Helper()
	if _, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: workspaceID, RefID: refID, SourcePath: "out/result.txt",
		FileName: "result.txt", Reader: strings.NewReader("artifact payload"), MaxBytes: 1024,
	}); err != nil {
		t.Fatalf("capture artifact %s: %v", refID, err)
	}
}

func TestDeleteArtifactRefErasesDerivedLineageAtomically(t *testing.T) {
	store := openArtifactTestStore(t)
	captureArtifactForInvalidationTest(t, store, "workspace-artifact-delete", "ref-delete")
	saveArtifactDerivedMemory(t, store, "workspace-artifact-delete", "ref-delete", "memory-delete")

	deleted, err := store.DeleteArtifactRef(context.Background(), "workspace-artifact-delete", "ref-delete")
	if err != nil || !deleted {
		t.Fatalf("delete artifact ref: deleted=%v err=%v", deleted, err)
	}
	derived, err := store.LoadDerivedMemories(context.Background(), "workspace-artifact-delete")
	if err != nil {
		t.Fatal(err)
	}
	if len(derived) != 0 {
		t.Fatalf("artifact-derived content survived explicit ref erasure: %+v", derived)
	}
	var refs, blobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", "workspace-artifact-delete").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", "workspace-artifact-delete").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if refs != 0 || blobs != 0 {
		t.Fatalf("artifact deletion incomplete: refs=%d blobs=%d", refs, blobs)
	}
}

func TestDeleteArtifactRefRollsBackDerivedErasureWhenSourceDeleteFails(t *testing.T) {
	store := openArtifactTestStore(t)
	captureArtifactForInvalidationTest(t, store, "workspace-artifact-rollback", "ref-rollback")
	saveArtifactDerivedMemory(t, store, "workspace-artifact-rollback", "ref-rollback", "memory-rollback")

	if _, err := store.DB.Exec(`CREATE TRIGGER reject_artifact_ref_delete
		BEFORE DELETE ON artifact_refs
		BEGIN SELECT RAISE(ABORT, 'injected artifact ref delete failure'); END`); err != nil {
		t.Fatal(err)
	}
	if deleted, err := store.DeleteArtifactRef(context.Background(), "workspace-artifact-rollback", "ref-rollback"); err == nil || deleted {
		t.Fatalf("expected atomic delete failure, deleted=%v err=%v", deleted, err)
	}
	derived, err := store.LoadDerivedMemories(context.Background(), "workspace-artifact-rollback")
	if err != nil {
		t.Fatal(err)
	}
	if len(derived) != 1 || derived[0].ID != "memory-rollback" {
		t.Fatalf("failed artifact deletion must roll back derived erasure: %+v", derived)
	}
	var refs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", "workspace-artifact-rollback").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if refs != 1 {
		t.Fatalf("failed artifact deletion must preserve source ref, got %d", refs)
	}
}

func TestDeleteWorkspaceArtifactsErasesAllDerivedArtifactLineage(t *testing.T) {
	store := openArtifactTestStore(t)
	captureArtifactForInvalidationTest(t, store, "workspace-artifact-all", "ref-all-a")
	captureArtifactForInvalidationTest(t, store, "workspace-artifact-all", "ref-all-b")
	saveArtifactDerivedMemory(t, store, "workspace-artifact-all", "ref-all-a", "memory-all-a")
	saveArtifactDerivedMemory(t, store, "workspace-artifact-all", "ref-all-b", "memory-all-b")

	refs, blobs, err := store.DeleteWorkspaceArtifacts(context.Background(), "workspace-artifact-all")
	if err != nil {
		t.Fatalf("delete workspace artifacts: %v", err)
	}
	if refs != 2 || blobs != 1 {
		t.Fatalf("unexpected deleted artifact counts: refs=%d blobs=%d", refs, blobs)
	}
	derived, err := store.LoadDerivedMemories(context.Background(), "workspace-artifact-all")
	if err != nil {
		t.Fatal(err)
	}
	if len(derived) != 0 {
		t.Fatalf("workspace artifact erasure left derived content: %+v", derived)
	}
}
