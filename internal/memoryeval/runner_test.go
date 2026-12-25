package memoryeval

import (
	"context"
	"strings"
	"testing"
)

func TestEvaluateDatasetUsesOneSplitAndReportsCategories(t *testing.T) {
	queries := []Query{
		{QueryID: "dev-1", WorkspaceID: "ws-a", Query: "development lookup", RelevantEventIDs: []string{"event-a"}, Category: "literal", Split: "development"},
		{QueryID: "eval-1", WorkspaceID: "ws-a", Query: "evaluation lookup", RelevantEventIDs: []string{"event-b"}, Category: "paraphrase", Split: "evaluation"},
		{QueryID: "eval-2", WorkspaceID: "ws-a", Query: "second evaluation lookup", RelevantEventIDs: []string{"event-c"}, Category: "paraphrase", Split: "evaluation"},
	}
	lookups := map[string]string{"event-a": "ws-a", "event-b": "ws-a", "event-c": "ws-a"}
	calls := 0
	result, err := EvaluateDataset(context.Background(), queries, "evaluation", []int{1, 3}, 5,
		func(id string) (string, bool) {
			workspace, ok := lookups[id]
			return workspace, ok
		},
		func(_ context.Context, workspaceID, query string, limit int) ([]Evidence, error) {
			calls++
			if workspaceID != "ws-a" || limit != 5 {
				t.Fatalf("unexpected search scope/limit: %q/%d", workspaceID, limit)
			}
			switch query {
			case "evaluation lookup":
				return []Evidence{{WorkspaceID: "ws-a", EventID: "event-b"}}, nil
			case "second evaluation lookup":
				return []Evidence{{WorkspaceID: "ws-a", EventID: "event-c"}}, nil
			default:
				t.Fatalf("development query must not be searched: %q", query)
				return nil, nil
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || result.Aggregate.QueryCount != 2 || len(result.Cases) != 2 {
		t.Fatalf("unexpected evaluation result: calls=%d result=%+v", calls, result)
	}
	if result.Aggregate.MacroMRR != 1 || result.ByCategory["paraphrase"].QueryCount != 2 {
		t.Fatalf("unexpected metrics: %+v", result)
	}
	if result.Cases[0].QueryID != "eval-1" || result.Split != "evaluation" {
		t.Fatalf("unexpected split/case order: %+v", result)
	}
}

func TestEvaluateDatasetRejectsInvalidInputsAndMissingSplit(t *testing.T) {
	query := Query{QueryID: "q", WorkspaceID: "ws", Query: "lookup", RelevantEventIDs: []string{"e"}, Category: "literal", Split: "evaluation"}
	lookup := func(string) (string, bool) { return "ws", true }
	search := func(context.Context, string, string, int) ([]Evidence, error) { return nil, nil }

	if _, err := EvaluateDataset(context.Background(), []Query{query}, "development", []int{1}, 5, lookup, search); err == nil {
		t.Fatal("expected empty split rejection")
	}
	if _, err := EvaluateDataset(context.Background(), []Query{query}, "evaluation", []int{1}, 5, nil, search); err == nil {
		t.Fatal("expected missing lookup rejection")
	}
	if _, err := EvaluateDataset(context.Background(), []Query{query}, "evaluation", []int{1}, 5, lookup, nil); err == nil {
		t.Fatal("expected missing retrieval rejection")
	}
}

func TestEvaluateDatasetRejectsUnverifiedSearchEvidence(t *testing.T) {
	query := Query{
		QueryID: "q", WorkspaceID: "ws-a", Query: "lookup",
		RelevantEventIDs: []string{"label-event"}, Category: "literal", Split: "evaluation",
	}
	tests := []struct {
		name      string
		evidence  Evidence
		resultID  string
		resultWS  string
		wantError string
	}{
		{
			name:      "result identity missing from local corpus",
			evidence:  Evidence{WorkspaceID: "ws-a", EventID: "unknown-event"},
			wantError: "does not exist in the local corpus",
		},
		{
			name:      "foreign result with truthful workspace",
			evidence:  Evidence{WorkspaceID: "ws-b", EventID: "foreign-event"},
			resultID:  "foreign-event",
			resultWS:  "ws-b",
			wantError: "authoritative workspace is \"ws-b\"",
		},
		{
			name:      "adapter forges current workspace for foreign result",
			evidence:  Evidence{WorkspaceID: "ws-a", EventID: "foreign-event"},
			resultID:  "foreign-event",
			resultWS:  "ws-b",
			wantError: "authoritative workspace is \"ws-b\"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(id string) (string, bool) {
				switch id {
				case "label-event":
					return "ws-a", true
				case tt.resultID:
					return tt.resultWS, tt.resultWS != ""
				default:
					return "", false
				}
			}
			_, err := EvaluateDataset(
				context.Background(), []Query{query}, "evaluation", []int{1}, 5,
				lookup,
				func(context.Context, string, string, int) ([]Evidence, error) {
					return []Evidence{tt.evidence}, nil
				},
			)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("expected error containing %q, got %v", tt.wantError, err)
			}
		})
	}
}

