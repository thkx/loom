package mcptools

import (
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/mcp"
)

func TestWrapToolTreatsExternalMCPOutcomeAsIrreversible(t *testing.T) {
	p := &Pack{}
	tool := p.wrapTool(mcp.Exposed{
		Server:      "billing",
		Tool:        "charge",
		FullName:    "billing__charge",
		Description: "Charge a customer",
	})

	if tool.DefaultAction != api.Confirm || !tool.Declared {
		t.Fatalf("MCP tool approval defaults = (%v, declared=%v), want explicit Confirm", tool.DefaultAction, tool.Declared)
	}
	if !tool.Irreversible {
		t.Fatal("MCP tool must be treated as irreversible because its remote side effects are unknown")
	}
	if tool.Idempotent {
		t.Fatal("MCP tool must not claim idempotency without provider-specific guarantees")
	}
	if tool.ReadOnly {
		t.Fatal("MCP tool must not claim read-only semantics based on untrusted server metadata")
	}
}
