package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Artifact retrieval must use the same bounded pairwise fallback contract as
// SessionEvent retrieval: recover two-term evidence, reject one-term decoys.
func TestSearchArtifactMemoryPairwiseFallbackRequiresTwoTerms(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "artifact-pairwise-fallback.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "artifact-pairwise-fallback-workspace"
	fixtures := []struct {
		refID, content string
	}{
		{"target", "orphanalpha orphanbeta supporting artifact evidence"},
		{"single-term-decoy", "orphanalpha unrelated generic artifact material"},
	}
	for _, fixture := range fixtures {
		ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspace, RefID: fixture.refID,
			SourcePath: "docs/" + fixture.refID + ".md", FileName: fixture.refID + ".md",
			Reader: strings.NewReader(fixture.content), MaxBytes: 2048,
		})
		if err != nil {
			t.Fatalf("capture artifact %s: %v", fixture.refID, err)
		}
		if err := store.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
			t.Fatalf("enable artifact indexing %s: %v", fixture.refID, err)
		}
	}
	if count, err := store.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || count != 2 {
		t.Fatalf("rebuild artifact memory index: count=%d err=%v", count, err)
	}

	hits, err := store.SearchArtifactMemory(context.Background(), workspace, "orphanalpha orphanbeta orphancharlie", 10)
	if err != nil {
		t.Fatalf("search artifact memory: %v", err)
	}
	foundTarget, foundSingleTermDecoy := false, false
	for _, hit := range hits {
		if hit.Artifact == nil {
			t.Fatalf("artifact search returned untyped evidence: %+v", hit)
		}
		switch hit.Artifact.RefID {
		case "target":
			foundTarget = true
		case "single-term-decoy":
			foundSingleTermDecoy = true
		}
	}
	if !foundTarget {
		t.Fatalf("pairwise fallback failed to recover artifact matching two terms: %+v", hits)
	}
	if foundSingleTermDecoy {
		t.Fatalf("pairwise fallback admitted artifact matching only one term: %+v", hits)
	}
}
