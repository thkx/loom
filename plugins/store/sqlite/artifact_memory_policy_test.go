package sqlite

import (
	"context"
	"strings"
	"testing"
)

func TestArtifactMemoryIndexingPolicyDefaultsOffAndRequiresExplicitOptIn(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-policy-ws", RefID: "ref-policy",
		SourcePath: "notes/design.md", FileName: "design.md",
		Reader: strings.NewReader("# private design"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	enabled, version, err := s.ArtifactMemoryIndexingEnabled(context.Background(), ref.WorkspaceID, ref.ID)
	if err != nil || enabled || version != 0 {
		t.Fatalf("capture must leave indexing disabled by default: enabled=%v version=%d err=%v", enabled, version, err)
	}

	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	enabled, version, err = s.ArtifactMemoryIndexingEnabled(context.Background(), ref.WorkspaceID, ref.ID)
	if err != nil || !enabled || version != 1 {
		t.Fatalf("explicit opt-in not persisted: enabled=%v version=%d err=%v", enabled, version, err)
	}

	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, false, 2); err != nil {
		t.Fatal(err)
	}
	enabled, version, err = s.ArtifactMemoryIndexingEnabled(context.Background(), ref.WorkspaceID, ref.ID)
	if err != nil || enabled || version != 2 {
		t.Fatalf("explicit revocation not persisted: enabled=%v version=%d err=%v", enabled, version, err)
	}
}

func TestArtifactMemoryIndexingPolicyCannotCrossWorkspaceOrReferenceMissingArtifact(t *testing.T) {
	s := openArtifactTestStore(t)
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-policy-a", RefID: "ref-a",
		SourcePath: "notes/a.md", FileName: "a.md",
		Reader: strings.NewReader("workspace A"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), "artifact-policy-b", "ref-a", true, 1); err == nil {
		t.Fatal("expected missing workspace-scoped ref to be rejected")
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), "artifact-policy-a", "missing-ref", true, 1); err == nil {
		t.Fatal("expected missing ref to be rejected")
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), "artifact-policy-a", "ref-a", true, 0); err == nil {
		t.Fatal("expected invalid policy version to be rejected")
	}
}

func TestDeletingArtifactRefCascadesItsIndexingPolicy(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-policy-delete", RefID: "ref-delete",
		SourcePath: "docs/delete.md", FileName: "delete.md",
		Reader: strings.NewReader("delete policy with ref"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteArtifactRef(context.Background(), ref.WorkspaceID, ref.ID)
	if err != nil || !deleted {
		t.Fatalf("delete artifact ref: deleted=%v err=%v", deleted, err)
	}
	enabled, version, err := s.ArtifactMemoryIndexingEnabled(context.Background(), ref.WorkspaceID, ref.ID)
	if err != nil || enabled || version != 0 {
		t.Fatalf("deleted ref must not retain an indexing policy: enabled=%v version=%d err=%v", enabled, version, err)
	}
}
