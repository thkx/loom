package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
)

// memLog is a minimal in-memory api.SessionLog, defined here rather than imported from
// kernel/eventlog's own test file (unexported test helpers don't cross package
// boundaries) -- this package needs its own small fake to drive eventlog.Logger.
type memLog struct {
	events []api.SessionEvent
}

func (m *memLog) Append(_ context.Context, e api.SessionEvent) error {
	m.events = append(m.events, e)
	return nil
}

func (m *memLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	var out []api.SessionEvent
	for _, e := range m.events {
		if e.SessionID == sessionID {
			out = append(out, e)
		}
	}
	return out, nil
}

func TestRunLogsUserInputAndModelCallWithNoToolCalls(t *testing.T) {
	log := &memLog{}
	agent := &Agent{
		Def: api.AgentDef{System: "you are a helper", MaxSteps: 5},
		Call: func(ctx context.Context, req api.Request) (*api.Response, error) {
			return &api.Response{Content: "the answer", Model: "test-model"}, nil
		},
		Log: eventlog.New(log, "job-1"),
	}

	out, err := agent.Run(context.Background(), nil, "what is the answer?")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if out != "the answer" {
		t.Errorf("expected %q, got %q", "the answer", out)
	}

	if len(log.events) != 2 {
		t.Fatalf("expected 2 events (user_input + model_call), got %d: %+v", len(log.events), log.events)
	}
	if log.events[0].Kind != api.EventUserInput {
		t.Errorf("expected first event Kind=%q, got %q", api.EventUserInput, log.events[0].Kind)
	}
	if log.events[1].Kind != api.EventModelCall {
		t.Errorf("expected second event Kind=%q, got %q", api.EventModelCall, log.events[1].Kind)
	}
}

func TestRunLogsRejectedFinalSummaryResponseAsUnaccepted(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("echo", func(string, json.RawMessage) (api.Action, string) { return api.Allow, "" })
	calls := 0
	agent := &Agent{
		Def: api.AgentDef{System: "sys", MaxSteps: 1, Tools: []string{"echo"}},
		Tools: map[string]*api.Tool{
			"echo": {
				Name: "echo", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) { return "echoed", nil },
			},
		},
		Gate: gate,
		Log: eventlog.New(log, "job-final-summary-rejected"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			calls++
			if calls == 1 {
				return &api.Response{
					Model: "test-model",
					ToolCalls: []api.ToolCall{{
						ID: "call-echo", Type: "function",
						Function: struct {
							Name string ` + "`json:"name"`" + `
							Arguments string ` + "`json:"arguments"`" + `
						}{Name: "echo", Arguments: "{}"},
					}},
				}, nil
			}
			return &api.Response{
				Content: "partial summary", Model: "test-model",
				Accounting: &api.UsageAccounting{CallID: "rejected-final-summary"},
			}, fmt.Errorf("provider rejected incomplete final summary")
		},
	}
	if _, err := agent.Run(context.Background(), nil, "run the tool and summarize"); err == nil { t.Fatal("expected rejected final summary error") }
	if calls != 2 { t.Fatalf("model calls = %d, want 2", calls) }
	var modelEvents []api.SessionEvent
	for _, event := range log.events { if event.Kind == api.EventModelCall { modelEvents = append(modelEvents, event) } }
	if len(modelEvents) != 2 { t.Fatalf("model events = %d, want accepted tool call plus rejected summary: %+v", len(modelEvents), log.events) }
	var payload struct {
		Accepted bool ` + "`json:"accepted"`" + `
		Response api.Response ` + "`json:"response"`" + `
	}
	if err := json.Unmarshal(modelEvents[1].Payload, &payload); err != nil { t.Fatalf("decode rejected final summary event: %v", err) }
	if payload.Accepted || payload.Response.Accounting == nil || payload.Response.Accounting.CallID != "rejected-final-summary" {
		t.Fatalf("rejected final summary was not durably logged as unaccepted with accounting: %+v", payload)
	}
}

func TestRunWithNilLogDoesNotPanic(t *testing.T) {
	// The most basic guarantee docs/SESSION_LOG.md requires: an Agent with no Log
	// configured must behave exactly as before this feature existed.
	agent := &Agent{
		Def: api.AgentDef{System: "sys", MaxSteps: 5},
		Call: func(ctx context.Context, req api.Request) (*api.Response, error) {
			return &api.Response{Content: "ok", Model: "m"}, nil
		},
	}
	out, err := agent.Run(context.Background(), nil, "hi")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if out != "ok" {
		t.Errorf("expected %q, got %q", "ok", out)
	}
}

func TestExecToolLogsAllowedToolCallWithResult(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("echo", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})

	called := 0
	tool := &api.Tool{
		Name: "echo", Declared: true, DefaultAction: api.Allow,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			called++
			return "echoed", nil
		},
	}

	agent := &Agent{
		Def:   api.AgentDef{System: "sys", MaxSteps: 5, Tools: []string{"echo"}},
		Tools: map[string]*api.Tool{"echo": tool},
		Gate:  gate,
		Log:   eventlog.New(log, "job-2"),
		Call:  scriptedToolCallThenAnswer("echo", `{}`, "done"),
	}

	out, err := agent.Run(context.Background(), nil, "please echo")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if out != "done" {
		t.Errorf("expected %q, got %q", "done", out)
	}
	if called != 1 {
		t.Fatalf("expected the tool to be called exactly once, got %d", called)
	}

	var toolCallEvents []api.SessionEvent
	for _, e := range log.events {
		if e.Kind == api.EventToolCall {
			toolCallEvents = append(toolCallEvents, e)
		}
	}
	if len(toolCallEvents) != 1 {
		t.Fatalf("expected exactly 1 tool_call event, got %d", len(toolCallEvents))
	}
	var decoded struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Result   string `json:"result"`
		Action   string `json:"action"`
		Approved bool   `json:"approved"`
	}
	if err := json.Unmarshal(toolCallEvents[0].Payload, &decoded); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if decoded.ID != "call-1" {
		t.Errorf("expected the tool call's original ID to be recorded, got %q", decoded.ID)
	}
	if decoded.Name != "echo" || decoded.Result != "echoed" || decoded.Action != "allow" || !decoded.Approved {
		t.Errorf("unexpected decoded tool_call payload: %+v", decoded)
	}
}

