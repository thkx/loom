package loop

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func executionViewToolCall(id, name string) api.ToolCall {
	call := api.ToolCall{ID: id}
	call.Function.Name = name
	return call
}

func TestExecutionViewRebuildsMultipleDelegationsWithoutExposingPayloads(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "execution-view.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const parentID = "parent-view"
	if err := store.JobStart(parentID, "Inspect the system and deliver a verified report.", "ws", "/workspace"); err != nil {
		t.Fatalf("start parent Job: %v", err)
	}
	logger := eventlog.New(eventlog.StoreAdapter{Backend: store}, parentID)
	ctx := context.Background()

	firstPlan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "research", Agent: "researcher", Objective: "Inspect the API behavior."},
		{ID: "review", Agent: "reviewer", Objective: "Independently verify the API behavior.", DependsOn: []string{"research"}},
	}}
	secondPlan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "write", Agent: "writer", Objective: "Prepare the final report."},
	}}

	if err := logger.LogModelCall(ctx, api.Request{}, api.Response{ToolCalls: []api.ToolCall{executionViewToolCall("call-1", "delegate_tasks")}}); err != nil {
		t.Fatalf("log first model call: %v", err)
	}
	first, err := store.CreateDelegationPlan(parentID, "call-1", firstPlan, map[string]string{
		"research": "child-research", "review": "child-review",
	})
	if err != nil {
		t.Fatalf("persist first delegation: %v", err)
	}
	for _, record := range first {
		if err := store.JobStart(record.ChildJobID, record.Task.Objective, "ws", "/workspace"); err != nil {
			t.Fatalf("start child %s: %v", record.ChildJobID, err)
		}
	}
	report := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportCompleted, Summary: "The API behavior was verified.",
	}
	if err := store.JobEnd("child-research", "done", 0, "The API behavior was verified.", ""); err != nil {
		t.Fatalf("finish research child: %v", err)
	}
	if err := store.UpdateDelegationExecution(parentID, "call-1", "research", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("persist research report: %v", err)
	}
	if err := store.UpdateDelegationExecution(parentID, "call-1", "review", delegation.ExecutionRunning, nil); err != nil {
		t.Fatalf("mark review running: %v", err)
	}
	if err := logger.LogToolCallOutcome(ctx, "call-1", "delegate_tasks", "{\"plan\":\"[private arguments]\"}", "[private tool output]", true, true, "allow", true); err != nil {
		t.Fatalf("log first delegation result: %v", err)
	}

	if err := logger.LogModelCall(ctx, api.Request{}, api.Response{ToolCalls: []api.ToolCall{executionViewToolCall("call-2", "delegate_tasks")}}); err != nil {
		t.Fatalf("log second model call: %v", err)
	}
	second, err := store.CreateDelegationPlan(parentID, "call-2", secondPlan, map[string]string{"write": "child-write"})
	if err != nil {
		t.Fatalf("persist second delegation: %v", err)
	}
	if len(second) != 1 {
		t.Fatalf("second delegation has %d tasks, want 1", len(second))
	}
	if err := store.JobStart("child-write", "Prepare the final report.", "ws", "/workspace"); err != nil {
		t.Fatalf("start second child: %v", err)
	}
	if err := store.UpdateDelegationExecution(parentID, "call-2", "write", delegation.ExecutionRunning, nil); err != nil {
		t.Fatalf("mark second child running: %v", err)
	}
	if err := logger.LogToolCallOutcome(ctx, "call-2", "delegate_tasks", "[private arguments]", "[private output]", true, true, "allow", true); err != nil {
		t.Fatalf("log second delegation result: %v", err)
	}

	if err := store.JobEnd(parentID, "running", 0, nil, ""); err != nil {
		t.Fatalf("persist parent running snapshot: %v", err)
	}
	app := &App{Store: store, EventLog: store}
	view, err := app.ExecutionView(ctx, parentID)
	if err != nil {
		t.Fatalf("build execution view: %v", err)
	}

	if view.JobID != parentID || view.Status != "running" || view.Task == "" {
		t.Fatalf("unexpected parent view: %+v", view)
	}
	if len(view.Events) != 4 {
		t.Fatalf("got %d parent events, want 4", len(view.Events))
	}
	if len(view.Delegations) != 2 {
		t.Fatalf("got %d delegation invocations, want 2", len(view.Delegations))
	}
	if view.Delegations[0].Status != "running" || view.Delegations[1].Status != "running" {
		t.Fatalf("delegation invocation lifecycle status is wrong: %+v", view.Delegations)
	}
	if view.Delegations[0].ToolCallID != "call-1" || view.Delegations[1].ToolCallID != "call-2" {
		t.Fatalf("delegation invocation order changed: %+v", view.Delegations)
	}
	firstTasks := view.Delegations[0].Tasks
	if len(firstTasks) != 2 || firstTasks[0].TaskID != "research" || firstTasks[1].TaskID != "review" {
		t.Fatalf("first delegation task order/dependencies lost: %+v", firstTasks)
	}
	if firstTasks[0].DelegationStatus != string(delegation.ExecutionCompleted) ||
		firstTasks[0].ChildJobStatus != "done" || firstTasks[0].Report == nil {
		t.Fatalf("completed child state/report missing: %+v", firstTasks[0])
	}
	if firstTasks[1].DelegationStatus != string(delegation.ExecutionRunning) ||
		firstTasks[1].ChildJobStatus != "running" {
		t.Fatalf("running child state missing: %+v", firstTasks[1])
	}
	if view.Delegations[1].Tasks[0].ChildJobStatus != "running" {
		t.Fatalf("second invocation child state missing: %+v", view.Delegations[1].Tasks[0])
	}
	serialized, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	if strings.Contains(string(serialized), "private arguments") || strings.Contains(string(serialized), "private output") {
		t.Fatalf("execution view leaked raw tool payloads: %s", serialized)
	}

	// Building the view must not advance or mutate any durable execution state.
	after, err := store.ListDelegationExecutions(parentID, "call-1")
	if err != nil {
		t.Fatalf("reload first delegation: %v", err)
	}
	if after[0].Status != delegation.ExecutionCompleted || after[1].Status != delegation.ExecutionRunning {
		t.Fatalf("read-only projection changed delegation state: %+v", after)
	}
}

