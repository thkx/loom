package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/pack/memory"
)

func TestApplyWorkspacePurgeDeletesOnlyProvenWorkspaceData(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	childExecutionPath := filepath.Join(t.TempDir(), "child-execution")
	if err := os.Mkdir(childExecutionPath, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, job := range []struct {
		id, workspace, executionPath string
	}{
		{"job-owned", "ws-owned", childExecutionPath},
		{"job-other", "ws-other", "/workspace/job-other"},
		{"job-legacy", "", "/workspace/job-legacy"},
	} {
		if err := s.JobStart(job.id, "task", job.workspace, job.executionPath); err != nil {
			t.Fatal(err)
		}
	}
	childSnapshot := snapshotFixture("job-owned", childExecutionPath)
	if err := s.AssignJobWorkspaceSnapshot(childSnapshot); err != nil {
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
	if _, err := s.DB.Exec(`INSERT INTO facts(job,key,value,version,updated_at) VALUES
		('job-owned','owned','{}',1,1),('missing-job','orphan','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO usage(ts,day,job) VALUES
		(1,'1970-01-01','job-owned'),(1,'1970-01-01',NULL),(1,'1970-01-01','missing-job')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO decisions(id,ts,job) VALUES
		('owned',1,'job-owned'),('null',1,NULL),('orphan',1,'missing-job')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO events(id,ts,type,job) VALUES
		(1,1,'legacy','job-owned'),(2,1,'legacy',NULL),(3,1,'legacy','missing-job')`); err != nil {
		t.Fatal(err)
	}
	for _, event := range []eventlog.Row{
		{ID: "owned-event", SessionID: "job-owned:step-1", Seq: 1, Kind: "tool", Time: time.Now(), Payload: `{"message":"workspace-private-needle"}`},
		{ID: "other-event", SessionID: "job-other:step-1", Seq: 1, Kind: "tool", Time: time.Now(), Payload: `{"message":"other-private-needle"}`},
		{ID: "orphan-event", SessionID: "missing-job:step-1", Seq: 1, Kind: "tool", Time: time.Now(), Payload: `{"message":"orphan-private-needle"}`},
		{ID: "empty-prefix-event", SessionID: ":step-1", Seq: 1, Kind: "tool", Time: time.Now(), Payload: `{"message":"empty-prefix-needle"}`},
	} {
		if err := s.AppendEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	capture := func(workspaceID, refID, jobID, stepID string) {
		t.Helper()
		if _, err := s.CaptureArtifact(ctx, ArtifactCapture{
			WorkspaceID: workspaceID, RefID: refID, JobID: jobID, StepID: stepID,
			SourcePath: "artifact.bin", FileName: "artifact.bin",
			Reader: strings.NewReader("same payload"), MaxBytes: 100,
		}); err != nil {
			t.Fatal(err)
		}
	}
	capture("ws-owned", "owned-ref-1", "job-owned", "step-1")
	capture("ws-owned", "owned-ref-2", "", "") // Same-workspace refs share one blob.
	capture("ws-other", "other-ref", "", "")   // Same digest, distinct workspace-scoped blob.
	created := time.Now().UTC()
	for _, item := range []memory.DerivedMemory{
		{ID: "derived-owned", WorkspaceID: "ws-owned", Kind: memory.MemoryKindDecision, Content: "private workspace decision", Sources: []memory.MemorySourceRef{{WorkspaceID: "ws-owned", Kind: memory.MemorySourceSessionEvent, ID: "owned-event"}}, Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: created, UpdatedAt: created},
		{ID: "derived-other", WorkspaceID: "ws-other", Kind: memory.MemoryKindDecision, Content: "other workspace decision", Sources: []memory.MemorySourceRef{{WorkspaceID: "ws-other", Kind: memory.MemorySourceSessionEvent, ID: "other-event"}}, Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: created, UpdatedAt: created},
	} {
		if err := s.SaveDerivedMemory(ctx, item); err != nil {
			t.Fatalf("save derived memory %s: %v", item.ID, err)
		}
	}
	if _, err := s.DB.Exec(`INSERT INTO policy_state(name,version,data,updated_at) VALUES('global',1,'{}',1)`); err != nil {
		t.Fatal(err)
	}

	got, err := s.ApplyWorkspacePurge(ctx, "ws-owned")
	if err != nil {
		t.Fatal(err)
	}
	want := WorkspacePurgeCounts{
		Jobs: 1, Steps: 1, Facts: 1, Usage: 1, Decisions: 1,
		Events: 1, SessionEvents: 1, DAGPlans: 1, DAGStepGenerations: 1, ArtifactRefs: 2, ArtifactBlobs: 1, WorkspaceSnapshots: 1, DerivedMemories: 1, MemoryIDReservations: 1,
	}
	if got != want {
		t.Fatalf("purge counts = %+v, want %+v", got, want)
	}

	for table, query := range map[string]string{
		"jobs":                "SELECT COUNT(*) FROM jobs WHERE workspace_id='ws-owned'",
		"steps":               "SELECT COUNT(*) FROM steps WHERE job='job-owned'",
		"DAG plans":           "SELECT COUNT(*) FROM dag_plans WHERE job='job-owned'",
		"DAG generations":     "SELECT COUNT(*) FROM dag_step_generations WHERE job='job-owned'",
		"facts":               "SELECT COUNT(*) FROM facts WHERE job='job-owned'",
		"usage":               "SELECT COUNT(*) FROM usage WHERE job='job-owned'",
		"decisions":           "SELECT COUNT(*) FROM decisions WHERE job='job-owned'",
		"events":              "SELECT COUNT(*) FROM events WHERE job='job-owned'",
		"session_events":      "SELECT COUNT(*) FROM session_events WHERE id='owned-event'",
		"artifact_refs":       "SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='ws-owned'",
		"artifact_blobs":      "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-owned'",
		"workspace snapshots": "SELECT COUNT(*) FROM job_workspace_snapshots WHERE job_id='job-owned'",
		"derived memories":    "SELECT COUNT(*) FROM derived_memories WHERE workspace_id='ws-owned'",
	} {
		var count int
		if err := s.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("%s remains: %d", table, count)
		}
	}
	for table, query := range map[string]string{
		"other job":              "SELECT COUNT(*) FROM jobs WHERE id='job-other'",
		"other DAG plan":         "SELECT COUNT(*) FROM dag_plans WHERE job='job-other'",
		"other DAG generation":   "SELECT COUNT(*) FROM dag_step_generations WHERE job='job-other'",
		"legacy job":             "SELECT COUNT(*) FROM jobs WHERE id='job-legacy'",
		"orphan fact":            "SELECT COUNT(*) FROM facts WHERE job='missing-job'",
		"null usage":             "SELECT COUNT(*) FROM usage WHERE job IS NULL",
		"orphan usage":           "SELECT COUNT(*) FROM usage WHERE job='missing-job'",
		"null decision":          "SELECT COUNT(*) FROM decisions WHERE id='null'",
		"orphan decision":        "SELECT COUNT(*) FROM decisions WHERE id='orphan'",
		"null event":             "SELECT COUNT(*) FROM events WHERE id=2",
		"orphan event":           "SELECT COUNT(*) FROM events WHERE id=3",
		"other raw event":        "SELECT COUNT(*) FROM session_events WHERE id='other-event'",
		"orphan raw event":       "SELECT COUNT(*) FROM session_events WHERE id='orphan-event'",
		"empty-prefix raw event": "SELECT COUNT(*) FROM session_events WHERE id='empty-prefix-event'",
		"other artifact ref":     "SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='ws-other' AND id='other-ref'",
		"other artifact blob":    "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-other'",
		"orphan DAG plan":        "SELECT COUNT(*) FROM dag_plans WHERE job='missing-job'",
		"orphan DAG generation":  "SELECT COUNT(*) FROM dag_step_generations WHERE job='missing-job'",
		"orphan delegation plan": "SELECT COUNT(*) FROM delegation_plans WHERE parent_job='missing-job'",
		"orphan delegation task": "SELECT COUNT(*) FROM delegation_tasks WHERE parent_job='missing-job'",
		"global policy":          "SELECT COUNT(*) FROM policy_state WHERE name='global'",
		"other derived memory":   "SELECT COUNT(*) FROM derived_memories WHERE workspace_id='ws-other' AND id='derived-other'",
	} {
		var count int
		if err := s.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("%s was not preserved: count=%d", table, count)
		}
	}
	if _, err := os.Stat(childExecutionPath); err != nil {
		t.Fatalf("database purge unexpectedly removed Child execution directory: %v", err)
	}
	hits, err := s.SearchEvents(ctx, "ws-owned", "workspace-private-needle", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("purged workspace remains searchable: %+v", hits)
	}
}

func TestApplyWorkspacePurgeIsIdempotentAndSupportsArtifactOnlyWorkspace(t *testing.T) {
	s := openArtifactTestStore(t)
	if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-only", RefID: "ref-only", SourcePath: "file.bin",
		FileName: "file.bin", Reader: strings.NewReader("payload"), MaxBytes: 100,
	}); err != nil {
		t.Fatal(err)
	}
	first, err := s.ApplyWorkspacePurge(context.Background(), "artifact-only")
	if err != nil {
		t.Fatal(err)
	}
	if first.Jobs != 0 || first.ArtifactRefs != 1 || first.ArtifactBlobs != 1 {
		t.Fatalf("unexpected artifact-only purge: %+v", first)
	}
	second, err := s.ApplyWorkspacePurge(context.Background(), "artifact-only")
	if err != nil {
		t.Fatal(err)
	}
	if second != (WorkspacePurgeCounts{}) {
		t.Fatalf("second purge should be a no-op, got %+v", second)
	}
	for _, workspaceID := range []string{"", " ", "\t"} {
		if _, err := s.ApplyWorkspacePurge(context.Background(), workspaceID); err == nil {
			t.Fatalf("expected empty workspace ID %q to fail", workspaceID)
		}
	}
}

