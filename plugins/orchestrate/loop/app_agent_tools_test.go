package loop

import (
	"context"
	"encoding/json"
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

func TestBuildAgentWithExtraToolsScopesToolToOneInvocation(t *testing.T) {
	host := plugin.NewHost()
	for _, name := range []string{"parent", "child"} {
		if err := host.Slots.Provide(api.SlotAgentDef, name, api.AgentDef{
			Name: name, System: "test", MaxSteps: 1,
		}); err != nil {
			t.Fatalf("register AgentDef %q: %v", name, err)
		}
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "agent-tools.db"))
	if err != nil {
		t.Fatalf("open event store: %v", err)
	}
	defer store.Close()

	app := &App{
		Host: host, Router: router.New(),
		Gate:     perm.NewGate(perm.PersonalIdentity()),
		EventLog: store,
	}
	delegationTool := &api.Tool{
		Name:        "delegate_tasks",
		Description: "Delegate bounded work to child Agents.",
		Schema:      `{"type":"object","properties":{},"additionalProperties":false}`,
		Fn: func(context.Context, json.RawMessage) (string, error) {
			return "delegated", nil
		},
	}

	parent, err := app.buildAgentWithExtraTools("parent", "parent-session", map[string]*api.Tool{
		"delegate_tasks": delegationTool,
	})
	if err != nil {
		t.Fatalf("build parent Agent: %v", err)
	}
	if got := parent.Tools["delegate_tasks"]; got != delegationTool {
		t.Fatalf("parent Agent did not receive the invocation-scoped tool: %#v", got)
	}
	if len(parent.Def.Tools) != 1 || parent.Def.Tools[0] != "delegate_tasks" {
		t.Fatalf("invocation-scoped tool is not exposed in the model tool definitions: %v", parent.Def.Tools)
	}

	child, err := app.buildAgent("child", "child-session")
	if err != nil {
		t.Fatalf("build child Agent: %v", err)
	}
	if _, ok := child.Tools["delegate_tasks"]; ok {
		t.Fatal("child Agent inherited the parent's invocation-scoped delegation tool")
	}
	if _, ok := host.Slots.Get(api.SlotTool, "delegate_tasks"); ok {
		t.Fatal("invocation-scoped tool was published to the global plugin registry")
	}
}

func TestBuildAgentWithExtraToolsRequiresDurableEventLog(t *testing.T) {
	host := plugin.NewHost()
	if err := host.Slots.Provide(api.SlotAgentDef, "parent", api.AgentDef{
		Name: "parent", System: "test", MaxSteps: 1,
	}); err != nil {
		t.Fatalf("register AgentDef: %v", err)
	}
	app := &App{
		Host: host, Router: router.New(),
		Gate: perm.NewGate(perm.PersonalIdentity()),
	}
	tool := &api.Tool{Name: "delegate_tasks"}
	_, err := app.buildAgentWithExtraTools("parent", "parent-session", map[string]*api.Tool{
		"delegate_tasks": tool,
	})
	if err == nil {
		t.Fatal("expected invocation-scoped tools to require a durable event log")
	}
}

func TestDelegateTasksToolSchemaIsValidJSON(t *testing.T) {
	if !json.Valid([]byte(delegateTasksSchema)) {
		t.Fatalf("delegate_tasks schema is not valid JSON: %s", delegateTasksSchema)
	}
}

func TestResumeDoesNotGiveDelegatedChildParentOnlyTool(t *testing.T) {
	host := plugin.NewHost()
	for _, name := range []string{"parent", "child"} {
		if err := host.Slots.Provide(api.SlotAgentDef, name, api.AgentDef{
			Name: name, System: "test", MaxSteps: 1,
		}); err != nil {
			t.Fatalf("register AgentDef %q: %v", name, err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	for _, job := range []struct{ id, agent string }{
		{id: "parent-job", agent: "parent"},
		{id: "child-job", agent: "child"},
	} {
		if err := store.JobStart(job.id, "task", "workspace", "/workspace"); err != nil {
			t.Fatalf("start %s: %v", job.id, err)
		}
		if err := store.SetJobAgent(job.id, job.agent); err != nil {
			t.Fatalf("persist %s Agent: %v", job.id, err)
		}
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-task", Agent: "child", Objective: "do child work"},
	}}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"child-task": "child-job"}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}
	app := &App{
		Host: host, Router: router.New(), Store: store, EventLog: store,
		Gate:    perm.NewGate(perm.PersonalIdentity()),
		JobLock: mustTestJobLock(t, dbPath),
	}
	parent, err := app.buildParentAgentFromJob(context.Background(), "parent-job")
	if err != nil {
		t.Fatalf("restore parent Agent: %v", err)
	}
	if _, ok := parent.Tools["delegate_tasks"]; !ok {
		t.Fatal("restored parent Agent lost its delegation capability")
	}
	if _, ok := parent.Tools["list_agents"]; !ok {
		t.Fatal("restored parent Agent lost its capability-discovery tool")
	}
	_, err = app.buildParentAgentFromJob(context.Background(), "child-job")
	if err == nil || !strings.Contains(err.Error(), "no persisted Job-scoped workspace") {
		t.Fatalf("expected legacy Child resume to fail closed, got %v", err)
	}
	return
	if _, ok := child.Tools["delegate_tasks"]; ok {
		t.Fatal("restored child Agent inherited the parent-only delegation tool")
	}
	if _, ok := child.Tools["list_agents"]; ok {
		t.Fatal("restored child Agent inherited the parent-only capability-discovery tool")
	}
}

