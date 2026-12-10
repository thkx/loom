package loop

import (
	"context"
	"testing"

	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/dag"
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
