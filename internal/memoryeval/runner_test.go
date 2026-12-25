package memoryeval

import (
	"context"
	"reflect"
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
	if !reflect.DeepEqual(result.Cases[0].QueryID, "eval-1") || result.Split != "evaluation" {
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