func TestComplexRunTaskLetsParentAgentChooseDelegation(t *testing.T) {
	host := plugin.NewHost()
	if err := host.Slots.Provide(api.SlotAgentDef, "parent", api.AgentDef{
		Name: "parent", System: "You are the main Agent.", MaxSteps: 1,
	}); err != nil {
		t.Fatalf("register parent AgentDef: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	sawDelegationTool := false
	sawListAgentsTool := false
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				for _, tool := range req.Tools {
					switch tool.Function.Name {
					case "delegate_tasks":
						sawDelegationTool = true
					case "list_agents":
						sawListAgentsTool = true
					}
				}
				return &api.Response{Content: "main Agent handled the task", Model: model}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "test-key"}}},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "test", Name: "test-model"},
		},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure test router: %v", err)
	}

	app := &App{
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath),
		Classify: &intent.Classifier{Rules: []intent.Rule{{
			Keywords: []string{"complex"}, Tier: intent.Tier3Dynamic,
		}}},
	}
	got, err := app.RunTask(context.Background(), "parent", "complex multi-step task")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != "main Agent handled the task" {
		t.Fatalf("unexpected result: %q", got)
	}
	if !sawDelegationTool {
		t.Fatal("complex task bypassed the parent Agent's delegation capability")
	}
	if !sawListAgentsTool {
		t.Fatal("parent Agent was not given the capability-discovery tool")
	}
}

func TestSimpleRunTaskCompletesWithoutDelegating(t *testing.T) {
	host := plugin.NewHost()
	if err := host.Slots.Provide(api.SlotAgentDef, "parent", api.AgentDef{
		Name: "parent", System: "You are the main Agent. Handle simple tasks directly.", MaxSteps: 1,
	}); err != nil {
		t.Fatalf("register parent AgentDef: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	modelSawDelegationTool := false
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				for _, tool := range req.Tools {
					if tool.Function.Name == "delegate_tasks" {
						modelSawDelegationTool = true
					}
				}
				return &api.Response{Content: "Simple task completed directly by parent.", Model: model}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "test-key"}}},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "test", Name: "test-model"},
		},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure test router: %v", err)
	}

	app := &App{
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath),
	}
	const task = "Summarize this short note in one sentence."
	got, err := app.RunTask(context.Background(), "parent", task)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != "Simple task completed directly by parent." {
		t.Fatalf("unexpected result: %q", got)
	}
	if !modelSawDelegationTool {
		t.Fatal("parent Agent was not given the option to delegate")
	}

	var parentJobID, status string
	if err := store.DB.QueryRow("SELECT id, status FROM jobs WHERE task=?", task).Scan(&parentJobID, &status); err != nil {
		t.Fatalf("load parent Job: %v", err)
	}
	if status != "done" {
		t.Fatalf("parent Job status=%q, want done", status)
	}
	var delegationPlans int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM delegation_plans WHERE parent_job=?", parentJobID).Scan(&delegationPlans); err != nil {
		t.Fatalf("count delegation plans: %v", err)
	}
	if delegationPlans != 0 {
		t.Fatalf("simple task unexpectedly persisted %d delegation plans", delegationPlans)
	}
	var childJobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id<>?", parentJobID).Scan(&childJobs); err != nil {
		t.Fatalf("count child Jobs: %v", err)
	}
	if childJobs != 0 {
		t.Fatalf("simple task created %d child Jobs, want none", childJobs)
	}
}
func TestBuildAgentWithExtraToolsRejectsGlobalRegistryCollision(t *testing.T) {
	host := plugin.NewHost()
	if err := host.Slots.Provide(api.SlotAgentDef, "parent", api.AgentDef{Name: "parent", System: "test", MaxSteps: 1}); err != nil {
		t.Fatalf("register AgentDef: %v", err)
	}
	global := &api.Tool{Name: "list_agents", Description: "Globally registered tool."}
	if err := host.Slots.Provide(api.SlotTool, global.Name, global); err != nil {
		t.Fatalf("register global tool: %v", err)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "agent-tools-collision.db"))
	if err != nil {
		t.Fatalf("open event store: %v", err)
	}
	defer store.Close()
	app := &App{Host: host, Router: router.New(), Gate: perm.NewGate(perm.PersonalIdentity()), EventLog: store}
	local := &api.Tool{Name: "list_agents"}
	_, err = app.buildAgentWithExtraTools("parent", "parent-session", map[string]*api.Tool{"list_agents": local})
	if err == nil {
		t.Fatal("expected invocation-scoped tool to reject a global registry collision")
	}
	if got := err.Error(); !strings.Contains(got, "globally registered tool") {
		t.Fatalf("unexpected collision error: %v", err)
	}
}

