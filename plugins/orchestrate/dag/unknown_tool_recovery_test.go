package dag

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
)

func TestRunOneFailsClosedWhenToolOutcomeIsUnknown(t *testing.T) {
	d, err := New("job-unknown", []*Step{{ID: "a", Agent: "worker"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	backend := newMemEventBackend()
	sessionID := "job-unknown:a"
	backend.rows[sessionID] = []eventlog.Row{
		{ID: "m1", SessionID: sessionID, Seq: 0, Kind: "model_call",
			Payload: mustMarshal(t, struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}{Response: api.Response{ToolCalls: []api.ToolCall{{ID: "pay-1", Type: "function", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "charge_card", Arguments: `{"amount":25}`}}}}})},
		{ID: "s1", SessionID: sessionID, Seq: 1, Kind: "tool_attempt_started",
			Payload: mustMarshal(t, map[string]any{
				"id": "pay-1", "name": "charge_card", "args": `{"amount":25}`,
				"idempotent": false, "irreversible": true,
			})},
	}
	runner := &recordingRunner{out: "must not execute"}
	exec := &Executor{Agents: map[string]AgentRunner{"worker": runner}, EventLog: backend}
	exec.runOne(context.Background(), d, d.Steps[0])
	if runner.lastCtx != nil {
		t.Fatal("runner must not be called when a prior tool outcome is unknown")
	}
	state, _ := d.State("a")
	if state.Status != Failed || !strings.Contains(state.Error, "outcome unknown") {
		t.Fatalf("expected failed step with explicit unknown-outcome reason, got %+v", state)
	}
}

type unknownToolOutcomeRunnerForRecoveryTest struct{}

func (unknownToolOutcomeRunnerForRecoveryTest) Run(context.Context, *session.Session, string) (string, error) {
	return "", session.ErrToolOutcomeUnknown
}

func TestExecutorReturnsRecoveryBlockedForUnknownToolOutcome(t *testing.T) {
	d, err := New("job-unknown-error", []*Step{{ID: "publish", Agent: "worker"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"worker": unknownToolOutcomeRunnerForRecoveryTest{}}}
	_, err = exec.Run(context.Background(), d)
	if !errors.Is(err, ErrRecoveryBlocked) {
		t.Fatalf("unknown tool outcome must block replanning, got %v", err)
	}
	state, ok := d.State("publish")
	if !ok || state.Status != Failed || !IsRecoveryBlockedError(state.Error) {
		t.Fatalf("expected durable recovery-blocked step state, got %+v", state)
	}
}

func TestStaleGenerationReplayUncertaintyBlocksCurrentGeneration(t *testing.T) {
	d, err := New("job-stale-replay", []*Step{{ID: "a", Agent: "worker"}})
	if err != nil {
		t.Fatal(err)
	}
	started, ok := d.StartStep("a")
	if !ok {
		t.Fatal("expected generation zero to start")
	}
	if applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "old attempt stopped", nil); err != nil || !applied {
		t.Fatalf("finish old generation before Steer: applied=%t err=%v", applied, err)
	}
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {
		t.Fatal(err)
	}
	backend := newMemEventBackend()
	sessionID := stepSessionID("job-stale-replay", "a", started.Generation)
	backend.rows[sessionID] = []eventlog.Row{
		{ID: "m1", SessionID: sessionID, Seq: 0, Kind: "model_call",
			Payload: mustMarshal(t, struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}{Response: api.Response{ToolCalls: []api.ToolCall{{ID: "call-1", Type: "function"}}}})},
		{ID: "s1", SessionID: sessionID, Seq: 1, Kind: "tool_attempt_started",
			Payload: mustMarshal(t, map[string]any{
				"id": "call-1", "name": "external_write", "args": "{}",
				"idempotent": false, "irreversible": true,
			})},
	}
	runner := &recordingRunner{out: "must not execute"}
	exec := &Executor{Agents: map[string]AgentRunner{"worker": runner}, EventLog: backend}
	exec.runOne(context.Background(), d, d.Steps[0], started.Generation)
	state, _ := d.State("a")
	if runner.lastCtx != nil {
		t.Fatal("stale generation replay must not invoke the AgentRunner")
	}
	if state.Generation != 1 || state.Status != Failed || !IsRecoveryBlockedError(state.Error) {
		t.Fatalf("unresolved stale EventLog outcome did not block current generation: %+v", state)
	}
}
