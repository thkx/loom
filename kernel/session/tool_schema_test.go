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

type countingApprover struct{ calls int }

func (a *countingApprover) Request(context.Context, string, string, string, string, string) (bool, string, error) {
	a.calls++
	return true, "", nil
}

func TestExecToolRejectsInvalidArgumentsBeforeApprovalOrExecution(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Confirm, "requires approval"
	})
	approver := &countingApprover{}
	called := false
	agent := &Agent{
		Def: api.AgentDef{Name: "worker"},
		Tools: map[string]*api.Tool{
			"write": {
				Name:     "write",
				Schema:   `{"type":"object","required":["path"],"properties":{"path":{"type":"string"}}}`,
				Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					called = true
					return "written", nil
				},
			},
		},
		Gate:     gate,
		Approver: approver,
		Log:      eventlog.New(log, "job-invalid-input"),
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
	if approver.calls != 0 {
		t.Fatalf("invalid arguments reached the approval flow %d times", approver.calls)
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

func TestRunCanCorrectInvalidToolArguments(t *testing.T) {
	log := &memLog{}
	gate := perm.NewGate(perm.PersonalIdentity())
	gate.RegisterOwner("write", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	calls, executions := 0, 0
	agent := &Agent{
		Def: api.AgentDef{Name: "worker", System: "sys", MaxSteps: 4, Tools: []string{"write"}},
		Tools: map[string]*api.Tool{
			"write": {
				Name:     "write",
				Schema:   `{"type":"object","required":["path"],"properties":{"path":{"type":"string"}}}`,
				Declared: true, DefaultAction: api.Allow,
				Fn: func(_ context.Context, args json.RawMessage) (string, error) {
					executions++
					var input struct {
						Path string `json:"path"`
					}
					if err := json.Unmarshal(args, &input); err != nil {
						return "", err
					}
					return "wrote " + input.Path, nil
				},
			},
		},
		Gate: gate,
		Log:  eventlog.New(log, "job-correct-input"),
		Call: func(_ context.Context, req api.Request) (*api.Response, error) {
			calls++
			switch calls {
			case 1:
				return &api.Response{Model: "test", ToolCalls: []api.ToolCall{{
					ID: "invalid", Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: "write", Arguments: `{"path":42}`},
				}}}, nil
			case 2:
				last := req.Messages[len(req.Messages)-1].Content
				if !strings.Contains(last, "invalid arguments") {
					t.Errorf("model did not receive validation feedback: %q", last)
				}
				return &api.Response{Model: "test", ToolCalls: []api.ToolCall{{
					ID: "valid", Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: "write", Arguments: `{"path":"/tmp/output"}`},
				}}}, nil
			default:
				return &api.Response{Model: "test", Content: "completed"}, nil
			}
		},
	}
	out, err := agent.Run(context.Background(), nil, "write a file")
	if err != nil {
		t.Fatalf("agent should recover from invalid model arguments: %v", err)
	}
	if out != "completed" || executions != 1 || calls != 3 {
		t.Fatalf("unexpected recovery result: output=%q executions=%d modelCalls=%d", out, executions, calls)
	}
}
