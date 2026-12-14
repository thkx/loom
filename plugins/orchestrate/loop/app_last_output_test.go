package loop

import (
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

func TestLastOutputUsesStableTerminalStepOrder(t *testing.T) {
	first := &dag.Step{ID: "step-a", Output: "alpha"}
	second := &dag.Step{ID: "step-b", Output: "beta"}
	third := &dag.Step{ID: "step-c", Output: "gamma", DependsOn: []string{"step-a"}}

	// These slices model the different map iteration orders that can be used
	// to reconstruct the same durable DAG after a process restart.
	for name, steps := range map[string][]*dag.Step{
		"planner order":    {first, second, third},
		"resume order one": {third, second, first},
		"resume order two": {second, first, third},
	} {
		t.Run(name, func(t *testing.T) {
			got := lastOutput(&dag.DAG{JobID: "job", Steps: steps})
			if want := "beta\n\ngamma"; got != want {
				t.Fatalf("lastOutput() = %q, want %q", got, want)
			}
		})
	}
}
