package loop

import (
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/plugins/llm/router"
)

func TestBuildAgentPassesToolConcurrencyBudget(t *testing.T) {
	host := plugin.NewHost()
	if err := host.Slots.Provide(api.SlotAgentDef, "worker", api.AgentDef{Name: "worker"}); err != nil {
		t.Fatalf("register Agent definition: %v", err)
	}
	app := &App{
		Host:               host,
		Router:             router.New(),
		Gate:               perm.NewGate(perm.PersonalIdentity()),
		MaxConcurrentTools: 2,
	}

	agent, err := app.buildAgent("worker", "session-tool-budget")
	if err != nil {
		t.Fatalf("build Agent: %v", err)
	}
	if agent.MaxConcurrentTools != 2 {
		t.Fatalf("Agent MaxConcurrentTools = %d, want 2", agent.MaxConcurrentTools)
	}
}
