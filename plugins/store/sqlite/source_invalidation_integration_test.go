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

func saveArtifactDerivedMemorySuccessor(t *testing.T, store *Store, workspaceID, parentID, successorID string) {
	t.Helper()
	records, err := store.LoadDerivedMemories(context.Background(), workspaceID)
	if err != nil {
		t.Fatalf("load parent derived memory: %v", err)
	}
	var parent *memory.DerivedMemory
	for i := range records {
		if records[i].ID == parentID {
			parent = &records[i]
			break
		}
	}
	if parent == nil {
		t.Fatalf("parent derived memory %q not found", parentID)
	}
	successor := *parent
	successor.ID = successorID
	successor.SupersedesIDs = []string{parentID}
	successor.Revision = parent.Revision + 1
	successor.UpdatedAt = parent.UpdatedAt.Add(time.Minute)
	if err := store.SaveDerivedMemory(context.Background(), successor); err != nil {
		t.Fatalf("save derived-memory successor: %v", err)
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
	saveArtifactDerivedMemorySuccessor(t, store, "workspace-artifact-delete", "memory-delete", "memory-delete-v2")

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
	saveArtifactDerivedMemorySuccessor(t, store, "workspace-artifact-rollback", "memory-rollback", "memory-rollback-v2")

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
	if len(derived) != 2 {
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

func TestDeleteWorkspaceArtifactsRollsBackDerivedErasureWhenBlobDeleteFails(t *testing.T) {
	store := openArtifactTestStore(t)
	captureArtifactForInvalidationTest(t, store, "workspace-artifact-all-rollback", "ref-all-rollback")
	saveArtifactDerivedMemory(t, store, "workspace-artifact-all-rollback", "ref-all-rollback", "memory-all-rollback")
	saveArtifactDerivedMemorySuccessor(t, store, "workspace-artifact-all-rollback", "memory-all-rollback", "memory-all-rollback-v2")

	if _, err := store.DB.Exec(`CREATE TRIGGER reject_workspace_artifact_blob_delete
		BEFORE DELETE ON artifact_blobs
		BEGIN SELECT RAISE(ABORT, 'injected workspace artifact blob delete failure'); END`); err != nil {
		t.Fatal(err)
	}
	if refs, blobs, err := store.DeleteWorkspaceArtifacts(context.Background(), "workspace-artifact-all-rollback"); err == nil || refs != 0 || blobs != 0 {
		t.Fatalf("expected atomic workspace artifact delete failure, refs=%d blobs=%d err=%v", refs, blobs, err)
	}
	derived, err := store.LoadDerivedMemories(context.Background(), "workspace-artifact-all-rollback")
	if err != nil {
		t.Fatal(err)
	}
	if len(derived) != 2 {
		t.Fatalf("failed workspace artifact deletion must roll back derived lineage erasure: %+v", derived)
	}
	var refs, blobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", "workspace-artifact-all-rollback").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", "workspace-artifact-all-rollback").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if refs != 1 || blobs != 1 {
		t.Fatalf("failed workspace artifact deletion must preserve source data: refs=%d blobs=%d", refs, blobs)
	}
}
