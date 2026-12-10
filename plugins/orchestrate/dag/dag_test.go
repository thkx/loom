package dag

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/session"
)

func TestNewDetectsCycle(t *testing.T) {
	_, err := New("job1", []*Step{
		{ID: "a", DependsOn: []string{"b"}},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err == nil {
		t.Fatal("expected cycle to be detected, got nil error")
	}
}

func TestNewDetectsMissingDependency(t *testing.T) {
	_, err := New("job1", []*Step{
		{ID: "a", DependsOn: []string{"nonexistent"}},
	})
	if err == nil {
		t.Fatal("expected missing dependency error, got nil")
	}
}

func TestNewDetectsDuplicateID(t *testing.T) {
	_, err := New("job1", []*Step{
		{ID: "a"},
		{ID: "a"},
	})
	if err == nil {
		t.Fatal("expected duplicate id error, got nil")
	}
}

func TestNewValidDAG(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "c", DependsOn: []string{"a", "b"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(d.Steps) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(d.Steps))
	}
	// Status defaults to Pending when not set explicitly.
	for _, s := range d.Steps {
		if s.Status != Pending {
			t.Errorf("step %s: expected default status Pending, got %s", s.ID, s.Status)
		}
	}
}

func TestReadyOnlyReturnsStepsWithSatisfiedDeps(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "c", DependsOn: []string{"b"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ready := d.Ready()
	if len(ready) != 1 || ready[0].ID != "a" {
		t.Fatalf("expected only [a] to be ready, got %v", stepIDs(ready))
	}

	d.SetDone("a", "")
	ready = d.Ready()
	if len(ready) != 1 || ready[0].ID != "b" {
		t.Fatalf("expected only [b] to be ready after a is done, got %v", stepIDs(ready))
	}
}

func TestDownstreamIncludesTransitiveDependents(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "c", DependsOn: []string{"b"}},
		{ID: "d", DependsOn: []string{"a"}}, // sibling branch, not downstream of b/c
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	down := stepIDs(d.Downstream("a"))
	want := map[string]bool{"b": true, "c": true, "d": true}
	if len(down) != len(want) {
		t.Fatalf("expected downstream of a to be %v, got %v", want, down)
	}
	for _, id := range down {
		if !want[id] {
			t.Errorf("unexpected step %s in downstream of a", id)
		}
	}
	// Downstream of b should only include c, not d (sibling) or a (ancestor).
	downB := stepIDs(d.Downstream("b"))
	if len(downB) != 1 || downB[0] != "c" {
		t.Fatalf("expected downstream of b to be [c], got %v", downB)
	}
}

func TestResetClearsStepAndDownstream(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d.SetDone("a", "a-output")
	d.SetDone("b", "b-output")

	d.Reset("a")
	aState, _ := d.State("a")
	if aState.Status != Pending || aState.Output != "" {
		t.Errorf("expected a reset to Pending with empty output, got status=%s output=%q", aState.Status, aState.Output)
	}
	bState, _ := d.State("b")
	if bState.Status != Pending || bState.Output != "" {
		t.Errorf("expected downstream b to also reset, got status=%s output=%q", bState.Status, bState.Output)
	}
}

func TestResetRejectsRunningAffectedStepAtomically(t *testing.T) {
	d, err := New("job-reset-running", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	d.SetDone("a", "a-output")
	d.SetRunning("b")
	if err := d.Reset("a"); err == nil {
		t.Fatal("expected reset to reject while a downstream step is running")
	}
	a, _ := d.State("a")
	b, _ := d.State("b")
	if a.Status != Done || a.Output != "a-output" || b.Status != Running {
		t.Fatalf("rejected reset partially mutated DAG: a=%+v b=%+v", a, b)
	}
	if err := d.Reset("missing"); err == nil {
		t.Fatal("expected unknown step to be rejected")
	}
}

func TestTrySetRunningRevalidatesPendingDependencies(t *testing.T) {
	d, err := New("job-claim", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	if d.TrySetRunning("b") {
		t.Fatal("step with incomplete dependency must not be claimed")
	}
	d.SetDone("a", "result")
	if !d.TrySetRunning("b") {
		t.Fatal("step with completed dependency should be claimed")
	}
	if d.TrySetRunning("b") {
		t.Fatal("already-running step must not be claimed twice")
	}
}

func stepIDs(steps []*Step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.ID
	}
	return out
}

// fakeRunner is a minimal AgentRunner for Executor tests: records calls and
// returns either a canned output or an error based on the step's agent name.
type fakeRunner struct {
	fail bool
}

func (f fakeRunner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	if f.fail {
		return "", errors.New("fake failure")
	}
	return "ok:" + input, nil
}

func TestExecutorRunCompletesAllSteps(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a", Agent: "ok"},
		{ID: "b", Agent: "ok", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": fakeRunner{}}}
	failed, err := exec.Run(context.Background(), d)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if failed != nil {
		t.Fatalf("expected no failed step, got %v", failed.ID)
	}
	if !d.Done() {
		t.Fatal("expected DAG to be done")
	}
	bState, _ := d.State("b")
	if bState.Output == "" {
		t.Error("expected step b to have output set")
	}
}

func TestExecutorRunReportsFailure(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a", Agent: "bad"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"bad": fakeRunner{fail: true}}}
	failed, err := exec.Run(context.Background(), d)
	if err == nil {
		t.Fatal("expected an error from failed step")
	}
	if failed == nil || failed.ID != "a" {
		t.Fatalf("expected failed step 'a', got %v", failed)
	}
}

func TestExecutorRunUnknownAgentFails(t *testing.T) {
	d, err := New("job1", []*Step{
		{ID: "a", Agent: "missing"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{}}
	failed, err := exec.Run(context.Background(), d)
	if err == nil {
		t.Fatal("expected an error for unknown agent")
	}
	if failed == nil || failed.ID != "a" {
		t.Fatalf("expected failed step 'a', got %v", failed)
	}
}

func TestSetRunningSetDoneSetFailedTransitions(t *testing.T) {
	d, err := New("job1", []*Step{{ID: "a"}, {ID: "b"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d.SetRunning("a")
	st, ok := d.State("a")
	if !ok || st.Status != Running {
		t.Fatalf("expected a to be Running, got %+v ok=%v", st, ok)
	}
	d.SetDone("a", "result")
	st, _ = d.State("a")
	if st.Status != Done || st.Output != "result" || st.Error != "" {
		t.Errorf("expected a to be Done with output set and error cleared, got %+v", st)
	}
	d.SetFailed("b", "boom")
	st, _ = d.State("b")
	if st.Status != Failed || st.Error != "boom" {
		t.Errorf("expected b to be Failed with error set, got %+v", st)
	}
}

func TestStateUnknownStepReturnsFalse(t *testing.T) {
	d, err := New("job1", []*Step{{ID: "a"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := d.State("nonexistent"); ok {
		t.Error("expected ok=false for a step that does not exist")
	}
}

// slowRunner introduces a tiny delay so that, without proper locking in DAG,
// concurrent Ready()/Done()/Failed() calls from the test's polling goroutine
// are very likely to race with runOne's writes to Status/Output/Error.
// Run this test with `go test -race` to verify the DAG's internal locking
// actually prevents a data race (see dag.go package comment).
type slowRunner struct{ delay time.Duration }

func (r slowRunner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	time.Sleep(r.delay)
	return "done:" + input, nil
}

func TestExecutorRunConcurrentStepsNoDataRace(t *testing.T) {
	// A wide independent batch (no DependsOn among them) so Executor.Run fires many
	// goroutines into runOne at once, while this test also polls DAG state concurrently
	// from the main goroutine -- exactly the pattern the package comment describes.
	var steps []*Step
	agents := map[string]AgentRunner{"slow": slowRunner{delay: 2 * time.Millisecond}}
	for i := 0; i < 20; i++ {
		steps = append(steps, &Step{ID: fmt.Sprintf("s%d", i), Agent: "slow"})
	}
	d, err := New("job1", steps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Poll DAG read methods concurrently with Executor.Run's writes, to exercise the
	// exact race pattern the package comment warns about.
	stopPolling := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopPolling:
				return
			default:
				d.Ready()
				d.Done()
				d.Failed()
			}
		}
	}()

	exec := &Executor{Agents: agents}
	failed, err := exec.Run(context.Background(), d)
	close(stopPolling)
	wg.Wait()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if failed != nil {
		t.Fatalf("expected no failed step, got %v", failed.ID)
	}
	if !d.Done() {
		t.Fatal("expected DAG to be done")
	}
}

type generationTestSaver struct {
	rows map[string]StepRow
}

func (s *generationTestSaver) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	if s.rows == nil {
		s.rows = map[string]StepRow{}
	}
	s.rows[id] = StepRow{Agent: agent, Input: input, Status: status, Output: output, Error: errMsg, DependsOn: dependsOn}
	return nil
}

func (s *generationTestSaver) LoadSteps(job string) (map[string]StepRow, error) {
	out := make(map[string]StepRow, len(s.rows))
	for id, row := range s.rows {
		out[id] = row
	}
	return out, nil
}

func (s *generationTestSaver) SavePlan(job string, steps []PlanStep) error {
	if s.rows == nil {
		s.rows = map[string]StepRow{}
	}
	for _, step := range steps {
		if _, exists := s.rows[step.ID]; !exists {
			s.rows[step.ID] = StepRow{Agent: step.Agent, Input: step.Input, Status: string(Pending), Generation: 7}
		}
	}
	return nil
}

func TestPersistPlanAppliesDurableGenerationBeforeExecution(t *testing.T) {
	d, err := New("generation-sync-job", []*Step{{ID: "retry", Agent: "worker"}})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	saver := &generationTestSaver{}
	exec := &Executor{Saver: saver}
	if err := exec.persistPlan(d); err != nil {
		t.Fatalf("persist plan: %v", err)
	}
	step, _ := d.Get("retry")
	if step.Generation != 7 {
		t.Fatalf("in-memory generation = %d, want durable generation 7", step.Generation)
	}
}
