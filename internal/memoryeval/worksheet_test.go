package memoryeval

import (
	"bytes"
	"strings"
	"testing"
)

func TestConvertWorksheetEmitsOnlySyntheticIdentities(t *testing.T) {
	worksheet := `{
		"version":1,
		"workspace_alias":"ws-opaque",
		"queries":[{
			"query_alias":"q-opaque",
			"query_seed":"seed phrase",
			"query":"edited query",
			"category":"paraphrase",
			"split":"evaluation",
			"candidates":[
				{"evidence_alias":"ev-full","kind":"session_event","candidate_relation":"originating_job","excerpt":"private excerpt","label":"relevant"},
				{"evidence_alias":"ev-partial","kind":"session_event","candidate_relation":"same_workspace_other_job","excerpt":"another private excerpt","label":"partially_relevant"},
				{"evidence_alias":"ev-negative","kind":"session_event","candidate_relation":"same_workspace_other_job","excerpt":"negative excerpt","label":"hard_negative"},
				{"evidence_alias":"ev-ignore","kind":"session_event","candidate_relation":"same_workspace_other_job","excerpt":"ignored excerpt","label":"ignore"}
			]
		}]
	}`
	manifest := `{
		"version":1,
		"workspace_alias":"ws-opaque",
		"workspace_id":"REAL-WORKSPACE-SECRET",
		"generated_at":"2026-12-26T00:00:00Z",
		"query_sources":[{"query_alias":"q-opaque","job_id":"REAL-JOB-SECRET"}],
		"evidence_sources":[
			{"evidence_alias":"ev-full","kind":"session_event","job_id":"REAL-JOB-SECRET","event_id":"REAL-EVENT-1","session_id":"REAL-SESSION-1"},
			{"evidence_alias":"ev-partial","kind":"session_event","job_id":"REAL-JOB-2","event_id":"REAL-EVENT-2","session_id":"REAL-SESSION-2"},
			{"evidence_alias":"ev-negative","kind":"session_event","job_id":"REAL-JOB-3","event_id":"REAL-EVENT-3","session_id":"REAL-SESSION-3"},
			{"evidence_alias":"ev-ignore","kind":"session_event","job_id":"REAL-JOB-4","event_id":"REAL-EVENT-4","session_id":"REAL-SESSION-4"}
		]
	}`
	var output bytes.Buffer
	if err := ConvertWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest), &output); err != nil {
		t.Fatal(err)
	}
	encoded := output.String()
	for _, secret := range []string{"REAL-WORKSPACE-SECRET", "REAL-JOB-SECRET", "REAL-EVENT-1", "REAL-SESSION-1", "private excerpt", "ignored excerpt"} {
		if strings.Contains(encoded, secret) {
			t.Fatalf("private source material leaked into evaluator JSONL: %q", secret)
		}
	}
	queries, err := DecodeJSONL(strings.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	query := queries[0]
	if query.WorkspaceID != "synthetic-workspace:ws-opaque" || query.Query != "edited query" {
		t.Fatalf("unexpected anonymized query: %+v", query)
	}
	if len(query.RelevantEvidence) != 1 || len(query.PartiallyRelevantEvidence) != 1 || len(query.HardNegativeEvidence) != 1 {
		t.Fatalf("labels were not converted: %+v", query)
	}
	if query.RelevantEvidence[0].ID != "ev-full" {
		t.Fatalf("evidence alias changed: %+v", query.RelevantEvidence)
	}
}

func TestConvertWorksheetRejectsInvalidAnnotationsWithoutPartialOutput(t *testing.T) {
	worksheet := `{"version":1,"workspace_alias":"ws","queries":[{"query_alias":"q","query_seed":"seed","category":"literal","split":"evaluation","candidates":[{"evidence_alias":"ev","kind":"session_event","label":"partially_relevant"}]}]}`
	manifest := `{"version":1,"workspace_alias":"ws","workspace_id":"real-ws","generated_at":"now","query_sources":[{"query_alias":"q","job_id":"real-job"}],"evidence_sources":[{"evidence_alias":"ev","kind":"session_event","job_id":"real-job","event_id":"real-event","session_id":"real-session"}]}`
	var output bytes.Buffer
	err := ConvertWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest), &output)
	if err == nil || !strings.Contains(err.Error(), "fully relevant") {
		t.Fatalf("expected missing fully relevant label error, got %v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("invalid worksheet wrote partial output: %q", output.String())
	}
}

func TestConvertWorksheetRejectsManifestAliasKindMismatch(t *testing.T) {
	worksheet := `{"version":1,"workspace_alias":"ws","queries":[{"query_alias":"q","query_seed":"seed","category":"literal","split":"evaluation","candidates":[{"evidence_alias":"ev","kind":"artifact","label":"relevant"}]}]}`
	manifest := `{"version":1,"workspace_alias":"ws","workspace_id":"real-ws","query_sources":[{"query_alias":"q","job_id":"real-job"}],"evidence_sources":[{"evidence_alias":"ev","kind":"session_event","job_id":"real-job","event_id":"real-event","session_id":"real-session"}]}`
	var output bytes.Buffer
	err := ConvertWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest), &output)
	if err == nil || !strings.Contains(err.Error(), "kind mismatch") {
		t.Fatalf("expected evidence kind mismatch, got %v", err)
	}
	if output.Len() != 0 {
		t.Fatalf("invalid manifest wrote partial output")
	}
}

func TestConvertWorksheetRejectsDuplicateJSONKeys(t *testing.T) {
	worksheet := `{"version":1,"version":1,"workspace_alias":"ws","queries":[]}`
	manifest := `{"version":1,"workspace_alias":"ws","workspace_id":"real-ws","query_sources":[],"evidence_sources":[]}`
	var output bytes.Buffer
	if err := ConvertWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest), &output); err == nil {
		t.Fatal("expected duplicate JSON key rejection")
	}
	if output.Len() != 0 {
		t.Fatal("invalid JSON wrote output")
	}
}


func TestConvertWorksheetAllowsSharedEvidenceAcrossQueries(t *testing.T) {
	worksheet := `{"version":1,"workspace_alias":"ws-shared","queries":[
		{"query_alias":"q-one","query_seed":"first query","category":"literal","split":"evaluation","candidates":[{"evidence_alias":"ev-shared","kind":"session_event","label":"relevant"}]},
		{"query_alias":"q-two","query_seed":"second query","category":"paraphrase","split":"evaluation","candidates":[{"evidence_alias":"ev-shared","kind":"session_event","label":"relevant"}]}
	]}`
	manifest := `{"version":1,"workspace_alias":"ws-shared","workspace_id":"real-workspace","query_sources":[
		{"query_alias":"q-one","job_id":"job-one"},{"query_alias":"q-two","job_id":"job-two"}
	],"evidence_sources":[{"evidence_alias":"ev-shared","kind":"session_event","job_id":"job-source","event_id":"event-shared","session_id":"session-shared"}]}`
	var output bytes.Buffer
	if err := ConvertWorksheet(strings.NewReader(worksheet), strings.NewReader(manifest), &output); err != nil {
		t.Fatalf("shared evidence alias should be valid across queries: %v", err)
	}
	queries, err := DecodeJSONL(strings.NewReader(output.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || queries[0].RelevantEvidence[0].ID != queries[1].RelevantEvidence[0].ID {
		t.Fatalf("shared evidence identity was not preserved: %+v", queries)
	}
}
