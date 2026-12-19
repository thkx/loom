package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func delegationPlanForStore() delegation.Plan {
	return delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{
			{ID: "research", Agent: "researcher", Objective: "Find the API behavior."},
			{ID: "review", Agent: "reviewer", Objective: "Independently verify the finding."},
		},
	}
}

func openDelegationStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close SQLite store: %v", err)
		}
	})
	return store
}

func startDelegationParent(t *testing.T, store *Store, jobID string) {
	t.Helper()
	if err := store.JobStart(jobID, "parent task", "workspace", "/workspace"); err != nil {
		t.Fatalf("start parent Job %s: %v", jobID, err)
	}
}

func TestCreateDelegationPlanPersistsOrderedChildIdentities(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	records, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-job-a",
		"review":   "child-job-b",
	})
	if err != nil {
		t.Fatalf("create delegation plan: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected two child records, got %d", len(records))
	}
	if records[0].Task.ID != "research" || records[0].ChildJobID != "child-job-a" {
		t.Fatalf("first child record lost plan order or identity: %+v", records[0])
	}
	if records[1].Task.ID != "review" || records[1].ChildJobID != "child-job-b" {
		t.Fatalf("second child record lost plan order or identity: %+v", records[1])
	}
	if records[0].Status != delegation.ExecutionPlanned || records[1].Status != delegation.ExecutionPlanned {
		t.Fatalf("new child executions must start planned: %+v", records)
	}

	loaded, err := store.ListDelegationExecutions("parent-1", "call-1")
	if err != nil {
		t.Fatalf("list delegation executions: %v", err)
	}
	if len(loaded) != 2 || loaded[0].ChildJobID != "child-job-a" || loaded[1].ChildJobID != "child-job-b" {
		t.Fatalf("persisted records differ from created records: %+v", loaded)
	}
}

func TestCreateDelegationPlanIsIdempotentForParentToolCall(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	first, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "stable-a",
		"review":   "stable-b",
	})
	if err != nil {
		t.Fatalf("create initial plan: %v", err)
	}
	retry, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "new-random-a",
		"review":   "new-random-b",
	})
	if err != nil {
		t.Fatalf("retry same plan: %v", err)
	}
	if len(retry) != len(first) {
		t.Fatalf("retry returned %d records, want %d", len(retry), len(first))
	}
	for i := range first {
		if retry[i].ChildJobID != first[i].ChildJobID {
			t.Fatalf("retry changed child identity at index %d: %q != %q", i, retry[i].ChildJobID, first[i].ChildJobID)
		}
	}
}

func TestCreateDelegationPlanRejectsDifferentPlanForSameToolCall(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-a",
		"review":   "child-b",
	}); err != nil {
		t.Fatalf("create initial plan: %v", err)
	}
	plan.Tasks[0].Objective = "A different objective"
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-c",
		"review":   "child-d",
	}); err == nil {
		t.Fatal("expected changed plan under the same tool-call ID to be rejected")
	}
}

func TestCreateDelegationPlanRollsBackOnChildIdentityConflict(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	startDelegationParent(t, store, "parent-2")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "shared-child",
		"review":   "child-b",
	}); err != nil {
		t.Fatalf("create first plan: %v", err)
	}

	otherPlan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks:   []delegation.Task{{ID: "write", Agent: "writer", Objective: "Write the result."}},
	}
	if _, err := store.CreateDelegationPlan("parent-2", "call-2", otherPlan, map[string]string{
		"write": "shared-child",
	}); err == nil {
		t.Fatal("expected globally duplicated child job ID to fail")
	}
	records, err := store.ListDelegationExecutions("parent-2", "call-2")
	if err != nil {
		t.Fatalf("list records after rolled-back insert: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("failed transaction left child records behind: %+v", records)
	}
}

