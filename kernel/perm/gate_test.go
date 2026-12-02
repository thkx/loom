package perm

import (
	"encoding/json"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestDecidePlanModeAllowsDeclaredReadOnlyTool(t *testing.T) {
	// This replaces the old (and, per the user's architectural critique, wrong)
	// expectation that Plan Mode blanket-denies every tool. A tool that has
	// genuinely declared itself ReadOnly (e.g. read_file) must still work under
	// Plan Mode -- otherwise Plan Mode is "nothing works" instead of "read and plan
	// only" (see kernel/perm.Gate.Decide and api.Tool.ReadOnly for the full rationale).
	g := NewGate(PersonalIdentity())
	g.RegisterOwner("read_file", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	g.RegisterReadOnly("read_file", true)
	g.SetMode(ModePlan)

	act, _ := g.Decide("read_file", nil)
	if act != api.Allow {
		t.Fatalf("expected a declared ReadOnly tool to be Allowed under Plan Mode, got %v", act)
	}
}

func TestDecidePlanModeDeniesToolsNotDeclaredReadOnly(t *testing.T) {
	// The other half of the same fix: a tool that is Allow in normal mode (because
	// it doesn't need user confirmation day-to-day) but was never declared ReadOnly
	// must still be denied under Plan Mode -- this is the exact put_fact scenario
	// (plugins/pack/research): DefaultAction: Allow but it writes to shared state.
	g := NewGate(PersonalIdentity())
	g.RegisterOwner("put_fact", func(string, json.RawMessage) (api.Action, string) {
		return api.Allow, ""
	})
	// Deliberately NOT calling RegisterReadOnly("put_fact", true) here.
	g.SetMode(ModePlan)

	act, _ := g.Decide("put_fact", nil)
	if act != api.Deny {
		t.Fatalf("expected a tool not declared ReadOnly to still be denied under Plan Mode "+
			"even if its owner policy says Allow, got %v", act)
	}
}

func TestDecidePlanModeDeniesUnregisteredTool(t *testing.T) {
	// A tool with no owner AND no ReadOnly registration at all must default to Deny
	// under Plan Mode -- "unknown capability" is treated as "has side effects",
	// the same conservative default as DefaultAction's "undeclared means Confirm".
	g := NewGate(PersonalIdentity())
	g.SetMode(ModePlan)

	act, _ := g.Decide("totally_unknown_tool", nil)
	if act != api.Deny {
		t.Fatalf("expected an unregistered tool to be denied under Plan Mode, got %v", act)
	}
}

func TestDecideReadOnlyFlagHasNoEffectOutsidePlanMode(t *testing.T) {
	// ReadOnly is purely a Plan Mode signal -- it must not change behavior in
	// ModeNormal (the owner's own policy is still what decides there).
	g := NewGate(PersonalIdentity())
	g.RegisterOwner("write_file", func(string, json.RawMessage) (api.Action, string) {
		return api.Confirm, "needs confirmation as usual"
	})
	g.RegisterReadOnly("write_file", false)

	act, reason := g.Decide("write_file", nil)
	if act != api.Confirm {
		t.Fatalf("expected normal-mode owner policy (Confirm) to apply unchanged, got %v", act)
	}
	if reason != "needs confirmation as usual" {
		t.Errorf("expected the owner's reason to be preserved, got %q", reason)
	}
}

func TestDecideUnregisteredToolDefaultsToConfirmUnderPersonalIdentity(t *testing.T) {
	g := NewGate(PersonalIdentity())

	act, reason := g.Decide("mystery_tool", nil)
	if act != api.Confirm {
		t.Fatalf("expected Confirm for an unregistered tool, got %v", act)
	}
	if reason == "" {
		t.Error("expected a non-empty reason explaining why confirmation is needed")
	}
}

func TestDecideUnregisteredToolMentionsRBACUnderTeamIdentity(t *testing.T) {
	// This is the behavior docs/TEAM_PROFILE.md 第3.1节 set out to make real:
	// ApprovalScope == "rbac" must change what Decide actually produces, not just
	// sit as an unread struct field (see kernel/perm 包注释 and IdentityScope history).
	g := NewGate(IdentityScope{AuthMode: "password", ApprovalScope: "rbac"})

	act, reason := g.Decide("mystery_tool", nil)
	if act != api.Confirm {
		t.Fatalf("expected Confirm (rbac does not deny by itself), got %v", act)
	}
	if reason == "" {
		t.Fatal("expected a non-empty reason")
	}
	if !containsRole(reason) {
		t.Errorf("expected the rbac-mode reason to mention a role requirement, got %q", reason)
	}
}

func TestDecideRegisteredOwnerReasonIsNotOverriddenByRBAC(t *testing.T) {
	// The rbac wording only applies to tools with NO declared owner (见 gate.go 里
	// `if owner == nil && ...` 的边界条件) -- a tool that already has its own
	// Confirm-with-reason must keep that reason untouched.
	g := NewGate(IdentityScope{AuthMode: "password", ApprovalScope: "rbac"})
	g.RegisterOwner("write_file", func(string, json.RawMessage) (api.Action, string) {
		return api.Confirm, "write_file 包自己声明的默认策略"
	})

	act, reason := g.Decide("write_file", nil)
	if act != api.Confirm {
		t.Fatalf("expected Confirm, got %v", act)
	}
	if reason != "write_file 包自己声明的默认策略" {
		t.Errorf("expected the tool's own declared reason to be preserved untouched, got %q", reason)
	}
}

func TestDecideSelfApprovalScopeKeepsOriginalUnregisteredReason(t *testing.T) {
	// ApprovalScope == "self" (personal profile's default) must behave exactly like
	// before this change -- no rbac wording leaking into personal profile's reason.
	g := NewGate(IdentityScope{AuthMode: "none", ApprovalScope: "self"})

	_, reason := g.Decide("mystery_tool", nil)
	if containsRole(reason) {
		t.Errorf("personal (self) profile must not mention roles, got %q", reason)
	}
}

func TestDecideTightenCanEscalateButNotDowngradeRBACReason(t *testing.T) {
	g := NewGate(IdentityScope{AuthMode: "password", ApprovalScope: "rbac"})
	g.RegisterTighten(func(string, json.RawMessage) (api.Action, string) {
		return api.Deny, "另一个插件的收紧规则"
	})

	act, reason := g.Decide("mystery_tool", nil)
	if act != api.Deny {
		t.Fatalf("a Tighten policy returning Deny must win over the rbac Confirm, got %v", act)
	}
	if reason != "另一个插件的收紧规则" {
		t.Errorf("expected the escalating Tighten policy's reason to win, got %q", reason)
	}
}

func TestIdentityRoundTrip(t *testing.T) {
	want := IdentityScope{AuthMode: "oauth", ApprovalScope: "rbac"}
	g := NewGate(want)
	if got := g.Identity(); got != want {
		t.Errorf("Identity() = %+v, want %+v", got, want)
	}
}

// containsRole is a small helper avoiding a hard-coded substring match in every test
// (keeps the assertion resilient to minor wording tweaks while still requiring that
// the reason actually talks about roles/approval scope, not just any non-empty string).
func containsRole(reason string) bool {
	for _, kw := range []string{"角色", "role"} {
		if len(reason) >= len(kw) && indexOf(reason, kw) >= 0 {
			return true
		}
	}
	return false
}

func indexOf(s, sub string) int {
	n, m := len(s), len(sub)
	if m == 0 {
		return 0
	}
	for i := 0; i+m <= n; i++ {
		if s[i:i+m] == sub {
			return i
		}
	}
	return -1
}
