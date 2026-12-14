package loop

import (
	"context"
	"encoding/json"
	"testing"
	"path/filepath"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestRecoverCompletedChildJobBeforeDelegationReportPersistence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("parent-job", "complete delegated work", "", ""); err != nil {
		t.Fatalf("start parent job: %v", err)
	}
	if err := store.SetJobAgent("parent-job", "parent"); err != nil {
		t.Fatalf("persist parent Agent: %v", err)
	}

	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "worker", Objective: "research the topic",
		}},
	}
	const toolCallID = "delegate-call"
	if _, err := store.CreateDelegationPlan("parent-job", toolCallID, plan, map[string]string{
		"research": "child-job",
	}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent-job", toolCallID, "research"); err != nil {
		t.Fatalf("create stable child job: %v", err)
	}
	if err := store.SetJobAgent("child-job", "worker"); err != nil {
		t.Fatalf("persist child Agent: %v", err)
	}
	if err := store.JobEnd("child-job", "done", 0, "durable child output", ""); err != nil {
		t.Fatalf("persist completed child JobResult: %v", err)
	}

	args, err := json.Marshal(struct {
		Plan delegation.Plan `json:"plan"`
	}{Plan: plan})
	if err != nil {
		t.Fatalf("marshal delegation arguments: %v", err)
	}
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{{
		ID: toolCallID, Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "delegate_tasks", Arguments: string(args)},
	}}}})
	if err != nil {
		t.Fatalf("marshal parent model event: %v", err)
	}
	attemptPayload, err := json.Marshal(map[string]any{
		"id": toolCallID, "name": "delegate_tasks", "args": string(args),
		"idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatalf("marshal parent tool attempt: %v", err)
	}
	for _, row := range []eventlog.Row{
		{ID: "parent-model", SessionID: "parent-job", Seq: 0, Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(modelPayload)},
		{ID: "parent-attempt", SessionID: "parent-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Time: time.Now(), Payload: string(attemptPayload)},
	} {
		if err := store.AppendEvent(row); err != nil {
			t.Fatalf("append parent event %s: %v", row.ID, err)
		}
	}

	newHost := func() *plugin.Host {
		host := plugin.NewHost()
		if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{
			Name: "worker", Route: "worker", System: "You are a research worker.", MaxSteps: 2,
		}); err != nil {
			t.Fatalf("register child Agent: %v", err)
		}
		return host
	}
	app := &App{Host: newHost(), Store: store, EventLog: store, JobLock: mustTestJobLock(t, dbPath)}
	events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "parent-job")
	if err != nil {
		t.Fatalf("load parent events: %v", err)
	}

	// Simulate a crash after the child report is durable but before the parent
	// reconciliation event can be appended. A second App instance must recover
	// from the persisted report without rerunning the child or duplicating it.
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_parent_reconciliation
		BEFORE INSERT ON session_events
		WHEN NEW.session_id = 'parent-job' AND NEW.kind = 'tool_attempt_reconciled'
		BEGIN SELECT RAISE(ABORT, 'injected parent reconciliation append failure'); END`); err != nil {
		t.Fatalf("create reconciliation failure trigger: %v", err)
	}
	if _, err := app.reconcileDelegationAttempts(context.Background(), "parent-job", events); err == nil {
		t.Fatal("expected parent reconciliation append to fail after report persistence")
	}
	persisted, err := store.ListDelegationExecutions("parent-job", toolCallID)
	if err != nil {
		t.Fatalf("load report after interrupted reconciliation: %v", err)
	}
	if len(persisted) != 1 || persisted[0].Report == nil ||
		persisted[0].Report.Status != delegation.ReportCompleted ||
		persisted[0].Report.Summary != "durable child output" {
		t.Fatalf("child report was not durable before parent event failure: %+v", persisted)
	}
	if _, err := store.DB.Exec("DROP TRIGGER reject_parent_reconciliation"); err != nil {
		t.Fatalf("remove reconciliation failure trigger: %v", err)
	}

	// A fresh App instance models another worker/process taking over recovery.
	app = &App{Host: newHost(), Store: store, EventLog: store}
	events, err = (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "parent-job")
	if err != nil {
		t.Fatalf("reload parent events after interrupted reconciliation: %v", err)
	}
	events, err = app.reconcileDelegationAttempts(context.Background(), "parent-job", events)
	if err != nil {
		t.Fatalf("recover completed child in replacement App: %v", err)
	}

	executions, err := store.ListDelegationExecutions("parent-job", toolCallID)
	if err != nil {
		t.Fatalf("load recovered delegation execution: %v", err)
	}
	if len(executions) != 1 || executions[0].Report == nil ||
		executions[0].Status != delegation.ExecutionCompleted ||
		executions[0].Report.Summary != "durable child output" {
		t.Fatalf("completed child result was not reconstructed into a durable report: %+v", executions)
	}

	// Simulate another process restart after reconciliation persisted the report
	// and parent tool result. Replaying recovery must not duplicate either record.
	firstRecoveryEventCount := len(events)
	events, err = app.reconcileDelegationAttempts(context.Background(), "parent-job", events)
	if err != nil {
		t.Fatalf("repeat completed-child recovery: %v", err)
	}
	if len(events) != firstRecoveryEventCount {
		t.Fatalf("repeated recovery appended events: before=%d after=%d", firstRecoveryEventCount, len(events))
	}

	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatalf("replay reconciled parent events: %v", err)
	}
	if len(replayed.UnknownToolAttempts) != 0 || len(replayed.Messages) != 2 ||
		replayed.Messages[1].Role != "tool" {
		t.Fatalf("parent tool result was not reconciled: %+v", replayed)
	}

	var jobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
		t.Fatalf("count durable jobs: %v", err)
	}
	if jobs != 2 {
		t.Fatalf("recovery should reuse the existing child job, got %d jobs", jobs)
	}
}

func TestValidateTerminalChildRejectsJobLifecycleMismatch(t *testing.T) {
	cases := []struct {
		name        string
		report      delegation.ReportStatus
		jobStatus   string
		createChild bool
		wantErr     bool
	}{
		{name: "completed report with running job", report: delegation.ReportCompleted, jobStatus: "running", createChild: true, wantErr: true},
		{name: "failed report with completed job", report: delegation.ReportFailed, jobStatus: "done", createChild: true, wantErr: true},
		{name: "cancelled report with failed job", report: delegation.ReportCancelled, jobStatus: "failed", createChild: true, wantErr: true},
		{name: "completed report with completed job", report: delegation.ReportCompleted, jobStatus: "done", createChild: true},
		{name: "blocked task has no child job", report: delegation.ReportBlocked},
		{name: "compacted child job leaves report authoritative", report: delegation.ReportCompleted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlite.Open(":memory:")
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer store.Close()
			if err := store.JobStart("parent", "parent task", "", ""); err != nil {
				t.Fatalf("start parent: %v", err)
			}
			plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
				ID: "task", Agent: "worker", Objective: "do work",
			}}}
			if _, err := store.CreateDelegationPlan("parent", "call", plan, map[string]string{"task": "child"}); err != nil {
				t.Fatalf("create delegation plan: %v", err)
			}
			executions, err := store.ListDelegationExecutions("parent", "call")
			if err != nil || len(executions) != 1 {
				t.Fatalf("load execution: records=%d err=%v", len(executions), err)
			}
			if tc.createChild {
				if _, _, _, err := store.EnsureDelegatedJob("parent", "call", "task"); err != nil {
					t.Fatalf("create child: %v", err)
				}
				if tc.jobStatus != "running" {
					if err := store.JobEnd("child", tc.jobStatus, 0, "result", ""); err != nil {
						t.Fatalf("finish child: %v", err)
					}
				}
			}
			report := delegation.Report{
				Version: delegation.ContractVersion, TaskID: "task", Agent: "worker",
				Status: tc.report, Summary: "persisted report",
			}
			err = (delegatedChildExecutor{app: &App{Store: store}}).ValidateTerminalChild(
				context.Background(), executions[0], report,
			)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateTerminalChild() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
