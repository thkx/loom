package loop

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// TestBuildAgentRegistersReadOnlyFlagForPlanMode verifies the full wiring chain: a
// tool declared ReadOnly in its api.Tool struct must still be runnable under Plan
// Mode after buildAgent registers it with the Gate -- this is the integration-level
// check for the fix described in docs/PLAN_MODE.md (Plan Mode must classify by tool
// capability, not blanket-deny every tool).
func TestBuildAgentRegistersReadOnlyFlagForPlanMode(t *testing.T) {
	host := plugin.NewHost()
	readTool := &api.Tool{
		Name: "read_only_tool", Declared: true, DefaultAction: api.Allow, ReadOnly: true,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) { return "ok", nil },
	}
	writeTool := &api.Tool{
		Name: "write_tool", Declared: true, DefaultAction: api.Allow, // ReadOnly left false (zero value)
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) { return "wrote", nil },
	}
	if err := host.Slots.Provide(api.SlotTool, readTool.Name, readTool); err != nil {
		t.Fatalf("Provide read_only_tool failed: %v", err)
	}
	if err := host.Slots.Provide(api.SlotTool, writeTool.Name, writeTool); err != nil {
		t.Fatalf("Provide write_tool failed: %v", err)
	}
	def := api.AgentDef{Name: "agent", System: "sys", MaxSteps: 5, Tools: []string{"read_only_tool", "write_tool"}}
	if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
		t.Fatalf("Provide agent def failed: %v", err)
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "plan-mode.db"))
	if err != nil {
		t.Fatalf("open event store: %v", err)
	}
	defer store.Close()

	gate := perm.NewGate(perm.PersonalIdentity())
	app := &App{Host: host, Gate: gate, EventLog: store}

	if _, err := app.buildAgent("agent", "job-1"); err != nil {
		t.Fatalf("buildAgent failed: %v", err)
	}

	gate.SetMode(perm.ModePlan)

	if act, _ := gate.Decide("read_only_tool", nil); act != api.Allow {
		t.Errorf("expected read_only_tool to be Allowed under Plan Mode, got %v", act)
	}
	if act, _ := gate.Decide("write_tool", nil); act != api.Deny {
		t.Errorf("expected write_tool (not declared ReadOnly) to be Denied under Plan Mode, got %v", act)
	}
}
