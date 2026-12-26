package memoryeval

import (
	"context"
	"strings"
	"testing"
)

func eventRef(id string) EvidenceRef {
	return EvidenceRef{Kind: EvidenceKindSessionEvent, ID: id}
}

func artifactRef(id string) EvidenceRef {
	return EvidenceRef{Kind: EvidenceKindArtifact, ID: id}
}

func TestEvaluateDatasetUsesOneSplitAndReportsCategories(t *testing.T) {
	queries := []Query{
		{QueryID: "dev-1", WorkspaceID: "ws-a", Query: "development lookup", RelevantEvidence: []EvidenceRef{eventRef("event-a")}, Category: "literal", Split: "development"},
		{QueryID: "eval-1", WorkspaceID: "ws-a", Query: "evaluation lookup", RelevantEvidence: []EvidenceRef{eventRef("event-b")}, Category: "paraphrase", Split: "evaluation"},
		{QueryID: "eval-2", WorkspaceID: "ws-a", Query: "second evaluation lookup", RelevantEvidence: []EvidenceRef{artifactRef("event-c")}, Category: "paraphrase", Split: "evaluation"},
	}
	lookups := map[EvidenceRef]EvidenceIdentity{
		eventRef("event-a"):    {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"},
		eventRef("event-b"):    {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"},
		artifactRef("event-c"): {Kind: EvidenceKindArtifact, WorkspaceID: "ws-a"},
	}
	calls := 0
	result, err := EvaluateDataset(context.Background(), queries, "evaluation", []int{1, 3}, 5,
		func(ref EvidenceRef) (EvidenceIdentity, bool) {
			identity, ok := lookups[ref]
			return identity, ok
		},
		func(_ context.Context, workspaceID, query string, limit int) ([]Evidence, error) {
			calls++
			if workspaceID != "ws-a" || limit != 5 {
				t.Fatalf("unexpected search scope/limit: %q/%d", workspaceID, limit)
			}
			switch query {
			case "evaluation lookup":
				return []Evidence{{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "event-b"}}, nil
			case "second evaluation lookup":
				return []Evidence{{Kind: EvidenceKindArtifact, WorkspaceID: "ws-a", ID: "event-c"}}, nil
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
	query := Query{QueryID: "q", WorkspaceID: "ws", Query: "lookup", RelevantEvidence: []EvidenceRef{eventRef("e")}, Category: "literal", Split: "evaluation"}
	lookup := func(EvidenceRef) (EvidenceIdentity, bool) {
		return EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws"}, true
	}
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
	query := Query{QueryID: "q", WorkspaceID: "ws-a", Query: "lookup", RelevantEvidence: []EvidenceRef{eventRef("label-event")}, Category: "literal", Split: "evaluation"}
	tests := []struct {
		name      string
		evidence  Evidence
		resultRef EvidenceRef
		result    EvidenceIdentity
		found     bool
		wantError string
	}{
		{name: "result identity missing from local corpus", evidence: Evidence{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "unknown-event"}, resultRef: eventRef("unknown-event"), wantError: "does not exist in the local corpus"},
		{name: "foreign result with truthful workspace", evidence: Evidence{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-b", ID: "foreign-event"}, resultRef: eventRef("foreign-event"), result: EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-b"}, found: true, wantError: "authoritative workspace is \"ws-b\""},
		{name: "adapter forges current workspace for foreign result", evidence: Evidence{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "foreign-event"}, resultRef: eventRef("foreign-event"), result: EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-b"}, found: true, wantError: "authoritative workspace is \"ws-b\""},
		{name: "result kind disagrees with authoritative source", evidence: Evidence{Kind: EvidenceKindArtifact, WorkspaceID: "ws-a", ID: "wrong-kind"}, resultRef: artifactRef("wrong-kind"), result: EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"}, found: true, wantError: "authoritative kind is \"session_event\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(ref EvidenceRef) (EvidenceIdentity, bool) {
				if ref == eventRef("label-event") {
					return EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"}, true
				}
				if ref == tt.resultRef {
					return tt.result, tt.found
				}
				return EvidenceIdentity{}, false
			}
			_, err := EvaluateDataset(context.Background(), []Query{query}, "evaluation", []int{1}, 5,
				lookup, func(context.Context, string, string, int) ([]Evidence, error) { return []Evidence{tt.evidence}, nil })
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("expected error containing %q, got %v", tt.wantError, err)
			}
		})
	}
}

func TestEvaluateDatasetRejectsLimitBelowMaximumCutoff(t *testing.T) {
	query := Query{QueryID: "q", WorkspaceID: "ws-a", Query: "lookup", RelevantEvidence: []EvidenceRef{eventRef("event-a")}, Category: "literal", Split: "evaluation"}
	searchCalled := false
	_, err := EvaluateDataset(context.Background(), []Query{query}, "evaluation", []int{1, 3, 5}, 3,
		func(EvidenceRef) (EvidenceIdentity, bool) {
			return EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"}, true
		},
		func(context.Context, string, string, int) ([]Evidence, error) { searchCalled = true; return nil, nil })
	if err == nil || !strings.Contains(err.Error(), "smaller than maximum evaluation cutoff 5") {
		t.Fatalf("expected insufficient retrieval limit rejection, got %v", err)
	}
	if searchCalled {
		t.Fatal("retrieval must not run when limit is smaller than the maximum cutoff")
	}
}

func TestEvaluateDatasetRejectsSearchResultsOverLimit(t *testing.T) {
	query := Query{QueryID: "q", WorkspaceID: "ws-a", Query: "lookup", RelevantEvidence: []EvidenceRef{eventRef("event-a")}, Category: "literal", Split: "evaluation"}
	lookup := func(ref EvidenceRef) (EvidenceIdentity, bool) {
		if ref == eventRef("event-a") || ref == eventRef("event-b") {
			return EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"}, true
		}
		return EvidenceIdentity{}, false
	}
	_, err := EvaluateDataset(context.Background(), []Query{query}, "evaluation", []int{1}, 1, lookup,
		func(context.Context, string, string, int) ([]Evidence, error) {
			return []Evidence{{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "event-a"}, {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "event-b"}}, nil
		})
	if err == nil || !strings.Contains(err.Error(), "exceeding requested limit 1") {
		t.Fatalf("expected over-limit retrieval rejection, got %v", err)
	}
}

func TestEvaluateDatasetRejectsCancellationAfterSearchReturns(t *testing.T) {
	query := Query{QueryID: "q", WorkspaceID: "ws-a", Query: "lookup", RelevantEvidence: []EvidenceRef{eventRef("event-a")}, Category: "literal", Split: "evaluation"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := EvaluateDataset(ctx, []Query{query}, "evaluation", []int{1}, 1,
		func(ref EvidenceRef) (EvidenceIdentity, bool) {
			return EvidenceIdentity{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"}, ref == eventRef("event-a")
		},
		func(context.Context, string, string, int) ([]Evidence, error) {
			cancel()
			return []Evidence{{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "event-a"}}, nil
		})
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled after retrieval, got %v", err)
	}
}
