package sqlite

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
)

func TestSearchFusesSessionEventsAndArtifactEvidence(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mixed-memory.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "mixed-memory-workspace"
	if err := store.JobStart("mixed-memory-job", "mixed retrieval fixture", workspace, "/work/mixed"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "mixed-event-id", SessionID: "mixed-memory-job:step", Seq: 2,
		Kind: "tool_call", Time: time.Unix(200, 0),
		Payload: `{"text":"sharedretrievalmarker event evidence"}`,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: workspace, RefID: "mixed-artifact-ref",
		SourcePath: "docs/design.md", FileName: "design.md",
		Reader:   strings.NewReader("sharedretrievalmarker artifact evidence"),
		MaxBytes: 2048,
	})
	if err != nil {
		t.Fatalf("capture artifact: %v", err)
	}
	if err := store.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
		t.Fatalf("opt in artifact: %v", err)
	}
	if count, err := store.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || count != 1 {
		t.Fatalf("rebuild artifact projection: count=%d err=%v", count, err)
	}

	hits, err := store.Search(context.Background(), workspace, "sharedretrievalmarker", 10)
	if err != nil {
		t.Fatalf("mixed search: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected one hit from each source, got %d: %+v", len(hits), hits)
	}
	// Both sources contribute rank 1, so their RRF scores tie. The Artifact
	// was captured after the deliberately old event timestamp and must sort
	// first by evidence time, with the result order stable across repeated runs.
	if hits[0].EvidenceKind != api.MemoryEvidenceArtifact {
		t.Fatalf("equal-score mixed-source tie did not prefer newer evidence: first=%+v", hits[0])
	}
	for attempt := 0; attempt < 5; attempt++ {
		repeated, err := store.Search(context.Background(), workspace, "sharedretrievalmarker", 10)
		if err != nil {
			t.Fatalf("repeated mixed search attempt %d: %v", attempt, err)
		}
		if len(repeated) != 2 || repeated[0].EvidenceKind != api.MemoryEvidenceArtifact ||
			repeated[1].EvidenceKind != api.MemoryEvidenceSessionEvent {
			t.Fatalf("attempt %d changed equal-score mixed-source order: %+v", attempt, repeated)
		}
	}
	seen := map[api.MemoryEvidenceKind]api.MemoryHit{}
	for _, hit := range hits {
		seen[hit.EvidenceKind] = hit
		// Each source contributes its own rank-1 result. The baseline RRF
		// score is therefore 1/(60+1); BM25 values are never compared across
		// the independent source indexes.
		const wantBaselineRRF = 1.0 / 61.0
		if math.Abs(hit.Rank-wantBaselineRRF) > 1e-12 {
			t.Fatalf("unexpected baseline RRF score for %s: got %.12f want %.12f", hit.EvidenceKind, hit.Rank, wantBaselineRRF)
		}
	}
	eventHit, ok := seen[api.MemoryEvidenceSessionEvent]
	if !ok || eventHit.EventID != "mixed-event-id" || eventHit.SourceID != "mixed-event-id" {
		t.Fatalf("SessionEvent provenance missing: %+v", eventHit)
	}
	artifactHit, ok := seen[api.MemoryEvidenceArtifact]
	if !ok || artifactHit.Artifact == nil || artifactHit.Artifact.RefID != "mixed-artifact-ref" ||
		artifactHit.SourceID != "artifact:"+workspace+":mixed-artifact-ref" {
		t.Fatalf("Artifact provenance missing: %+v", artifactHit)
	}
	if artifactHit.EventID != "" || artifactHit.SessionID != "" || artifactHit.JobID != "" ||
		artifactHit.Seq != 0 || artifactHit.Kind != "" {
		t.Fatalf("Artifact hit must not acquire SessionEvent fields: %+v", artifactHit)
	}

	limited, err := store.Search(context.Background(), workspace, "sharedretrievalmarker", 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("mixed result limit not enforced: hits=%d err=%v", len(limited), err)
	}
	foreign, err := store.Search(context.Background(), "other-workspace", "sharedretrievalmarker", 10)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("mixed search leaked across workspaces: hits=%d err=%v", len(foreign), err)
	}
}

func TestSearchMixedSourcesHonorsArtifactRevocation(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mixed-memory-revoke.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "mixed-revoke-workspace"
	ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: workspace, RefID: "revoked-artifact",
		SourcePath: "docs/revoked.md", FileName: "revoked.md",
		Reader:   strings.NewReader("revokedmixedretrievalmarker"),
		MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture artifact: %v", err)
	}
	if err := store.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
		t.Fatalf("opt in artifact: %v", err)
	}
	if _, err := store.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil {
		t.Fatalf("rebuild artifact projection: %v", err)
	}
	if err := store.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, false, 2); err != nil {
		t.Fatalf("revoke artifact: %v", err)
	}
	hits, err := store.Search(context.Background(), workspace, "revokedmixedretrievalmarker", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("revoked Artifact remained in mixed search: hits=%d err=%v", len(hits), err)
	}
}

func TestSearchRejectsOversizedRawQueryBeforeTrimming(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mixed-memory-query-limit.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for name, query := range map[string]string{
		"content":           strings.Repeat("a", maxMemorySearchQueryBytes+1),
		"whitespace prefix": strings.Repeat(" ", maxMemorySearchQueryBytes) + "x",
		"whitespace only":   strings.Repeat(" ", maxMemorySearchQueryBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := store.Search(context.Background(), "workspace-query-limit", query, 5); err == nil ||
				!strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("expected oversized mixed-search query rejection, got %v", err)
			}
		})
	}
}

// Equal FTS5 BM25 scores must have a stable secondary order before LIMIT is
// applied; otherwise mixed-source RRF can inherit nondeterministic event ranks.
func TestSearchEventsBreaksEqualRankTiesDeterministically(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mixed-memory-ties.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "mixed-memory-ties-workspace"
	const jobID = "mixed-memory-ties-job"
	if err := store.JobStart(jobID, "equal-rank event fixtures", workspace, "/work/mixed-ties"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	for i, id := range []string{"tie-event-c", "tie-event-a", "tie-event-b"} {
		if err := store.AppendEvent(eventlog.Row{
			ID: id, SessionID: jobID + ":step", Seq: i + 1,
			Kind: "tool_call", Time: time.Unix(500, 0),
			Payload: `{"text":"stableorderingmarker identical evidence payload"}`,
		}); err != nil {
			t.Fatalf("append event %s: %v", id, err)
		}
	}

	want := []string{"tie-event-a", "tie-event-b", "tie-event-c"}
	for attempt := 0; attempt < 5; attempt++ {
		hits, err := store.SearchEvents(context.Background(), workspace, "stableorderingmarker", 10)
		if err != nil {
			t.Fatalf("search events attempt %d: %v", attempt, err)
		}
		if len(hits) != len(want) {
			t.Fatalf("expected %d equal-rank hits, got %d: %+v", len(want), len(hits), hits)
		}
		for i, id := range want {
			if hits[i].Event.ID != id {
				t.Fatalf("attempt %d rank %d: got %q, want %q", attempt, i, hits[i].Event.ID, id)
			}
		}
	}
}