func TestApplyWorkspacePurgeRollsBackAllDeletesOnFailure(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()

	if err := s.JobStart("job-rollback", "task", "ws-rollback", "/workspace/rollback"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStep("job-rollback", "step-1", "agent", "", "done", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO dag_plans(job,step_count,created_at) VALUES('job-rollback',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO dag_step_generations(job,step_id,generation) VALUES('job-rollback','step-1',3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO facts(job,key,value,version,updated_at)
		VALUES('job-rollback','rollback','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO usage(ts,day,job) VALUES(1,'1970-01-01','job-rollback')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO decisions(id,ts,job) VALUES('rollback-decision',1,'job-rollback')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO events(id,ts,type,job) VALUES(99,1,'rollback','job-rollback')`); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(eventlog.Row{
		ID: "rollback-event", SessionID: "job-rollback:step-1", Seq: 1,
		Kind: "tool", Time: time.Now(),
		Payload: `{"message":"rollback-search-needle"}`,
	}); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC()
	if err := s.SaveDerivedMemory(ctx, memory.DerivedMemory{
		ID: "rollback-derived-memory", WorkspaceID: "ws-rollback",
		Kind: memory.MemoryKindDecision, Content: "rollback derived memory",
		Sources:  []memory.MemorySourceRef{{WorkspaceID: "ws-rollback", Kind: memory.MemorySourceSessionEvent, ID: "rollback-event"}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: created, UpdatedAt: created,
	}); err != nil {
		t.Fatalf("save rollback derived memory: %v", err)
	}
	if _, err := s.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "ws-rollback", RefID: "rollback-ref", SourcePath: "artifact.bin",
		FileName: "artifact.bin", Reader: strings.NewReader("rollback bytes"), MaxBytes: 100,
	}); err != nil {
		t.Fatal(err)
	}

	delegationPlan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "rollback-child", Agent: "worker", Objective: "child work that must survive rollback"},
	}}
	if _, err := s.CreateDelegationPlan("job-rollback", "rollback-call", delegationPlan, map[string]string{
		"rollback-child": "job-rollback-child",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.EnsureDelegatedJob("job-rollback", "rollback-call", "rollback-child"); err != nil {
		t.Fatal(err)
	}

	// Fail late in Apply, after dependent rows and session events have
	// already been deleted inside the transaction.
	if _, err := s.DB.Exec(`CREATE TRIGGER fail_workspace_purge_job
		BEFORE DELETE ON jobs
		BEGIN
			SELECT RAISE(ABORT, 'injected workspace purge failure');
		END`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ApplyWorkspacePurge(ctx, "ws-rollback"); err == nil {
		t.Fatal("ApplyWorkspacePurge() succeeded despite injected delete failure")
	}
	derived, err := s.LoadDerivedMemories(ctx, "ws-rollback")
	if err != nil {
		t.Fatal(err)
	}
	if len(derived) != 1 || derived[0].ID != "rollback-derived-memory" {
		t.Fatalf("failed workspace purge must roll back derived-memory erasure: %+v", derived)
	}

	for table, query := range map[string]string{
		"jobs":                "SELECT COUNT(*) FROM jobs WHERE id='job-rollback'",
		"steps":               "SELECT COUNT(*) FROM steps WHERE job='job-rollback'",
		"DAG plan":            "SELECT COUNT(*) FROM dag_plans WHERE job='job-rollback'",
		"DAG generation":      "SELECT COUNT(*) FROM dag_step_generations WHERE job='job-rollback'",
		"facts":               "SELECT COUNT(*) FROM facts WHERE job='job-rollback'",
		"usage":               "SELECT COUNT(*) FROM usage WHERE job='job-rollback'",
		"decisions":           "SELECT COUNT(*) FROM decisions WHERE id='rollback-decision'",
		"legacy events":       "SELECT COUNT(*) FROM events WHERE id=99",
		"session_events":      "SELECT COUNT(*) FROM session_events WHERE id='rollback-event'",
		"artifact_refs":       "SELECT COUNT(*) FROM artifact_refs WHERE id='rollback-ref'",
		"artifact_blobs":      "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-rollback'",
		"delegation plan":     "SELECT COUNT(*) FROM delegation_plans WHERE parent_job='job-rollback'",
		"delegation task":     "SELECT COUNT(*) FROM delegation_tasks WHERE parent_job='job-rollback'",
		"delegated child Job": "SELECT COUNT(*) FROM jobs WHERE id='job-rollback-child'",
	} {
		var count int
		if err := s.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("%s after rollback = %d, want 1", table, count)
		}
	}

	hits, err := s.SearchEvents(ctx, "ws-rollback", "rollback-search-needle", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("search hits after rollback = %d, want 1", len(hits))
	}
}

func TestApplyWorkspacePurgeClearsOnlyWorkspaceArtifactMemoryProjectionAndFTS(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	for _, workspace := range []string{"purge-memory-target", "purge-memory-keep"} {
		ref, err := s.CaptureArtifact(ctx, ArtifactCapture{
			WorkspaceID: workspace,
			RefID:       "shared-ref",
			SourcePath:  "docs/retention.md",
			FileName:    "retention.md",
			Reader:      strings.NewReader("workspacepurgeapplyartifactmemorymarker"),
			MaxBytes:    1024,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetArtifactMemoryIndexing(ctx, workspace, ref.ID, true, 1); err != nil {
			t.Fatal(err)
		}
		if n, err := s.RebuildArtifactMemoryIndex(ctx, workspace); err != nil || n != 1 {
			t.Fatalf("rebuild %s: count=%d err=%v", workspace, n, err)
		}
	}

	counts, err := s.ApplyWorkspacePurge(ctx, "purge-memory-target")
	if err != nil {
		t.Fatal(err)
	}
	if counts.ArtifactRefs != 1 || counts.ArtifactBlobs != 1 {
		t.Fatalf("unexpected artifact purge counts: %+v", counts)
	}

	var count int
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_projection
		WHERE workspace_id='purge-memory-target'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("purged workspace projection remains: count=%d err=%v", count, err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_index_policy
		WHERE workspace_id='purge-memory-target'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("purged workspace indexing policy remains: count=%d err=%v", count, err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_fts
		WHERE artifact_memory_search_fts MATCH ?`, "workspacepurgeapplyartifactmemorymarker").Scan(&count); err != nil || count != 1 {
		t.Fatalf("purge must remove only target FTS postings: remaining=%d err=%v", count, err)
	}
	hits, err := s.SearchArtifactMemory(ctx, "purge-memory-keep", "workspacepurgeapplyartifactmemorymarker", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("other workspace artifact must remain searchable: hits=%d err=%v", len(hits), err)
	}
}

func TestApplyWorkspacePurgeDeletesDelegationPlansAndTasks(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	if err := s.JobStart("parent-delegation", "coordinate work", "ws-delegation", "/workspace/delegation"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-task", Agent: "worker", Objective: "perform child work"},
	}}
	if _, err := s.CreateDelegationPlan("parent-delegation", "call-1", plan, map[string]string{"child-task": "child-delegation"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.EnsureDelegatedJob("parent-delegation", "call-1", "child-task"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO child_artifact_acceptances(
		workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, "ws-delegation", "parent-delegation", "call-1", "child-task",
		"child-delegation", "artifact-snapshot", strings.Repeat("a", 64), "deliverable.txt", 10, "accepted", 1, 1); err != nil {
		t.Fatal(err)
	}

	preview, err := s.PreviewWorkspacePurge(ctx, "ws-delegation")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Counts.Jobs != 2 || preview.Counts.DelegationPlans != 1 || preview.Counts.DelegationTasks != 1 || preview.Counts.ChildArtifactAcceptances != 1 {
		t.Fatalf("delegation purge preview = %+v", preview.Counts)
	}
	counts, err := s.ApplyWorkspacePurge(ctx, "ws-delegation")
	if err != nil {
		t.Fatal(err)
	}
	if counts.Jobs != 2 || counts.DelegationPlans != 1 || counts.DelegationTasks != 1 || counts.ChildArtifactAcceptances != 1 {
		t.Fatalf("delegation purge counts = %+v", counts)
	}
	for table, query := range map[string]string{
		"delegation_plans":                 "SELECT COUNT(*) FROM delegation_plans WHERE parent_job='parent-delegation'",
		"delegation_tasks":                 "SELECT COUNT(*) FROM delegation_tasks WHERE parent_job='parent-delegation'",
		"child artifact acceptance ledger": "SELECT COUNT(*) FROM child_artifact_acceptances WHERE parent_job='parent-delegation'",
		"parent job":                       "SELECT COUNT(*) FROM jobs WHERE id='parent-delegation'",
		"child job":                        "SELECT COUNT(*) FROM jobs WHERE id='child-delegation'",
	} {
		var got int
		if err := s.DB.QueryRow(query).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != 0 {
			t.Errorf("%s remains after workspace purge: %d", table, got)
		}
	}
}

func TestApplyWorkspacePurgeBlocksImmutableVerificationReconciliation(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	if err := s.JobStart("parent-audit", "coordinate", "ws-audit", "/workspace/audit"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-audit", Agent: "worker", Objective: "verify audit retention"},
	}}
	if _, err := s.CreateDelegationPlan("parent-audit", "call-audit", plan, map[string]string{
		"child-audit": "child-audit-job",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.EnsureDelegatedJob("parent-audit", "call-audit", "child-audit"); err != nil {
		t.Fatal(err)
	}
	_, err := s.DB.Exec(`INSERT INTO delegation_verifications (
		id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,
		criterion,command,args_json,executor,isolated,status,exit_code,stdout,stderr,
		stdout_sha256,stderr_sha256,stdout_truncated,stderr_truncated,error,started_at,finished_at,
		artifact_set_sha256,artifact_count
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		"verify-audit", "parent-audit", "call-audit", "child-audit", "child-audit-job",
		"artifact-audit", strings.Repeat("a", 64), "test", "go test", "[]", "local", 0,
		"unknown", -1, "", "", strings.Repeat("0", 64), strings.Repeat("0", 64),
		0, 0, "interrupted", time.Now().UnixMilli(), 0, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordDelegationVerificationReconciliation(ctx,
		"reconcile-audit", "verify-audit", "parent-audit", "call-audit", "child-audit",
		"inconclusive", "operator", "provider outcome remains unknown"); err != nil {
		t.Fatal(err)
	}

	preview, err := s.PreviewWorkspacePurge(ctx, "ws-audit")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Counts.VerificationReconciliations != 1 {
		t.Fatalf("preview reconciliation count = %d, want 1", preview.Counts.VerificationReconciliations)
	}
	if _, err := s.ApplyWorkspacePurge(ctx, "ws-audit"); err == nil ||
		!strings.Contains(err.Error(), "immutable verification reconciliation") {
		t.Fatalf("ApplyWorkspacePurge() error = %v, want immutable audit blocker", err)
	}
	for table, query := range map[string]string{
		"parent job":      "SELECT COUNT(*) FROM jobs WHERE id='parent-audit'",
		"delegation task": "SELECT COUNT(*) FROM delegation_tasks WHERE task_id='child-audit'",
		"verification":    "SELECT COUNT(*) FROM delegation_verifications WHERE id='verify-audit'",
		"reconciliation":  "SELECT COUNT(*) FROM delegation_verification_reconciliations WHERE id='reconcile-audit'",
	} {
		var count int
		if err := s.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("%s after blocked purge = %d, want 1", table, count)
		}
	}
}

func TestApplyWorkspacePurgeBlocksPublishingChildArtifactAcceptance(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	if err := s.JobStart("parent-publishing", "coordinate", "ws-publishing", "/workspace/publishing"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-publishing", Agent: "worker", Objective: "publish a deliverable"},
	}}
	if _, err := s.CreateDelegationPlan("parent-publishing", "call-publishing", plan, map[string]string{
		"child-publishing": "child-publishing-job",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.EnsureDelegatedJob("parent-publishing", "call-publishing", "child-publishing"); err != nil {
		t.Fatal(err)
	}

	acceptance, created, err := s.BeginChildArtifactAcceptance(ctx, "ws-publishing", "parent-publishing",
		"child-publishing-job", "artifact-publishing", strings.Repeat("a", 64), "deliverable.txt", 12)
	if err != nil || !created || acceptance.Status != "publishing" {
		t.Fatalf("begin pending artifact acceptance: acceptance=%+v created=%v err=%v", acceptance, created, err)
	}

	preview, err := s.PreviewWorkspacePurge(ctx, "ws-publishing")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Counts.ChildArtifactAcceptances != 1 || preview.Counts.PublishingChildArtifactAcceptances != 1 {
		t.Fatalf("pending acceptance purge preview = %+v", preview.Counts)
	}
	if _, err := s.ApplyWorkspacePurge(ctx, "ws-publishing"); err == nil ||
		!strings.Contains(err.Error(), "publication(s) are still pending") {
		t.Fatalf("ApplyWorkspacePurge() error = %v, want pending publication blocker", err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM child_artifact_acceptances WHERE artifact_ref='artifact-publishing' AND status='publishing'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("pending acceptance after blocked purge = %d, err=%v", count, err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id='parent-publishing'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("Parent Job after blocked purge = %d, err=%v", count, err)
	}

	if err := s.SetChildArtifactAcceptanceStatus(ctx, acceptance, "accepted"); err != nil {
		t.Fatalf("complete publication: %v", err)
	}
	counts, err := s.ApplyWorkspacePurge(ctx, "ws-publishing")
	if err != nil {
		t.Fatalf("purge after publication completed: %v", err)
	}
	if counts.ChildArtifactAcceptances != 1 || counts.PublishingChildArtifactAcceptances != 0 || counts.Jobs != 2 {
		t.Fatalf("completed-publication purge counts = %+v", counts)
	}
	var remainingAcceptances int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM child_artifact_acceptances WHERE workspace_id='ws-publishing'").Scan(&remainingAcceptances); err != nil {
		t.Fatal(err)
	}
	if remainingAcceptances != 0 {
		t.Fatalf("completed Child artifact acceptance ledger remains after workspace purge: %d", remainingAcceptances)
	}
}
