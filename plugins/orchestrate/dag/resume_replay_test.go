package dag

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
)

// memEventBackend is a minimal in-memory eventlog.Backend used to test
// Executor.tryReplay/runOne's resume integration without a real sqlite database.
type memEventBackend struct {
	rows map[string][]eventlog.Row
}

func newMemEventBackend() *memEventBackend {
	return &memEventBackend{rows: map[string][]eventlog.Row{}}
}

func (b *memEventBackend) AppendEvent(e eventlog.Row) error {
	b.rows[e.SessionID] = append(b.rows[e.SessionID], e)
	return nil
}

func (b *memEventBackend) LoadEvents(sessionID string) ([]eventlog.Row, error) {
	return b.rows[sessionID], nil
}

// recordingRunner captures the ctx it was called with, so tests can check whether
// eventlog.ResumeHistoryFrom(ctx) would see replayed history -- it doesn't actually
// need to call RunHistory itself (that's plugins/orchestrate/loop's job); dag only
// needs to prove it put the history where the real AgentRunner implementation expects it.
type recordingRunner struct {
	lastCtx context.Context
	out     string
	err     error
}

func (r *recordingRunner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	r.lastCtx = ctx
	return r.out, r.err
}

func TestRunOneSkipsReplayWhenEventLogIsNil(t *testing.T) {
	d, err := New("job1", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	runner := &recordingRunner{out: "done"}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": runner}} // EventLog left nil

	exec.runOne(context.Background(), d, d.Steps[0])

	if _, ok := eventlog.ResumeHistoryFrom(runner.lastCtx); ok {
		t.Error("expected no resume history in ctx when Executor.EventLog is nil")
	}
	st, _ := d.State("a")
	if st.Status != Done {
		t.Errorf("expected Done, got %s", st.Status)
	}
}

func TestRunOneSkipsReplayWhenNoEventsExist(t *testing.T) {
	d, err := New("job2", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	runner := &recordingRunner{out: "done"}
	backend := newMemEventBackend() // empty: no prior history for job2:a
	exec := &Executor{Agents: map[string]AgentRunner{"ok": runner}, EventLog: backend}

	exec.runOne(context.Background(), d, d.Steps[0])

	if _, ok := eventlog.ResumeHistoryFrom(runner.lastCtx); ok {
		t.Error("expected no resume history in ctx when there is no prior event log")
	}
}

func TestRunOnePassesReplayedHistoryWhenPartialProgressExists(t *testing.T) {
	d, err := New("job3", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	backend := newMemEventBackend()
	sessionID := "job3:a"
	toolCallPayload := api.ToolCall{ID: "call-1", Type: "function"}
	backend.rows[sessionID] = []eventlog.Row{
		{ID: "e1", SessionID: sessionID, Seq: 0, Kind: "user_input",
			Payload: `{"text":"do the thing","mode":"queue"}`},
		{ID: "e2", SessionID: sessionID, Seq: 1, Kind: "model_call",
			Payload: mustMarshal(t, struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}{Response: api.Response{ToolCalls: []api.ToolCall{toolCallPayload}}})},
		{ID: "e3", SessionID: sessionID, Seq: 2, Kind: "tool_call",
			Payload: `{"id":"call-1","result":"tool ran fine","action":"allow","approved":true}`},
	}
	runner := &recordingRunner{out: "done"}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": runner}, EventLog: backend}

	exec.runOne(context.Background(), d, d.Steps[0])

	history, ok := eventlog.ResumeHistoryFrom(runner.lastCtx)
	if !ok {
		t.Fatal("expected resume history to be present in ctx")
	}
	if len(history) != 3 {
		t.Fatalf("expected 3 replayed messages (user, assistant, tool), got %d: %+v", len(history), history)
	}
	st, _ := d.State("a")
	if st.Status != Done {
		t.Errorf("expected the step to still complete normally (runner.out used), got %s", st.Status)
	}
}

func TestRunOneFinishesImmediatelyWhenLogShowsCompleteAnswer(t *testing.T) {
	d, err := New("job4", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	backend := newMemEventBackend()
	sessionID := "job4:a"
	backend.rows[sessionID] = []eventlog.Row{
		{ID: "e1", SessionID: sessionID, Seq: 0, Kind: "model_call",
			Payload: mustMarshal(t, struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}{Response: api.Response{Content: "already finished"}})}, // no ToolCalls -> final answer
	}
	runner := &recordingRunner{out: "SHOULD NOT BE USED"}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": runner}, EventLog: backend}

	exec.runOne(context.Background(), d, d.Steps[0])

	if runner.lastCtx != nil {
		t.Error("expected the AgentRunner to never be called when the log already shows a complete answer")
	}
	st, _ := d.State("a")
	if st.Status != Done || st.Output != "already finished" {
		t.Errorf("expected step to be marked Done with the logged final answer, got status=%s output=%q",
			st.Status, st.Output)
	}
}

func TestRunOneFailsClosedWhenReplayCompletionCannotBeSaved(t *testing.T) {
	d, err := New("job6", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	backend := newMemEventBackend()
	backend.rows["job6:a"] = []eventlog.Row{
		{ID: "e1", SessionID: "job6:a", Seq: 0, Kind: "model_call",
			Payload: mustMarshal(t, struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}{Response: api.Response{Content: "already finished"}})},
	}
	runner := &recordingRunner{out: "SHOULD NOT BE USED"}
	saver := &failingSaver{}
	var reported int
	exec := &Executor{
		Agents:      map[string]AgentRunner{"ok": runner},
		EventLog:    backend,
		Saver:       saver,
		OnSaveError: func(job, stepID string, err error) { reported++ },
	}

	exec.runOne(context.Background(), d, d.Steps[0])

	if runner.lastCtx != nil {
		t.Fatal("runner must not execute again when replay already has a final answer")
	}
	st, _ := d.State("a")
	if st.Status != Failed {
		t.Fatalf("expected Failed when replay completion cannot be persisted, got %s", st.Status)
	}
	if st.Error == "" {
		t.Fatal("expected a persistence failure reason")
	}
	if reported == 0 {
		t.Fatal("expected persistence failure to be reported")
	}
}

func TestRunOneFailsClosedWhenEventLogIsMalformed(t *testing.T) {
	// A malformed log may hide a durable tool-attempt start; replaying from scratch could duplicate side effects.
	d, err := New("job5", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	backend := newMemEventBackend()
	backend.rows["job5:a"] = []eventlog.Row{
		{ID: "e1", SessionID: "job5:a", Seq: 0, Kind: "user_input", Payload: "not valid json"},
	}
	runner := &recordingRunner{out: "done"}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": runner}, EventLog: backend}

	exec.runOne(context.Background(), d, d.Steps[0])

	if runner.lastCtx != nil {
		t.Fatal("runner must not execute when prior event history is malformed")
	}
	st, _ := d.State("a")
	if st.Status != Failed || !strings.Contains(st.Error, "event log is malformed") {
		t.Errorf("expected the step to fail closed on malformed history, got %+v", st)
	}
}

func TestRunOneUsesFreshSessionAfterSteerGeneration(t *testing.T) {
	d, err := New("job-steered", []*Step{{ID: "a", Agent: "ok", Generation: 1}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	backend := newMemEventBackend()
	// A prior completed answer exists under the legacy session ID. A Steer reset
	// must move the next execution to a new generation-specific session.
	backend.rows["job-steered:a"] = []eventlog.Row{
		{ID: "old-final", SessionID: "job-steered:a", Seq: 0, Kind: "model_call",
			Payload: mustMarshal(t, struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}{Response: api.Response{Content: "stale answer"}})},
	}
	runner := &recordingRunner{out: "fresh answer"}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": runner}, EventLog: backend}

	exec.runOne(context.Background(), d, d.Steps[0])

	if runner.lastCtx == nil {
		t.Fatal("expected the AgentRunner to execute instead of replaying the stale answer")
	}
	if _, ok := eventlog.ResumeHistoryFrom(runner.lastCtx); ok {
		t.Fatal("stale generation history must not be attached to the new execution")
	}
	state, _ := d.State("a")
	if state.Status != Done || state.Output != "fresh answer" {
		t.Fatalf("step state = %+v, want fresh answer", state)
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	return string(b)
}
