package memoryeval

import (
	"bytes"
	"strings"
	"testing"
)

func TestAnalyzeWorksheetAggregateReportIsDeterministicAndPrivate(t *testing.T) {
	worksheet := `{
		"version": 1,
		"workspace_alias": "ws",
		"queries": [
			{"query_alias":"q1","query_seed":"PRIVATE QUERY ONE","category":"literal","split":"development","candidates":[
				{"evidence_alias":"shared","kind":"session_event","candidate_relation":"originating_job","excerpt":"PRIVATE EXCERPT","label":"relevant"},
				{"evidence_alias":"ev2","kind":"artifact","candidate_relation":"same_workspace_artifact","excerpt":"private","label":"ignore"}
			]},
			{"query_alias":"q2","query_seed":"PRIVATE QUERY TWO","category":"paraphrase","split":"development","candidates":[
				{"evidence_alias":"shared","kind":"session_event","candidate_relation":"same_workspace_other_job","excerpt":"private","label":"partially_relevant"},
				{"evidence_alias":"ev3","kind":"artifact","candidate_relation":"same_workspace_artifact","excerpt":"private","label":"relevant"}
			]},
			{"query_alias":"q3","query_seed":"PRIVATE QUERY THREE","category":"literal","split":"evaluation","candidates":[
				{"evidence_alias":"ev4","kind":"session_event","candidate_relation":"originating_job","excerpt":"private","label":"hard_negative"},
				{"evidence_alias":"ev6","kind":"session_event","candidate_relation":"same_workspace_other_job","excerpt":"private","label":"relevant"}
			]}
		]
	}`
	manifest := `{
		"version": 1,
		"workspace_alias": "ws",
		"workspace_id": "PRIVATE-WORKSPACE",
		"generated_at": "2026-12-26T00:00:00Z",
		"query_sources": [
			{"query_alias":"q1","job_id":"job1"},
			{"query_alias":"q2","job_id":"job2"},
			{"query_alias":"q3","job_id":"job3"}
		],
		"evidence_sources": [
			{"evidence_alias":"shared","kind":"session_event","job_id":"source-job","event_id":"event1","session_id":"session1"},
			{"evidence_alias":"ev2","kind":"artifact","artifact_id":"artifact2"},
			{"evidence_alias":"ev3","kind":"artifact","artifact_id":"artifact3"},
			{"evidence_alias":"ev4","kind":"session_event","job_id":"source-job4","event_id":"event4","session_id":"session4"},
			{"evidence_alias":"ev6","kind":"session_event","job_id":"source-job6","event_id":"event6","session_id":"session6"}
		]
	}`

	report, err := AnalyzeWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest))
	if err != nil {
		t.Fatal(err)
	}
	if report.Queries != 3 || report.Candidates != 6 {
		t.Fatalf("unexpected totals: %+v", report)
	}
	if report.QueriesBySplit["development"] != 2 || report.QueriesBySplit["evaluation"] != 1 {
		t.Fatalf("unexpected split counts: %+v", report.QueriesBySplit)
	}
	if report.QueriesByCategory["literal"] != 2 || report.QueriesByCategory["paraphrase"] != 1 {
		t.Fatalf("unexpected category counts: %+v", report.QueriesByCategory)
	}
	if report.CandidatesByKind["session_event"] != 4 || report.CandidatesByKind["artifact"] != 2 {
		t.Fatalf("unexpected source counts: %+v", report.CandidatesByKind)
	}
	if report.Labels["relevant"] != 3 || report.Labels["partially_relevant"] != 1 ||
		report.Labels["hard_negative"] != 1 || report.Labels["ignore"] != 1 ||
		report.Labels["unlabelled"] != 0 {
		t.Fatalf("unexpected label counts: %+v", report.Labels)
	}
	if report.EvidenceAliasesReused != 1 || report.RepeatedEvidenceReferences != 1 ||
		report.SplitIsolation != "pass" {
		t.Fatalf("unexpected reuse/isolation counts: %+v", report)
	}

	var first, second bytes.Buffer
	if err := EncodeAnnotationQualityReport(report, &first); err != nil {
		t.Fatal(err)
	}
	if err := EncodeAnnotationQualityReport(report, &second); err != nil {
		t.Fatal(err)
	}
	if first.String() != second.String() {
		t.Fatal("report encoding is not deterministic")
	}
	for _, secret := range []string{"PRIVATE QUERY", "PRIVATE EXCERPT", "PRIVATE-WORKSPACE", "job1", "artifact2"} {
		if strings.Contains(first.String(), secret) {
			t.Fatalf("aggregate report leaked private data %q", secret)
		}
	}
}

func TestAnalyzeWorksheetRejectsCrossSplitLeak(t *testing.T) {
	worksheet := `{
		"version": 1,
		"workspace_alias": "ws",
		"queries": [
			{"query_alias":"q1","query_seed":"one","category":"literal","split":"development","candidates":[
				{"evidence_alias":"ev1","kind":"session_event","candidate_relation":"originating_job","excerpt":"one","label":"relevant"}
			]},
			{"query_alias":"q2","query_seed":"two","category":"literal","split":"evaluation","candidates":[
				{"evidence_alias":"ev2","kind":"session_event","candidate_relation":"originating_job","excerpt":"two","label":"relevant"}
			]}
		]
	}`
	manifest := `{
		"version": 1,
		"workspace_alias": "ws",
		"workspace_id": "real",
		"generated_at": "2026-12-26T00:00:00Z",
		"query_sources": [
			{"query_alias":"q1","job_id":"same-job"},
			{"query_alias":"q2","job_id":"same-job"}
		],
		"evidence_sources": [
			{"evidence_alias":"ev1","kind":"session_event","job_id":"event1","event_id":"e1","session_id":"s1"},
			{"evidence_alias":"ev2","kind":"session_event","job_id":"event2","event_id":"e2","session_id":"s2"}
		]
	}`

	_, err := AnalyzeWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest))
	if err == nil || !strings.Contains(err.Error(), "both") {
		t.Fatalf("expected cross-split isolation failure, got %v", err)
	}
}

func TestAnalyzeWorksheetRejectsUncontrolledCategory(t *testing.T) {
	worksheet := `{
		"version": 1,
		"workspace_alias": "ws",
		"queries": [{
			"query_alias": "q1",
			"query_seed": "PRIVATE QUERY",
			"category": "PRIVATE QUERY TEXT",
			"split": "evaluation",
			"candidates": [{
				"evidence_alias": "ev1",
				"kind": "session_event",
				"candidate_relation": "originating_job",
				"excerpt": "PRIVATE EXCERPT",
				"label": "relevant"
			}]
		}]
	}`
	manifest := `{
		"version": 1,
		"workspace_alias": "ws",
		"workspace_id": "PRIVATE-WORKSPACE",
		"generated_at": "2026-12-26T00:00:00Z",
		"query_sources": [{"query_alias":"q1","job_id":"job1"}],
		"evidence_sources": [{"evidence_alias":"ev1","kind":"session_event","job_id":"job1","event_id":"event1","session_id":"session1"}]
	}`
	_, err := AnalyzeWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest))
	if err == nil || !strings.Contains(err.Error(), "unsupported query category") {
		t.Fatalf("expected uncontrolled category to be rejected, got %v", err)
	}
}
