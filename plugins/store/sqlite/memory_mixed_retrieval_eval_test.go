package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
)

// This task-derived mixed-source evaluation is a deterministic smoke test.
// It validates that both source kinds participate in the same retrieval path;
// it is not a substitute for labelled evaluation on real user histories.
func TestMixedMemoryRetrievalTaskDerivedEvaluation(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mixed-memory-eval.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "mixed-eval-workspace"
	type fixture struct {
		query, expectedSource string
		kind                  api.MemoryEvidenceKind
	}
	cases := []fixture{
		{"eventrecoverymarker", "event:mixed-eval-event-recovery", api.MemoryEvidenceSessionEvent},
		{"artifactdesignmarker", "artifact:" + workspace + ":mixed-eval-artifact-design", api.MemoryEvidenceArtifact},
		{"eventresumemarker", "event:mixed-eval-event-resume", api.MemoryEvidenceSessionEvent},
		{"artifactpolicy marker", "artifact:" + workspace + ":mixed-eval-artifact-policy", api.MemoryEvidenceArtifact},
	}

	for i, tc := range cases {
		if tc.kind == api.MemoryEvidenceSessionEvent {
			jobID := "mixed-eval-job-" + tc.expectedSource
			if err := store.JobStart(jobID, "mixed retrieval evaluation", workspace, "/work/mixed-eval"); err != nil {
				t.Fatalf("create job %s: %v", jobID, err)
			}
			if err := store.AppendEvent(eventlog.Row{
				ID: strings.TrimPrefix(tc.expectedSource, "event:"),
				SessionID: jobID + ":step", Seq: 0, Kind: "tool_call",
				Time: time.Unix(int64(100+i), 0),
				Payload: `{"text":"` + strings.ReplaceAll(tc.query, " ", "") + ` authoritative event evidence"}`,
			}); err != nil {
				t.Fatalf("append event for %q: %v", tc.query, err)
			}
			continue
		}

		refID := strings.TrimPrefix(tc.expectedSource, "artifact:"+workspace+":")
		ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspace, RefID: refID,
			SourcePath: "docs/" + refID + ".md", FileName: refID + ".md",
			Reader: strings.NewReader(strings.ReplaceAll(tc.query, " ", "") + " authoritative artifact evidence"),
			MaxBytes: 2048,
		})
		if err != nil {
			t.Fatalf("capture Artifact %s: %v", refID, err)
		}
		if err := store.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
			t.Fatalf("opt in Artifact %s: %v", refID, err)
		}
	}

	if count, err := store.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || count != 2 {
		t.Fatalf("rebuild Artifact projection: count=%d err=%v", count, err)
	}

	const k = 3
	var reciprocalRankSum float64
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			hits, err := store.Search(context.Background(), workspace, tc.query, k)
			if err != nil {
				t.Fatalf("mixed search %q: %v", tc.query, err)
			}
			found := false
			for i, hit := range hits {
				key := string(hit.EvidenceKind) + ":" + hit.SourceID
				if tc.kind == api.MemoryEvidenceArtifact {
					key = string(hit.EvidenceKind) + ":" + hit.SourceID
				}
				if key == string(tc.kind)+":"+strings.TrimPrefix(tc.expectedSource, string(tc.kind)+":") ||
					(tc.kind == api.MemoryEvidenceSessionEvent && hit.EventID == strings.TrimPrefix(tc.expectedSource, "event:")) ||
					(tc.kind == api.MemoryEvidenceArtifact && hit.SourceID == strings.TrimPrefix(tc.expectedSource, "artifact:")) {
					found = true
					reciprocalRankSum += 1 / float64(i+1)
					break
				}
			}
			if !found {
				t.Errorf("expected %s evidence %q in top %d; got %+v", tc.kind, tc.expectedSource, k, hits)
			}

			// A second identical query must preserve the complete typed ordering.
			again, err := store.Search(context.Background(), workspace, tc.query, k)
			if err != nil {
				t.Fatalf("repeat mixed search %q: %v", tc.query, err)
			}
			if len(again) != len(hits) {
				t.Fatalf("repeat query changed result count: first=%d second=%d", len(hits), len(again))
			}
			for i := range hits {
				if hits[i].EvidenceKind != again[i].EvidenceKind || hits[i].SourceID != again[i].SourceID {
					t.Fatalf("repeat query changed rank order at %d: first=%+v second=%+v", i, hits[i], again[i])
				}
			}
		})
	}
	meanReciprocalRank := reciprocalRankSum / float64(len(cases))
	t.Logf("mixed task-derived MRR@%d=%.3f across %d event/Artifact queries", k, meanReciprocalRank, len(cases))
	if meanReciprocalRank < 1 {
		t.Fatalf("mixed task-derived MRR@%d fell below 1.0: %.3f", k, meanReciprocalRank)
	}

	foreign, err := store.Search(context.Background(), "different-workspace", "artifactdesignmarker", k)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("mixed evaluation leaked across workspaces: hits=%d err=%v", len(foreign), err)
	}
}
