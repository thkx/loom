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

		// Edges only point from a lower index to a higher index, so every
		// generated graph is acyclic while still allowing parallel branches.
		for i := 0; i < n; i++ {
			ids[i] = fmt.Sprintf("step-%d", i)
			for j := 0; j < i; j++ {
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

		// Complete nodes in their generated topological order. At every
		// boundary, compare Ready against an independent dependency check;
		// this exercises both parallel-ready sets and blocked joins.
		done := make([]bool, n)
		for completed := 0; completed < n; completed++ {
			wantReady := make(map[string]bool)
			for i, id := range ids {
				if done[i] {
					continue
				}
				ready := true
				for _, dep := range dependencies[i] {
					for depIndex, depID := range ids {
						if depID == dep && !done[depIndex] {
							ready = false
							break
						}
					}
					if !ready {
						break
					}
				}
				if ready {
					wantReady[id] = true
				}
			}

			gotReady := make(map[string]bool)
			for _, step := range d.Ready() {
				gotReady[step.ID] = true
			}
			if len(gotReady) != len(wantReady) {
				t.Fatalf("Ready set size after %d completions = %v, want %v; deps=%v",
					completed, gotReady, wantReady, dependencies)
			}
			for id := range wantReady {
				if !gotReady[id] {
					t.Fatalf("Ready omitted %s after %d completions; got=%v want=%v deps=%v",
						id, completed, gotReady, wantReady, dependencies)
				}
			}

			// Index order is a valid topological order because edges only
			// point backward. The next node must therefore be ready.
			if !wantReady[ids[completed]] {
				t.Fatalf("generated topological step %s was not ready; deps=%v", ids[completed], dependencies)
			}
			d.SetDone(ids[completed], "result")
			done[completed] = true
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

		// Adding a reverse edge for an existing edge must create a cycle.
		// If the generated graph has no edges, use a self-cycle instead.
		cyclic := make([]*Step, n)
		for i, step := range steps {
			copyStep := *step
			copyStep.DependsOn = append([]string(nil), step.DependsOn...)
			cyclic[i] = &copyStep
		}
		cycleAdded := false
		for child := 0; child < n && !cycleAdded; child++ {
			if len(dependencies[child]) == 0 {
				continue
			}
			parentID := dependencies[child][0]
			for parent := 0; parent < n; parent++ {
				if ids[parent] == parentID {
					cyclic[parent].DependsOn = append(cyclic[parent].DependsOn, ids[child])
					cycleAdded = true
					break
				}
			}
		}
		if !cycleAdded {
			cyclic[target].DependsOn = append(cyclic[target].DependsOn, ids[target])
		}
		if _, err := New("rapid-cycle-job", cyclic); err == nil {
			t.Fatalf("cycle accepted after adding a cycle edge; dependencies=%v", dependencies)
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