func TestUpdateDelegationExecutionPersistsValidatedTerminalReport(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-a",
		"review":   "child-b",
	}); err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionRunning, nil); err != nil {
		t.Fatalf("mark child running: %v", err)
	}

	report := &delegation.Report{
		Version: delegation.ContractVersion,
		TaskID:  "research",
		Agent:   "researcher",
		Status:  delegation.ReportCompleted,
		Summary: "Found and checked the relevant API behavior.",
		Artifacts: []delegation.Artifact{
			{Kind: "report", Ref: "workspace://reports/research.md"},
		},
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("complete child execution: %v", err)
	}

	records, err := store.ListDelegationExecutions("parent-1", "call-1")
	if err != nil {
		t.Fatalf("list child executions: %v", err)
	}
	if records[0].Status != delegation.ExecutionCompleted || records[0].Report == nil {
		t.Fatalf("terminal status/report was not persisted: %+v", records[0])
	}
	if records[0].Report.Summary != report.Summary {
		t.Fatalf("persisted report summary = %q, want %q", records[0].Report.Summary, report.Summary)
	}
}

func TestUpdateDelegationExecutionRejectsWrongOwnerAndStatusMismatch(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-a",
		"review":   "child-b",
	}); err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionRunning, nil); err != nil {
		t.Fatalf("mark child running: %v", err)
	}

	wrongOwner := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "reviewer",
		Status: delegation.ReportCompleted, Summary: "Wrong Agent.",
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionCompleted, wrongOwner); err == nil {
		t.Fatal("expected report from an unassigned Agent to be rejected")
	}
	wrongStatus := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportFailed, Summary: "The child failed.",
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionCompleted, wrongStatus); err == nil {
		t.Fatal("expected report/execution status mismatch to be rejected")
	}

	records, err := store.ListDelegationExecutions("parent-1", "call-1")
	if err != nil {
		t.Fatalf("list child executions: %v", err)
	}
	if records[0].Status != delegation.ExecutionRunning || records[0].Report != nil {
		t.Fatalf("invalid report attempt changed execution state: %+v", records[0])
	}
}

func TestUpdateDelegationExecutionMakesTerminalReportImmutable(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-a",
		"review":   "child-b",
	}); err != nil {
		t.Fatalf("create plan: %v", err)
	}
	report := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportCompleted, Summary: "Verified result.",
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionRunning, nil); err != nil {
		t.Fatalf("mark child running: %v", err)
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("complete child: %v", err)
	}
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionFailed, &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportFailed, Summary: "Conflicting second result.",
	}); err == nil {
		t.Fatal("expected terminal child execution to be immutable")
	}
	// Replaying the exact same terminal write is safe and idempotent.
	if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("repeat identical terminal write: %v", err)
	}
}

func TestDelegationExecutionsSurviveStoreReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loom.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	startDelegationParent(t, store, "parent-restart")
	plan := delegationPlanForStore()
	created, err := store.CreateDelegationPlan("parent-restart", "call-restart", plan, map[string]string{
		"research": "stable-child-a",
		"review":   "stable-child-b",
	})
	if err != nil {
		store.Close()
		t.Fatalf("create persistent delegation plan: %v", err)
	}
	report := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportCompleted, Summary: "Persisted before process restart.",
	}
	if err := store.UpdateDelegationExecution("parent-restart", "call-restart", "research", delegation.ExecutionRunning, nil); err != nil {
		store.Close()
		t.Fatalf("mark child running: %v", err)
	}
	if err := store.UpdateDelegationExecution("parent-restart", "call-restart", "research", delegation.ExecutionCompleted, report); err != nil {
		store.Close()
		t.Fatalf("persist child report: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close initial store: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	loaded, err := reopened.ListDelegationExecutions("parent-restart", "call-restart")
	if err != nil {
		t.Fatalf("load delegation records after reopen: %v", err)
	}
	if len(loaded) != len(created) {
		t.Fatalf("reopened store returned %d records, want %d", len(loaded), len(created))
	}
	if loaded[0].ChildJobID != "stable-child-a" || loaded[0].Status != delegation.ExecutionCompleted {
		t.Fatalf("child identity/status did not survive reopen: %+v", loaded[0])
	}
	if loaded[0].Report == nil || loaded[0].Report.Summary != report.Summary {
		t.Fatalf("child report did not survive reopen: %+v", loaded[0].Report)
	}
}

func TestEnsureDelegatedJobCreatesAndReusesStableChildIdentity(t *testing.T) {
	store := openDelegationStore(t)
	if err := store.JobStart("parent-job", "parent task", "workspace-a", "/workspace/a"); err != nil {
		t.Fatalf("create parent job: %v", err)
	}
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "researcher", Objective: "Research the API behavior.",
		}},
	}
	if _, err := store.CreateDelegationPlan("parent-job", "tool-call-1", plan, map[string]string{
		"research": "stable-child-job",
	}); err != nil {
		t.Fatalf("create delegation plan: %v", err)
	}

	childID, status, created, err := store.EnsureDelegatedJob("parent-job", "tool-call-1", "research")
	if err != nil {
		t.Fatalf("ensure child job: %v", err)
	}
	if childID != "stable-child-job" || status != "running" || !created {
		t.Fatalf("first ensure = (%q, %q, %v), want stable child, running, created", childID, status, created)
	}

	var task, jobStatus, workspaceID, workspacePath string
	if err := store.DB.QueryRow(`SELECT task,status,workspace_id,workspace_path FROM jobs WHERE id=?`, childID).
		Scan(&task, &jobStatus, &workspaceID, &workspacePath); err != nil {
		t.Fatalf("load materialized child job: %v", err)
	}
	if task != "Research the API behavior." || jobStatus != "running" ||
		workspaceID != "workspace-a" || workspacePath != "/workspace/a" {
		t.Fatalf("child job identity was not inherited correctly: task=%q status=%q workspace=%q path=%q",
			task, jobStatus, workspaceID, workspacePath)
	}

	reusedID, reusedStatus, created, err := store.EnsureDelegatedJob("parent-job", "tool-call-1", "research")
	if err != nil {
		t.Fatalf("repeat ensure child job: %v", err)
	}
	if reusedID != childID || reusedStatus != "running" || created {
		t.Fatalf("repeat ensure = (%q, %q, %v), want same running child and created=false",
			reusedID, reusedStatus, created)
	}

	var count int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id=?`, childID).Scan(&count); err != nil {
		t.Fatalf("count child job rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("child job row count = %d, want exactly one", count)
	}
}

func TestCreateDelegationPlanRequiresExistingParent(t *testing.T) {
	store := openDelegationStore(t)
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "researcher", Objective: "Research the API behavior.",
		}},
	}
	if _, err := store.CreateDelegationPlan("missing-parent", "tool-call-1", plan, map[string]string{
		"research": "stable-child-job",
	}); err == nil {
		t.Fatal("expected delegation plan creation without a parent Job to fail")
	}
	var plans, tasks, jobs int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM delegation_plans WHERE parent_job='missing-parent'`).Scan(&plans); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM delegation_tasks WHERE parent_job='missing-parent'`).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id='stable-child-job'`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if plans != 0 || tasks != 0 || jobs != 0 {
		t.Fatalf("missing-parent attempt left orphan rows: plans=%d tasks=%d jobs=%d", plans, tasks, jobs)
	}
}

