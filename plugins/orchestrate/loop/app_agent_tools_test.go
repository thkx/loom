package loop

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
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
	store, err := sqlite.Open(":memory:")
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
		Gate: perm.NewGate(perm.PersonalIdentity()),
	}
	parent, err := app.buildParentAgentFromJob("parent-job")
	if err != nil {
		t.Fatalf("restore parent Agent: %v", err)
	}
	if _, ok := parent.Tools["delegate_tasks"]; !ok {
		t.Fatal("restored parent Agent lost its delegation capability")
	}
	child, err := app.buildParentAgentFromJob("child-job")
	if err != nil {
		t.Fatalf("restore child Agent: %v", err)
	}
	if _, ok := child.Tools["delegate_tasks"]; ok {
		t.Fatal("restored child Agent inherited the parent-only delegation tool")
	}
}
