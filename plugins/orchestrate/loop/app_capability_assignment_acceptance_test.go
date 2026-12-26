package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestParentSelectsRegisteredAgentFromCapabilityCatalog(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	dbPath := filepath.Join(root, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the accountable main Agent.", MaxSteps: 6},
		{
			Name: "docs_researcher", Description: "Find and synthesize project documentation and architecture decisions.",
			Route: "docs_researcher", System: "Research project documentation.", MaxSteps: 4,
			Tools: []string{"search_docs"},
		},
		{
			Name: "code_implementer", Description: "Inspect and modify source code, then run focused tests.",
			Route: "code_implementer", System: "Inspect source code.", MaxSteps: 4,
			Tools: []string{"inspect_code"},
		},
		{
			Name: "offline_researcher", Description: "Search an external archive that is not configured in this workspace.",
			Route: "offline_researcher", System: "Search the external archive.", MaxSteps: 4,
			Tools: []string{"remote_search"},
		},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %q: %v", def.Name, err)
		}
	}

	const searchDescription = "Search project documentation for architecture decisions."
	const searchSchema = `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`
	const inspectDescription = "Inspect source code and identify implementation details."
	const inspectSchema = `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`
	searchInvoked := false
	globalSearch := &api.Tool{
		Name: "search_docs", Description: searchDescription, Schema: searchSchema,
		Idempotent: true, DefaultAction: api.Allow, Declared: true, ReadOnly: true,
		Fn: func(context.Context, json.RawMessage) (string, error) {
			return "", fmt.Errorf("global search implementation must not be used for a Child Job")
		},
	}
	globalInspect := &api.Tool{
		Name: "inspect_code", Description: inspectDescription, Schema: inspectSchema,
		Idempotent: true, DefaultAction: api.Allow, Declared: true, ReadOnly: true,
		Fn: func(context.Context, json.RawMessage) (string, error) {
			return "", fmt.Errorf("global inspect implementation must not be used for a Child Job")
		},
	}
	for _, tool := range []*api.Tool{globalSearch, globalInspect} {
		if err := host.Slots.Provide(api.SlotTool, tool.Name, tool); err != nil {
			t.Fatalf("register tool %q: %v", tool.Name, err)
		}
	}

	toolCall := func(id, name string, args any) api.ToolCall {
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatalf("marshal %s arguments: %v", name, err)
		}
		return api.ToolCall{
			ID: id, Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: name, Arguments: string(raw)},
		}
	}
	planArgs := func() string {
		raw, err := json.Marshal(struct {
			Plan delegation.Plan `json:"plan"`
		}{Plan: delegation.Plan{
			Version: delegation.ContractVersion,
			Tasks: []delegation.Task{{
				ID: "research", Agent: "docs_researcher",
				Objective:          "Find the documented sandbox policy and summarize its constraints.",
				AcceptanceCriteria: []string{"The answer is grounded in project documentation."},
			}},
		}})
		if err != nil {
			t.Fatalf("marshal delegation plan: %v", err)
		}
		return string(raw)
	}
	lastTool := func(req api.Request) (api.Message, bool) {
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "tool" {
				return req.Messages[i], true
			}
		}
		return api.Message{}, false
	}

	parentCalls, researcherCalls := 0, 0
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"mock": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				switch model {
				case "parent-model":
					parentCalls++
					switch parentCalls {
					case 1:
						foundList, foundDelegate := false, false
						for _, tool := range req.Tools {
							switch tool.Function.Name {
							case "list_agents":
								foundList = true
							case "delegate_tasks":
								foundDelegate = true
							}
						}
						if !foundList || !foundDelegate {
							return nil, fmt.Errorf("Parent tools missing list_agents=%v delegate_tasks=%v", foundList, foundDelegate)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("discover-capabilities", "list_agents", map[string]any{}),
						}}, nil
					case 2:
						message, ok := lastTool(req)
						if !ok || message.ToolCallID != "discover-capabilities" {
							return nil, fmt.Errorf("Parent did not receive capability catalog before assignment: %+v", message)
						}
						var catalog []agentCapability
						if err := json.Unmarshal([]byte(message.Content), &catalog); err != nil {
							return nil, fmt.Errorf("decode capability catalog: %w; content=%s", err, message.Content)
						}
						var researcherFound, implementerFound, unavailableFound bool
						for _, item := range catalog {
							switch item.Name {
							case "docs_researcher":
								researcherFound = item.Description == "Find and synthesize project documentation and architecture decisions." &&
									len(item.Tools) == 1 && item.Tools[0].Name == "search_docs" &&
									item.Tools[0].Registered && item.Tools[0].ReadOnly
							case "code_implementer":
								implementerFound = item.Description == "Inspect and modify source code, then run focused tests." &&
									len(item.Tools) == 1 && item.Tools[0].Name == "inspect_code" &&
									item.Tools[0].Registered && item.Tools[0].ReadOnly
							case "offline_researcher":
								unavailableFound = len(item.Tools) == 1 && item.Tools[0].Name == "remote_search" && !item.Tools[0].Registered
							case "parent":
								return nil, fmt.Errorf("capability catalog must not expose the current Parent as a Child")
							}
						}
						if !researcherFound || !implementerFound || !unavailableFound {
							return nil, fmt.Errorf("capability catalog did not expose the expected registered capabilities: %+v", catalog)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("delegate-by-capability", "delegate_tasks", json.RawMessage(planArgs())),
						}}, nil
					case 3:
						message, ok := lastTool(req)
						if !ok || message.ToolCallID != "delegate-by-capability" ||
							!strings.Contains(message.Content, "sandbox policy is documented") {
							return nil, fmt.Errorf("Parent did not receive the selected research result: %+v", message)
						}
						return &api.Response{Model: model, Content: "The documented sandbox policy has been reviewed and summarized."}, nil
					default:
						return nil, fmt.Errorf("unexpected Parent model call %d", parentCalls)
					}
				case "researcher-model":
					researcherCalls++
					if len(req.Messages) == 0 || req.Messages[0].Role != "system" ||
						strings.Contains(req.Messages[0].Content, "Parent responsibilities:") {
						return nil, fmt.Errorf("Child received the Parent-only orchestration policy")
					}
					if len(req.Tools) != 1 || req.Tools[0].Function.Name != "search_docs" {
						return nil, fmt.Errorf("docs_researcher received tools outside its allowlist: %+v", req.Tools)
					}
					if researcherCalls == 1 {
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("search-project-docs", "search_docs", map[string]string{"query": "sandbox policy"}),
						}}, nil
					}
					message, ok := lastTool(req)
					if !ok || message.ToolCallID != "search-project-docs" ||
						!strings.Contains(message.Content, "sandbox policy is documented") {
						return nil, fmt.Errorf("researcher did not receive its scoped search result: %+v", message)
					}
					return &api.Response{Model: model, Content: "The project documentation states the sandbox policy is documented and enforced by the host runtime."}, nil
				default:
					return nil, fmt.Errorf("unexpected model %q", model)
				}
			},
		},
		Keys: map[string][]keypool.KeyEntry{"mock": {{ID: "mock-key", Value: "mock-key"}}},
		Models: map[string]router.ModelSpec{
			"parent-model":      {Provider: "mock", Name: "parent-model"},
			"researcher-model":  {Provider: "mock", Name: "researcher-model"},
			"implementer-model": {Provider: "mock", Name: "implementer-model"},
		},
		Prices: map[string]router.Price{"parent-model": {}, "researcher-model": {}, "implementer-model": {}},
		Routes: map[string][]string{
			"default": {"parent-model"}, "parent": {"parent-model"},
			"docs_researcher": {"researcher-model"}, "code_implementer": {"implementer-model"},
		},
	}); err != nil {
		t.Fatalf("configure Mock Provider router: %v", err)
	}

	app := &App{
		WorkspaceID: "workspace-capability-assignment", WorkspacePath: root,
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath), MaxConcurrentChildren: 1,
		BuildChildTools: func(_ context.Context, _ string, agentName, _ string) (map[string]*api.Tool, error) {
			switch agentName {
			case "docs_researcher":
				scoped := *globalSearch
				scoped.Fn = func(_ context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Query string `json:"query"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					if input.Query != "sandbox policy" {
						return "", fmt.Errorf("unexpected search query %q", input.Query)
					}
					searchInvoked = true
					return "The sandbox policy is documented and enforced by the host runtime.", nil
				}
				return map[string]*api.Tool{"search_docs": &scoped}, nil
			case "code_implementer":
				scoped := *globalInspect
				scoped.Fn = func(context.Context, json.RawMessage) (string, error) {
					return "source inspected", nil
				}
				return map[string]*api.Tool{"inspect_code": &scoped}, nil
			default:
				return nil, fmt.Errorf("unexpected Child Agent %q", agentName)
			}
		},
		Classify: &intent.Classifier{Rules: []intent.Rule{{Keywords: []string{"sandbox policy"}, Tier: intent.Tier3Dynamic}}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := app.RunTask(ctx, "parent", "Find the documented sandbox policy and summarize its constraints.")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != "The documented sandbox policy has been reviewed and summarized." {
		t.Fatalf("unexpected Parent answer: %q", got)
	}
	if parentCalls != 3 || researcherCalls != 2 || !searchInvoked {
		t.Fatalf("model/tool calls parent=%d researcher=%d searchInvoked=%v", parentCalls, researcherCalls, searchInvoked)
	}

	var parentJobID string
	if err := store.DB.QueryRow("SELECT id FROM jobs WHERE task=?", "Find the documented sandbox policy and summarize its constraints.").Scan(&parentJobID); err != nil {
		t.Fatalf("load Parent Job ID: %v", err)
	}
	executions, err := store.ListDelegationExecutions(parentJobID, "delegate-by-capability")
	if err != nil {
		t.Fatalf("load capability-selected delegation: %v", err)
	}
	if len(executions) != 1 || executions[0].Task.Agent != "docs_researcher" ||
		executions[0].Report == nil || executions[0].Report.Status != delegation.ReportCompleted {
		t.Fatalf("Parent did not delegate to the capability-matched registered Agent: %+v", executions)
	}
}
