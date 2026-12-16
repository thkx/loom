package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestSearchArtifactMemoryReturnsTypedWorkspaceScopedEvidence(t *testing.T) {
	s := openArtifactTestStore(t)
	for _, fixture := range []struct {
		workspace string
		ref       string
		content   string
	}{
		{"artifact-search-a", "design-a", "distinctiveartifactsearchmarker belongs to workspace A"},
		{"artifact-search-b", "design-b", "distinctiveartifactsearchmarker belongs to workspace B"},
	} {
		ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: fixture.workspace,
			RefID:       fixture.ref,
			SourcePath:  "docs/design.md",
			FileName:    "design.md",
			Reader:      strings.NewReader(fixture.content),
			MaxBytes:    2048,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 1); err != nil {
			t.Fatal(err)
		}
		if n, err := s.RebuildArtifactMemoryIndex(context.Background(), fixture.workspace); err != nil || n != 1 {
			t.Fatalf("rebuild %s: count=%d err=%v", fixture.workspace, n, err)
		}
	}

	hits, err := s.SearchArtifactMemory(context.Background(), "artifact-search-a", "distinctiveartifactsearchmarker", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("workspace A should see exactly one artifact hit, got %d", len(hits))
	}
	hit := hits[0]
	if hit.EvidenceKind != api.MemoryEvidenceArtifact || hit.SourceID != "artifact:artifact-search-a:design-a" {
		t.Fatalf("unexpected evidence identity: kind=%q source=%q", hit.EvidenceKind, hit.SourceID)
	}
	if hit.Artifact == nil || hit.Artifact.WorkspaceID != "artifact-search-a" ||
		hit.Artifact.RefID != "design-a" || hit.Artifact.FileName != "design.md" ||
		hit.Artifact.SourcePath != "docs/design.md" || hit.Artifact.SHA256 == "" {
		t.Fatalf("artifact provenance missing: %#v", hit.Artifact)
	}
	if hit.EventID != "" || hit.SessionID != "" || hit.JobID != "" || hit.Seq != 0 || hit.Kind != "" {
		t.Fatalf("Artifact hit must not synthesize SessionEvent fields: %#v", hit)
	}
	if !strings.Contains(hit.Payload, "workspace A") {
		t.Fatalf("unexpected artifact payload: %q", hit.Payload)
	}
}

func TestSearchArtifactMemoryHonorsRevocationAndWorkspaceBoundary(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-search-revoke",
		RefID:       "revoked-ref",
		SourcePath:  "docs/private-design.md",
		FileName:    "private-design.md",
		Reader:      strings.NewReader("revokedartifactsearchmarker"),
		MaxBytes:    1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID); err != nil {
		t.Fatal(err)
	}

	foreign, err := s.SearchArtifactMemory(context.Background(), "another-workspace", "revokedartifactsearchmarker", 10)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("foreign workspace must not retrieve artifact: hits=%d err=%v", len(foreign), err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, false, 2); err != nil {
		t.Fatal(err)
	}
	revoked, err := s.SearchArtifactMemory(context.Background(), ref.WorkspaceID, "revokedartifactsearchmarker", 10)
	if err != nil || len(revoked) != 0 {
		t.Fatalf("revoked artifact must not remain searchable: hits=%d err=%v", len(revoked), err)
	}
}

func TestSearchArtifactMemoryRejectsMissingWorkspaceAndHonorsCancellation(t *testing.T) {
	s := openArtifactTestStore(t)
	if _, err := s.SearchArtifactMemory(context.Background(), "", "some search query", 10); err == nil {
		t.Fatal("expected missing workspace to be rejected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.SearchArtifactMemory(ctx, "workspace", "some search query", 10); err == nil {
		t.Fatal("expected cancelled context to be rejected")
	}
}
