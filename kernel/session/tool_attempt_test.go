package session

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/trace"
)

func TestExecToolPersistsAttemptBeforeCallingToolFunction(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("charge", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	called := false
	tool := &api.Tool{
		Name: "charge", Declared: true, DefaultAction: api.Allow, Irreversible: true,
		Fn: func(context.Context, json.RawMessage) (string, error) {
			if len(log.events) == 0 || log.events[len(log.events)-1].Kind != api.EventToolAttemptStarted {
				t.Fatal("tool function ran before durable attempt-start event")
			}
			called = true
			return "charged", nil
		},
	}
	agent := &Agent{
		Def:   api.AgentDef{System: "sys", MaxSteps: 3, Tools: []string{"charge"}},
		Tools: map[string]*api.Tool{"charge": tool}, Gate: gate,
		Log:  eventlog.New(log, "job-attempt"),
		Call: scriptedToolCallThenAnswer("charge", `{"amount":25}`, "done"),
	}
	if _, err := agent.Run(context.Background(), nil, "charge the account"); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !called {
		t.Fatal("expected tool function to run")
	}
	var started, finished int
	for _, ev := range log.events {
		switch ev.Kind {
		case api.EventToolAttemptStarted:
			started++
		case api.EventToolCall:
			finished++
		}
	}
	if started != 1 || finished != 1 {
		t.Fatalf("expected one start and one result event, got starts=%d results=%d", started, finished)
	}
}

type failAttemptStartLog struct {
	events []api.SessionEvent
}

func (f *failAttemptStartLog) Append(_ context.Context, ev api.SessionEvent) error {
	if ev.Kind == api.EventToolAttemptStarted {
		return context.DeadlineExceeded
	}
	f.events = append(f.events, ev)
	return nil
}
func (f *failAttemptStartLog) Load(context.Context, string) ([]api.SessionEvent, error) {
	return f.events, nil
}

type cancelingApprover struct{ cancel context.CancelFunc }

func (a cancelingApprover) Request(context.Context, string, string, string, string, string) (bool, string, error) {
	a.cancel()
	return true, "approved concurrently with cancellation", nil
}

func TestExecToolDoesNotLaunchAfterCancellationDuringApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Confirm, "requires approval"
	})
	called := false
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"write": {
				Name: "write", Declared: true, DefaultAction: api.Confirm,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					called = true
					return "written", nil
				},
			},
		},
		Gate: gate, Approver: cancelingApprover{cancel: cancel},
		Log: eventlog.New(log, "cancel-during-approval"),
	}
	_, err := agent.execTool(ctx, nil, api.ToolCall{
		ID: "write-after-approval",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "write", Arguments: "{}"},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation to abort tool launch, got %v", err)
	}
	if called {
		t.Fatal("tool function must not run after cancellation during approval")
	}
	for _, event := range log.events {
		if event.Kind == api.EventToolAttemptStarted {
			t.Fatal("cancelled tool must not persist an attempt-start event")
		}
	}
	if len(log.events) == 0 || log.events[len(log.events)-1].Kind != api.EventToolCall {
		t.Fatalf("expected a durable not-executed outcome event, got %+v", log.events)
	}
	var outcome struct {
		Executed  bool `json:"executed"`
		Completed bool `json:"completed"`
	}
	if err := json.Unmarshal(log.events[len(log.events)-1].Payload, &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.Executed || outcome.Completed {
		t.Fatalf("cancelled tool must be recorded as not executed: %+v", outcome)
	}
}
func TestExecToolDoesNotCallToolWhenAttemptStartCannotBePersisted(t *testing.T) {
	log := &failAttemptStartLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	toolCalled := false
	agent := &Agent{
		Def: api.AgentDef{System: "sys", MaxSteps: 3, Tools: []string{"write"}},
		Tools: map[string]*api.Tool{
			"write": {
				Name: "write", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					toolCalled = true
					return "ok", nil
				},
			},
		},
		Gate: gate, Log: eventlog.New(log, "job-start-fail"),
		Call: scriptedToolCallThenAnswer("write", "{}", "done"),
	}
	if _, err := agent.Run(context.Background(), nil, "write something"); err == nil {
		t.Fatal("expected tool attempt log failure to stop the run")
	}
	if toolCalled {
		t.Fatal("tool function must not run if its attempt-start event was not durable")
	}
}