func TestExecutionViewRejectsMalformedPersistedEvent(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("parent-bad", "task", "", ""); err != nil {
		t.Fatalf("start parent: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "bad-event", SessionID: "parent-bad", Seq: 0,
		Kind: string(api.EventModelCall), Payload: "{",
	}); err != nil {
		t.Fatalf("append malformed event: %v", err)
	}
	if err := store.JobEnd("parent-bad", "running", 0, nil, ""); err != nil {
		t.Fatalf("persist parent snapshot: %v", err)
	}
	app := &App{Store: store, EventLog: store}
	if _, err := app.ExecutionView(context.Background(), "parent-bad"); err == nil {
		t.Fatal("expected malformed persisted event to fail closed")
	}
}

func TestExecutionViewRequiresDurableSources(t *testing.T) {
	app := &App{}
	if _, err := app.ExecutionView(context.Background(), "job-1"); err == nil {
		t.Fatal("expected missing durable sources to be rejected")
	}
	if _, err := app.ExecutionView(context.Background(), " "); err == nil {
		t.Fatal("expected blank Job ID to be rejected")
	}
}

func TestExecutionViewDistinguishesUnpersistedDelegation(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("parent-unpersisted", "task", "", ""); err != nil {
		t.Fatalf("start parent: %v", err)
	}
	logger := eventlog.New(eventlog.StoreAdapter{Backend: store}, "parent-unpersisted")
	if err := logger.LogModelCall(context.Background(), api.Request{}, api.Response{
		ToolCalls: []api.ToolCall{executionViewToolCall("call-not-started", "delegate_tasks")},
	}); err != nil {
		t.Fatalf("log delegation model call: %v", err)
	}
	if err := store.JobEnd("parent-unpersisted", "running", 0, nil, ""); err != nil {
		t.Fatalf("persist parent snapshot: %v", err)
	}
	view, err := (&App{Store: store, EventLog: store}).ExecutionView(context.Background(), "parent-unpersisted")
	if err != nil {
		t.Fatalf("build execution view: %v", err)
	}
	if len(view.Delegations) != 1 || view.Delegations[0].Status != "not_persisted" || len(view.Delegations[0].Tasks) != 0 {
		t.Fatalf("unpersisted delegation was misrepresented: %+v", view.Delegations)
	}
}

func TestExecutionViewRejectsPersistedPlanWithoutTaskRows(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("parent-corrupt", "task", "", ""); err != nil {
		t.Fatalf("start parent: %v", err)
	}
	logger := eventlog.New(eventlog.StoreAdapter{Backend: store}, "parent-corrupt")
	if err := logger.LogModelCall(context.Background(), api.Request{}, api.Response{
		ToolCalls: []api.ToolCall{executionViewToolCall("call-corrupt", "delegate_tasks")},
	}); err != nil {
		t.Fatalf("log delegation model call: %v", err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child", Agent: "researcher", Objective: "Inspect the source."},
	}}
	if _, err := store.CreateDelegationPlan("parent-corrupt", "call-corrupt", plan, map[string]string{"child": "child-corrupt"}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}
	if _, err := store.DB.Exec("DELETE FROM delegation_tasks WHERE parent_job=? AND tool_call_id=?", "parent-corrupt", "call-corrupt"); err != nil {
		t.Fatalf("corrupt delegation task rows: %v", err)
	}
	if err := store.JobEnd("parent-corrupt", "running", 0, nil, ""); err != nil {
		t.Fatalf("persist parent snapshot: %v", err)
	}
	if _, err := (&App{Store: store, EventLog: store}).ExecutionView(context.Background(), "parent-corrupt"); err == nil {
		t.Fatal("expected missing task rows under a persisted plan to fail closed")
	}
}

