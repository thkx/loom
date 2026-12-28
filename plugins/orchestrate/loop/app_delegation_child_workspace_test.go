package loop

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestBuildParentAgentFromJobRestoresDelegatedChildWorkspaceTools(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("parent-job", "parent task", "workspace", "/parent/workspace"); err != nil {
		t.Fatalf("start Parent Job: %v", err)
	}
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks:   []delegation.Task{{ID: "work", Agent: "worker", Objective: "work in isolation"}},
	}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"work": "child-job"}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "work"); err != nil || !created {
		t.Fatalf("create Child Job: created=%v err=%v", created, err)
	}
	if err := store.SetJobAgent("child-job", "worker"); err != nil {
		t.Fatalf("persist Child Agent: %v", err)
	}
	if err := store.SetJobExecutionPath("child-job", "/durable/children/child-job/workspace"); err != nil {
		t.Fatalf("persist Child execution path: %v", err)
	}

	host := plugin.NewHost()
	globalTool := &api.Tool{
		Name: "read_file", Description: "Read a file in the assigned workspace.",
		Schema:   `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`,
		ReadOnly: true, Idempotent: true, DefaultAction: api.Allow, Declared: true,
		Fn: func(context.Context, json.RawMessage) (string, error) { return "global", nil },
	}
	if err := host.Slots.Provide(api.SlotTool, globalTool.Name, globalTool); err != nil {
		t.Fatalf("register global tool: %v", err)
	}
	if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{
		Name: "worker", System: "You are a focused worker.", Tools: []string{"read_file"},
	}); err != nil {
		t.Fatalf("register Child Agent: %v", err)
	}

	var factoryCalls int
	scopedTool := *globalTool
	scopedTool.Fn = func(context.Context, json.RawMessage) (string, error) { return "child", nil }
	app := &App{
		Host: host, Store: store, EventLog: store, Gate: perm.NewGate(perm.PersonalIdentity()),
		BuildChildTools: func(_ context.Context, jobID, agentName, parentRoot string) (map[string]*api.Tool, error) {
			factoryCalls++
			if jobID != "child-job" || agentName != "worker" || parentRoot != "/parent/workspace" {
				t.Fatalf("BuildChildTools args = (%q, %q, %q)", jobID, agentName, parentRoot)
			}
			return map[string]*api.Tool{"read_file": &scopedTool}, nil
		},
	}

	agent, err := app.buildParentAgentFromJob(context.Background(), "child-job")
	if err != nil {
		t.Fatalf("restore Child Agent: %v", err)
	}
	if factoryCalls != 1 {
		t.Fatalf("BuildChildTools calls = %d, want 1", factoryCalls)
	}
	if agent.Tools["read_file"] != &scopedTool {
		t.Fatal("resumed Child Agent did not receive the Job-scoped tool implementation")
	}
}

func TestBuildChildAgentFromJobRejectsMissingPersistedExecutionPath(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "child task", "workspace", "/parent/workspace"); err != nil {
		t.Fatalf("start Child Job: %v", err)
	}

	called := false
	app := &App{
		Store: store,
		BuildChildTools: func(context.Context, string, string, string) (map[string]*api.Tool, error) {
			called = true
			return nil, nil
		},
	}
	if _, err := app.buildChildAgentFromJob(context.Background(), "child-job", "worker"); err == nil {
		t.Fatal("Child resume without persisted execution path unexpectedly succeeded")
	}
	if called {
		t.Fatal("Child tool factory ran without a persisted execution path")
	}
}