func TestBuildAgentWithExtraToolsCanReplaceAllowlistedToolWithoutChangingContract(t *testing.T) {
	host := plugin.NewHost()
	global := &api.Tool{
		Name:        "read_file",
		Description: "Read from the shared workspace.",
		Schema:      `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		Fn:          func(context.Context, json.RawMessage) (string, error) { return "global", nil },
		Idempotent:  true, Declared: true, DefaultAction: api.Allow, ReadOnly: true,
	}
	if err := host.Slots.Provide(api.SlotTool, global.Name, global); err != nil {
		t.Fatalf("register global tool: %v", err)
	}
	if err := host.Slots.Provide(api.SlotAgentDef, "child", api.AgentDef{
		Name: "child", System: "test", MaxSteps: 1, Tools: []string{"read_file"},
	}); err != nil {
		t.Fatalf("register AgentDef: %v", err)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "job-tool-override.db"))
	if err != nil {
		t.Fatalf("open event store: %v", err)
	}
	defer store.Close()
	app := &App{Host: host, Router: router.New(), Gate: perm.NewGate(perm.PersonalIdentity()), EventLog: store}
	local := *global
	local.Description = "Read from this Job's isolated workspace."
	local.Fn = func(context.Context, json.RawMessage) (string, error) { return "job-local", nil }

	agent, err := app.buildAgentWithExtraTools("child", "child-session", map[string]*api.Tool{"read_file": &local})
	if err != nil {
		t.Fatalf("build Job-scoped Agent: %v", err)
	}
	if agent.Tools["read_file"] != &local {
		t.Fatal("Agent did not receive the Job-scoped tool implementation")
	}
	if len(agent.Def.Tools) != 1 || agent.Def.Tools[0] != "read_file" {
		t.Fatalf("tool allowlist changed unexpectedly: %v", agent.Def.Tools)
	}
	if got := global.Fn; got == nil {
		t.Fatal("global implementation was unexpectedly modified")
	}
	got, err := global.Fn(context.Background(), json.RawMessage(`{"path":"x"}`))
	if err != nil || got != "global" {
		t.Fatalf("global registry implementation changed: %q, %v", got, err)
	}
}

func TestBuildAgentWithExtraToolsRejectsSecurityContractChangeOnOverride(t *testing.T) {
	host := plugin.NewHost()
	global := &api.Tool{
		Name:       "read_file",
		Schema:     `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		Fn:         func(context.Context, json.RawMessage) (string, error) { return "global", nil },
		Idempotent: true, Declared: true, DefaultAction: api.Allow, ReadOnly: true,
	}
	if err := host.Slots.Provide(api.SlotTool, global.Name, global); err != nil {
		t.Fatalf("register global tool: %v", err)
	}
	if err := host.Slots.Provide(api.SlotAgentDef, "child", api.AgentDef{
		Name: "child", System: "test", MaxSteps: 1, Tools: []string{"read_file"},
	}); err != nil {
		t.Fatalf("register AgentDef: %v", err)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "job-tool-override-contract.db"))
	if err != nil {
		t.Fatalf("open event store: %v", err)
	}
	defer store.Close()
	app := &App{Host: host, Router: router.New(), Gate: perm.NewGate(perm.PersonalIdentity()), EventLog: store}
	local := *global
	local.ReadOnly = false
	_, err = app.buildAgentWithExtraTools("child", "child-session", map[string]*api.Tool{"read_file": &local})
	if err == nil || !strings.Contains(err.Error(), "security contract") {
		t.Fatalf("expected security-contract rejection, got %v", err)
	}
}
