package memoryeval

import (
 "bytes"
 "strings"
 "testing"
)

func TestAnalyzeWorksheetAggregateReportIsDeterministicAndPrivate(t *testing.T) {
 worksheet := "{\"version\":1,\"workspace_alias\":\"ws\",\"queries\":["+
 "{\"query_alias\":\"q1\",\"query_seed\":\"PRIVATE QUERY ONE\",\"category\":\"literal\",\"split\":\"development\",\"candidates\":[{\"evidence_alias\":\"shared\",\"kind\":\"session_event\",\"excerpt\":\"PRIVATE EXCERPT\",\"label\":\"relevant\"},{\"evidence_alias\":\"ev2\",\"kind\":\"artifact\",\"label\":\"ignore\"}]},"+
 "{\"query_alias\":\"q2\",\"query_seed\":\"PRIVATE QUERY TWO\",\"category\":\"paraphrase\",\"split\":\"development\",\"candidates\":[{\"evidence_alias\":\"shared\",\"kind\":\"session_event\",\"label\":\"partially_relevant\"},{\"evidence_alias\":\"ev3\",\"kind\":\"artifact\"}]},"+
 "{\"query_alias\":\"q3\",\"query_seed\":\"PRIVATE QUERY THREE\",\"category\":\"literal\",\"split\":\"evaluation\",\"candidates\":[{\"evidence_alias\":\"ev4\",\"kind\":\"session_event\",\"label\":\"hard_negative\"}]}]}"
 manifest := "{\"version\":1,\"workspace_alias\":\"ws\",\"workspace_id\":\"PRIVATE-WORKSPACE\",\"query_sources\":[{\"query_alias\":\"q1\",\"job_id\":\"job1\"},{\"query_alias\":\"q2\",\"job_id\":\"job2\"},{\"query_alias\":\"q3\",\"job_id\":\"job3\"}],\"evidence_sources\":["+
 "{\"evidence_alias\":\"shared\",\"kind\":\"session_event\",\"job_id\":\"source-job\",\"event_id\":\"event1\",\"session_id\":\"session1\"},"+
 "{\"evidence_alias\":\"ev2\",\"kind\":\"artifact\",\"artifact_id\":\"artifact2\"},{\"evidence_alias\":\"ev3\",\"kind\":\"artifact\",\"artifact_id\":\"artifact3\"},"+
 "{\"evidence_alias\":\"ev4\",\"kind\":\"session_event\",\"job_id\":\"source-job4\",\"event_id\":\"event4\",\"session_id\":\"session4\"}]}"
 report,err:=AnalyzeWorksheet(strings.NewReader(worksheet),strings.NewReader(manifest)); if err!=nil{t.Fatal(err)}
 if report.Queries!=3||report.Candidates!=5{t.Fatalf("totals: %+v",report)}
 if report.QueriesBySplit["development"]!=2||report.QueriesBySplit["evaluation"]!=1{t.Fatalf("split: %+v",report.QueriesBySplit)}
 if report.QueriesByCategory["literal"]!=2||report.QueriesByCategory["paraphrase"]!=1{t.Fatalf("category: %+v",report.QueriesByCategory)}
 if report.CandidatesByKind["session_event"]!=3||report.CandidatesByKind["artifact"]!=2{t.Fatalf("kinds: %+v",report.CandidatesByKind)}
 if report.Labels["relevant"]!=1||report.Labels["partially_relevant"]!=1||report.Labels["hard_negative"]!=1||report.Labels["ignore"]!=1||report.Labels["unlabelled"]!=1{t.Fatalf("labels: %+v",report.Labels)}
 if report.EvidenceAliasesReused!=1||report.RepeatedEvidenceReferences!=1||report.CrossSplitFamilyLeaks!=0||report.SplitIsolation!="pass"{t.Fatalf("reuse/isolation: %+v",report)}
 var a,b bytes.Buffer
 if err:=EncodeAnnotationQualityReport(report,&a);err!=nil{t.Fatal(err)}
 if err:=EncodeAnnotationQualityReport(report,&b);err!=nil{t.Fatal(err)}
 if a.String()!=b.String(){t.Fatal("encoding is not deterministic")}
 for _,secret:=range []string{"PRIVATE QUERY","PRIVATE EXCERPT","PRIVATE-WORKSPACE","job1","artifact2"}{if strings.Contains(a.String(),secret){t.Fatalf("private data leaked: %q",secret)}}
}

func TestAnalyzeWorksheetRejectsCrossSplitLeak(t *testing.T) {
 worksheet := "{\"version\":1,\"workspace_alias\":\"ws\",\"queries\":[{\"query_alias\":\"q1\",\"query_seed\":\"one\",\"category\":\"literal\",\"split\":\"development\",\"candidates\":[{\"evidence_alias\":\"ev1\",\"kind\":\"session_event\",\"label\":\"relevant\"}]},{\"query_alias\":\"q2\",\"query_seed\":\"two\",\"category\":\"literal\",\"split\":\"evaluation\",\"candidates\":[{\"evidence_alias\":\"ev2\",\"kind\":\"session_event\",\"label\":\"relevant\"}]}]}"
 manifest := "{\"version\":1,\"workspace_alias\":\"ws\",\"workspace_id\":\"real\",\"query_sources\":[{\"query_alias\":\"q1\",\"job_id\":\"same-job\"},{\"query_alias\":\"q2\",\"job_id\":\"same-job\"}],\"evidence_sources\":[{\"evidence_alias\":\"ev1\",\"kind\":\"session_event\",\"job_id\":\"event1\",\"event_id\":\"e1\",\"session_id\":\"s1\"},{\"evidence_alias\":\"ev2\",\"kind\":\"session_event\",\"job_id\":\"event2\",\"event_id\":\"e2\",\"session_id\":\"s2\"}]}"
 _,err:=AnalyzeWorksheet(strings.NewReader(worksheet),strings.NewReader(manifest))
 if err==nil||!strings.Contains(err.Error(),"both"){t.Fatalf("expected split isolation error, got %v",err)}
}
