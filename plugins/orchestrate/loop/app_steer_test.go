package loop

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func newTestAppWithSession() (*App, *session.Registry) {
	sess := session.NewRegistry()
	return &App{Sess: sess}, sess
}

func TestSteerTier1JobRoutesToInbox(t *testing.T) {
	app, sess := newTestAppWithSession()
	_, s := sess.Start(context.Background(), "job1")
	defer sess.Done("job1")

	if err := app.Steer("job1", SteerOptions{Text: "please add tests"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	in, ok := s.Poll()
	if !ok {
		t.Fatal("expected the Steer text to land in the session's Inbox")
	}
	if in.Mode != session.Steer || in.Text != "please add tests" {
		t.Errorf("unexpected inbox input: %+v", in)
	}
}

func TestSteerRejectsMixedStepAndInputOptions(t *testing.T) {
	app, _ := newTestAppWithSession()
	for _, opts := range []SteerOptions{
		{Step: "step-a", Text: "also send this"},
		{Step: "step-a", Interrupt: true},
	} {
		if err := app.Steer("job-mixed", opts); err == nil {
			t.Fatalf("expected mixed Step and input options to be rejected: %+v", opts)
		}
	}
}

func TestSteerTier1JobWithStepIsRejected(t *testing.T) {
	app, sess := newTestAppWithSession()
	sess.Start(context.Background(), "job1")
	defer sess.Done("job1")

	err := app.Steer("job1", SteerOptions{Step: "some-step"})
	if err == nil {
		t.Fatal("expected an error: job1 is not a DAG task, so -step should be rejected")
	}
}

func TestSteerDAGJobRequiresStep(t *testing.T) {
	app, _ := newTestAppWithSession()
	d, err := dag.New("job2", []*dag.Step{{ID: "a"}, {ID: "b", DependsOn: []string{"a"}}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	app.trackDAG("job2", d)
	defer app.untrackDAG("job2")

	// This is the bug this unification fixes: previously, calling the Tier1-style Steer
	// (plain text, no -step) against a DAG job would succeed silently -- the text went
	// into a top-level Inbox that nothing ever polled. Now it must be a clear error.
	err = app.Steer("job2", SteerOptions{Text: "just some text, no step"})
	if err == nil {
		t.Fatal("expected an error: a DAG job without -step must not silently succeed")
	}
}

func TestSteerDAGJobWithStepResetsIt(t *testing.T) {
	app, _ := newTestAppWithSession()
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.Store = store
	if err := store.JobStart("job3", "test durable Steer", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job3", "a", "coder", "work", "done", "a-output", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job3", "b", "coder", "work", "done", "b-output", "", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	d, err := dag.New("job3", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Done, Output: "a-output"}, {ID: "b", Agent: "coder", Input: "work", Status: dag.Done, Output: "b-output", DependsOn: []string{"a"}}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d.SetDone("a", "a-output")
	d.SetDone("b", "b-output")
	app.trackDAG("job3", d)
	defer app.untrackDAG("job3")

	if err := app.Steer("job3", SteerOptions{Step: "a"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	stA, _ := d.State("a")
	stB, _ := d.State("b")
	if stA.Status != dag.Pending || stB.Status != dag.Pending {
		t.Errorf("expected step a and its downstream b to be reset to Pending, got a=%s b=%s", stA.Status, stB.Status)
	}
	if stA.Generation != 1 || stB.Generation != 1 {
		t.Errorf("expected durable generations to advance to 1, got a=%d b=%d", stA.Generation, stB.Generation)
	}
	rows, err := store.LoadSteps("job3")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if rows[id].Generation != 1 || rows[id].Status != string(dag.Pending) || rows[id].Output != "" {
			t.Errorf("durable Step %s was not reset: %+v", id, rows[id])
		}
	}
}

func TestSteerDAGRejectsResetWhenAffectedStepIsRunning(t *testing.T) {
	app, _ := newTestAppWithSession()
	d, err := dag.New("job-steer-running", []*dag.Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	d.SetDone("a", "completed")
	d.SetRunning("b")
	app.trackDAG("job-steer-running", d)
	defer app.untrackDAG("job-steer-running")

	if err := app.Steer("job-steer-running", SteerOptions{Step: "a"}); err == nil {
		t.Fatal("expected reset to reject while an affected downstream step is running")
	}
	aState, _ := d.State("a")
	bState, _ := d.State("b")
	if aState.Status != dag.Done || bState.Status != dag.Running {
		t.Fatalf("rejected reset changed DAG state: a=%s b=%s", aState.Status, bState.Status)
	}
}

func TestSteerDAGPersistsResetAtomically(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	const jobID = "job-steer-persist"
	if err := store.JobStart(jobID, "task", "", ""); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.SaveStep(jobID, "a", "coder", "A", "done", "a-output", "", nil); err != nil {
		t.Fatalf("save a: %v", err)
	}
	if err := store.SaveStep(jobID, "b", "tester", "B", "done", "b-output", "", []string{"a"}); err != nil {
		t.Fatalf("save b: %v", err)
	}
	d, err := dag.New(jobID, []*dag.Step{
		{ID: "a", Agent: "coder", Input: "A"},
		{ID: "b", Agent: "tester", Input: "B", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	d.SetDone("a", "a-output")
	d.SetDone("b", "b-output")
	app := &App{Store: store}
	app.trackDAG(jobID, d)
	defer app.untrackDAG(jobID)

	if err := app.Steer(jobID, SteerOptions{Step: "a"}); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	rows, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load steps: %v", err)
	}
	for _, id := range []string{"a", "b"} {
		if got := rows[id].Status; got != string(dag.Pending) {
			t.Fatalf("persisted step %s status = %q, want pending", id, got)
		}
		if rows[id].Generation != 1 {
			t.Fatalf("persisted step %s generation = %d, want 1", id, rows[id].Generation)
		}
		if rows[id].Output != "" || rows[id].Error != "" {
			t.Fatalf("persisted step %s retained stale output/error: %+v", id, rows[id])
		}
		state, _ := d.State(id)
		if state.Status != dag.Pending || state.Output != "" {
			t.Fatalf("in-memory step %s was not reset: %+v", id, state)
		}
		step, _ := d.Get(id)
		if step.Generation != 1 {
			t.Fatalf("in-memory step %s generation = %d, want 1", id, step.Generation)
		}
	}
}

func TestSteerDAGPersistenceFailureRollsBackMemoryAndDatabase(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	const jobID = "job-steer-rollback"
	if err := store.JobStart(jobID, "task", "", ""); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.SaveStep(jobID, "a", "coder", "A", "done", "a-output", "", nil); err != nil {
		t.Fatalf("save a: %v", err)
	}
	// Deliberately make the persisted definition disagree with the in-memory DAG.
	if err := store.SaveStep(jobID, "b", "different-agent", "B", "done", "b-output", "", []string{"a"}); err != nil {
		t.Fatalf("save b: %v", err)
	}
	d, err := dag.New(jobID, []*dag.Step{
		{ID: "a", Agent: "coder", Input: "A"},
		{ID: "b", Agent: "tester", Input: "B", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	d.SetDone("a", "a-output")
	d.SetDone("b", "b-output")
	app := &App{Store: store}
	app.trackDAG(jobID, d)
	defer app.untrackDAG(jobID)

	if err := app.Steer(jobID, SteerOptions{Step: "a"}); err == nil {
		t.Fatal("expected Steer to fail when persisted step definition differs")
	}
	rows, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load steps: %v", err)
	}
	if rows["a"].Status != string(dag.Done) || rows["a"].Output != "a-output" {
		t.Fatalf("database reset was not rolled back atomically: %+v", rows["a"])
	}
	for _, id := range []string{"a", "b"} {
		state, _ := d.State(id)
		if state.Status != dag.Done {
			t.Fatalf("failed persistence mutated in-memory step %s: %+v", id, state)
		}
	}
}

func TestSteerDAGCompatibilityWrapper(t *testing.T) {
	app, _ := newTestAppWithSession()
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.Store = store
	if err := store.JobStart("job4", "test compatibility Steer", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job4", "a", "coder", "work", "done", "x", "", nil); err != nil {
		t.Fatal(err)
	}
	d, err := dag.New("job4", []*dag.Step{{ID: "a", Agent: "coder", Input: "work"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d.SetDone("a", "x")
	app.trackDAG("job4", d)
	defer app.untrackDAG("job4")

	// SteerDAG is kept as a thin wrapper around the unified Steer -- verify it still works.
	if err := app.SteerDAG("job4", "a"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	st, _ := d.State("a")
	if st.Status != dag.Pending {
		t.Errorf("expected SteerDAG to reset step a, got status=%s", st.Status)
	}
}

func TestSteerInterruptCancelsContext(t *testing.T) {
	app, sess := newTestAppWithSession()
	ctx, _ := sess.Start(context.Background(), "job5")
	defer sess.Done("job5")

	if err := app.Steer("job5", SteerOptions{Interrupt: true, Text: "stop"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	select {
	case <-ctx.Done():
		// expected: Interrupt mode cancels the session's context
	default:
		t.Error("expected Interrupt to cancel the session context")
	}
}

func TestSteerUnknownJobReturnsError(t *testing.T) {
	app, _ := newTestAppWithSession()
	if err := app.Steer("nonexistent-job", SteerOptions{Text: "x"}); err == nil {
		t.Fatal("expected an error for a job that was never started and is not a tracked DAG")
	}
}

func TestDagForAfterUntrack(t *testing.T) {
	app, _ := newTestAppWithSession()
	d, err := dag.New("job6", []*dag.Step{{ID: "a"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	app.trackDAG("job6", d)
	if _, ok := app.dagFor("job6"); !ok {
		t.Fatal("expected job6 to be tracked as a DAG")
	}
	app.untrackDAG("job6")
	if _, ok := app.dagFor("job6"); ok {
		t.Error("expected job6 to no longer be tracked as a DAG after untrackDAG")
	}
}

func TestSteerTargetsPublishedReplanAndRejectsDuringTransition(t *testing.T) {
	app, _ := newTestAppWithSession()
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.Store = store
	if err := store.JobStart("replan-steer", "test replan Steer registry", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("replan-steer", "a", "coder", "work", "done", "durable output", "", nil); err != nil {
		t.Fatal(err)
	}
	oldDAG, err := dag.New("replan-steer", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Done, Output: "durable output"}})
	if err != nil {
		t.Fatal(err)
	}
	nextDAG, err := dag.New("replan-steer", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Done, Output: "durable output"}})
	if err != nil {
		t.Fatal(err)
	}
	app.trackDAGForPreparation("replan-steer", oldDAG)
	if err := app.Steer("replan-steer", SteerOptions{Step: "a"}); err == nil {
		t.Fatal("Steer should be rejected while the initial plan is being prepared")
	}
	if err := app.finishDAGReplan("replan-steer", oldDAG, oldDAG, true); err != nil {
		t.Fatalf("publish initial DAG: %v", err)
	}

	oldDAG.SetFailed("a", "simulated failure")
	if err := store.SaveStep("replan-steer", "a", "coder", "work", "failed", "", "simulated failure", nil); err != nil {
		t.Fatal(err)
	}
	failed := oldDAG.Failed()
	tracked, err := app.beginDAGReplan("replan-steer", oldDAG, failed)
	if err != nil || !tracked {
		t.Fatalf("beginDAGReplan = (%t, %v), want (true, nil)", tracked, err)
	}
	if err := app.Steer("replan-steer", SteerOptions{Step: "a"}); err == nil {
		t.Fatal("Steer should be rejected while the replacement DAG is being planned")
	}
	if err := app.finishDAGReplan("replan-steer", oldDAG, nextDAG, tracked); err != nil {
		t.Fatalf("publish replanned DAG: %v", err)
	}

	published, ok := app.dagFor("replan-steer")
	if !ok || published != nextDAG {
		t.Fatal("running DAG registry did not publish the replacement DAG")
	}
	if err := app.Steer("replan-steer", SteerOptions{Step: "a"}); err != nil {
		t.Fatalf("Steer against the replacement DAG: %v", err)
	}
	oldState, _ := oldDAG.State("a")
	newState, _ := nextDAG.State("a")
	if oldState.Generation != 0 || oldState.Status != dag.Failed {
		t.Fatalf("old DAG was unexpectedly mutated: %+v", oldState)
	}
	if newState.Generation != 1 || newState.Status != dag.Pending {
		t.Fatalf("replacement DAG was not reset: %+v", newState)
	}
	rows, err := store.LoadSteps("replan-steer")
	if err != nil {
		t.Fatal(err)
	}
	if rows["a"].Generation != 1 || rows["a"].Status != string(dag.Pending) {
		t.Fatalf("durable replacement Step was not reset: %+v", rows["a"])
	}
}

func TestBeginDAGReplanDetectsSteerThatWonFirst(t *testing.T) {
	app, _ := newTestAppWithSession()
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.Store = store
	if err := store.JobStart("steer-before-replan", "test Steer wins before replan", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("steer-before-replan", "a", "coder", "work", "failed", "", "old failure", nil); err != nil {
		t.Fatal(err)
	}
	d, err := dag.New("steer-before-replan", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Failed, Error: "old failure"}})
	if err != nil {
		t.Fatal(err)
	}
	app.trackDAG("steer-before-replan", d)
	failed := d.Failed()

	if err := app.Steer("steer-before-replan", SteerOptions{Step: "a"}); err != nil {
		t.Fatalf("Steer before replan: %v", err)
	}
	tracked, err := app.beginDAGReplan("steer-before-replan", d, failed)
	if tracked || err != errDAGReplanSuperseded {
		t.Fatalf("beginDAGReplan = (%t, %v), want superseded", tracked, err)
	}
	state, _ := d.State("a")
	if state.Status != dag.Pending || state.Generation != 1 {
		t.Fatalf("Steer state was not preserved: %+v", state)
	}
	if app.replanningDAGs["steer-before-replan"] {
		t.Fatal("superseded replan unexpectedly marked the DAG as transitioning")
	}
}

type blockingSteerAgent struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockingSteerAgent) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	close(r.started)
	<-r.release
	return "completed:" + input, nil
}

func TestSteerRejectsWhileAgentCallIsInFlight(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("blocked-steer", "test in-flight Steer", "", ""); err != nil {
		t.Fatal(err)
	}

	d, err := dag.New("blocked-steer", []*dag.Step{{ID: "a", Agent: "blocking", Input: "work"}})
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store}
	app.trackDAG("blocked-steer", d)
	defer app.untrackDAG("blocked-steer")

	runner := &blockingSteerAgent{started: make(chan struct{}), release: make(chan struct{})}
	exec := &dag.Executor{Agents: map[string]dag.AgentRunner{"blocking": runner}, Saver: store}
	runDone := make(chan error, 1)
	go func() {
		_, runErr := exec.Run(context.Background(), d)
		runDone <- runErr
	}()

	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("Agent call did not reach its deterministic blocking point")
	}

	if err := app.Steer("blocked-steer", SteerOptions{Step: "a"}); err == nil {
		t.Fatal("Steer must reject a reset while the old Agent call is still in flight")
	} else if !strings.Contains(err.Error(), "is running") {
		t.Fatalf("Steer rejected for an unexpected reason: %v", err)
	}
	state, _ := d.State("a")
	if state.Status != dag.Running || state.Generation != 0 {
		t.Fatalf("rejected Steer changed in-memory execution: %+v", state)
	}
	rows, err := store.LoadSteps("blocked-steer")
	if err != nil {
		t.Fatal(err)
	}
	if rows["a"].Status != string(dag.Pending) || rows["a"].Generation != 0 {
		t.Fatalf("rejected Steer changed durable pre-execution state: %+v", rows["a"])
	}

	close(runner.release)
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("original Agent execution failed after release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("original Agent execution did not finish after release")
	}
	state, _ = d.State("a")
	if state.Status != dag.Done || state.Generation != 0 {
		t.Fatalf("original generation did not complete cleanly: %+v", state)
	}
}
