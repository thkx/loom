package session

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
)

func TestExecToolPropagatesJobAndToolCallIdentity(t *testing.T) {
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("capture_identity", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})

	var gotJobID, gotSessionID, gotToolCallID string
	modelCalls := 0
	tool := &api.Tool{
		Name: "capture_identity", Declared: true, DefaultAction: api.Allow,
		Fn: func(ctx context.Context, _ json.RawMessage) (string, error) {
			gotJobID = api.JobIDFrom(ctx)
			gotSessionID = api.SessionIDFrom(ctx)
			gotToolCallID = api.ToolCallIDFrom(ctx)
			return "identity captured", nil
		},
	}
	agent := &Agent{
		Def:   api.AgentDef{System: "test", MaxSteps: 2, Tools: []string{"capture_identity"}},
		Tools: map[string]*api.Tool{"capture_identity": tool},
		Gate:  gate,
		Call: func(_ context.Context, req api.Request) (*api.Response, error) {
			modelCalls++
			if modelCalls > 1 {
				return &api.Response{Content: "done", Model: "test-model"}, nil
			}
			if len(req.Tools) != 1 || req.Tools[0].Function.Name != "capture_identity" {
				t.Fatalf("identity tool not exposed: %+v", req.Tools)
			}
			return &api.Response{Model: "test-model", ToolCalls: []api.ToolCall{{
				ID: "model-call-42", Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: "capture_identity", Arguments: "{}"},
			}}}, nil
		},
	}

	ctx := api.WithJobID(context.Background(), "parent-job-7")
	if _, err := agent.Run(ctx, &Session{ID: "parent-job-7:build:generation-3"}, "capture the invocation identity"); err != nil {
		t.Fatalf("Agent.Run failed: %v", err)
	}
	if gotJobID != "parent-job-7" {
		t.Fatalf("tool received JobID %q, want %q", gotJobID, "parent-job-7")
	}
	if gotSessionID != "parent-job-7:build:generation-3" {
		t.Fatalf("tool received SessionID %q, want %q", gotSessionID, "parent-job-7:build:generation-3")
	}
	if gotToolCallID != "model-call-42" {
		t.Fatalf("tool received ToolCallID %q, want %q", gotToolCallID, "model-call-42")
	}
}
