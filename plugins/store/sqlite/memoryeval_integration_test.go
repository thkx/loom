package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/internal/memoryeval"
	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
)

// TestSearchEventsMemoryEvalIntegration wires the production SQLite retriever
// into the offline evaluator without introducing private corpus data or a
// production dependency from the store package to the evaluator.
func TestSearchEventsMemoryEvalIntegration(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memoryeval.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	fixtures := []struct {
		job, workspace, eventID, payload string
	}{
		{"job-relevant", "workspace-a", "event-relevant", `{"text":"PostgreSQL connection pool saturation caused request queueing under concurrent load"}`},
		{"job-negative", "workspace-a", "event-negative", `{"text":"PostgreSQL connection pool saturation is not the issue; configuration and default limits were reviewed"}`},
		{"job-other", "workspace-b", "event-other-workspace", `{"text":"PostgreSQL connection pool saturation in another project"}`},
	}
	for i, fixture := range fixtures {
		if err := store.JobStart(fixture.job, "memory evaluation fixture", fixture.workspace, "/work/"+fixture.workspace); err != nil {
			t.Fatalf("create job %s: %v", fixture.job, err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: fixture.eventID, SessionID: fixture.job + ":step", Seq: 0,
			Kind: "tool_call", Time: time.Unix(int64(100+i), 0), Payload: fixture.payload,
		}); err != nil {
			t.Fatalf("append event %s: %v", fixture.eventID, err)
		}
	}

	aliasToEventID := map[string]string{
		"label-relevant": "event-relevant",
		"label-negative": "event-negative",
		"label-foreign":  "event-other-workspace",
	}
	eventIDToAlias := map[string]string{
		"event-relevant":        "label-relevant",
		"event-negative":        "label-negative",
		"event-other-workspace": "label-foreign",
	}
	lookupEvidence := func(ref memoryeval.EvidenceRef) (memoryeval.EvidenceIdentity, bool) {
		if ref.Kind != memoryeval.EvidenceKindSessionEvent {
			return memoryeval.EvidenceIdentity{}, false
		}
		eventID, ok := aliasToEventID[ref.ID]
		if !ok {
			return memoryeval.EvidenceIdentity{}, false
		}
		var workspaceID string
		err := store.DB.QueryRow(`SELECT j.workspace_id
			FROM session_events e
			JOIN jobs j ON j.id = CASE
				WHEN instr(e.session_id, ':') > 0
				THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
				ELSE e.session_id
			END
			WHERE e.id = ?`, eventID).Scan(&workspaceID)
		if err != nil {
			if err == sql.ErrNoRows {
				return memoryeval.EvidenceIdentity{}, false
			}
			t.Fatalf("lookup event workspace for %s: %v", eventID, err)
		}
		return memoryeval.EvidenceIdentity{Kind: memoryeval.EvidenceKindSessionEvent, WorkspaceID: workspaceID}, true
	}

	queries := []memoryeval.Query{{
		QueryID: "synthetic-query-1", WorkspaceID: "workspace-a",
		Query:                "PostgreSQL connection pool saturation",
		RelevantEvidence:     []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindSessionEvent, ID: "label-relevant"}},
		HardNegativeEvidence: []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindSessionEvent, ID: "label-negative"}},
		Category:             "literal-technical", Split: "evaluation",
	}}
	result, err := memoryeval.EvaluateDataset(
		context.Background(), queries, "evaluation", []int{1, 3, 5}, 10,
		lookupEvidence,
		func(ctx context.Context, workspaceID, query string, limit int) ([]memoryeval.Evidence, error) {
			hits, err := store.SearchEvents(ctx, workspaceID, query, limit)
			if err != nil {
				return nil, err
			}
			evidence := make([]memoryeval.Evidence, 0, len(hits))
			for _, hit := range hits {
				alias, ok := eventIDToAlias[hit.Event.ID]
				if !ok {
					continue
				}
				evidence = append(evidence, memoryeval.Evidence{
					Kind: memoryeval.EvidenceKindSessionEvent, WorkspaceID: workspaceID, ID: alias,
				})
			}
			return evidence, nil
		},
	)
	if err != nil {
		t.Fatalf("evaluate SQLite event retrieval: %v", err)
	}
	if result.Aggregate.QueryCount != 1 || result.Aggregate.MacroMRR != 1 {
		t.Fatalf("expected the labelled relevant event at rank 1, got %+v", result.Aggregate)
	}
	if result.Aggregate.MacroPrecisionAt[1] != 1 || result.Aggregate.MacroRecallAt[1] != 1 {
		t.Fatalf("unexpected Precision/Recall@1: %+v", result.Aggregate)
	}
	if result.Cases[0].HardNegativeHitsAt[3] != 1 {
		t.Fatalf("expected the same-workspace hard negative to be counted in top 3, got %+v", result.Cases[0])
	}
	if result.ByCategory["literal-technical"].QueryCount != 1 {
		t.Fatalf("missing category aggregate: %+v", result.ByCategory)
	}
}

