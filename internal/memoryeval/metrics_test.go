package memoryeval

import (
	"strings"
	"testing"
)

func sampleQuery() Query {
	return Query{
		QueryID:                   "q-1",
		WorkspaceID:               "ws-a",
		Query:                     "find recovery evidence",
		RelevantEventIDs:          []string{"evt-a", "evt-b"},
		PartiallyRelevantEventIDs: []string{"evt-c"},
		HardNegativeEventIDs:      []string{"evt-d"},
		Category:                  "paraphrase",
		Split:                     "evaluation",
	}
}

func TestEvaluateMultiLabelMetricsAndLabelKinds(t *testing.T) {
	query := sampleQuery()
	results := []Evidence{
		{WorkspaceID: "ws-a", EventID: "evt-c"},
		{WorkspaceID: "ws-a", EventID: "evt-b"},
		{WorkspaceID: "ws-a", EventID: "evt-d"},
		{WorkspaceID: "ws-a", EventID: "evt-a"},
	}
	got, err := Evaluate(query, results, []int{1, 3, 5})
	if err != nil {
		t.Fatal(err)
	}
	if got.PrecisionAt[3] != 1.0/3.0 || got.RecallAt[3] != 0.5 {
		t.Fatalf("unexpected P@3 / Recall@3: %#v / %#v", got.PrecisionAt, got.RecallAt)
	}
	if got.PrecisionAt[5] != 0.4 || got.RecallAt[5] != 1 {
		t.Fatalf("unexpected P@5 / Recall@5: %#v / %#v", got.PrecisionAt, got.RecallAt)
	}
	if got.ReciprocalRank != 0.5 {
		t.Fatalf("MRR contribution = %v, want 0.5", got.ReciprocalRank)
	}
	if got.PartialHitsAt[3] != 1 || got.HardNegativeHitsAt[3] != 1 {
		t.Fatalf("partial/hard-negative diagnostics missing: %#v %#v", got.PartialHitsAt, got.HardNegativeHitsAt)
	}
}

func TestEvaluateRejectsWorkspaceLeakageAcrossEntirePage(t *testing.T) {
	query := sampleQuery()
	results := []Evidence{
		{WorkspaceID: "ws-a", EventID: "evt-a"},
		{WorkspaceID: "ws-b", EventID: "evt-secret"},
	}
	if _, err := Evaluate(query, results, []int{1}); err == nil || !strings.Contains(err.Error(), "workspace leakage") {
		t.Fatalf("expected workspace leakage failure, got %v", err)
	}
}

func TestEvaluateRejectsDuplicateResultsAndInvalidCutoffs(t *testing.T) {
	query := sampleQuery()
	duplicate := []Evidence{
		{WorkspaceID: "ws-a", EventID: "evt-a"},
		{WorkspaceID: "ws-a", EventID: "evt-a"},
	}
	if _, err := Evaluate(query, duplicate, []int{1}); err == nil {
		t.Fatal("expected duplicate result rejection")
	}
	if _, err := Evaluate(query, nil, []int{0}); err == nil {
		t.Fatal("expected invalid cutoff rejection")
	}
}

func TestAggregateUsesMacroAverages(t *testing.T) {
	first, err := Evaluate(sampleQuery(), []Evidence{{WorkspaceID: "ws-a", EventID: "evt-a"}}, []int{1, 3})
	if err != nil {
		t.Fatal(err)
	}
	secondQuery := Query{
		QueryID: "q-2", WorkspaceID: "ws-a", Query: "another query",
		RelevantEventIDs: []string{"evt-x"}, Category: "literal", Split: "development",
	}
	second, err := Evaluate(secondQuery, nil, []int{1, 3})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Aggregate([]CaseMetrics{first, second}, []int{1, 3})
	if err != nil {
		t.Fatal(err)
	}
	if got.QueryCount != 2 || got.MacroRecallAt[1] != 0.25 || got.MacroMRR != 0.5 || got.EmptyResultRate != 0.5 {
		t.Fatalf("unexpected macro aggregate: %+v", got)
	}
}

func TestAggregateRejectsDuplicateQueriesAndMixedSplits(t *testing.T) {
	first, err := Evaluate(sampleQuery(), []Evidence{{WorkspaceID: "ws-a", EventID: "evt-a"}}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Aggregate([]CaseMetrics{first, first}, []int{1}); err == nil || !strings.Contains(err.Error(), "duplicate query ID") {
		t.Fatalf("expected duplicate query ID rejection, got %v", err)
	}
	secondQuery := sampleQuery()
	secondQuery.QueryID = "q-2"
	secondQuery.Split = "development"
	second, err := Evaluate(secondQuery, []Evidence{{WorkspaceID: "ws-a", EventID: "evt-a"}}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Aggregate([]CaseMetrics{first, second}, []int{1}); err == nil || !strings.Contains(err.Error(), "mixed dataset splits") {
		t.Fatalf("expected mixed split rejection, got %v", err)
	}
}

func TestValidateQueryRejectsOverlappingLabelsAndInvalidSplit(t *testing.T) {
	query := sampleQuery()
	query.HardNegativeEventIDs = []string{"evt-b"}
	if err := ValidateQuery(query); err == nil {
		t.Fatal("expected overlapping labels to fail")
	}
	query = sampleQuery()
	query.Split = "heldout"
	if err := ValidateQuery(query); err == nil {
		t.Fatal("expected unsupported split to fail")
	}
}

func TestDecodeJSONLRejectsUnknownFieldsAndDuplicateQueryIDs(t *testing.T) {
	unknown := `{"query_id":"q","workspace_id":"ws","query":"x","relevant_event_ids":["e"],"category":"literal","split":"evaluation","payload":"must-not-be-accepted"}`
	if _, err := DecodeJSONL(strings.NewReader(unknown)); err == nil {
		t.Fatal("expected unknown field rejection")
	}
	duplicate := strings.Join([]string{
		`{"query_id":"q","workspace_id":"ws","query":"x","relevant_event_ids":["e"],"category":"literal","split":"evaluation"}`,
		`{"query_id":"q","workspace_id":"ws","query":"y","relevant_event_ids":["f"],"category":"literal","split":"evaluation"}`,
	}, "\n")
	if _, err := DecodeJSONL(strings.NewReader(duplicate)); err == nil {
		t.Fatal("expected duplicate query ID rejection")
	}
}

func TestDecodeJSONLRejectsInvalidUTF8(t *testing.T) {
	input := append([]byte(`{"query_id":"q","workspace_id":"ws","query":"`), 0xff)
	input = append(input, []byte(`","relevant_event_ids":["e"],"category":"literal","split":"evaluation"}`)...)
	if _, err := DecodeJSONL(strings.NewReader(string(input))); err == nil {
		t.Fatal("expected invalid UTF-8 rejection")
	}
}
