package session

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
)

func TestRunHistoryHonorsCancellationAfterModelReturnsToolCalls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	log := &memLog{}
	toolCalled := false
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	agent := &Agent{
		Def: api.AgentDef{Name: "worker", System: "sys", MaxSteps: 2, Tools: []string{"write"}},
		Tools: map[string]*api.Tool{
			"write": {
				Name: "write", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					toolCalled = true
					return "written", nil
				},
			},
		},
		Gate: gate,
		Log:  eventlog.New(log, "cancel-before-tool"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			cancel()
			return &api.Response{
				Model: "test-model",
				ToolCalls: []api.ToolCall{{
					ID: "call-write", Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: "write", Arguments: "{}"},
				}},
			}, nil
		},
	}

	_, err := agent.Run(ctx, nil, "write a file")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if toolCalled {
		t.Fatal("tool must not run after cancellation during the model call")
	}
	var modelCalls int
	for _, event := range log.events {
		if event.Kind == api.EventModelCall {
			modelCalls++
		}
	}
	if modelCalls != 1 {
		t.Fatalf("expected completed model response to be logged, got %d model-call events", modelCalls)
	}
	for _, event := range log.events {
		if event.Kind != api.EventModelCall {
			continue
		}
		var payload struct {
			Accepted *bool `json:"accepted"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Accepted == nil || *payload.Accepted {
			t.Fatal("response returned after cancellation must be persisted as unaccepted")
		}
	}
}

func TestRunHistoryHonorsCancellationAfterFinalSummaryResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("noop", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	calls := 0
	agent := &Agent{
		Def: api.AgentDef{Name: "worker", System: "sys", MaxSteps: 1, Tools: []string{"noop"}},
		Tools: map[string]*api.Tool{
			"noop": {
				Name: "noop", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) { return "ok", nil },
			},
		},
		Gate: gate,
		Log:  eventlog.New(log, "cancel-final-summary"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			calls++
			if calls == 1 {
				return &api.Response{
					Model: "test-model",
					ToolCalls: []api.ToolCall{{
						ID: "call-noop", Type: "function",
						Function: struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						}{Name: "noop", Arguments: "{}"},
					}},
				}, nil
			}
			cancel()
			return &api.Response{Model: "test-model", Content: "the task is complete"}, nil
		},
	}

	_, err := agent.Run(ctx, nil, "do a small task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected normal call and final summary call, got %d calls", calls)
	}
	var finalAccepted *bool
	for _, event := range log.events {
		if event.Kind != api.EventModelCall {
			continue
		}
		var payload struct {
			Accepted *bool `json:"accepted"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		finalAccepted = payload.Accepted
	}
	if finalAccepted == nil || *finalAccepted {
		t.Fatal("final summary response returned after cancellation must be persisted as unaccepted")
	}
}
