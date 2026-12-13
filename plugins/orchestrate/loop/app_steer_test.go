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
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.Store = store
	if err := store.JobStart("job3", "test durable Steer", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := store.SaveStep("job3", id, "coder", "work", "done", id+"-output", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	d, err := dag.New("job3", []*dag.Step{{ID: "a", Status: dag.Done, Output: "a-output"}, {ID: "b", Status: dag.Done, Output: "b-output", DependsOn: []string{"a"}}})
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
	oldDAG, err := dag.New("replan-steer", []*dag.Step{{ID: "a", Status: dag.Done, Output: "durable output"}})
	if err != nil {
		t.Fatal(err)
	}
	nextDAG, err := dag.New("replan-steer", []*dag.Step{{ID: "a", Status: dag.Done, Output: "durable output"}})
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
	d, err := dag.New("steer-before-replan", []*dag.Step{{ID: "a", Status: dag.Failed, Error: "old failure"}})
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