func TestEnsureDelegatedJobReturnsTerminalJobWithoutRecreatingIt(t *testing.T) {
	store := openDelegationStore(t)
	if err := store.JobStart("parent-job", "parent task", "workspace-a", "/workspace/a"); err != nil {
		t.Fatalf("create parent job: %v", err)
	}
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "researcher", Objective: "Research the API behavior.",
		}},
	}
	if _, err := store.CreateDelegationPlan("parent-job", "tool-call-1", plan, map[string]string{
		"research": "stable-child-job",
	}); err != nil {
		t.Fatalf("create delegation plan: %v", err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent-job", "tool-call-1", "research"); err != nil {
		t.Fatalf("materialize child job: %v", err)
	}
	if err := store.JobEnd("stable-child-job", "done", 0, "completed research", ""); err != nil {
		t.Fatalf("persist completed child job: %v", err)
	}

	childID, status, created, err := store.EnsureDelegatedJob("parent-job", "tool-call-1", "research")
	if err != nil {
		t.Fatalf("recover existing terminal child job: %v", err)
	}
	if childID != "stable-child-job" || status != "done" || created {
		t.Fatalf("ensure terminal child = (%q, %q, %v), want stable ID, done, created=false",
			childID, status, created)
	}

	records, err := store.ListDelegationExecutions("parent-job", "tool-call-1")
	if err != nil {
		t.Fatalf("load delegation records: %v", err)
	}
	if len(records) != 1 || records[0].Status != delegation.ExecutionRunning || records[0].Report != nil {
		t.Fatalf("terminal Job must remain available for report reconstruction, not be relaunched or silently finalized: %+v", records)
	}
	var count int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id=?`, childID).Scan(&count); err != nil {
		t.Fatalf("count child job rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("child job row count = %d, want exactly one", count)
	}
}

func TestCreateDelegationPlanRejectsCycleBeforePersistence(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-job")
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{
			{ID: "first", Agent: "researcher", Objective: "Research", DependsOn: []string{"second"}},
			{ID: "second", Agent: "reviewer", Objective: "Review", DependsOn: []string{"first"}},
		},
	}
	if _, err := store.CreateDelegationPlan("parent-job", "tool-call-cycle", plan, map[string]string{
		"first":  "child-first",
		"second": "child-second",
	}); err == nil {
		t.Fatal("expected cyclic delegation plan to be rejected by the persistence boundary")
	}
	records, err := store.ListDelegationExecutions("parent-job", "tool-call-cycle")
	if err != nil {
		t.Fatalf("list records after rejected plan: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("cyclic plan must not leave persisted child records: %+v", records)
	}
	var plans int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM delegation_plans WHERE parent_job=? AND tool_call_id=?`,
		"parent-job", "tool-call-cycle").Scan(&plans); err != nil {
		t.Fatalf("count persisted plans: %v", err)
	}
	if plans != 0 {
		t.Fatalf("cyclic plan left %d persisted plan rows, want zero", plans)
	}
}

func TestIsDelegatedChildJob(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "parent task", "workspace", "/workspace"); err != nil {
		t.Fatalf("start parent: %v", err)
	}
	if err := store.JobStart("ordinary", "ordinary task", "workspace", "/workspace"); err != nil {
		t.Fatalf("start ordinary job: %v", err)
	}
	if err := store.JobStart("child", "child task", "workspace", "/workspace"); err != nil {
		t.Fatalf("start child job: %v", err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-task", Agent: "worker", Objective: "child objective"},
	}}
	if _, err := store.CreateDelegationPlan("parent", "tool-call", plan, map[string]string{"child-task": "child"}); err != nil {
		t.Fatalf("create delegation plan: %v", err)
	}
	if err := store.SetJobAgent("child", "worker"); err != nil {
		t.Fatalf("set child Agent: %v", err)
	}
	isChild, err := store.IsDelegatedChildJob("child")
	if err != nil || !isChild {
		t.Fatalf("child classification = %v, err=%v; want true", isChild, err)
	}
	isChild, err = store.IsDelegatedChildJob("ordinary")
	if err != nil || isChild {
		t.Fatalf("ordinary Job classification = %v, err=%v; want false", isChild, err)
	}
}

func TestUpdateDelegationExecutionRejectsSuccessOrFailureBeforeChildStarts(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-1")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-1", "call-1", plan, map[string]string{
		"research": "child-a",
		"review":   "child-b",
	}); err != nil {
		t.Fatalf("create plan: %v", err)
	}

	for _, item := range []struct {
		status delegation.ExecutionStatus
		report delegation.ReportStatus
	}{
		{delegation.ExecutionCompleted, delegation.ReportCompleted},
		{delegation.ExecutionFailed, delegation.ReportFailed},
	} {
		t.Run(string(item.status), func(t *testing.T) {
			report := &delegation.Report{
				Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
				Status: item.report, Summary: "impossible pre-start outcome",
			}
			if err := store.UpdateDelegationExecution("parent-1", "call-1", "research", item.status, report); err == nil {
				t.Fatalf("planned child accepted impossible %s outcome", item.status)
			}
			records, err := store.ListDelegationExecutions("parent-1", "call-1")
			if err != nil {
				t.Fatal(err)
			}
			if records[0].Status != delegation.ExecutionPlanned || records[0].Report != nil {
				t.Fatalf("rejected transition changed durable state: %+v", records[0])
			}
		})
	}
}

