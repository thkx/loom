package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/internal/memoryeval"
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
		"event-negative":         "label-negative",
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
