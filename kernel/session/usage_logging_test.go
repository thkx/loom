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

type usageCaptureLog struct {
	events []api.SessionEvent
}

func (l *usageCaptureLog) Append(_ context.Context, event api.SessionEvent) error {
	l.events = append(l.events, event)
	return nil
}

func (l *usageCaptureLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	out := make([]api.SessionEvent, 0, len(l.events))
	for _, event := range l.events {
		if event.SessionID == sessionID {
			out = append(out, event)
		}
	}
	return out, nil
}

func TestRunHistoryPersistsFinalSummaryModelUsage(t *testing.T) {
	log := &usageCaptureLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("noop", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	modelCalls := 0
	agent := &Agent{
		Def: api.AgentDef{Name: "worker", System: "system", MaxSteps: 1, Tools: []string{"noop"}},
		Tools: map[string]*api.Tool{
			"noop": {
				Name: "noop", Schema: "{}", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) { return "ok", nil },
			},
		},
		Gate: gate,
		Log:  eventlog.New(log, "job-final-summary"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			modelCalls++
			if modelCalls == 1 {
				call := api.ToolCall{ID: "noop-1", Type: "function"}
				call.Function.Name = "noop"
				call.Function.Arguments = "{}"
				return &api.Response{
					ToolCalls: []api.ToolCall{call},
					Usage:     api.Usage{Prompt: 5, Completion: 1, TokenUsageAvailable: true},
					Model:     "test-model",
				}, nil
			}
			return &api.Response{
				Content: "partial progress",
				Usage:   api.Usage{Prompt: 7, Completion: 2, TokenUsageAvailable: true},
				Model:   "test-model",
			}, nil
		},
	}

	if _, err := agent.Run(context.Background(), nil, "do one tool call"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if modelCalls != 2 {
		t.Fatalf("model calls = %d, want 2", modelCalls)
	}

	var modelEvents []api.SessionEvent
	for _, event := range log.events {
		if event.Kind == api.EventModelCall {
			modelEvents = append(modelEvents, event)
		}
	}
	if len(modelEvents) != 2 {
		t.Fatalf("persisted model-call events = %d, want 2", len(modelEvents))
	}
	var final struct {
		Response api.Response `json:"response"`
	}
	if err := json.Unmarshal(modelEvents[1].Payload, &final); err != nil {
		t.Fatalf("decode final model event: %v", err)
	}
	want := api.Usage{Prompt: 7, Completion: 2, TokenUsageAvailable: true}
	if final.Response.Usage != want {
		t.Fatalf("final summary usage = %+v, want %+v", final.Response.Usage, want)
	}
}

func TestRunHistoryPersistsRejectedProviderResponseAsUnaccepted(t *testing.T) {
	log := &usageCaptureLog{}
	agent := &Agent{
		Def:  api.AgentDef{Name: "worker", System: "system"},
		Gate: perm.NewGate(perm.PersonalIdentity()),
		Log:  eventlog.New(log, "job-rejected-call"),
		Call: func(context.Context, api.Request) (*api.Response, error) {
			return &api.Response{
				Content: "must not be replayed",
				Accounting: &api.UsageAccounting{
					CallID: "billable-rejected-call", Route: "default", Model: "model-a",
					InputTokens: 9, OutputTokens: 4, CostUSD: 0.02, CostKnown: true,
				},
			}, errors.New("provider response rejected")
		},
	}
	if _, err := agent.Run(context.Background(), nil, "do task"); err == nil {
		t.Fatal("expected rejected provider response to fail the Agent run")
	}
	var modelEvents []api.SessionEvent
	for _, event := range log.events {
		if event.Kind == api.EventModelCall {
			modelEvents = append(modelEvents, event)
		}
	}
	if len(modelEvents) != 1 {
		t.Fatalf("model-call events = %d, want 1", len(modelEvents))
	}
	var payload struct {
		Response api.Response `json:"response"`
		Accepted bool         `json:"accepted"`
	}
	if err := json.Unmarshal(modelEvents[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Accepted {
		t.Fatal("rejected provider response was incorrectly marked accepted")
	}
	if payload.Response.Accounting == nil || payload.Response.Accounting.CallID != "billable-rejected-call" {
		t.Fatalf("rejected provider accounting receipt was not persisted: %+v", payload.Response.Accounting)
	}
}
