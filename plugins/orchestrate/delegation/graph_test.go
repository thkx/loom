package delegation

import (
	"strings"
	"testing"
)

func TestValidateGraphAcceptsDependencies(t *testing.T) {
	plan := Plan{
		Version: ContractVersion,
		Tasks: []Task{
			{ID: "research", Agent: "researcher", Objective: "Collect evidence."},
			{ID: "review", Agent: "reviewer", Objective: "Check evidence.", DependsOn: []string{"research"}},
		},
	}
	if err := ValidateGraph(plan, 2); err != nil {
		t.Fatalf("valid dependency graph rejected: %v", err)
	}
}

func TestValidateGraphRejectsCyclesBeforeExecution(t *testing.T) {
	plan := Plan{
		Version: ContractVersion,
		Tasks: []Task{
			{ID: "research", Agent: "researcher", Objective: "Collect evidence.", DependsOn: []string{"review"}},
			{ID: "review", Agent: "reviewer", Objective: "Check evidence.", DependsOn: []string{"research"}},
		},
	}
	err := ValidateGraph(plan, 2)
	if err == nil || !strings.Contains(err.Error(), "DAG 存在环") {
		t.Fatalf("expected dependency cycle to be rejected, got %v", err)
	}
}

func TestValidateGraphAppliesTaskLimitBeforeGraphConstruction(t *testing.T) {
	plan := Plan{
		Version: ContractVersion,
		Tasks: []Task{
			{ID: "one", Agent: "worker", Objective: "One."},
			{ID: "two", Agent: "worker", Objective: "Two."},
		},
	}
	err := ValidateGraph(plan, 1)
	if err == nil || !strings.Contains(err.Error(), "limit is 1") {
		t.Fatalf("expected task limit to be enforced, got %v", err)
	}
}
