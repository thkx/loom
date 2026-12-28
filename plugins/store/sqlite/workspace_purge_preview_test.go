package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestPreviewWorkspacePurgeReportsOwnedAndUnattributableRowsReadOnly(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	if err := s.JobStart("job-owned", "task", "ws-owned", "/workspace/owned"); err != nil {
		t.Fatal(err)
	}
	if err := s.JobStart("job-other", "task", "ws-other", "/workspace/other"); err != nil {
		t.Fatal(err)
	}
	if err := s.JobStart("job-legacy", "task", "", "/workspace/legacy"); err != nil {
		t.Fatal(err)
	}
	if err := s.AssignJobWorkspaceSnapshot(snapshotFixture("job-owned", "/workspace/owned")); err != nil {
		t.Fatalf("assign Child workspace snapshot: %v", err)
	}
	if err := s.SaveStep("job-owned", "step-1", "agent", "", "done", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO dag_plans(job,step_count,created_at) VALUES
		('job-owned',1,1),('job-other',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO dag_step_generations(job,step_id,generation) VALUES
		('job-owned','step-1',2),('job-other','step-1',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO dag_plans(job,step_count,created_at) VALUES('missing-job',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO dag_step_generations(job,step_id,generation) VALUES('missing-job','orphan-step',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at)
		VALUES('missing-job','orphan-call',1,'{}',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at)
		VALUES('missing-job','orphan-call','orphan-task',0,'orphan-child','{}','planned',1,1)`); err != nil {
		t.Fatal(err)
	}
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO facts(job,key,value,version,updated_at) VALUES(?,?,?,?,?)`, []any{"job-owned", "owned", "{}", 1, 1}},
		{`INSERT INTO facts(job,key,value,version,updated_at) VALUES(?,?,?,?,?)`, []any{"missing-job", "orphan", "{}", 1, 1}},
		{`INSERT INTO usage(ts,day,job) VALUES(?,?,?)`, []any{1, "1970-01-01", "job-owned"}},
		{`INSERT INTO usage(ts,day,job) VALUES(?,?,?)`, []any{1, "1970-01-01", nil}},
		{`INSERT INTO usage(ts,day,job) VALUES(?,?,?)`, []any{1, "1970-01-01", "missing-job"}},
		{`INSERT INTO decisions(id,ts,job) VALUES(?,?,?)`, []any{"decision-owned", 1, "job-owned"}},
		{`INSERT INTO decisions(id,ts,job) VALUES(?,?,?)`, []any{"decision-null", 1, nil}},
		{`INSERT INTO decisions(id,ts,job) VALUES(?,?,?)`, []any{"decision-orphan", 1, "missing-job"}},
		{`INSERT INTO events(id,ts,type,job) VALUES(?,?,?,?)`, []any{1, 1, "legacy", "job-owned"}},
		{`INSERT INTO events(id,ts,type,job) VALUES(?,?,?,?)`, []any{2, 1, "legacy", nil}},
		{`INSERT INTO events(id,ts,type,job) VALUES(?,?,?,?)`, []any{3, 1, "legacy", "missing-job"}},
		{`INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES(?,?,?,?,?,?)`, []any{"event-owned", "job-owned:step-1", 1, "tool", 1, "{}"}},
		{`INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES(?,?,?,?,?,?)`, []any{"event-empty", ":step-1", 1, "tool", 1, "{}"}},
		{`INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES(?,?,?,?,?,?)`, []any{"event-orphan", "missing-job:step-1", 1, "tool", 1, "{}"}},
	}
	for _, statement := range statements {
		if _, err := s.DB.Exec(statement.query, statement.args...); err != nil {
			t.Fatalf("seed %q: %v", statement.query, err)
		}
	}
	if _, err := s.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "ws-owned", RefID: "ref-owned", SourcePath: "artifact.bin",
		FileName: "artifact.bin", Reader: strings.NewReader("owned bytes"), MaxBytes: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "ws-artifact-only", RefID: "ref-only", SourcePath: "artifact.bin",
		FileName: "artifact.bin", Reader: strings.NewReader("only bytes"), MaxBytes: 100,
	}); err != nil {
		t.Fatal(err)
	}

	before := make(map[string]int)
	for _, table := range []string{"jobs", "steps", "dag_plans", "dag_step_generations", "delegation_plans", "delegation_tasks", "facts", "usage", "decisions", "events", "session_events", "artifact_refs", "artifact_blobs", "job_workspace_snapshots"} {
		var count int
		if err := s.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		before[table] = count
	}

	got, err := s.PreviewWorkspacePurge(ctx, "ws-owned")
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspacePurgeCounts{Jobs: 1, Steps: 1, Facts: 1, Usage: 1, Decisions: 1, Events: 1, SessionEvents: 1, DAGPlans: 1, DAGStepGenerations: 1, ArtifactRefs: 1, ArtifactBlobs: 1, WorkspaceSnapshots: 1}
	if got.Counts != want {
		t.Fatalf("owned counts = %+v, want %+v", got.Counts, want)
	}
	diagnostics := WorkspacePurgeUnattributable{
		JobsWithoutWorkspaceID: 1,
		OrphanFacts:            1, NullUsage: 1, OrphanUsage: 1,
		NullDecisions: 1, OrphanDecisions: 1,
		NullEvents: 1, OrphanEvents: 1,
		EmptyPrefixSessionEvents: 1, OrphanSessionEvents: 1,
		OrphanDAGPlans: 1, OrphanDAGStepGenerations: 1,
		OrphanDelegationPlans: 1, OrphanDelegationTasks: 1,
	}
	if got.Unattributable != diagnostics {
		t.Fatalf("unattributable = %+v, want %+v", got.Unattributable, diagnostics)
	}

	artifactOnly, err := s.PreviewWorkspacePurge(ctx, "ws-artifact-only")
	if err != nil {
		t.Fatal(err)
	}
	if artifactOnly.Counts.Jobs != 0 || artifactOnly.Counts.ArtifactRefs != 1 || artifactOnly.Counts.ArtifactBlobs != 1 {
		t.Fatalf("artifact-only preview = %+v", artifactOnly.Counts)
	}
	for table, count := range before {
		var after int
		if err := s.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if after != count {
			t.Fatalf("preview mutated %s: before=%d after=%d", table, count, after)
		}
	}
}

func TestPreviewWorkspacePurgeRequiresExactNonEmptyWorkspaceID(t *testing.T) {
	s := openArtifactTestStore(t)
	for _, workspaceID := range []string{"", " ", "\t"} {
		if _, err := s.PreviewWorkspacePurge(context.Background(), workspaceID); err == nil {
			t.Fatalf("expected empty workspace ID %q to fail", workspaceID)
		}
	}
}

func TestPreviewWorkspacePurgeCountsDelegationRecordsByParentWorkspace(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("parent-delegation", "coordinate work", "ws-delegation", "/workspace/delegation"); err != nil {
		t.Fatal(err)
	}
	if err := s.JobStart("parent-other", "other work", "ws-other", "/workspace/other"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-task", Agent: "worker", Objective: "perform child work"},
	}}
	for _, parent := range []string{"parent-delegation", "parent-other"} {
		if _, err := s.CreateDelegationPlan(parent, "call-1", plan, map[string]string{"child-task": "child-" + parent}); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := s.PreviewWorkspacePurge(context.Background(), "ws-delegation")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Counts.DelegationPlans != 1 || preview.Counts.DelegationTasks != 1 {
		t.Fatalf("workspace delegation counts = %+v, want one plan and one task", preview.Counts)
	}
}
