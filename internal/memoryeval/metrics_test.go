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
		RelevantEvidence:          []EvidenceRef{eventRef("evt-a"), eventRef("evt-b")},
		PartiallyRelevantEvidence: []EvidenceRef{eventRef("evt-c")},
		HardNegativeEvidence:      []EvidenceRef{eventRef("evt-d")},
		Category:                  "paraphrase",
		Split:                     "evaluation",
	}
}

func TestEvaluateMultiLabelMetricsAndLabelKinds(t *testing.T) {
	query := sampleQuery()
	results := []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-c"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-b"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-d"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"},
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
	if got.PartialHitsAt[3] != 1 || got.HardNegativeHitsAt[3] != 1 || got.UnjudgedHitsAt[3] != 0 {
		t.Fatalf("partial/hard-negative/unjudged diagnostics missing: %#v %#v %#v", got.PartialHitsAt, got.HardNegativeHitsAt, got.UnjudgedHitsAt)
	}
}

func TestEvaluateReportsUnjudgedResultsSeparately(t *testing.T) {
	query := Query{
		QueryID: "q-unjudged", WorkspaceID: "ws-a", Query: "find evidence",
		RelevantEvidence: []EvidenceRef{eventRef("known-relevant")},
		Category:         "literal", Split: "evaluation",
	}
	results := []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "not-in-worksheet"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "known-relevant"},
	}
	got, err := Evaluate(query, results, []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.UnjudgedHitsAt[1] != 1 || got.UnjudgedHitsAt[2] != 1 {
		t.Fatalf("unjudged retrieval hits = %#v, want 1 at both cutoffs", got.UnjudgedHitsAt)
	}
	if got.PrecisionAt[2] != 0.5 || got.RecallAt[2] != 1 {
		t.Fatalf("existing precision/recall semantics changed: P@2=%v R@2=%v", got.PrecisionAt[2], got.RecallAt[2])
	}
}

func TestEvaluateRejectsWorkspaceLeakageAcrossEntirePage(t *testing.T) {
	query := sampleQuery()
	results := []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-b", ID: "evt-secret"},
	}
	if _, err := Evaluate(query, results, []int{1}); err == nil || !strings.Contains(err.Error(), "workspace leakage") {
		t.Fatalf("expected workspace leakage failure, got %v", err)
	}
}

func TestEvaluateRejectsDuplicateResultsAndInvalidCutoffs(t *testing.T) {
	query := sampleQuery()
	duplicate := []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"},
	}
	if _, err := Evaluate(query, duplicate, []int{1}); err == nil {
		t.Fatal("expected duplicate result rejection")
	}
	if _, err := Evaluate(query, nil, []int{0}); err == nil {
		t.Fatal("expected invalid cutoff rejection")
	}
}

func TestAggregateUsesMacroAverages(t *testing.T) {
	first, err := Evaluate(sampleQuery(), []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-c"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-d"},
	}, []int{1, 3})
	if err != nil {
		t.Fatal(err)
	}
	secondQuery := Query{
		QueryID: "q-2", WorkspaceID: "ws-a", Query: "another query",
		RelevantEvidence: []EvidenceRef{eventRef("evt-x")}, Category:         "literal", Split: "evaluation",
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
	if got.MacroPartialHitsAt[3] != 0.5 || got.MacroHardNegativeAt[3] != 0.5 || got.MacroUnjudgedHitsAt[3] != 0 {
		t.Fatalf("partial/hard-negative/unjudged macro hits = %v/%v/%v, want 0.5/0.5/0",
			got.MacroPartialHitsAt[3], got.MacroHardNegativeAt[3], got.MacroUnjudgedHitsAt[3])
	}
}

func TestAggregateMacroAveragesUnjudgedHitsAndRejectsNegativeCounts(t *testing.T) {
	firstQuery := Query{
		QueryID: "q-unjudged", WorkspaceID: "ws-a", Query: "find evidence",
		RelevantEvidence: []EvidenceRef{eventRef("known-relevant")},
		Category:         "literal", Split: "evaluation",
	}
	first, err := Evaluate(firstQuery, []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "outside-worksheet"},
	}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	secondQuery := Query{
		QueryID: "q-judged", WorkspaceID: "ws-a", Query: "find another",
		RelevantEvidence: []EvidenceRef{eventRef("known-relevant-2")},
		Category:         "literal", Split: "evaluation",
	}
	second, err := Evaluate(secondQuery, []Evidence{
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "known-relevant-2"},
	}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Aggregate([]CaseMetrics{first, second}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if got.MacroUnjudgedHitsAt[1] != 0.5 {
		t.Fatalf("macro unjudged hits = %v, want 0.5", got.MacroUnjudgedHitsAt[1])
	}

	invalid := first
	invalid.UnjudgedHitsAt = map[int]int{1: -1}
	if _, err := Aggregate([]CaseMetrics{invalid}, []int{1}); err == nil || !strings.Contains(err.Error(), "UnjudgedHits") {
		t.Fatalf("expected negative unjudged-hit rejection, got %v", err)
	}
}

