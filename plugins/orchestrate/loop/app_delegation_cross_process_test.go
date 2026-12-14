package loop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// TestDelegationRecoveryProcessHelper is invoked in separate OS processes to
// establish durable child state and then reconcile it from a fresh process.
func TestDelegationRecoveryProcessHelper(t *testing.T) {
	phase := os.Getenv("LOOM_DELEGATION_RECOVERY_PHASE")
	if phase == "" {
		return
	}
	dbPath := os.Getenv("LOOM_DELEGATION_RECOVERY_DB")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	switch phase {
	case "seed":
		seedCompletedDelegationForProcessRecovery(t, store)
	case "interrupt":
		lock, err := coord.NewFileLock(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := lock.Acquire(context.Background(), "parent-job", "interrupt-process")
		if err != nil || !ok {
			t.Fatalf("acquire parent Job lock: acquired=%t err=%v", ok, err)
		}
		if _, err := store.DB.Exec(`CREATE TRIGGER reject_parent_reconciliation
			BEFORE INSERT ON session_events
			WHEN NEW.session_id = 'parent-job' AND NEW.kind = 'tool_attempt_reconciled'
			BEGIN SELECT RAISE(ABORT, 'injected parent reconciliation append failure'); END`); err != nil {
			t.Fatal(err)
		}
		host := plugin.NewHost()
		if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{
			Name: "worker", Route: "worker", System: "You are a research worker.", MaxSteps: 2,
		}); err != nil {
			t.Fatal(err)
		}
		app := &App{Host: host, Store: store, EventLog: store, JobLock: lock}
		events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "parent-job")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.reconcileDelegationAttempts(context.Background(), "parent-job", events); err == nil {
			t.Fatal("expected injected parent reconciliation append failure")
		}
		executions, err := store.ListDelegationExecutions("parent-job", "delegate-call")
		if err != nil || len(executions) != 1 || executions[0].Report == nil ||
			executions[0].Status != delegation.ExecutionCompleted ||
			executions[0].Report.Summary != "durable child output" {
			t.Fatalf("child report was not durable before process exit: executions=%+v err=%v", executions, err)
		}
		// Exit without running defers: the next helper is a genuinely new OS
		// process recovering after the report commit and failed parent append.
		os.Exit(0)
	case "clear-trigger":
		if _, err := store.DB.Exec("DROP TRIGGER reject_parent_reconciliation"); err != nil {
			t.Fatal(err)
		}
	case "recover":
		lock, err := coord.NewFileLock(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := lock.Acquire(context.Background(), "parent-job", "recovery-process")
		if err != nil || !ok {
			t.Fatalf("acquire parent Job lock: acquired=%t err=%v", ok, err)
		}
		defer func() {
			if err := lock.Release(context.Background(), "parent-job", "recovery-process"); err != nil {
				t.Errorf("release parent Job lock: %v", err)
			}
		}()

		host := plugin.NewHost()
		if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{
			Name: "worker", Route: "worker", System: "You are a research worker.", MaxSteps: 2,
		}); err != nil {
			t.Fatal(err)
		}
		app := &App{Host: host, Store: store, EventLog: store, JobLock: lock}
		events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "parent-job")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.reconcileDelegationAttempts(context.Background(), "parent-job", events); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown helper phase %q", phase)
	}
}