func TestEnsureDelegatedJobRollsBackChildWhenExecutionTransitionFails(t *testing.T) {
	store := openDelegationStore(t)
	if err := store.JobStart("parent-job", "parent task", "workspace-a", "/workspace/a"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "research", Agent: "researcher", Objective: "Research the API behavior."},
	}}
	if _, err := store.CreateDelegationPlan("parent-job", "call-1", plan, map[string]string{
		"research": "stable-child-job",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_delegation_start
		BEFORE UPDATE OF status ON delegation_tasks
		WHEN NEW.status = 'running'
		BEGIN SELECT RAISE(ABORT, 'injected delegation transition failure'); END`); err != nil {
		t.Fatal(err)
	}

	if _, _, _, err := store.EnsureDelegatedJob("parent-job", "call-1", "research"); err == nil {
		t.Fatal("EnsureDelegatedJob succeeded despite injected execution transition failure")
	}
	var childJobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id='stable-child-job'").Scan(&childJobs); err != nil {
		t.Fatal(err)
	}
	if childJobs != 0 {
		t.Fatalf("failed delegated transition left %d child Job rows, want zero", childJobs)
	}
	records, err := store.ListDelegationExecutions("parent-job", "call-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Status != delegation.ExecutionPlanned {
		t.Fatalf("failed delegated transition left inconsistent execution state: %+v", records)
	}
}

func TestOpenEnforcesDelegationTaskForeignKey(t *testing.T) {
	store := openDelegationStore(t)

	var enabled int
	if err := store.DB.QueryRow("PRAGMA foreign_keys").Scan(&enabled); err != nil {
		t.Fatalf("read SQLite foreign-key setting: %v", err)
	}
	if enabled != 1 {
		t.Fatalf("SQLite foreign-key enforcement = %d, want 1", enabled)
	}

	_, err := store.DB.Exec(`INSERT INTO delegation_tasks(
		parent_job, tool_call_id, task_id, ordinal, child_job, task_json, status, created_at, updated_at
	) VALUES('missing-parent', 'call-1', 'task-1', 0, 'child-1', '{}', 'planned', 1, 1)`)
	if err == nil {
		t.Fatal("delegation task without its parent plan was accepted")
	}
}

func TestJobExecutionPathAssignmentIsImmutableAndIdempotent(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-execution-path")

	assigned := filepath.Join(t.TempDir(), "child-execution")
	if err := store.SetJobExecutionPath("parent-execution-path", assigned); err != nil {
		t.Fatalf("assign execution path: %v", err)
	}
	if err := store.SetJobExecutionPath("parent-execution-path", assigned); err != nil {
		t.Fatalf("repeat identical execution path assignment: %v", err)
	}
	got, err := store.JobExecutionPath("parent-execution-path")
	if err != nil {
		t.Fatalf("read execution path: %v", err)
	}
	if got != assigned {
		t.Fatalf("execution path = %q, want %q", got, assigned)
	}

	other := filepath.Join(t.TempDir(), "replacement-execution")
	if err := store.SetJobExecutionPath("parent-execution-path", other); err == nil {
		t.Fatal("expected reassignment to a different execution path to fail")
	}
	got, err = store.JobExecutionPath("parent-execution-path")
	if err != nil {
		t.Fatalf("read execution path after rejected reassignment: %v", err)
	}
	if got != assigned {
		t.Fatalf("rejected reassignment changed execution path to %q, want %q", got, assigned)
	}
}

func TestJobExecutionPathRejectsInvalidAssignments(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-invalid-execution-path")

	for _, path := range []string{"", "relative/child", filepath.Join(".", "relative")} {
		if err := store.SetJobExecutionPath("parent-invalid-execution-path", path); err == nil {
			t.Errorf("SetJobExecutionPath accepted invalid path %q", path)
		}
	}
	if err := store.SetJobExecutionPath("missing-job", filepath.Join(t.TempDir(), "child")); err == nil {
		t.Fatal("expected assignment for a missing Job to fail")
	}
	got, err := store.JobExecutionPath("parent-invalid-execution-path")
	if err != nil {
		t.Fatalf("read unassigned execution path: %v", err)
	}
	if got != "" {
		t.Fatalf("invalid assignment changed execution path to %q", got)
	}
}

func TestJobExecutionPathSurvivesStoreReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	if err := store.JobStart("job-reopen", "child task", "workspace", "/workspace"); err != nil {
		store.Close()
		t.Fatalf("start Job: %v", err)
	}
	assigned := filepath.Join(t.TempDir(), "persisted-child")
	if err := store.SetJobExecutionPath("job-reopen", assigned); err != nil {
		store.Close()
		t.Fatalf("assign execution path: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close initial store: %v", err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	got, err := reopened.JobExecutionPath("job-reopen")
	if err != nil {
		t.Fatalf("read execution path after reopen: %v", err)
	}
	if got != assigned {
		t.Fatalf("reopened execution path = %q, want %q", got, assigned)
	}
}

func TestJobExecutionPathLegacyDatabaseMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy SQLite database: %v", err)
	}
	if _, err := legacy.Exec(`CREATE TABLE jobs (
		id TEXT PRIMARY KEY,
		task TEXT NOT NULL,
		status TEXT NOT NULL,
		workspace_id TEXT NOT NULL DEFAULT '',
		workspace_path TEXT NOT NULL DEFAULT '',
		spent REAL DEFAULT 0,
		error TEXT,
		result TEXT,
		created_at INTEGER NOT NULL,
		ended_at INTEGER
	)`); err != nil {
		legacy.Close()
		t.Fatalf("create legacy jobs table: %v", err)
	}
	if _, err := legacy.Exec(`INSERT INTO jobs(id, task, status, workspace_id, workspace_path, created_at)
		VALUES('legacy-job', 'existing task', 'completed', 'legacy-workspace', '/legacy/workspace', 1)`); err != nil {
		legacy.Close()
		t.Fatalf("insert legacy Job: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open and migrate legacy database: %v", err)
	}
	defer store.Close()

	got, err := store.JobExecutionPath("legacy-job")
	if err != nil {
		t.Fatalf("read migrated execution path: %v", err)
	}
	if got != "" {
		t.Fatalf("legacy Job execution path = %q, want empty until explicitly allocated", got)
	}

	assigned := filepath.Join(t.TempDir(), "legacy-child-execution")
	if err := store.SetJobExecutionPath("legacy-job", assigned); err != nil {
		t.Fatalf("assign execution path after migration: %v", err)
	}
	got, err = store.JobExecutionPath("legacy-job")
	if err != nil {
		t.Fatalf("read assigned execution path after migration: %v", err)
	}
	if got != assigned {
		t.Fatalf("migrated Job execution path = %q, want %q", got, assigned)
	}
}

func TestIsDelegatedChildOfScopesChildToDirectParent(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-a")
	startDelegationParent(t, store, "parent-b")
	plan := delegationPlanForStore()
	if _, err := store.CreateDelegationPlan("parent-a", "call-a", plan, map[string]string{
		"research": "child-a",
		"review":   "child-b",
	}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		parent, child string
		want          bool
	}{
		{"parent-a", "child-a", true},
		{"parent-a", "child-b", true},
		{"parent-b", "child-a", false},
		{"parent-a", "parent-a", false},
		{"parent-a", "unknown-child", false},
	}
	for _, tc := range cases {
		got, err := store.IsDelegatedChildOf(tc.parent, tc.child)
		if err != nil {
			t.Fatalf("IsDelegatedChildOf(%q,%q): %v", tc.parent, tc.child, err)
		}
		if got != tc.want {
			t.Errorf("IsDelegatedChildOf(%q,%q) = %v, want %v", tc.parent, tc.child, got, tc.want)
		}
	}
	if _, err := store.IsDelegatedChildOf("", "child-a"); err == nil {
		t.Fatal("expected empty parent ID to be rejected")
	}
}
