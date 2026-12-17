package dag

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"
)

func TestRapidGeneratedDAGInvariants(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 20).Draw(t, "step_count")
		steps := make([]*Step, n)
		ids := make([]string, n)
		dependencies := make([][]string, n)

		// Every generated graph contains a chain, while optional edges add
		// branches and joins without introducing a cycle.
		for i := 0; i < n; i++ {
			ids[i] = fmt.Sprintf("step-%d", i)
			if i > 0 {
				dependencies[i] = append(dependencies[i], ids[i-1])
			}
			for j := 0; j < i-1; j++ {
				if rapid.Bool().Draw(t, fmt.Sprintf("edge_%d_%d", i, j)) {
					dependencies[i] = append(dependencies[i], ids[j])
				}
			}
			steps[i] = &Step{ID: ids[i], DependsOn: append([]string(nil), dependencies[i]...)}
		}

		d, err := New("rapid-job", steps)
		if err != nil {
			t.Fatalf("valid generated DAG rejected: %v; dependencies=%v", err, dependencies)
		}

		// The mandatory chain makes exactly the next step ready after each
		// topological completion, even when extra edges create joins.
		for i := 0; i < n; i++ {
			ready := d.Ready()
			if len(ready) != 1 || ready[0].ID != ids[i] {
				t.Fatalf("ready at topological position %d = %v, want [%s]", i, stepIDs(ready), ids[i])
			}
			d.SetDone(ids[i], "result")
		}
		if !d.Done() {
			t.Fatal("DAG did not become Done after every step completed topologically")
		}

		target := rapid.IntRange(0, n-1).Draw(t, "downstream_target")
		want := map[int]bool{target: true}
		queue := []int{target}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			for child := 0; child < n; child++ {
				if want[child] {
					continue
				}
				for _, dep := range dependencies[child] {
					if dep == ids[current] {
						want[child] = true
						queue = append(queue, child)
						break
					}
				}
			}
		}

		gotDownstream := d.Downstream(ids[target])
		got := make(map[int]bool, len(gotDownstream))
		for _, step := range gotDownstream {
			for i, id := range ids {
				if step.ID == id {
					got[i] = true
					break
				}
			}
		}
		for i := 0; i < n; i++ {
			if got[i] != (want[i] && i != target) {
				t.Fatalf("Downstream(%s) membership for %s = %t, want %t; deps=%v",
					ids[target], ids[i], got[i], want[i] && i != target, dependencies)
			}
		}

		// Reset must clear exactly the target and its transitive descendants.
		d.Reset(ids[target])
		for i, id := range ids {
			state, ok := d.State(id)
			if !ok {
				t.Fatalf("step %s disappeared from DAG", id)
			}
			expected := Done
			if want[i] {
				expected = Pending
			}
			if state.Status != expected {
				t.Fatalf("state after Reset(%s) for %s = %s, want %s; deps=%v",
					ids[target], id, state.Status, expected, dependencies)
			}
		}

		// Adding a back-edge from the root to the last node closes the
		// mandatory chain into a cycle (including the one-node self-cycle).
		cyclic := make([]*Step, n)
		for i, step := range steps {
			copyStep := *step
			copyStep.DependsOn = append([]string(nil), step.DependsOn...)
			cyclic[i] = &copyStep
		}
		cyclic[0].DependsOn = append(cyclic[0].DependsOn, ids[n-1])
		if _, err := New("rapid-cycle-job", cyclic); err == nil {
			t.Fatalf("cycle accepted after adding back-edge; dependencies=%v", dependencies)
		}

		// A single dangling edge must always be rejected.
		dangling := make([]*Step, n)
		for i, step := range steps {
			copyStep := *step
			copyStep.DependsOn = append([]string(nil), step.DependsOn...)
			dangling[i] = &copyStep
		}
		dangling[target].DependsOn = append(dangling[target].DependsOn, "missing-step")
		if _, err := New("rapid-missing-job", dangling); err == nil {
			t.Fatalf("missing dependency accepted for %s", ids[target])
		}
	})
}
