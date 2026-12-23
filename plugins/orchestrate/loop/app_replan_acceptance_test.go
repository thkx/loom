package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestParentCanReplanAfterFailedChildReport(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the main Agent.", MaxSteps: 5},
		{Name: "worker-a", Route: "worker-a", System: "You are worker A.", MaxSteps: 2},
		{Name: "worker-b", Route: "worker-b", System: "You are worker B.", MaxSteps: 2},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %q: %v", def.Name, err)
		}
	}

	planArgs := func(agent, objective string) string {
		payload, err := json.Marshal(struct {
			Plan delegation.Plan `json:"plan"`
		}{Plan: delegation.Plan{
			Version: delegation.ContractVersion,
			Tasks: []delegation.Task{{
				ID: "research", Agent: agent, Objective: objective,
			}},
		}})
		if err != nil {
			t.Fatalf("marshal plan for %s: %v", agent, err)
		}
		return string(payload)
	}

	var parentCalls, workerACalls, workerBCalls int
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				switch model {
				case "parent-model":
					parentCalls++
					switch parentCalls {
					case 1:
						found := false
						for _, tool := range req.Tools {
							if tool.Function.Name == "delegate_tasks" {
								found = true
							}
						}
						if !found {
							return nil, fmt.Errorf("parent did not receive delegate_tasks")
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{{
							ID: "delegate-first", Type: "function",
							Function: struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							}{Name: "delegate_tasks", Arguments: planArgs("worker-a", "Investigate the primary approach.")},
						}}}, nil
					case 2:
						if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "tool" ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, `"status":"failed"`) {
							return nil, fmt.Errorf("parent did not receive the failed child report: %+v", req.Messages)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{{
							ID: "delegate-second", Type: "function",
							Function: struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							}{Name: "delegate_tasks", Arguments: planArgs("worker-b", "Try the fallback approach using the failed attempt as context.")},
						}}}, nil
					case 3:
						if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "tool" ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, "fallback evidence") {
							return nil, fmt.Errorf("parent did not receive the fallback report: %+v", req.Messages)
						}
						return &api.Response{Model: model, Content: "Fallback result validated and integrated."}, nil
					default:
						return nil, fmt.Errorf("unexpected parent model call %d", parentCalls)
					}
				case "worker-a-model":
					workerACalls++
					return nil, fmt.Errorf("simulated worker A provider outage")
				case "worker-b-model":
					workerBCalls++
					return &api.Response{Model: model, Content: "fallback evidence"}, nil
				default:
					return nil, fmt.Errorf("unexpected model %q", model)
				}
			},
		},
		Keys: map[string][]keypool.KeyEntry{
			"test": {{ID: "test-key", Value: "test-key"}},
		},
		Models: map[string]router.ModelSpec{
			"parent-model":   {Provider: "test", Name: "parent-model"},
			"worker-a-model": {Provider: "test", Name: "worker-a-model"},
			"worker-b-model": {Provider: "test", Name: "worker-b-model"},
		},
		Prices: map[string]router.Price{
			"parent-model": {}, "worker-a-model": {}, "worker-b-model": {},
		},
		Routes: map[string][]string{
			"default":  {"parent-model"},
			"parent":   {"parent-model"},
			"worker-a": {"worker-a-model"},
			"worker-b": {"worker-b-model"},
		},
	}); err != nil {
		t.Fatalf("configure router: %v", err)
	}

	app := &App{
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath),
		BuildChildTools: func(context.Context, string, string, string) (map[string]*api.Tool, error) {
			return map[string]*api.Tool{}, nil
		},
		Classify: &intent.Classifier{Rules: []intent.Rule{{
			Keywords: []string{"complex"}, Tier: intent.Tier3Dynamic,
		}}},
	}

	got, err := app.RunTask(context.Background(), "parent", "complex research with fallback")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != "Fallback result validated and integrated." {
		t.Fatalf("unexpected final answer: %q", got)
	}
	if parentCalls != 3 || workerACalls != 1 || workerBCalls != 1 {
		t.Fatalf("model calls parent=%d worker-a=%d worker-b=%d, want 3/1/1", parentCalls, workerACalls, workerBCalls)
	}

	var parentJobID string
	if err := store.DB.QueryRow("SELECT id FROM jobs WHERE task=?", "complex research with fallback").Scan(&parentJobID); err != nil {
		t.Fatalf("load parent Job ID: %v", err)
	}
	for _, tc := range []struct {
		callID string
		agent  string
		status delegation.ReportStatus
	}{
		{callID: "delegate-first", agent: "worker-a", status: delegation.ReportFailed},
		{callID: "delegate-second", agent: "worker-b", status: delegation.ReportCompleted},
	} {
		executions, err := store.ListDelegationExecutions(parentJobID, tc.callID)
		if err != nil {
			t.Fatalf("load %s executions: %v", tc.callID, err)
		}
		if len(executions) != 1 || executions[0].Report == nil ||
			executions[0].Task.Agent != tc.agent || executions[0].Report.Status != tc.status {
			t.Fatalf("unexpected durable report for %s: %+v", tc.callID, executions)
		}
	}
}


