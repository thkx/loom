package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestRecoverChildKeepsUnknownOutcomeResumableAfterReconciliation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		resolution string
		detail     string
	}{
		{name: "completed", resolution: "completed", detail: "provider confirms release is visible"},
		{name: "not_executed", resolution: "not_executed", detail: "provider confirms no release was created"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlite.Open(":memory:")
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer store.Close()
			if err := store.JobStart("child-job", "publish release", "", ""); err != nil {
				t.Fatalf("start child job: %v", err)
			}
			if err := store.SetJobAgent("child-job", "worker"); err != nil {
				t.Fatalf("persist child Agent: %v", err)
			}
			if err := store.JobEnd("child-job", "failed", 0, nil, session.ErrToolOutcomeUnknown.Error()); err != nil {
				t.Fatalf("persist interrupted child: %v", err)
			}

			const callID = "publish-call"
			modelPayload, err := json.Marshal(struct {
				Response api.Response `json:"response"`
			}{Response: api.Response{ToolCalls: []api.ToolCall{{
				ID: callID, Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: "publish_release", Arguments: "{}"},
			}}}})
			if err != nil {
				t.Fatalf("marshal model event: %v", err)
			}
			attemptPayload, err := json.Marshal(map[string]any{
				"id": callID, "name": "publish_release", "args": "{}",
				"idempotent": false, "irreversible": true,
			})
			if err != nil {
				t.Fatalf("marshal attempt event: %v", err)
			}
			backend := &fakeEventBackend{rows: map[string][]eventlog.Row{
				"child-job": {
					{ID: "model", SessionID: "child-job", Seq: 0, Kind: string(api.EventModelCall), Payload: string(modelPayload)},
					{ID: "attempt", SessionID: "child-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Payload: string(attemptPayload)},
				},
			}}
			executor := delegatedChildExecutor{app: &App{Store: store, EventLog: backend}}
			execution := delegation.Execution{
				ParentJobID: "parent", ToolCallID: "delegate-call", ChildJobID: "child-job",
				Task: delegation.Task{ID: "publish", Agent: "worker", Objective: "publish release"},
			}

			_, recovered, err := executor.RecoverChild(context.Background(), execution)
			if recovered || !errors.Is(err, session.ErrToolOutcomeUnknown) {
				t.Fatalf("unresolved side effect must remain blocked, recovered=%v err=%v", recovered, err)
			}

			reconcilePayload, err := json.Marshal(map[string]string{
				"id": callID, "resolution": tc.resolution, "detail": tc.detail,
				"resolved_by": "operator",
			})
			if err != nil {
				t.Fatalf("marshal reconciliation event: %v", err)
			}
			if err := backend.AppendEvent(eventlog.Row{
				ID: "reconciled", SessionID: "child-job", Seq: 2,
				Kind: string(api.EventToolAttemptReconciled), Time: time.Now(), Payload: string(reconcilePayload),
			}); err != nil {
				t.Fatalf("append reconciliation event: %v", err)
			}

			_, recovered, err = executor.RecoverChild(context.Background(), execution)
			if err != nil || recovered {
				t.Fatalf("reconciled child should resume the same Job, recovered=%v err=%v", recovered, err)
			}
			events, err := (eventlog.StoreAdapter{Backend: backend}).Load(context.Background(), "child-job")
			if err != nil {
				t.Fatalf("reload reconciled child history: %v", err)
			}
			replayed, err := eventlog.Replay(events)
			if err != nil {
				t.Fatalf("replay reconciled child history: %v", err)
			}
			if len(replayed.UnknownToolAttempts) != 0 {
				t.Fatalf("reconciled child still has unknown attempts: %+v", replayed.UnknownToolAttempts)
			}
			if len(replayed.Messages) != 2 || !strings.Contains(replayed.Messages[1].Content, tc.detail) {
				t.Fatalf("replay did not preserve the operator decision: %+v", replayed.Messages)
			}
		})
	}
}

func TestRunChildKeepsMalformedHistoryNonTerminal(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "inspect malformed history", "", ""); err != nil {
		t.Fatalf("start child job: %v", err)
	}

	host := plugin.NewHost()
	if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{
		Name: "worker", System: "You are a worker.",
	}); err != nil {
		t.Fatalf("register worker Agent: %v", err)
	}
	backend := &fakeEventBackend{rows: map[string][]eventlog.Row{
		"child-job": {{
			ID: "malformed", SessionID: "child-job", Seq: 0,
			Kind: string(api.EventModelCall), Payload: "{",
		}},
	}}
	executor := delegatedChildExecutor{app: &App{
		Store: store, EventLog: backend, Host: host, Sess: session.NewRegistry(),
	}}
	execution := delegation.Execution{
		ParentJobID: "parent-job", ToolCallID: "delegate-call", ChildJobID: "child-job",
		Task: delegation.Task{ID: "inspect", Agent: "worker", Objective: "inspect malformed history"},
	}

	if _, err := executor.RunChild(context.Background(), execution, nil); err == nil {
		t.Fatal("malformed history must block automatic child execution")
	}
	status, _, _, err := store.JobResult("child-job")
	if err != nil {
		t.Fatalf("read child JobResult: %v", err)
	}
	if status != "running" {
		t.Fatalf("malformed history made child terminal with status %q; want running for reconciliation", status)
	}
}

func TestRecoverChildReconstructsReportAfterJobEndBeforeReportPersistence(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "research the API", "", ""); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	const output = "The API guarantees idempotent retries."
	if err := store.JobEnd("child-job", "done", 17, output, ""); err != nil {
		t.Fatalf("persist child Job result: %v", err)
	}

	execution := delegation.Execution{
		ParentJobID: "parent-job", ToolCallID: "delegate-call", ChildJobID: "child-job",
		Task: delegation.Task{ID: "research", Agent: "researcher", Objective: "research the API"},
	}
	executor := delegatedChildExecutor{app: &App{Store: store}}
	report, recovered, err := executor.RecoverChild(context.Background(), execution)
	if err != nil {
		t.Fatalf("reconstruct report from terminal child Job: %v", err)
	}
	if !recovered {
		t.Fatal("terminal child Job must reconstruct a report after report persistence was interrupted")
	}
	if report.Status != delegation.ReportCompleted || report.Summary != output {
		t.Fatalf("reconstructed report = %+v, want completed report with original output", report)
	}
	if err := executor.ValidateTerminalChild(context.Background(), execution, report); err != nil {
		t.Fatalf("validate reconstructed report against child Job: %v", err)
	}
}

func TestValidateTerminalChildRejectsReportConflictingWithJobStatus(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "research the API", "", ""); err != nil {
		t.Fatalf("start child Job: %v", err)
	}
	if err := store.JobEnd("child-job", "failed", 0, nil, "provider unavailable"); err != nil {
		t.Fatalf("persist failed child Job: %v", err)
	}

	execution := delegation.Execution{
		ParentJobID: "parent-job", ToolCallID: "delegate-call", ChildJobID: "child-job",
		Task: delegation.Task{ID: "research", Agent: "researcher", Objective: "research the API"},
	}
	contradictory := delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportCompleted, Summary: "Claimed success.",
	}
	executor := delegatedChildExecutor{app: &App{Store: store}}
	if err := executor.ValidateTerminalChild(context.Background(), execution, contradictory); err == nil {
		t.Fatal("terminal report that conflicts with the durable child Job must be rejected")
	}
}
