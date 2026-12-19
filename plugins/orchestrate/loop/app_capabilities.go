package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/plugin"
)

type agentCapability struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Tools       []toolCapability `json:"tools"`
}

type toolCapability struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Registered     bool   `json:"registered"`
	ActionDeclared bool   `json:"action_declared"`
	DeclaredAction string `json:"declared_action,omitempty"`
	ReadOnly       bool   `json:"read_only"`
	Idempotent     bool   `json:"idempotent"`
	Irreversible   bool   `json:"irreversible"`
}

// newListAgentsTool gives only the top-level Agent a read-only view of the
// registered Agent catalog and each Agent's allowlisted tools. It exposes
// capability metadata, never tool implementations or plugin internals.
func newListAgentsTool(host *plugin.Host, parentAgentName string) *api.Tool {
	return &api.Tool{
		Name:          "list_agents",
		Description:   "List registered Agents and their declared tool capabilities. The declared_action is metadata only, not effective authorization; the permission gate evaluates each invocation. Call this before delegation to choose an Agent based on its registered capabilities.",
		Schema:        `{"type":"object","additionalProperties":false}`,
		Idempotent:    true,
		DefaultAction: api.Allow,
		Declared:      true,
		ReadOnly:      true,
		Fn: func(_ context.Context, _ json.RawMessage) (string, error) {
			if host == nil || host.Slots == nil {
				return "", fmt.Errorf("Agent registry is unavailable")
			}

			agentEntries := host.Slots.All(api.SlotAgentDef)
			toolEntries := host.Slots.All(api.SlotTool)
			agents := make([]agentCapability, 0, len(agentEntries))
			for name, raw := range agentEntries {
				if name == parentAgentName {
					continue
				}
				def, ok := raw.(api.AgentDef)
				if !ok {
					return "", fmt.Errorf("registered Agent %q has an invalid definition type", name)
				}
				entry := agentCapability{
					Name:        def.Name,
					Description: def.Description,
					Tools:       make([]toolCapability, 0, len(def.Tools)),
				}
				for _, toolName := range def.Tools {
					capability := toolCapability{Name: toolName}
					rawTool, exists := toolEntries[toolName]
					if exists {
						tool, ok := rawTool.(*api.Tool)
						if !ok || tool == nil {
							return "", fmt.Errorf("registered tool %q has an invalid definition type", toolName)
						}
						capability.Description = tool.Description
						capability.Registered = true
						capability.ActionDeclared = tool.Declared
						capability.ReadOnly = tool.ReadOnly
						capability.Idempotent = tool.Idempotent
						capability.Irreversible = tool.Irreversible
						capability.DeclaredAction = toolActionName(tool)
					}
					entry.Tools = append(entry.Tools, capability)
				}
				sort.Slice(entry.Tools, func(i, j int) bool {
					return entry.Tools[i].Name < entry.Tools[j].Name
				})
				agents = append(agents, entry)
			}
			sort.Slice(agents, func(i, j int) bool {
				return agents[i].Name < agents[j].Name
			})

			encoded, err := json.Marshal(agents)
			if err != nil {
				return "", fmt.Errorf("encode Agent capability catalog: %w", err)
			}
			return string(encoded), nil
		},
	}
}

func toolActionName(tool *api.Tool) string {
	if !tool.Declared {
		return ""
	}
	switch tool.DefaultAction {
	case api.Allow:
		return "allow"
	case api.Confirm:
		return "confirm"
	case api.Deny:
		return "deny"
	default:
		return "confirm"
	}
}