func seedCompletedDelegationForProcessRecovery(t *testing.T, store *sqlite.Store) {
	t.Helper()
	if err := store.JobStart("parent-job", "complete delegated work", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("parent-job", "parent"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "research", Agent: "worker", Objective: "research the topic",
	}}}
	const callID = "delegate-call"
	if _, err := store.CreateDelegationPlan("parent-job", callID, plan, map[string]string{
		"research": "child-job",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent-job", callID, "research"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("child-job", "worker"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobEnd("child-job", "done", 0, "durable child output", ""); err != nil {
		t.Fatal(err)
	}

	args, err := json.Marshal(struct {
		Plan delegation.Plan `json:"plan"`
	}{Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{{
		ID: callID, Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "delegate_tasks", Arguments: string(args)},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	attemptPayload, err := json.Marshal(map[string]any{
		"id": callID, "name": "delegate_tasks", "args": string(args),
		"idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []eventlog.Row{
		{ID: "parent-model", SessionID: "parent-job", Seq: 0, Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(modelPayload)},
		{ID: "parent-attempt", SessionID: "parent-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Time: time.Now(), Payload: string(attemptPayload)},
	} {
		if err := store.AppendEvent(row); err != nil {
			t.Fatal(err)
		}
	}
}

func runDelegationRecoveryProcess(t *testing.T, dbPath, phase string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDelegationRecoveryProcessHelper$")
	cmd.Env = append(os.Environ(),
		"LOOM_DELEGATION_RECOVERY_PHASE="+phase,
		"LOOM_DELEGATION_RECOVERY_DB="+dbPath,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("delegation recovery subprocess (%s): %v\n%s", phase, err, output)
	}
}

// TestDelegationRecoveryUsesDurableChildResultAcrossProcesses verifies that a
// fresh OS process can reconstruct the parent report from a completed child
// JobResult, reconcile the parent EventLog, and do so idempotently.
func TestDelegationRecoveryUsesDurableChildResultAcrossProcesses(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Seed a durable completed child, then kill the parent recovery process
	// after its report commit but while the parent EventLog append is failing.
	runDelegationRecoveryProcess(t, dbPath, "seed")
	runDelegationRecoveryProcess(t, dbPath, "interrupt")
	// A fresh process removes the injected storage fault and takes over recovery.
	runDelegationRecoveryProcess(t, dbPath, "clear-trigger")
	runDelegationRecoveryProcess(t, dbPath, "recover")
	// A second independent recovery process proves the operation is idempotent.
	runDelegationRecoveryProcess(t, dbPath, "recover")

	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	executions, err := store.ListDelegationExecutions("parent-job", "delegate-call")
	if err != nil {
		t.Fatal(err)
	}
	if len(executions) != 1 || executions[0].Status != delegation.ExecutionCompleted ||
		executions[0].Report == nil || executions[0].Report.Summary != "durable child output" {
		t.Fatalf("cross-process recovery did not persist the completed report: %+v", executions)
	}
	events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "parent-job")
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.UnknownToolAttempts) != 0 || len(replayed.Messages) != 2 ||
		replayed.Messages[1].Role != "tool" {
		t.Fatalf("cross-process recovery did not reconcile the parent attempt: %+v", replayed)
	}
	var jobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 2 {
		t.Fatalf("recovery created a replacement child Job: jobs=%d", jobs)
	}
}

// TestDelegationUnknownToolOutcomeProcessHelper seeds an interrupted child whose
// external side effect happened after the durable attempt-start event.
func TestDelegationUnknownToolOutcomeProcessHelper(t *testing.T) {
	phase := os.Getenv("LOOM_DELEGATION_UNKNOWN_PHASE")
	if phase == "" {
		return
	}
	dbPath := os.Getenv("LOOM_DELEGATION_UNKNOWN_DB")
	markerPath := os.Getenv("LOOM_DELEGATION_UNKNOWN_MARKER")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	switch phase {
	case "seed":
		seedUnknownToolOutcomeForProcessRecovery(t, store, markerPath)
	case "recover":
		// Both parent and child were active when the owning process exited.
		// Recover the parent first, then the child, as a new process would
		// observe their durable records after the previous process was lost.
		if _, err := store.RecoverJob("parent-job"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecoverJob("child-job"); err != nil {
			t.Fatal(err)
		}
		lock, err := coord.NewFileLock(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		host := plugin.NewHost()
		if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{
			Name: "worker", Route: "worker", System: "You are a worker.", MaxSteps: 2,
		}); err != nil {
			t.Fatal(err)
		}
		app := &App{
			Host: host, Store: store, EventLog: store, JobLock: lock,
			Sess: session.NewRegistry(), Router: &router.Router{}, Gate: &perm.Gate{},
		}
		runtime, err := app.delegationRuntime()
		if err != nil {
			t.Fatal(err)
		}
		plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
			ID: "research", Agent: "worker", Objective: "perform the side effect",
		}}}
		if _, err := runtime.Execute(context.Background(), "parent-job", "delegate-call", plan); !errors.Is(err, session.ErrToolOutcomeUnknown) {
			t.Fatalf("recovery execution error = %v; want ErrToolOutcomeUnknown", err)
		}
		events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), "child-job")
		if err != nil {
			t.Fatal(err)
		}
		replayed, err := eventlog.Replay(events)
		if err != nil {
			t.Fatal(err)
		}
		if len(replayed.UnknownToolAttempts) != 1 || replayed.UnknownToolAttempts[0].ID != "side-effect-call" {
			t.Fatalf("child replay lost unresolved side effect: %+v", replayed.UnknownToolAttempts)
		}
		executions, err := store.ListDelegationExecutions("parent-job", "delegate-call")
		if err != nil || len(executions) != 1 || executions[0].ChildJobID != "child-job" ||
			executions[0].Status == delegation.ExecutionCompleted {
			t.Fatalf("recovery changed child identity or marked it complete: %+v err=%v", executions, err)
		}
		var jobs int
		if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
			t.Fatal(err)
		}
		if jobs != 2 {
			t.Fatalf("recovery created a replacement child Job: jobs=%d", jobs)
		}
		parentStatus, err := store.JobStatus("parent-job")
		if err != nil {
			t.Fatal(err)
		}
		if parentStatus != "failed" {
			t.Fatalf("parent Job status after blocked recovery = %q, want failed (never done)", parentStatus)
		}
		childStatus, err := store.JobStatus("child-job")
		if err != nil {
			t.Fatal(err)
		}
		if childStatus != "failed" {
			t.Fatalf("child Job status after blocked recovery = %q, want failed pending reconciliation", childStatus)
		}
		data, err := os.ReadFile(markerPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "effect\n" {
			t.Fatalf("external side-effect marker = %q; want exactly one effect", data)
		}
	default:
		t.Fatalf("unknown helper phase %q", phase)
	}
}

