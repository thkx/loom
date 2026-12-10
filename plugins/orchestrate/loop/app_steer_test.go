package loop

import (
	"context"
	"testing"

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
	d, err := dag.New("job3", []*dag.Step{{ID: "a"}, {ID: "b", DependsOn: []string{"a"}}})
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
	d, err := dag.New("job4", []*dag.Step{{ID: "a"}})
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
