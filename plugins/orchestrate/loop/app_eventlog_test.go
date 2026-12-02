package loop

import (
	"context"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
)

// memEventBackend is a minimal in-memory eventlog.Backend for testing App.buildAgent's
// EventLog wiring without a real sqlite database.
type memEventBackend struct {
	rows map[string][]eventlog.Row
}

func newMemEventBackend() *memEventBackend {
	return &memEventBackend{rows: map[string][]eventlog.Row{}}
}

func (b *memEventBackend) AppendEvent(e eventlog.Row) error {
	b.rows[e.SessionID] = append(b.rows[e.SessionID], e)
	return nil
}

func (b *memEventBackend) LoadEvents(sessionID string) ([]eventlog.Row, error) {
	return b.rows[sessionID], nil
}

func newAppWithAgent(t *testing.T, agentName string, backend eventlog.Backend) *App {
	t.Helper()
	host := plugin.NewHost()
	def := api.AgentDef{Name: agentName, System: "sys", MaxSteps: 5}
	if err := host.Slots.Provide(api.SlotAgentDef, agentName, def); err != nil {
		t.Fatalf("Provide failed: %v", err)
	}
	return &App{
		Host:     host,
		Gate:     perm.NewGate(perm.PersonalIdentity()),
		EventLog: backend,
	}
}

func TestBuildAgentWiresLoggerWhenEventLogSet(t *testing.T) {
	backend := newMemEventBackend()
	app := newAppWithAgent(t, "general", backend)

	ag, err := app.buildAgent("general", "job-1")
	if err != nil {
		t.Fatalf("buildAgent failed: %v", err)
	}
	if ag.Log == nil {
		t.Fatal("expected buildAgent to set Agent.Log when App.EventLog is non-nil")
	}

	// Drive the agent through one no-tool-call run and confirm events actually land
	// in the backend under the sessionID passed to buildAgent.
	ag.Call = func(ctx context.Context, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "done", Model: "m"}, nil
	}
	if _, err := ag.Run(context.Background(), nil, "hello"); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(backend.rows["job-1"]) == 0 {
		t.Error("expected at least one event to be recorded under session ID job-1")
	}
}

func TestBuildAgentLeavesLoggerNilWhenEventLogUnset(t *testing.T) {
	app := newAppWithAgent(t, "general", nil)

	ag, err := app.buildAgent("general", "job-2")
	if err != nil {
		t.Fatalf("buildAgent failed: %v", err)
	}
	if ag.Log != nil {
		t.Error("expected Agent.Log to stay nil when App.EventLog is nil (unchanged behavior)")
	}
}