func seedUnknownToolOutcomeForProcessRecovery(t *testing.T, store *sqlite.Store, markerPath string) {
	t.Helper()
	if err := store.JobStart("parent-job", "recover delegated work", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("parent-job", "parent"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "research", Agent: "worker", Objective: "perform the side effect",
	}}}
	const callID = "delegate-call"
	if _, err := store.CreateDelegationPlan("parent-job", callID, plan, map[string]string{
		"research": "child-job",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent-job", callID, "research"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("child-job", "worker"); err != nil {
		t.Fatal(err)
	}

	toolCall := api.ToolCall{
		ID: "side-effect-call", Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "charge_account", Arguments: "{\"amount\":\"10\"}"},
	}
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{toolCall}}})
	if err != nil {
		t.Fatal(err)
	}
	attemptPayload, err := json.Marshal(map[string]any{
		"id": toolCall.ID, "name": toolCall.Function.Name, "args": toolCall.Function.Arguments,
		"idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []eventlog.Row{
		{ID: "child-model", SessionID: "child-job", Seq: 0, Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(modelPayload)},
		{ID: "child-attempt", SessionID: "child-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Time: time.Now(), Payload: string(attemptPayload)},
	} {
		if err := store.AppendEvent(row); err != nil {
			t.Fatal(err)
		}
	}
	// The marker models an irreversible external effect after attempt-start was
	// committed. Exit immediately without writing tool_call or JobEnd.
	if err := os.WriteFile(markerPath, []byte("effect\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	parentModelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{{
		ID: callID, Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "delegate_tasks", Arguments: mustJSON(t, struct {
			Plan delegation.Plan `json:"plan"`
		}{Plan: plan})},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	parentAttemptPayload, err := json.Marshal(map[string]any{
		"id": callID, "name": "delegate_tasks", "args": mustJSON(t, struct {
			Plan delegation.Plan `json:"plan"`
		}{Plan: plan}), "idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []eventlog.Row{
		{ID: "parent-model", SessionID: "parent-job", Seq: 0, Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(parentModelPayload)},
		{ID: "parent-attempt", SessionID: "parent-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Time: time.Now(), Payload: string(parentAttemptPayload)},
	} {
		if err := store.AppendEvent(row); err != nil {
			t.Fatal(err)
		}
	}
	os.Exit(0)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestDelegationUnknownToolOutcomeFailsClosedAcrossProcesses verifies that a
// real process exit after an irreversible side effect cannot cause child replay.
func TestDelegationUnknownToolOutcomeFailsClosedAcrossProcesses(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	markerPath := filepath.Join(t.TempDir(), "external-effect.marker")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	run := func(phase string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestDelegationUnknownToolOutcomeProcessHelper$")
		cmd.Env = append(os.Environ(),
			"LOOM_DELEGATION_UNKNOWN_PHASE="+phase,
			"LOOM_DELEGATION_UNKNOWN_DB="+dbPath,
			"LOOM_DELEGATION_UNKNOWN_MARKER="+markerPath,
		)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("unknown-outcome subprocess (%s): %v\n%s", phase, err, output)
		}
	}
	run("seed")
	run("recover")
}