func TestExecutionViewMarksUnknownToolOutcome(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("parent-unknown", "task", "", ""); err != nil {
		t.Fatalf("start parent: %v", err)
	}
	logger := eventlog.New(eventlog.StoreAdapter{Backend: store}, "parent-unknown")
	if err := logger.LogToolCallOutcome(context.Background(), "call-unknown", "external_write", "{}", "", true, false, "allow", true); err != nil {
		t.Fatalf("log incomplete tool outcome: %v", err)
	}
	if err := store.JobEnd("parent-unknown", "failed", 0, nil, "recovery blocked: unresolved tool outcome"); err != nil {
		t.Fatalf("persist parent snapshot: %v", err)
	}
	view, err := (&App{Store: store, EventLog: store}).ExecutionView(context.Background(), "parent-unknown")
	if err != nil {
		t.Fatalf("build execution view: %v", err)
	}
	if len(view.Events) != 1 || view.Events[0].Outcome != "unknown" {
		t.Fatalf("unknown tool outcome was not preserved: %+v", view.Events)
	}
}

func TestExecutionViewSurvivesStoreReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "execution-view-restart.db")
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	if err := store.JobStart("parent-restart-view", "Build a verified summary.", "ws", "/workspace"); err != nil {
		store.Close()
		t.Fatalf("start parent: %v", err)
	}
	logger := eventlog.New(eventlog.StoreAdapter{Backend: store}, "parent-restart-view")
	ctx := context.Background()
	if err := logger.LogModelCall(ctx, api.Request{}, api.Response{
		ToolCalls: []api.ToolCall{executionViewToolCall("call-restart", "delegate_tasks")},
	}); err != nil {
		store.Close()
		t.Fatalf("log model call: %v", err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "verify", Agent: "reviewer", Objective: "Verify the persisted result."},
	}}
	if _, err := store.CreateDelegationPlan("parent-restart-view", "call-restart", plan, map[string]string{"verify": "child-restart-view"}); err != nil {
		store.Close()
		t.Fatalf("persist delegation: %v", err)
	}
	if err := store.JobStart("child-restart-view", "Verify the persisted result.", "ws", "/workspace"); err != nil {
		store.Close()
		t.Fatalf("start child: %v", err)
	}
	if err := store.JobEnd("child-restart-view", "done", 0, "Verified after restart.", ""); err != nil {
		store.Close()
		t.Fatalf("finish child: %v", err)
	}
	report := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "verify", Agent: "reviewer",
		Status: delegation.ReportCompleted, Summary: "Verified after restart.",
	}
	if err := store.UpdateDelegationExecution("parent-restart-view", "call-restart", "verify", delegation.ExecutionCompleted, report); err != nil {
		store.Close()
		t.Fatalf("persist child report: %v", err)
	}
	if err := logger.LogToolCallOutcome(ctx, "call-restart", "delegate_tasks", "{}", "[]", true, true, "allow", true); err != nil {
		store.Close()
		t.Fatalf("log tool result: %v", err)
	}
	if err := store.JobEnd("parent-restart-view", "done", 0, "Verified after restart.", ""); err != nil {
		store.Close()
		t.Fatalf("finish parent: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close initial store: %v", err)
	}

	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	view, err := (&App{Store: reopened, EventLog: reopened}).ExecutionView(ctx, "parent-restart-view")
	if err != nil {
		t.Fatalf("rebuild execution view after reopen: %v", err)
	}
	if view.Status != "done" || len(view.Events) != 2 || len(view.Delegations) != 1 {
		t.Fatalf("reopened execution view is incomplete: %+v", view)
	}
	invocation := view.Delegations[0]
	if invocation.Status != "completed" || len(invocation.Tasks) != 1 {
		t.Fatalf("delegation did not rebuild as completed: %+v", invocation)
	}
	child := invocation.Tasks[0]
	if child.ChildJobStatus != "done" || child.Report == nil || child.Report.Summary != "Verified after restart." {
		t.Fatalf("child Job/report did not survive reopen: %+v", child)
	}
}

func TestDelegationInvocationStatusRejectsInconsistentTerminalReport(t *testing.T) {
	records := []delegation.Execution{{
		Task:   delegation.Task{ID: "task-1", Agent: "researcher", Objective: "Research."},
		Status: delegation.ExecutionCompleted,
	}}
	if _, err := delegationInvocationStatus(records); err == nil {
		t.Fatal("expected terminal execution without report to fail closed")
	}
}