func TestAggregateRejectsDuplicateQueriesAndMixedSplits(t *testing.T) {
	first, err := Evaluate(sampleQuery(), []Evidence{{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"}}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Aggregate([]CaseMetrics{first, first}, []int{1}); err == nil || !strings.Contains(err.Error(), "duplicate query ID") {
		t.Fatalf("expected duplicate query ID rejection, got %v", err)
	}
	secondQuery := sampleQuery()
	secondQuery.QueryID = "q-2"
	secondQuery.Split = "development"
	second, err := Evaluate(secondQuery, []Evidence{{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "evt-a"}}, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Aggregate([]CaseMetrics{first, second}, []int{1}); err == nil || !strings.Contains(err.Error(), "mixed dataset splits") {
		t.Fatalf("expected mixed split rejection, got %v", err)
	}
	missing := first
	missing.PartialHitsAt = nil
	if _, err := Aggregate([]CaseMetrics{missing}, []int{1}); err == nil || !strings.Contains(err.Error(), "PartialHits") {
		t.Fatalf("expected missing partial-hit metric rejection, got %v", err)
	}
	missing = first
	missing.UnjudgedHitsAt = nil
	if _, err := Aggregate([]CaseMetrics{missing}, []int{1}); err == nil || !strings.Contains(err.Error(), "UnjudgedHits") {
		t.Fatalf("expected missing unjudged-hit metric rejection, got %v", err)
	}
}

func TestValidateQueryRejectsOverlappingLabelsAndInvalidSplit(t *testing.T) {
	query := sampleQuery()
	query.HardNegativeEvidence = []EvidenceRef{eventRef("evt-b")}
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
	unknown := `{"query_id":"q","workspace_id":"ws","query":"x","relevant_evidence":[{"kind":"session_event","id":"e"}],"category":"literal","split":"evaluation","payload":"must-not-be-accepted"}`
	if _, err := DecodeJSONL(strings.NewReader(unknown)); err == nil {
		t.Fatal("expected unknown field rejection")
	}
	duplicate := strings.Join([]string{
		`{"query_id":"q","workspace_id":"ws","query":"x","relevant_evidence":[{"kind":"session_event","id":"e"}],"category":"literal","split":"evaluation"}`,
		`{"query_id":"q","workspace_id":"ws","query":"y","relevant_evidence":[{"kind":"session_event","id":"f"}],"category":"literal","split":"evaluation"}`,
	}, "\n")
	if _, err := DecodeJSONL(strings.NewReader(duplicate)); err == nil {
		t.Fatal("expected duplicate query ID rejection")
	}
}

func TestDecodeJSONLRejectsDuplicateObjectKeysAtEveryDepth(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "duplicate top-level key",
			input: `{"query_id":"q","query_id":"overridden","workspace_id":"ws","query":"x","relevant_evidence":[{"kind":"session_event","id":"e"}],"category":"literal","split":"evaluation"}`,
		},
		{
			name:  "duplicate nested evidence key",
			input: `{"query_id":"q","workspace_id":"ws","query":"x","relevant_evidence":[{"kind":"session_event","id":"e","id":"overridden"}],"category":"literal","split":"evaluation"}`,
		},
		{
			name:  "escaped-equivalent object key",
			input: `{"query_id":"q","workspace_id":"ws","query":"x","relevant_evidence":[{"kind":"session_event","id":"e","\u0069d":"overridden"}],"category":"literal","split":"evaluation"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := DecodeJSONL(strings.NewReader(tt.input)); err == nil || !strings.Contains(err.Error(), "duplicate JSON object key") {
				t.Fatalf("expected duplicate object key rejection, got %v", err)
			}
		})
	}
}

func TestDecodeJSONLRejectsInvalidUTF8(t *testing.T) {
	input := append([]byte(`{"query_id":"q","workspace_id":"ws","query":"`), 0xff)
	input = append(input, []byte(`","relevant_evidence":[{"kind":"session_event","id":"e"}],"category":"literal","split":"evaluation"}`)...)
	if _, err := DecodeJSONL(strings.NewReader(string(input))); err == nil {
		t.Fatal("expected invalid UTF-8 rejection")
	}
}

func TestEvaluateDistinguishesSameAliasAcrossEvidenceKinds(t *testing.T) {
	query := Query{
		QueryID: "mixed-q", WorkspaceID: "ws-a", Query: "mixed evidence",
		RelevantEvidence: []EvidenceRef{eventRef("shared-alias"), artifactRef("shared-alias")},
		Category:         "mixed-source", Split: "evaluation",
	}
	results := []Evidence{
		{Kind: EvidenceKindArtifact, WorkspaceID: "ws-a", ID: "shared-alias"},
		{Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a", ID: "shared-alias"},
	}
	got, err := Evaluate(query, results, []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.RecallAt[2] != 1 || got.PrecisionAt[2] != 1 || got.ReciprocalRank != 1 {
		t.Fatalf("typed identities were not scored independently: %+v", got)
	}
}

func TestValidateQueryRejectsUnsupportedEvidenceKind(t *testing.T) {
	query := sampleQuery()
	query.RelevantEvidence = []EvidenceRef{{Kind: EvidenceKind("unknown"), ID: "alias"}}
	if err := ValidateQuery(query); err == nil {
		t.Fatal("expected unsupported evidence kind rejection")
	}
}

func TestValidateQueryRejectsUncontrolledCategory(t *testing.T) {
	query := Query{
		QueryID: "q", WorkspaceID: "ws", Query: "lookup",
		RelevantEvidence: []EvidenceRef{eventRef("e")},
		Category:         "PRIVATE QUERY TEXT", Split: "evaluation",
	}
	if err := ValidateQuery(query); err == nil || !strings.Contains(err.Error(), "unsupported query category") {
		t.Fatalf("expected uncontrolled category to be rejected, got %v", err)
	}
}

func TestValidateQueryAcceptsExistingControlledCategories(t *testing.T) {
	for _, category := range []string{"integration", "literal-technical"} {
		query := sampleQuery()
		query.Category = category
		if err := ValidateQuery(query); err != nil {
			t.Errorf("category %q should remain supported: %v", category, err)
		}
	}
}