func TestExecToolLogsDeniedToolCallWithNoResult(t *testing.T) {
	// docs/SESSION_LOG.md 第2.5节: a denied call must carry no result, so replay can
	// tell "never ran" apart from "ran and produced this result".
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("dangerous", func(string, json.RawMessage) (api.Action, string) {
		return api.Deny, "not allowed in tests"
	})

	tool := &api.Tool{
		Name: "dangerous", Declared: true, DefaultAction: api.Deny,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			t.Fatal("the tool Fn must not be called when the Gate denies the call")
			return "", nil
		},
	}

	agent := &Agent{
		Def:   api.AgentDef{System: "sys", MaxSteps: 5, Tools: []string{"dangerous"}},
		Tools: map[string]*api.Tool{"dangerous": tool},
		Gate:  gate,
		Log:   eventlog.New(log, "job-3"),
		Call:  scriptedToolCallThenAnswer("dangerous", `{}`, "done"),
	}

	if _, err := agent.Run(context.Background(), nil, "do something dangerous"); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	var toolCallEvents []api.SessionEvent
	for _, e := range log.events {
		if e.Kind == api.EventToolCall {
			toolCallEvents = append(toolCallEvents, e)
		}
	}
	if len(toolCallEvents) != 1 {
		t.Fatalf("expected exactly 1 tool_call event, got %d", len(toolCallEvents))
	}
	var raw map[string]any
	if err := json.Unmarshal(toolCallEvents[0].Payload, &raw); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if raw["executed"] != false {
		t.Errorf("expected executed=false, got %#v", raw["executed"])
	}
	if raw["action"] != "deny" || raw["approved"] != false {
		t.Errorf("unexpected action/approved: %+v", raw)
	}
}

// scriptedToolCallThenAnswer returns a ModelCaller that, on its first call, asks to
// invoke the given tool once, then on the second call returns a final answer with no
// further tool calls -- enough to drive one full execTool pass through RunHistory.
func scriptedToolCallThenAnswer(toolName, argsJSON, finalAnswer string) ModelCaller {
	step := 0
	return func(ctx context.Context, req api.Request) (*api.Response, error) {
		step++
		if step == 1 {
			return &api.Response{
				ToolCalls: []api.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: toolName, Arguments: argsJSON},
				}},
				Model: "test-model",
			}, nil
		}
		return &api.Response{Content: finalAnswer, Model: "test-model"}, nil
	}
}

type failingSessionLog struct{ err error }

func (f failingSessionLog) Append(context.Context, api.SessionEvent) error { return f.err }
func (f failingSessionLog) Load(context.Context, string) ([]api.SessionEvent, error) {
	return nil, nil
}

func TestRunStopsWhenCriticalEventLogWriteFails(t *testing.T) {
	want := fmt.Errorf("disk unavailable")
	agent := &Agent{
		Def: api.AgentDef{System: "sys", MaxSteps: 2},
		Log: eventlog.New(failingSessionLog{want}, "job-fail"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			t.Fatal("model must not run after input log failure")
			return nil, nil
		},
	}
	_, err := agent.Run(context.Background(), nil, "hello")
	if err == nil || !strings.Contains(err.Error(), "log user input") {
		t.Fatalf("expected input log failure, got %v", err)
	}
}

func TestRunHistoryDoesNotDuplicatePersistedResumeInput(t *testing.T) {
	log := &memLog{}
	logger := eventlog.New(log, "job-resume-input")
	if err := logger.LogUserInput(context.Background(), "continue this task", "queue"); err != nil {
		t.Fatalf("seed persisted user input: %v", err)
	}

	ctx := eventlog.WithResumeHistory(context.Background(), []api.Message{
		{Role: "user", Content: "continue this task"},
	})
	agent := &Agent{
		Def: api.AgentDef{System: "you are a helper", MaxSteps: 2},
		Call: func(context.Context, api.Request) (*api.Response, error) {
			return &api.Response{Content: "continued", Model: "test-model"}, nil
		},
		Log: logger,
	}
	out, err := agent.RunHistory(ctx, nil, []api.Message{
		{Role: "user", Content: "continue this task"},
	})
	if err != nil {
		t.Fatalf("RunHistory failed: %v", err)
	}
	if out != "continued" {
		t.Fatalf("unexpected output %q", out)
	}
	if len(log.events) != 2 {
		t.Fatalf("resume must append only the model call, not duplicate user input: %+v", log.events)
	}
	if log.events[0].Kind != api.EventUserInput || log.events[1].Kind != api.EventModelCall {
		t.Fatalf("unexpected resumed event sequence: %+v", log.events)
	}
}