func TestExecToolPanicLeavesOutcomeUnknown(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("danger", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{"danger": {
			Name: "danger", Declared: true, DefaultAction: api.Allow, Irreversible: true,
			Fn: func(context.Context, json.RawMessage) (string, error) {
				panic("simulated crash after side effect may have started")
			},
		}},
		Gate: gate, Log: eventlog.New(log, "job-panic"),
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected tool panic")
			}
		}()
		_, _ = agent.execTool(context.Background(), nil, api.ToolCall{
			ID: "panic-call", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "danger", Arguments: "{}"},
		})
	}()
	var replayEvents []api.SessionEvent
	for _, ev := range log.events {
		if ev.Kind == api.EventToolAttemptStarted || ev.Kind == api.EventToolCall {
			replayEvents = append(replayEvents, ev)
		}
	}
	if len(replayEvents) != 2 || replayEvents[0].Kind != api.EventToolAttemptStarted || replayEvents[1].Kind != api.EventToolCall {
		t.Fatalf("expected start then incomplete result event, got %+v", replayEvents)
	}
	var result struct {
		Completed bool `json:"completed"`
		Executed  bool `json:"executed"`
	}
	if err := json.Unmarshal(replayEvents[1].Payload, &result); err != nil {
		t.Fatalf("decode tool result event: %v", err)
	}
	if !result.Executed || result.Completed {
		t.Fatalf("panic must be recorded as entered-but-not-completed: %+v", result)
	}
}

func TestExecToolErrorLeavesOutcomeUnknown(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("publish", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"publish": {
				Name: "publish", Declared: true, DefaultAction: api.Allow, Irreversible: true,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					return "", errors.New("remote request timed out after submission")
				},
			},
		},
		Gate: gate, Log: eventlog.New(log, "job-tool-error"),
	}
	_, err := agent.execTool(context.Background(), nil, api.ToolCall{
		ID: "publish-1",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "publish", Arguments: "{}"},
	})
	if err == nil || !errors.Is(err, ErrToolOutcomeUnknown) || !strings.Contains(err.Error(), "tool outcome unknown") {
		t.Fatalf("tool errors must stop the agent with an unknown-outcome error, got %v", err)
	}
	if len(log.events) != 2 || log.events[0].Kind != api.EventToolAttemptStarted || log.events[1].Kind != api.EventToolCall {
		t.Fatalf("expected durable start and result events, got %+v", log.events)
	}
	var outcome struct {
		Executed  bool `json:"executed"`
		Completed bool `json:"completed"`
	}
	if err := json.Unmarshal(log.events[1].Payload, &outcome); err != nil {
		t.Fatalf("decode result event: %v", err)
	}
	if !outcome.Executed || outcome.Completed {
		t.Fatalf("a tool error may follow an external side effect; outcome must remain unknown: %+v", outcome)
	}
}

func TestAgentDoesNotRetryToolAfterUnknownErrorInSameRun(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("publish", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	modelCalls := 0
	agent := &Agent{
		Def: api.AgentDef{System: "sys", MaxSteps: 3, Tools: []string{"publish"}},
		Tools: map[string]*api.Tool{
			"publish": {
				Name: "publish", Declared: true, DefaultAction: api.Allow, Irreversible: true,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					return "", errors.New("remote request timed out after submission")
				},
			},
		},
		Gate: gate, Log: eventlog.New(log, "job-no-retry"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			modelCalls++
			return &api.Response{
				ToolCalls: []api.ToolCall{{
					ID: "publish-1", Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: "publish", Arguments: "{}"},
				}},
				Model: "test-model",
			}, nil
		},
	}
	if _, err := agent.Run(context.Background(), nil, "publish release"); err == nil {
		t.Fatal("expected unknown tool outcome to stop the run")
	}
	if modelCalls != 1 {
		t.Fatalf("model was called %d times; it must not automatically retry an unknown tool outcome", modelCalls)
	}
}

type failToolOutcomeLog struct {
	events []api.SessionEvent
}

func (f *failToolOutcomeLog) Append(_ context.Context, ev api.SessionEvent) error {
	if ev.Kind == api.EventToolCall {
		return errors.New("simulated event store failure")
	}
	f.events = append(f.events, ev)
	return nil
}