// TestCombinedSearchMemoryEvalIntegration wires the production mixed-source
// Store.Search path into the offline evaluator. It verifies that Event and
// explicitly opted-in Artifact results retain typed identities and ranking
// positions through scoring. This remains a deterministic fixture, not a
// real-history relevance baseline.
func TestCombinedSearchMemoryEvalIntegration(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "combined-memoryeval.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "combined-memoryeval-workspace"
	const queryText = "crosssourceevaluationmarker"
	if err := store.JobStart("combined-memoryeval-job", "combined retrieval fixture", workspace, "/work/combined"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "combined-event-relevant", SessionID: "combined-memoryeval-job:step",
		Seq: 1, Kind: "tool_call", Time: time.Unix(100, 0),
		Payload: `{"text":"crosssourceevaluationmarker directly answers the task"}`,
	}); err != nil {
		t.Fatalf("append relevant event: %v", err)
	}

	artifacts := []struct {
		refID, content, alias string
		label                 string
	}{
		{"combined-artifact-partial", "crosssourceevaluationmarker provides useful supporting context", "label-artifact-partial", "partial"},
		{"combined-artifact-negative", "crosssourceevaluationmarker mentions the same topic but does not answer it", "label-artifact-negative", "negative"},
	}
	aliasBySource := map[string]string{
		"combined-event-relevant": "label-event-relevant",
	}
	identityByAlias := map[string]memoryeval.EvidenceIdentity{
		"label-event-relevant": {Kind: memoryeval.EvidenceKindSessionEvent, WorkspaceID: workspace},
	}
	for _, item := range artifacts {
		ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspace, RefID: item.refID,
			SourcePath: "docs/" + item.refID + ".md", FileName: item.refID + ".md",
			Reader: strings.NewReader(item.content), MaxBytes: 2048,
		})
		if err != nil {
			t.Fatalf("capture artifact %s: %v", item.refID, err)
		}
		if err := store.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
			t.Fatalf("opt in artifact %s: %v", item.refID, err)
		}
		sourceID := "artifact:" + workspace + ":" + ref.ID
		aliasBySource[sourceID] = item.alias
		identityByAlias[item.alias] = memoryeval.EvidenceIdentity{Kind: memoryeval.EvidenceKindArtifact, WorkspaceID: workspace}
	}
	if count, err := store.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || count != len(artifacts) {
		t.Fatalf("rebuild Artifact projection: count=%d err=%v", count, err)
	}

	lookup := func(ref memoryeval.EvidenceRef) (memoryeval.EvidenceIdentity, bool) {
		identity, ok := identityByAlias[ref.ID]
		return identity, ok && identity.Kind == ref.Kind
	}
	queries := []memoryeval.Query{{
		QueryID: "synthetic-combined-query", WorkspaceID: workspace,
		Query:                     queryText,
		RelevantEvidence:          []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindSessionEvent, ID: "label-event-relevant"}},
		PartiallyRelevantEvidence: []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindArtifact, ID: "label-artifact-partial"}},
		HardNegativeEvidence:      []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindArtifact, ID: "label-artifact-negative"}},
		Category:                  "mixed-source", Split: "evaluation",
	}}
	result, err := memoryeval.EvaluateDataset(
		context.Background(), queries, "evaluation", []int{1, 3}, 10, lookup,
		func(ctx context.Context, workspaceID, query string, limit int) ([]memoryeval.Evidence, error) {
			hits, err := store.Search(ctx, workspaceID, query, limit)
			if err != nil {
				return nil, err
			}
			evidence := make([]memoryeval.Evidence, 0, len(hits))
			for _, hit := range hits {
				var sourceID string
				var kind memoryeval.EvidenceKind
				switch hit.EvidenceKind {
				case api.MemoryEvidenceSessionEvent:
					if hit.EventID == "" || hit.JobID == "" || hit.SessionID == "" {
						t.Fatalf("incomplete SessionEvent provenance: %+v", hit)
					}
					sourceID = hit.EventID
					kind = memoryeval.EvidenceKindSessionEvent
				case api.MemoryEvidenceArtifact:
					if hit.Artifact == nil || hit.Artifact.RefID == "" ||
						hit.Artifact.WorkspaceID != workspace ||
						hit.SourceID != "artifact:"+workspace+":"+hit.Artifact.RefID {
						t.Fatalf("incomplete or inconsistent Artifact provenance: %+v", hit)
					}
					sourceID = hit.SourceID
					kind = memoryeval.EvidenceKindArtifact
				default:
					t.Fatalf("unsupported production evidence kind %q", hit.EvidenceKind)
				}
				alias, ok := aliasBySource[sourceID]
				if !ok {
					t.Fatalf("production search result was dropped instead of retaining its rank: %+v", hit)
				}
				evidence = append(evidence, memoryeval.Evidence{
					Kind: kind, ID: alias, WorkspaceID: workspaceID,
				})
			}
			return evidence, nil
		},
	)
	if err != nil {
		t.Fatalf("evaluate combined production retrieval: %v", err)
	}
	if result.Aggregate.QueryCount != 1 || result.Aggregate.MacroRecallAt[3] != 1 {
		t.Fatalf("combined evaluator did not retain the relevant Event: %+v", result.Aggregate)
	}
	if result.Cases[0].PartialHitsAt[3] != 1 || result.Cases[0].HardNegativeHitsAt[3] != 1 {
		t.Fatalf("combined evaluator did not retain partial/negative Artifact results: %+v", result.Cases[0])
	}
	if result.ByCategory["mixed-source"].QueryCount != 1 {
		t.Fatalf("missing mixed-source category aggregate: %+v", result.ByCategory)
	}
}
