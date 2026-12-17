package dag

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// failingSaver is a StepSaver whose SaveStep always fails -- used to reproduce and
// verify the fix for the bug reported by the user: a SaveStep failure after a
// successful agent run must not leave the step marked Done in memory while the
// persisted row stays stale.
type failingSaver struct {
	mu    sync.Mutex
	calls []string // records "<id>:<status>" for every SaveStep call, for assertions
}

func (s *failingSaver) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	s.mu.Lock()
	s.calls = append(s.calls, id+":"+status)
	s.mu.Unlock()
	return errors.New("simulated disk full")
}

func (s *failingSaver) LoadSteps(job string) (map[string]StepRow, error) {
	return nil, nil
}

func TestRunOneDowngradesToFailedWhenSaveStepFailsAfterSuccess(t *testing.T) {
	// This is the exact scenario reported: SaveStep's error was previously discarded,
	// so a step whose agent succeeded but whose persistence failed would stay Done in
	// memory forever, while the database kept a stale row -- memory and durable state
	// diverge, and the job could complete "successfully" with corrupted resume data.
	d, err := New("job1", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	saver := &failingSaver{}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": fakeRunner{}}, Saver: saver}

	exec.runOne(context.Background(), d, d.Steps[0])

	st, ok := d.State("a")
	if !ok {
		t.Fatal("expected step a to exist")
	}
	if st.Status != Failed {
		t.Fatalf("expected the step to be downgraded to Failed when SaveStep fails after a "+
			"successful run, got status=%s", st.Status)
	}
	if st.Error == "" {
		t.Error("expected a non-empty Error explaining the save failure")
	}
}

func TestRunOneReportsSaveErrorViaCallback(t *testing.T) {
	d, err := New("job2", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	saver := &failingSaver{}
	var reported []string
	exec := &Executor{
		Agents: map[string]AgentRunner{"ok": fakeRunner{}},
		Saver:  saver,
		OnSaveError: func(job, stepID string, err error) {
			reported = append(reported, job+"/"+stepID+": "+err.Error())
		},
	}

	exec.runOne(context.Background(), d, d.Steps[0])

	if len(reported) == 0 {
		t.Fatal("expected OnSaveError to be called at least once when SaveStep fails")
	}
}

func TestRunOneStillAttemptsToPersistTheDowngradedFailure(t *testing.T) {
	// After the first SaveStep (for the success) fails, runOne must still try to save
	// the downgraded Failed status -- "persistence is broken" is not a reason to give
	// up on trying, even if that second attempt also fails with the same backend.
	d, err := New("job3", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	saver := &failingSaver{}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": fakeRunner{}}, Saver: saver}

	exec.runOne(context.Background(), d, d.Steps[0])

	saver.mu.Lock()
	calls := append([]string(nil), saver.calls...)
	saver.mu.Unlock()

	if len(calls) < 2 {
		t.Fatalf("expected at least 2 SaveStep calls (the original Done attempt and the "+
			"downgrade-to-Failed attempt), got %d: %v", len(calls), calls)
	}
	if calls[0] != "a:done" {
		t.Errorf("expected the first SaveStep call to be for the Done status, got %q", calls[0])
	}
	if calls[1] != "a:failed" {
		t.Errorf("expected the second SaveStep call to be the downgrade to Failed, got %q", calls[1])
	}
}

func TestRunOneSucceedsNormallyWhenSaveStepSucceeds(t *testing.T) {
	// Regression guard: the fix must not change behavior on the happy path.
	d, err := New("job4", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": fakeRunner{}}, Saver: nil}

	exec.runOne(context.Background(), d, d.Steps[0])

	st, ok := d.State("a")
	if !ok {
		t.Fatal("expected step a to exist")
	}
	if st.Status != Done {
		t.Errorf("expected Done with no Saver configured, got status=%s", st.Status)
	}
}

// alreadyFailingSaver only fails when asked to save a Failed status -- used to verify
// that the three branches which were ALREADY failing in memory (unknown agent, session
// error, agent error) still report the save error via OnSaveError without needing any
// "downgrade" (there's no worse state to downgrade a Failed step to).
type alreadyFailingSaverRecorder struct {
	mu    sync.Mutex
	calls int
}

func (s *alreadyFailingSaverRecorder) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return errors.New("simulated save failure")
}

func (s *alreadyFailingSaverRecorder) LoadSteps(job string) (map[string]StepRow, error) {
	return nil, nil
}

func TestRunOneReportsSaveErrorOnAgentFailurePathToo(t *testing.T) {
	d, err := New("job5", []*Step{{ID: "a", Agent: "failing"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	saver := &alreadyFailingSaverRecorder{}
	var reported int
	exec := &Executor{
		Agents: map[string]AgentRunner{"failing": fakeRunner{fail: true}},
		Saver:  saver,
		OnSaveError: func(job, stepID string, err error) {
			reported++
		},
	}

	exec.runOne(context.Background(), d, d.Steps[0])

	st, _ := d.State("a")
	if st.Status != Failed {
		t.Fatalf("expected status=Failed for a failing agent, got %s", st.Status)
	}
	if reported == 0 {
		t.Error("expected OnSaveError to fire even on the already-failing agent path")
	}
	if saver.calls == 0 {
		t.Error("expected SaveStep to have been attempted")
	}
}

type failDoneSaver struct{}

func (s *failDoneSaver) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	if status == string(Done) {
		return errors.New("simulated disk full after execution")
	}
	return nil
}

func (s *failDoneSaver) LoadSteps(job string) (map[string]StepRow, error) {
	return nil, nil
}

func TestExecutorReturnsPersistenceBlockedWhenSuccessfulStepCannotBeSaved(t *testing.T) {
	d, err := New("job-persistence-blocked", []*Step{{ID: "publish", Agent: "ok"}})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	exec := &Executor{
		Agents: map[string]AgentRunner{"ok": fakeRunner{}},
		Saver:  &failDoneSaver{},
	}
	failed, err := exec.Run(context.Background(), d)
	if !errors.Is(err, ErrPersistenceBlocked) {
		t.Fatalf("expected persistence-blocked error, got %v", err)
	}
	if failed == nil || failed.ID != "publish" {
		t.Fatalf("expected publish step to be returned as failed, got %+v", failed)
	}
}
