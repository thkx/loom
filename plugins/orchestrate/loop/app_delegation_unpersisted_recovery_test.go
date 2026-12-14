package loop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"path/filepath"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestRecoverUnpersistedDelegationAsNotExecuted(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("parent-job", "recover delegation", "", ""); err != nil {
		t.Fatalf("start parent job: %v", err)
	}
	if err := store.SetJobAgent("parent-job", "parent"); err != nil {
		t.Fatalf("persist parent Agent: %v", err)
	}

	plan, err := json.Marshal(delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "worker", Objective: "Research the topic.",
		}},
	})
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{{
		ID: "delegate-call", Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "delegate_tasks", Arguments: string(mustMarshalPlanInput(t, plan))},
	}}}})
	if err != nil {
		t.Fatalf("marshal model event: %v", err)
	}
	attemptPayload, err := json.Marshal(map[string]any{
		"id": "delegate-call", "name": "delegate_tasks", "args": string(mustMarshalPlanInput(t, plan)),
		"idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatalf("marshal attempt event: %v", err)
	}
	for _, row := range []eventlog.Row{
		{ID: "model", SessionID: "parent-job", Seq: 0, Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(modelPayload)},
		{ID: "attempt", SessionID: "parent-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Time: time.Now(), Payload: string(attemptPayload)},
	} {
		if err := store.AppendEvent(row); err != nil {
			t.Fatalf("append parent event %s: %v", row.ID, err)
		}
	}

	app := &App{Store: store, EventLog: store, JobLock: mustTestJobLock(t, dbPath)}
	events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "parent-job")
	if err != nil {
		t.Fatalf("load parent events: %v", err)
	}
	events, err = app.reconcileDelegationAttempts(context.Background(), "parent-job", events)
	if err != nil {
		t.Fatalf("reconcile unpersisted delegation: %v", err)
	}

	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatalf("replay reconciled parent events: %v", err)
	}
	if len(replayed.UnknownToolAttempts) != 0 {
		t.Fatalf("unpersisted delegation remains unresolved: %+v", replayed.UnknownToolAttempts)
	}
	if len(replayed.Messages) != 2 || replayed.Messages[1].Role != "tool" ||
		!strings.Contains(replayed.Messages[1].Content, "safe to reconsider") {
		t.Fatalf("expected a not-executed tool result for the parent: %+v", replayed.Messages)
	}

	executions, err := store.ListDelegationExecutions("parent-job", "delegate-call")
	if err != nil {
		t.Fatalf("load delegation executions: %v", err)
	}
	if len(executions) != 0 {
		t.Fatalf("recovery must not create a plan or child executions: %+v", executions)
	}
	var jobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobs != 1 {
		t.Fatalf("recovery launched child jobs without a persisted plan: job count=%d", jobs)
	}
}

func mustMarshalPlanInput(t *testing.T, plan json.RawMessage) []byte {
	t.Helper()
	input, err := json.Marshal(struct {
		Plan json.RawMessage `json:"plan"`
	}{Plan: plan})
	if err != nil {
		t.Fatalf("marshal delegation tool input: %v", err)
	}
	return input
}