func TestParentReportsFollowUpChildFailureWithoutClaimingSuccess(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the accountable main Agent.", MaxSteps: 5},
		{Name: "worker-a", Route: "worker-a", System: "You are worker A.", MaxSteps: 2},
		{Name: "worker-b", Route: "worker-b", System: "You are worker B.", MaxSteps: 2},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %q: %v", def.Name, err)
		}
	}

	planArgs := func(agent, objective string) string {
		payload, err := json.Marshal(struct {
			Plan delegation.Plan `json:"plan"`
		}{Plan: delegation.Plan{
			Version: delegation.ContractVersion,
			Tasks: []delegation.Task{{ID: "follow-up", Agent: agent, Objective: objective}},
		}})
		if err != nil {
			t.Fatalf("marshal plan for %s: %v", agent, err)
		}
		return string(payload)
	}

	var parentCalls, workerACalls, workerBCalls int
	const finalAnswer = "The follow-up failed, so the requested result is incomplete and has not been verified."
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				switch model {
				case "parent-model":
					parentCalls++
					switch parentCalls {
					case 1:
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{{
							ID: "delegate-initial", Type: "function",
							Function: struct {
								Name string `json:"name"`
								Arguments string `json:"arguments"`
							}{Name: "delegate_tasks", Arguments: planArgs("worker-a", "Produce initial evidence.")},
						}}}, nil
					case 2:
						if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "tool" ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, `"status":"completed"`) {
							return nil, fmt.Errorf("parent did not receive the completed first-round report: %+v", req.Messages)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{{
							ID: "delegate-follow-up", Type: "function",
							Function: struct {
								Name string `json:"name"`
								Arguments string `json:"arguments"`
							}{Name: "delegate_tasks", Arguments: planArgs("worker-b", "Complete the missing verification using the initial evidence.")},
						}}}, nil
					case 3:
						if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "tool" ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, `"status":"failed"`) ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, "simulated follow-up worker outage") {
							return nil, fmt.Errorf("parent did not receive the follow-up failure evidence: %+v", req.Messages)
						}
						return &api.Response{Model: model, Content: finalAnswer}, nil
					default:
						return nil, fmt.Errorf("unexpected parent model call %d", parentCalls)
					}
				case "worker-a-model":
					workerACalls++
					return &api.Response{Model: model, Content: "initial evidence"}, nil
				case "worker-b-model":
					workerBCalls++
					return nil, fmt.Errorf("simulated follow-up worker outage")
				default:
					return nil, fmt.Errorf("unexpected model %q", model)
				}
			},
		},
		Keys: map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "test-key"}}},
		Models: map[string]router.ModelSpec{
			"parent-model": {Provider: "test", Name: "parent-model"},
			"worker-a-model": {Provider: "test", Name: "worker-a-model"},
			"worker-b-model": {Provider: "test", Name: "worker-b-model"},
		},
		Prices: map[string]router.Price{
			"parent-model": {}, "worker-a-model": {}, "worker-b-model": {},
		},
		Routes: map[string][]string{
			"default": {"parent-model"}, "parent": {"parent-model"},
			"worker-a": {"worker-a-model"}, "worker-b": {"worker-b-model"},
		},
	}); err != nil {
		t.Fatalf("configure router: %v", err)
	}

	app := &App{
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath),
		BuildChildTools: func(context.Context, string, string, string) (map[string]*api.Tool, error) {
			return map[string]*api.Tool{}, nil
		},
		Classify: &intent.Classifier{Rules: []intent.Rule{{
			Keywords: []string{"complex"}, Tier: intent.Tier3Dynamic,
		}}},
	}

	got, err := app.RunTask(context.Background(), "parent", "complex task requiring follow-up verification")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != finalAnswer {
		t.Fatalf("final answer = %q, want explicit incomplete result %q", got, finalAnswer)
	}
	if parentCalls != 3 || workerACalls != 1 || workerBCalls != 1 {
		t.Fatalf("model calls parent=%d worker-a=%d worker-b=%d, want 3/1/1", parentCalls, workerACalls, workerBCalls)
	}

	var parentJobID string
	if err := store.DB.QueryRow("SELECT id FROM jobs WHERE task=?", "complex task requiring follow-up verification").Scan(&parentJobID); err != nil {
		t.Fatalf("load parent Job ID: %v", err)
	}
	for _, tc := range []struct {
		callID string
		agent string
		status delegation.ReportStatus
	}{
		{callID: "delegate-initial", agent: "worker-a", status: delegation.ReportCompleted},
		{callID: "delegate-follow-up", agent: "worker-b", status: delegation.ReportFailed},
	} {
		executions, err := store.ListDelegationExecutions(parentJobID, tc.callID)
		if err != nil {
			t.Fatalf("load %s executions: %v", tc.callID, err)
		}
		if len(executions) != 1 || executions[0].Report == nil ||
			executions[0].Task.Agent != tc.agent || executions[0].Report.Status != tc.status {
			t.Fatalf("unexpected durable report for %s: %+v", tc.callID, executions)
		}
	}
}
