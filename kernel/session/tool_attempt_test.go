package session

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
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
		Def: api.AgentDef{System: "sys", MaxSteps: 3, Tools: []string{"charge"}},
		Tools: map[string]*api.Tool{"charge": tool}, Gate: gate,
		Log: eventlog.New(log, "job-attempt"),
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

type failAttemptStartLog struct { events []api.SessionEvent }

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

func TestExecToolDoesNotCallToolWhenAttemptStartCannotBePersisted(t *testing.T) {
	log := &failAttemptStartLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	toolCalled := false
	agent := &Agent{
		Def: api.AgentDef{System: "sys", MaxSteps: 3, Tools: []string{"write"}},
		Tools: map[string]*api.Tool{"write": {Name: "write", Declared: true, DefaultAction: api.Allow,
			Fn: func(context.Context, json.RawMessage) (string, error) { toolCalled = true; return "ok", nil }}},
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