func (f *failToolOutcomeLog) Load(context.Context, string) ([]api.SessionEvent, error) {
	return f.events, nil
}

type spanCapture struct {
	spans []*trace.Span
}

func (c *spanCapture) Export(span *trace.Span) {
	c.spans = append(c.spans, span)
}

func TestExecToolMarksSpanErrorWhenOutcomeCannotBePersisted(t *testing.T) {
	capture := &spanCapture{}
	trace.SetDefaultExporter(capture)
	defer trace.SetDefaultExporter(nil)

	log := &failToolOutcomeLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("publish", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	called := false
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"publish": {
				Name: "publish", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					called = true
					return "published", nil
				},
			},
		},
		Gate: gate, Log: eventlog.New(log, "job-outcome-log-fail"),
	}

	result, err := agent.execTool(context.Background(), nil, api.ToolCall{
		ID: "publish-unknown",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "publish", Arguments: "{}"},
	})
	if !called || result != "published" {
		t.Fatalf("tool execution result = %q, called=%v; want published and invoked", result, called)
	}
	if !errors.Is(err, ErrToolOutcomeUnknown) {
		t.Fatalf("outcome persistence failure must remain unknown, got %v", err)
	}
	if len(capture.spans) != 1 {
		t.Fatalf("captured %d spans, want one tool span", len(capture.spans))
	}
	if capture.spans[0].Status != "error" {
		t.Fatalf("tool span status = %q, want error when outcome is not durable", capture.spans[0].Status)
	}
	if len(log.events) != 1 || log.events[0].Kind != api.EventToolAttemptStarted {
		t.Fatalf("expected durable attempt-start only, got %+v", log.events)
	}
}

func TestExecAllRecoversToolPanicAndPreservesUnknownOutcome(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("danger", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{"danger": {
			Name: "danger", Declared: true, DefaultAction: api.Allow, Irreversible: true,
			Fn: func(context.Context, json.RawMessage) (string, error) {
				panic("simulated plugin panic")
			},
		}},
		Gate: gate, Log: eventlog.New(log, "job-panic-worker"),
	}
	_, err := agent.execAll(context.Background(), nil, []api.ToolCall{{
		ID: "panic-call",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "danger", Arguments: "{}"},
	}})
	if !errors.Is(err, ErrToolOutcomeUnknown) {
		t.Fatalf("execAll error = %v, want unknown tool outcome", err)
	}
	if len(log.events) != 2 || log.events[0].Kind != api.EventToolAttemptStarted || log.events[1].Kind != api.EventToolCall {
		t.Fatalf("expected durable start and incomplete result events, got %+v", log.events)
	}
	var outcome struct {
		Completed bool `json:"completed"`
		Executed  bool `json:"executed"`
	}
	if err := json.Unmarshal(log.events[1].Payload, &outcome); err != nil {
		t.Fatalf("decode tool outcome: %v", err)
	}
	if !outcome.Executed || outcome.Completed {
		t.Fatalf("panic outcome = %+v, want executed but incomplete", outcome)
	}
}

func TestExecAllStopsQueuedCallsAfterUnknownOutcomeAndWaitsForSiblings(t *testing.T) {
	gate := perm.NewGate(perm.PersonalIdentity())
	for _, name := range []string{"panic", "sibling", "queued"} {
		toolName := name
		gate.RegisterOwner(toolName, func(string, json.RawMessage) (api.Action, string) {
			return api.Allow, ""
		})
	}
	panicStarted := make(chan struct{})
	siblingStarted := make(chan struct{})
	releaseSibling := make(chan struct{})
	queuedStarted := make(chan struct{})
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"panic": {
				Name: "panic", Declared: true, ReadOnly: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					close(panicStarted)
					panic("unknown external outcome")
				},
			},
			"sibling": {
				Name: "sibling", Declared: true, ReadOnly: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					close(siblingStarted)
					<-releaseSibling
					return "sibling completed", nil
				},
			},
			"queued": {
				Name: "queued", Declared: true, ReadOnly: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					close(queuedStarted)
					return "must not run", nil
				},
			},
		},
		Gate: gate, MaxConcurrentTools: 2,
	}

	makeCall := func(id, name string) api.ToolCall {
		return api.ToolCall{
			ID: id,
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: name, Arguments: "{}"},
		}
	}
	type result struct {
		messages []api.Message
		err      error
	}
	done := make(chan result, 1)
	go func() {
		messages, err := agent.execAll(context.Background(), nil, []api.ToolCall{
			makeCall("panic-call", "panic"),
			makeCall("sibling-call", "sibling"),
			makeCall("queued-call", "queued"),
		})
		done <- result{messages: messages, err: err}
	}()

	<-panicStarted
	<-siblingStarted
	close(releaseSibling)
	got := <-done
	if !errors.Is(got.err, ErrToolOutcomeUnknown) {
		t.Fatalf("execAll error = %v, want unknown tool outcome", got.err)
	}
	if len(got.messages) != 3 {
		t.Fatalf("execAll returned %d tool messages, want one slot per model call", len(got.messages))
	}
	select {
	case <-queuedStarted:
		t.Fatal("queued tool must not start after an in-flight sibling has an unknown outcome")
	default:
	}
	if got.messages[1].Content != "sibling completed" {
		t.Fatalf("completed sibling result was not preserved: %+v", got.messages[1])
	}
	if got.messages[2].Content != "" {
		t.Fatalf("unstarted queued tool should have no fabricated result: %+v", got.messages[2])
	}
}

