package session

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
)

func TestExecToolRejectsInvalidArgumentsBeforeApprovalOrExecution(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	called := false
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"write": {
				Name: "write",
				Schema: `{"type":"object","required":["path"],"properties":{"path":{"type":"string"}}}`,
				Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					called = true
					return "written", nil
				},
			},
		},
		Gate: gate,
		Log: eventlog.New(log, "job-invalid-input"),
	}

	result, err := agent.execTool(context.Background(), nil, api.ToolCall{
		ID: "invalid-call",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "write", Arguments: `{"path":42}`},
	})
	if err != nil {
		t.Fatalf("invalid model arguments should be returned to the model, not abort the run: %v", err)
	}
	if !strings.Contains(result, "invalid arguments") {
		t.Fatalf("expected actionable validation feedback, got %q", result)
	}
	if called {
		t.Fatal("tool function ran with arguments that violated its schema")
	}
	for _, ev := range log.events {
		if ev.Kind == api.EventToolAttemptStarted {
			t.Fatal("invalid arguments must be rejected before recording a tool execution attempt")
		}
	}
	if len(log.events) == 0 || log.events[len(log.events)-1].Kind != api.EventToolCall {
		t.Fatalf("expected rejected invocation to be recorded in the session log, got %+v", log.events)
	}
}

func TestRunRejectsInvalidToolSchemaBeforeCallingModel(t *testing.T) {
	modelCalled := false
	agent := &Agent{
		Def: api.AgentDef{Name: "worker", System: "sys", MaxSteps: 2, Tools: []string{"broken"}},
		Tools: map[string]*api.Tool{
			"broken": {Name: "broken", Schema: `{"type":`},
		},
		Call: func(context.Context, api.Request) (*api.Response, error) {
			modelCalled = true
			return &api.Response{Content: "unexpected"}, nil
		},
	}
	_, err := agent.Run(context.Background(), nil, "run tool")
	if err == nil || !strings.Contains(err.Error(), "invalid input schema") {
		t.Fatalf("expected invalid schema error, got %v", err)
	}
	if modelCalled {
		t.Fatal("model must not receive a malformed tool schema")
	}
}
