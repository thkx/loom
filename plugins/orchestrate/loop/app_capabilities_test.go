package loop

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/plugin"
)

func TestListAgentsToolReturnsSortedAllowlistedCapabilities(t *testing.T) {
	host := plugin.NewHost()
	tools := []*api.Tool{
		{
			Name: "read_file", Description: "Read a workspace file.",
			Idempotent: true, DefaultAction: api.Allow, Declared: true, ReadOnly: true,
		},
		{
			Name: "run_command", Description: "Run a workspace command.",
			DefaultAction: api.Confirm, Declared: true,
		},
		{
			Name: "unused_global_tool", Description: "Not assigned to an Agent.",
			DefaultAction: api.Allow, Declared: true, ReadOnly: true,
		},
		{
			Name: "legacy_tool", Description: "Tool without an explicit action declaration.",
			DefaultAction: api.Allow,
		},
	}
	for _, tool := range tools {
		if err := host.Slots.Provide(api.SlotTool, tool.Name, tool); err != nil {
			t.Fatalf("register tool %q: %v", tool.Name, err)
		}
	}
	defs := []api.AgentDef{
		{Name: "researcher", Description: "Research the web.", Tools: []string{"web_search"}},
		{Name: "coordinator", Description: "Top-level coordinator.", Tools: []string{"read_file"}},
		{Name: "coder", Description: "Work with source code.", Tools: []string{"run_command", "read_file", "missing_tool", "legacy_tool"}},
	}
	for _, def := range defs {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register Agent %q: %v", def.Name, err)
		}
	}

	tool := newListAgentsTool(host, "coordinator")
	if !tool.ReadOnly || !tool.Idempotent || tool.DefaultAction != api.Allow || !tool.Declared {
		t.Fatalf("list_agents must be an explicitly read-only, allowed, idempotent tool: %+v", tool)
	}
	raw, err := tool.Fn(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list agent capabilities: %v", err)
	}
	var got []agentCapability
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode capability catalog: %v; output=%s", err, raw)
	}
	if len(got) != 2 || got[0].Name != "coder" || got[1].Name != "researcher" {
		t.Fatalf("child Agents are not complete and sorted or parent was not excluded: %+v", got)
	}
	if len(got[0].Tools) != 4 {
		t.Fatalf("coder tool allowlist length = %d, want 3: %+v", len(got[0].Tools), got[0].Tools)
	}
	if got[0].Tools[0].Name != "legacy_tool" || !got[0].Tools[0].Registered || got[0].Tools[0].ActionDeclared || got[0].Tools[0].DeclaredAction != "" {
		t.Fatalf("undeclared action must not be presented as a declared action: %+v", got[0].Tools[0])
	}
	if got[0].Tools[1].Name != "missing_tool" || got[0].Tools[1].Registered || got[0].Tools[1].ActionDeclared || got[0].Tools[1].DeclaredAction != "" {
		t.Fatalf("missing tool should be visible as unregistered: %+v", got[0].Tools[1])
	}
	if got[0].Tools[2].Name != "read_file" || !got[0].Tools[2].Registered || !got[0].Tools[2].ActionDeclared ||
		!got[0].Tools[2].ReadOnly || !got[0].Tools[2].Idempotent || got[0].Tools[2].DeclaredAction != "allow" {
		t.Fatalf("read_file metadata was not preserved: %+v", got[0].Tools[2])
	}
	if got[0].Tools[3].Name != "run_command" || !got[0].Tools[3].ActionDeclared || got[0].Tools[3].DeclaredAction != "confirm" ||
		got[0].Tools[3].ReadOnly {
		t.Fatalf("run_command metadata was not preserved: %+v", got[0].Tools[3])
	}
	if len(got[1].Tools) != 1 || got[1].Tools[0].Name != "web_search" || got[1].Tools[0].Registered {
		t.Fatalf("researcher allowlist should remain scoped and report missing registration: %+v", got[1])
	}
}

func TestListAgentsToolRejectsMissingRegistry(t *testing.T) {
	tool := newListAgentsTool(nil, "")
	if _, err := tool.Fn(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected missing registry error")
	}
}