func TestExecToolPreservesDiagnosticsWhenOutcomeIsUnknown(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("run_command", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	const output = "stdout:\nFAIL TestExample\nstderr:\ncompile error"
	agent := &Agent{
		Def: api.AgentDef{Name: "coder"},
		Tools: map[string]*api.Tool{
			"run_command": {
				Name: "run_command", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					return output, errors.New("command exited with status 1")
				},
			},
		},
		Gate: gate, Log: eventlog.New(log, "job-diagnostic-output"),
	}
	got, err := agent.execTool(context.Background(), nil, api.ToolCall{
		ID: "run-1",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "run_command", Arguments: "{}"},
	})
	if err == nil || !errors.Is(err, ErrToolOutcomeUnknown) {
		t.Fatalf("execTool error = %v, want unknown outcome", err)
	}
	if !strings.Contains(got, output) {
		t.Fatalf("tool response lost command diagnostics: %q", got)
	}
	if len(log.events) != 2 || log.events[0].Kind != api.EventToolAttemptStarted || log.events[1].Kind != api.EventToolCall {
		t.Fatalf("expected durable start and result events, got %+v", log.events)
	}
	var outcome struct {
		Result    string `json:"result"`
		Executed  bool   `json:"executed"`
		Completed bool   `json:"completed"`
	}
	if err := json.Unmarshal(log.events[1].Payload, &outcome); err != nil {
		t.Fatalf("decode tool result event: %v", err)
	}
	if outcome.Result != output || !outcome.Executed || outcome.Completed {
		t.Fatalf("diagnostics must be retained without marking the outcome complete: %+v", outcome)
	}
}

func TestExecReadOnlyToolErrorIsCompletedAndReplayable(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("read_file", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	const diagnostic = "open missing.go: no such file or directory"
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"read_file": {
				Name: "read_file", Declared: true, ReadOnly: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					return "", errors.New(diagnostic)
				},
			},
		},
		Gate: gate, Log: eventlog.New(log, "job-readonly-error"),
	}
	got, err := agent.execTool(context.Background(), nil, api.ToolCall{
		ID: "read-missing",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "read_file", Arguments: `{"path":"missing.go"}`},
	})
	if err != nil {
		t.Fatalf("read-only tool error must be recoverable, got %v", err)
	}
	if !strings.Contains(got, diagnostic) {
		t.Fatalf("model-facing result lost read diagnostic: %q", got)
	}
	if len(log.events) != 2 || log.events[0].Kind != api.EventToolAttemptStarted || log.events[1].Kind != api.EventToolCall {
		t.Fatalf("expected durable start and completed result events, got %+v", log.events)
	}
	var outcome struct {
		Result    string `json:"result"`
		Executed  bool   `json:"executed"`
		Completed bool   `json:"completed"`
	}
	if err := json.Unmarshal(log.events[1].Payload, &outcome); err != nil {
		t.Fatal(err)
	}
	if !outcome.Executed || !outcome.Completed || !strings.Contains(outcome.Result, diagnostic) {
		t.Fatalf("read-only error must be a completed replayable result: %+v", outcome)
	}
}
