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

func TestArtifactMemoryPolicyVersionChangeInvalidatesProjectionUntilRebuild(t *testing.T) {
	s := openArtifactTestStore(t)
	const workspace, refID, marker = "artifact-policy-version", "versioned-ref", "policyversionmarker"
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: workspace, RefID: refID,
		SourcePath: "docs/versioned.md", FileName: "versioned.md",
		Reader: strings.NewReader(marker + " original content"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || n != 1 {
		t.Fatalf("initial rebuild: count=%d err=%v", n, err)
	}
	hits, err := s.SearchArtifactMemory(context.Background(), workspace, marker, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("initial projection should be searchable: hits=%d err=%v", len(hits), err)
	}

	if err := s.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 2); err != nil {
		t.Fatal(err)
	}
	hits, err = s.SearchArtifactMemory(context.Background(), workspace, marker, 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("policy mutation must invalidate old projection until rebuild: hits=%d err=%v", len(hits), err)
	}
	if n, err := s.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || n != 1 {
		t.Fatalf("rebuild with new policy version: count=%d err=%v", n, err)
	}
	hits, err = s.SearchArtifactMemory(context.Background(), workspace, marker, 10)
	if err != nil || len(hits) != 1 || hits[0].Artifact == nil {
		t.Fatalf("rebuilt projection should be searchable with new policy version: hits=%d err=%v", len(hits), err)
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
