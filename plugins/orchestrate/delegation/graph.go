package delegation

import (
	"fmt"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

// ValidateGraph checks the dependency graph after the contract's local shape
// validation. The DAG package is the canonical owner of missing-node and cycle
// detection; this adapter keeps the persisted delegation contract independent
// from scheduler internals while ensuring invalid graphs are rejected before
// child jobs are materialized.
func ValidateGraph(plan Plan, maxTasks int) error {
	if err := plan.Validate(maxTasks); err != nil {
		return fmt.Errorf("validate delegation contract: %w", err)
	}

	steps := make([]*dag.Step, 0, len(plan.Tasks))
	for _, task := range plan.Tasks {
		steps = append(steps, &dag.Step{
			ID:        task.ID,
			Agent:     task.Agent,
			Input:     task.Objective,
			DependsOn: append([]string(nil), task.DependsOn...),
		})
	}
	if _, err := dag.New("delegation-plan-validation", steps); err != nil {
		return fmt.Errorf("validate delegation dependency graph: %w", err)
	}
	return nil
}