func TestEvaluateDatasetRejectsLimitBelowMaximumCutoff(t *testing.T) {
	query := Query{
		QueryID: "q", WorkspaceID: "ws-a", Query: "lookup",
		RelevantEventIDs: []string{"event-a"}, Category: "literal", Split: "evaluation",
	}
	searchCalled := false
	_, err := EvaluateDataset(
		context.Background(), []Query{query}, "evaluation", []int{1, 3, 5}, 3,
		func(string) (string, bool) { return "ws-a", true },
		func(context.Context, string, string, int) ([]Evidence, error) {
			searchCalled = true
			return nil, nil
		},
	)
	if err == nil || !strings.Contains(err.Error(), "smaller than maximum evaluation cutoff 5") {
		t.Fatalf("expected insufficient retrieval limit rejection, got %v", err)
	}
	if searchCalled {
		t.Fatal("retrieval must not run when limit is smaller than the maximum cutoff")
	}
}

func TestEvaluateDatasetRejectsSearchResultsOverLimit(t *testing.T) {
	query := Query{
		QueryID: "q", WorkspaceID: "ws-a", Query: "lookup",
		RelevantEventIDs: []string{"event-a"}, Category: "literal", Split: "evaluation",
	}
	lookup := func(id string) (string, bool) {
		if id == "event-a" || id == "event-b" {
			return "ws-a", true
		}
		return "", false
	}
	_, err := EvaluateDataset(
		context.Background(), []Query{query}, "evaluation", []int{1}, 1,
		lookup,
		func(context.Context, string, string, int) ([]Evidence, error) {
			return []Evidence{
				{WorkspaceID: "ws-a", EventID: "event-a"},
				{WorkspaceID: "ws-a", EventID: "event-b"},
			}, nil
		},
	)
	if err == nil || !strings.Contains(err.Error(), "exceeding requested limit 1") {
		t.Fatalf("expected over-limit retrieval rejection, got %v", err)
	}
}

func TestEvaluateDatasetRejectsCancellationAfterSearchReturns(t *testing.T) {
	query := Query{
		QueryID: "q", WorkspaceID: "ws-a", Query: "lookup",
		RelevantEventIDs: []string{"event-a"}, Category: "literal", Split: "evaluation",
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := EvaluateDataset(
		ctx, []Query{query}, "evaluation", []int{1}, 1,
		func(id string) (string, bool) {
			return "ws-a", id == "event-a"
		},
		func(context.Context, string, string, int) ([]Evidence, error) {
			cancel()
			// Simulate an adapter that does not propagate cancellation and
			// returns a plausible partial page anyway.
			return []Evidence{{WorkspaceID: "ws-a", EventID: "event-a"}}, nil
		},
	)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled after retrieval, got %v", err)
	}
}
