package dag

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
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
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err == nil {
		t.Fatal("expected reset to reject while a downstream step is running")
	}
	a, _ := d.State("a")
	b, _ := d.State("b")
	if a.Status != Done || a.Output != "a-output" || b.Status != Running {
		t.Fatalf("rejected reset partially mutated DAG: a=%+v b=%+v", a, b)
	}
	if err := d.ResetPersistently("missing", generationResetterStub{generation: 1}); err == nil {
		t.Fatal("expected unknown step to be rejected")
	}
}

func TestStartStepRevalidatesPendingDependencies(t *testing.T) {
	d, err := New("job-claim", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	if _, ok := d.StartStep("b"); ok {
		t.Fatal("step with incomplete dependency must not be claimed")
	}
	d.SetDone("a", "result")
	if _, ok := d.StartStep("b"); !ok {
		t.Fatal("step with completed dependency should be claimed")
	}
	if _, ok := d.StartStep("b"); ok {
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

func TestExecutorReleasesStepSessionAfterCompletion(t *testing.T) {
	for _, fail := range []bool{false, true} {
		d, err := New("job-session-cleanup", []*Step{{ID: "step", Agent: "agent"}})
		if err != nil {
			t.Fatal(err)
		}
		registry := session.NewRegistry()
		exec := &Executor{Agents: map[string]AgentRunner{"agent": fakeRunner{fail: fail}}, Sess: registry}
		_, _ = exec.Run(context.Background(), d)

		sessionID := SessionIDForStep("job-session-cleanup", "step", 0)
		if _, err := registry.Get(sessionID); !errors.Is(err, session.ErrNotFound) {
			t.Fatalf("failed=%v: Step Session remains registered: %v", fail, err)
		}
	}
}

func TestExecutorRejectsExistingStepSessionWithoutReplacingIt(t *testing.T) {
	const jobID, stepID = "job-session-duplicate", "step"
	d, err := New(jobID, []*Step{{ID: stepID, Agent: "agent"}})
	if err != nil {
		t.Fatal(err)
	}
	registry := session.NewRegistry()
	_, original, err := registry.StartUnique(context.Background(), SessionIDForStep(jobID, stepID, 0))
	if err != nil {
		t.Fatal(err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"agent": fakeRunner{}}, Sess: registry}
	if _, err := exec.Run(context.Background(), d); err == nil {
		t.Fatal("expected duplicate Step Session to block execution")
	}
	current, err := registry.Get(original.ID)
	if err != nil || current != original {
		t.Fatalf("duplicate execution replaced original Session: got %p, %v; want %p", current, err, original)
	}
	registry.DoneSession(original)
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

type persistenceFailingSaver struct{}

func (persistenceFailingSaver) LoadSteps(string) (map[string]StepRow, error) {
	return map[string]StepRow{}, nil
}

func (persistenceFailingSaver) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	if status == string(Done) || status == string(Failed) {
		return fmt.Errorf("injected %s persistence failure", status)
	}
	return nil
}

type countingRunner struct {
	calls int
}

func (r *countingRunner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	r.calls++
	return "side-effect-completed:" + input, nil
}

func TestExecutorBlocksDownstreamWhenSuccessAndFailurePersistenceBothFail(t *testing.T) {
	d, err := New("job-persistence-failure", []*Step{
		{ID: "first", Agent: "runner"},
		{ID: "second", Agent: "runner", DependsOn: []string{"first"}},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}

	runner := &countingRunner{}
	saveErrors := 0
	exec := &Executor{
		Agents: map[string]AgentRunner{"runner": runner},
		Saver:  persistenceFailingSaver{},
		OnSaveError: func(job, stepID string, err error) {
			saveErrors++
		},
	}

	failed, err := exec.Run(context.Background(), d)
	if !errors.Is(err, ErrPersistenceBlocked) {
		t.Fatalf("expected ErrPersistenceBlocked, got %v", err)
	}
	if failed == nil || failed.ID != "first" {
		t.Fatalf("expected first step to be reported as failed, got %#v", failed)
	}
	if runner.calls != 1 {
		t.Fatalf("expected only the first step to execute once, got %d calls", runner.calls)
	}
	if saveErrors != 2 {
		t.Fatalf("expected both failed persistence attempts to be reported, got %d", saveErrors)
	}

	first, _ := d.State("first")
	if first.Status != Failed || !IsPersistenceBlockedError(first.Error) {
		t.Fatalf("expected first step to remain persistence-blocked, got %+v", first)
	}
	second, _ := d.State("second")
	if second.Status != Pending {
		t.Fatalf("expected downstream step to remain pending, got %+v", second)
	}
}

type siblingPersistenceSaver struct {
	mu                     sync.Mutex
	rows                   map[string]StepRow
	brokenFailureAttempted chan struct{}
}

func newSiblingPersistenceSaver() *siblingPersistenceSaver {
	return &siblingPersistenceSaver{
		rows:                   make(map[string]StepRow),
		brokenFailureAttempted: make(chan struct{}),
	}
}

func (s *siblingPersistenceSaver) LoadSteps(string) (map[string]StepRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make(map[string]StepRow, len(s.rows))
	for id, row := range s.rows {
		row.DependsOn = append([]string(nil), row.DependsOn...)
		rows[id] = row
	}
	return rows, nil
}

func (s *siblingPersistenceSaver) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	if id == "broken" && (status == string(Done) || status == string(Failed)) {
		if status == string(Failed) {
			close(s.brokenFailureAttempted)
		}
		return fmt.Errorf("injected %s persistence failure for %s", status, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[id] = StepRow{
		Agent: agent, Input: input, Status: status, Output: output, Error: errMsg,
		DependsOn: append([]string(nil), dependsOn...),
	}
	return nil
}

type siblingPersistenceRunner struct {
	saver *siblingPersistenceSaver
	mu    sync.Mutex
	calls map[string]int
}

func (r *siblingPersistenceRunner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	r.mu.Lock()
	r.calls[input]++
	r.mu.Unlock()

	switch input {
	case "broken":
		return "external work completed", nil
	case "sibling":
		<-r.saver.brokenFailureAttempted
		return "sibling result", nil
	case "downstream":
		return "must not run", nil
	default:
		return "", fmt.Errorf("unexpected input %q", input)
	}
}

func (r *siblingPersistenceRunner) callCount(input string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[input]
}

func TestExecutorWaitsForParallelSiblingsAndPreservesSuccessfulPersistence(t *testing.T) {
	d, err := New("job-parallel-persistence-failure", []*Step{
		{ID: "broken", Agent: "runner", Input: "broken"},
		{ID: "sibling", Agent: "runner", Input: "sibling"},
		{ID: "downstream", Agent: "runner", Input: "downstream", DependsOn: []string{"broken"}},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}

	saver := newSiblingPersistenceSaver()
	runner := &siblingPersistenceRunner{saver: saver, calls: make(map[string]int)}
	exec := &Executor{
		Agents: map[string]AgentRunner{"runner": runner},
		Saver:  saver,
	}

	failed, err := exec.Run(context.Background(), d)
	if !errors.Is(err, ErrPersistenceBlocked) {
		t.Fatalf("expected persistence-blocked error, got %v", err)
	}
	if failed == nil || failed.ID != "broken" {
		t.Fatalf("expected broken step to be reported as failed, got %#v", failed)
	}

	broken, _ := d.State("broken")
	if broken.Status != Failed || !IsPersistenceBlockedError(broken.Error) {
		t.Fatalf("expected broken step to be persistence-blocked, got %+v", broken)
	}
	sibling, _ := d.State("sibling")
	if sibling.Status != Done || sibling.Output != "sibling result" {
		t.Fatalf("expected parallel sibling to finish successfully, got %+v", sibling)
	}
	downstream, _ := d.State("downstream")
	if downstream.Status != Pending {
		t.Fatalf("expected downstream step to remain pending, got %+v", downstream)
	}
	if runner.callCount("downstream") != 0 {
		t.Fatal("downstream step must not start after a batch member fails")
	}

	rows, err := saver.LoadSteps(d.JobID)
	if err != nil {
		t.Fatalf("load persisted steps: %v", err)
	}
	if rows["sibling"].Status != string(Done) || rows["sibling"].Output != "sibling result" {
		t.Fatalf("expected successful sibling result to remain persisted, got %+v", rows["sibling"])
	}
	if rows["broken"].Status != string(Pending) {
		t.Fatalf("expected failed writes to leave broken step's prior durable state unchanged, got %+v", rows["broken"])
	}

	// Resume reconstructs Step state from LoadSteps. A successfully persisted sibling
	// must therefore remain Done and be skipped, even though another batch member failed.
	resumedSteps := make([]*Step, 0, len(rows))
	for id, row := range rows {
		resumedSteps = append(resumedSteps, &Step{
			ID: id, Agent: row.Agent, Input: row.Input, Status: Status(row.Status),
			Output: row.Output, Error: row.Error, DependsOn: row.DependsOn,
		})
	}
	resumed, err := New(d.JobID, resumedSteps)
	if err != nil {
		t.Fatalf("reconstruct DAG for resume: %v", err)
	}
	resumedSibling, _ := resumed.State("sibling")
	if resumedSibling.Status != Done || resumedSibling.Output != "sibling result" {
		t.Fatalf("resume must retain the persisted sibling result, got %+v", resumedSibling)
	}
	if runner.callCount("sibling") != 1 {
		t.Fatalf("expected sibling to execute exactly once, got %d calls", runner.callCount("sibling"))
	}
}

type panickingAgentRunner struct {
	calls int
}

func (r *panickingAgentRunner) Run(context.Context, *session.Session, string) (string, error) {
	r.calls++
	panic("injected runner panic")
}

func TestExecutorBlocksRecoveryAfterAgentRunnerPanic(t *testing.T) {
	d, err := New("job-agent-panic", []*Step{
		{ID: "first", Agent: "runner"},
		{ID: "downstream", Agent: "runner", DependsOn: []string{"first"}},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}

	runner := &panickingAgentRunner{}
	exec := &Executor{Agents: map[string]AgentRunner{"runner": runner}}
	failed, err := exec.Run(context.Background(), d)
	if !errors.Is(err, ErrRecoveryBlocked) {
		t.Fatalf("expected panic to block recovery, got %v", err)
	}
	if failed == nil || failed.ID != "first" {
		t.Fatalf("expected first step to be reported as failed, got %#v", failed)
	}
	if runner.calls != 1 {
		t.Fatalf("expected the panicking runner to execute once and downstream not to start, got %d calls", runner.calls)
	}

	first, _ := d.State("first")
	if first.Status != Failed || !IsRecoveryBlockedError(first.Error) {
		t.Fatalf("expected first step to be recovery-blocked, got %+v", first)
	}
	downstream, _ := d.State("downstream")
	if downstream.Status != Pending {
		t.Fatalf("expected downstream step to remain pending, got %+v", downstream)
	}
}

type failingEventLogBackend struct {
	err error
}

func (b failingEventLogBackend) AppendEvent(eventlog.Row) error {
	return nil
}

func (b failingEventLogBackend) LoadEvents(string) ([]eventlog.Row, error) {
	return nil, b.err
}

func TestExecutorBlocksRecoveryWhenEventLogReadFails(t *testing.T) {
	d, err := New("job-eventlog-read-failure", []*Step{
		{ID: "step", Agent: "runner", Input: "must not execute"},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}
	runner := &countingRunner{}
	exec := &Executor{
		Agents:   map[string]AgentRunner{"runner": runner},
		EventLog: failingEventLogBackend{err: errors.New("injected event log read failure")},
	}

	failed, err := exec.Run(context.Background(), d)
	if !errors.Is(err, ErrRecoveryBlocked) {
		t.Fatalf("expected recovery-blocked error, got %v", err)
	}
	if failed == nil || failed.ID != "step" || !IsRecoveryBlockedError(failed.Error) {
		t.Fatalf("expected step to be marked recovery-blocked, got %#v", failed)
	}
	if runner.calls != 0 {
		t.Fatalf("runner must not execute when prior event history cannot be read, got %d calls", runner.calls)
	}
}

func TestGenerationTransitionRejectsStaleExecutionAfterReset(t *testing.T) {
	d, err := New("generation-transition", []*Step{{ID: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	started, ok := d.StartStep("a")
	if !ok || started.Generation != 0 {
		t.Fatalf("StartStep = (%+v, %t), want generation 0", started, ok)
	}
	if applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "old attempt stopped", nil); err != nil || !applied {
		t.Fatalf("stop old generation before reset: applied=%t err=%v", applied, err)
	}
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {
		t.Fatal(err)
	}
	persisted := false
	applied, err := d.TransitionAtGeneration("a", started.Generation, Done, "stale", "", func() error {
		persisted = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if applied || persisted {
		t.Fatalf("stale transition applied=%t persisted=%t", applied, persisted)
	}
	state, _ := d.State("a")
	if state.Generation != 1 || state.Status != Pending || state.Output != "" {
		t.Fatalf("stale execution changed current state: %+v", state)
	}
}

type generationResetterStub struct {
	generation int64
}

func (s generationResetterStub) ResetSteps(_ string, ids []string) (map[string]int64, error) {
	out := make(map[string]int64, len(ids))
	for _, id := range ids {
		out[id] = s.generation
	}
	return out, nil
}

func TestResetPersistentlyRejectsRunningAffectedSteps(t *testing.T) {
	tests := []struct {
		name  string
		steps []*Step
		start string
		reset string
	}{
		{name: "target", steps: []*Step{{ID: "a"}}, start: "a", reset: "a"},
		{name: "downstream", steps: []*Step{{ID: "a", Status: Done}, {ID: "b", DependsOn: []string{"a"}}}, start: "b", reset: "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := New("running-steer", tt.steps)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := d.StartStep(tt.start); !ok {
				t.Fatalf("could not start %s", tt.start)
			}
			if err := d.ResetPersistently(tt.reset, generationResetterStub{generation: 1}); err == nil {
				t.Fatal("Steer unexpectedly reset an affected running Step")
			}
			state, _ := d.State(tt.start)
			if state.Status != Running || state.Generation != 0 {
				t.Fatalf("rejected Steer changed running Step: %+v", state)
			}
		})
	}
}

func TestDAGCompletionAndSteerShareTransitionBarrier(t *testing.T) {
	d, err := New("completion-barrier", []*Step{{ID: "a", Status: Done}})
	if err != nil {
		t.Fatal(err)
	}
	if !d.FinishIfDone() {
		t.Fatal("expected completed DAG to win completion transition")
	}
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err == nil {
		t.Fatal("Steer unexpectedly reset a DAG after completion won")
	}
	state, _ := d.State("a")
	if state.Status != Done || state.Generation != 0 {
		t.Fatalf("completed DAG was modified by late Steer: %+v", state)
	}
}

type blockingGenerationResetter struct {
	entered chan struct{}
	release chan struct{}
}

func (r blockingGenerationResetter) ResetSteps(_ string, ids []string) (map[string]int64, error) {
	close(r.entered)
	<-r.release
	generations := make(map[string]int64, len(ids))
	for _, id := range ids {
		generations[id] = 1
	}
	return generations, nil
}

func TestSteerResetAndCompletionAreMutuallyExclusive(t *testing.T) {
	d, err := New("steer-completion-race", []*Step{{ID: "a", Status: Done}})
	if err != nil {
		t.Fatal(err)
	}
	resetter := blockingGenerationResetter{entered: make(chan struct{}), release: make(chan struct{})}
	resetDone := make(chan error, 1)
	go func() { resetDone <- d.ResetPersistently("a", resetter) }()
	<-resetter.entered

	finishStarted := make(chan struct{})
	finishDone := make(chan bool, 1)
	go func() {
		close(finishStarted)
		finishDone <- d.FinishIfDone()
	}()
	<-finishStarted
	select {
	case finished := <-finishDone:
		t.Fatalf("completion observed a partially committed Steer transition: %t", finished)
	case <-time.After(20 * time.Millisecond):
	}

	close(resetter.release)
	if err := <-resetDone; err != nil {
		t.Fatal(err)
	}
	if finished := <-finishDone; finished {
		t.Fatal("DAG completion won after Steer reset had committed")
	}
	state, _ := d.State("a")
	if state.Generation != 1 || state.Status != Pending {
		t.Fatalf("unexpected post-Steer state: %+v", state)
	}
}

type failingGenerationResetter struct{}

func (failingGenerationResetter) ResetSteps(string, []string) (map[string]int64, error) {
	return nil, errors.New("simulated durable reset failure")
}

func TestFailedPersistentResetLeavesMemoryUnchanged(t *testing.T) {
	d, err := New("failed-steer-reset", []*Step{{ID: "a", Status: Done, Output: "original"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ResetPersistently("a", failingGenerationResetter{}); err == nil {
		t.Fatal("expected durable reset failure")
	}
	state, _ := d.State("a")
	if state.Generation != 0 || state.Status != Done || state.Output != "original" {
		t.Fatalf("failed durable reset changed in-memory state: %+v", state)
	}
}

func TestStepSessionIDIsGenerationScopedAndLegacyCompatible(t *testing.T) {
	if got := stepSessionID("job", "step", 0); got != "job:step" {
		t.Fatalf("generation zero session ID = %q, want legacy identity", got)
	}
	if got := stepSessionID("job", "step", 2); got != "job:step:generation:2" {
		t.Fatalf("generation two session ID = %q", got)
	}
}

func TestLateUnknownExecutionBlocksSteeredGeneration(t *testing.T) {
	d, err := New("late-unknown", []*Step{{ID: "a", Agent: "unknown"}})
	if err != nil {
		t.Fatal(err)
	}
	started, ok := d.StartStep("a")
	if !ok {
		t.Fatal("expected initial Step execution to start")
	}
	if applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "execution stopped", nil); err != nil || !applied {
		t.Fatalf("finish old generation before Steer: applied=%t err=%v", applied, err)
	}
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {
		t.Fatal(err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"unknown": unknownToolOutcomeRunnerForRecoveryTest{}}}
	exec.runOne(context.Background(), d, d.Steps[0], started.Generation)
	state, _ := d.State("a")
	if state.Generation != 1 || state.Status != Failed || !IsRecoveryBlockedError(state.Error) {
		t.Fatalf("late unknown outcome did not block the steered generation: %+v", state)
	}
}

func TestLateSuccessfulExecutionCannotOverwriteSteeredGeneration(t *testing.T) {
	d, err := New("late-success", []*Step{{ID: "a", Agent: "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	started, ok := d.StartStep("a")
	if !ok {
		t.Fatal("expected initial Step execution to start")
	}
	if applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "execution stopped", nil); err != nil || !applied {
		t.Fatalf("finish old generation before Steer: applied=%t err=%v", applied, err)
	}
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {
		t.Fatal(err)
	}
	exec := &Executor{Agents: map[string]AgentRunner{"ok": fakeRunner{}}}
	exec.runOne(context.Background(), d, d.Steps[0], started.Generation)
	state, _ := d.State("a")
	if state.Generation != 1 || state.Status != Failed || state.Output != "" || !IsRecoveryBlockedError(state.Error) {
		t.Fatalf("late successful execution must block re-execution pending side-effect reconciliation: %+v", state)
	}
}

type sideEffectThenGenericErrorRunner struct {
	calls       *int
	sideEffects *int
}

func (r sideEffectThenGenericErrorRunner) Run(context.Context, *session.Session, string) (string, error) {
	*r.calls++
	*r.sideEffects++
	return "", errors.New("provider unavailable after a completed external action")
}

func TestLateGenericErrorBlocksSteeredGeneration(t *testing.T) {
	d, err := New("late-generic-error", []*Step{{ID: "a", Agent: "side-effect"}})
	if err != nil {
		t.Fatal(err)
	}
	started, ok := d.StartStep("a")
	if !ok {
		t.Fatal("expected initial Step execution to start")
	}
	if applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "execution stopped", nil); err != nil || !applied {
		t.Fatalf("finish old generation before Steer: applied=%t err=%v", applied, err)
	}
	if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {
		t.Fatal(err)
	}

	calls, sideEffects := 0, 0
	runner := sideEffectThenGenericErrorRunner{calls: &calls, sideEffects: &sideEffects}
	exec := &Executor{Agents: map[string]AgentRunner{"side-effect": runner}}
	exec.runOne(context.Background(), d, d.Steps[0], started.Generation)

	state, _ := d.State("a")
	if calls != 1 || sideEffects != 1 {
		t.Fatalf("initial stale execution calls=%d sideEffects=%d, want 1/1", calls, sideEffects)
	}
	if state.Generation != 1 || state.Status != Failed || !IsRecoveryBlockedError(state.Error) {
		t.Fatalf("late generic error left steered generation replayable: %+v", state)
	}

	if _, err := exec.Run(context.Background(), d); err == nil {
		t.Fatal("executor unexpectedly resumed a generation blocked for stale side-effect reconciliation")
	}
	if calls != 1 || sideEffects != 1 {
		t.Fatalf("blocked generation was re-executed: calls=%d sideEffects=%d", calls, sideEffects)
	}
}

type generationPlanSaverStub struct {
	rows map[string]StepRow
}

func (s *generationPlanSaverStub) SaveStep(string, string, string, string, string, string, string, []string) error {
	return nil
}

func (s *generationPlanSaverStub) LoadSteps(string) (map[string]StepRow, error) {
	rows := make(map[string]StepRow, len(s.rows))
	for id, row := range s.rows {
		rows[id] = row
	}
	return rows, nil
}

func (s *generationPlanSaverStub) SavePlan(_ string, plan []PlanStep) error {
	for _, step := range plan {
		if _, ok := s.rows[step.ID]; !ok {
			s.rows[step.ID] = StepRow{Agent: step.Agent, Input: step.Input, DependsOn: step.DependsOn}
		}
	}
	return nil
}

func TestPersistPlanReloadsDurableGenerationAfterReplan(t *testing.T) {
	d, err := New("replan-generation", []*Step{{ID: "a", Agent: "coder"}})
	if err != nil {
		t.Fatal(err)
	}
	saver := &generationPlanSaverStub{rows: map[string]StepRow{
		"a": {Agent: "coder", Input: "", Generation: 3},
	}}
	exec := &Executor{Saver: saver}
	if err := exec.persistPlan(d); err != nil {
		t.Fatal(err)
	}
	state, _ := d.State("a")
	if state.Generation != 3 {
		t.Fatalf("replanned DAG generation = %d, want persisted generation 3", state.Generation)
	}
}

func TestSnapshotStepsReturnsDetachedConsistentState(t *testing.T) {
	d, err := New("snapshot-steps", []*Step{
		{ID: "upstream", Status: Done, Output: "upstream output"},
		{ID: "a", DependsOn: []string{"upstream"}, Status: Done, Output: "original"},
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := d.SnapshotSteps()
	if len(snapshot) != 2 || snapshot[1].Status != Done || snapshot[1].Output != "original" {
		t.Fatalf("unexpected initial snapshot: %+v", snapshot)
	}
	snapshot[1].Status = Failed
	snapshot[1].Output = "mutated"
	snapshot[1].DependsOn[0] = "mutated-dependency"

	state, ok := d.State("a")
	if !ok {
		t.Fatal("step disappeared")
	}
	step, _ := d.Get("a")
	if state.Status != Done || state.Output != "original" || step.DependsOn[0] != "upstream" {
		t.Fatalf("snapshot mutation leaked into DAG: state=%+v step=%+v", state, step)
	}
}

func TestFailedPrioritizesBlockedStepsOverOrdinaryFailures(t *testing.T) {
	for _, blockedError := range []string{
		"[recovery-blocked] external side effect outcome is unknown",
		"[persistence-blocked] durable Step state could not be saved",
	} {
		d, err := New("blocked-failure-priority", []*Step{
			{ID: "ordinary", Status: Failed, Error: "ordinary agent failure"},
			{ID: "blocked", Status: Failed, Error: blockedError},
		})
		if err != nil {
			t.Fatal(err)
		}
		failed := d.Failed()
		if failed == nil || failed.ID != "blocked" {
			t.Fatalf("Failed() = %+v, want blocked Step for error %q", failed, blockedError)
		}
	}
}

func TestNewRejectsInvalidJobID(t *testing.T) {
	for _, jobID := range []string{"", " \t\n", "job:child", "job\x00id"} {
		t.Run(fmt.Sprintf("%q", jobID), func(t *testing.T) {
			if _, err := New(jobID, []*Step{{ID: "step"}}); err == nil {
				t.Fatalf("expected invalid job ID %q to be rejected", jobID)
			}
		})
	}
}

func TestNewRejectsInvalidStepID(t *testing.T) {
	for _, stepID := range []string{"", " \t\n", "step\x00id"} {
		t.Run(fmt.Sprintf("%q", stepID), func(t *testing.T) {
			if _, err := New("job", []*Step{{ID: stepID}}); err == nil {
				t.Fatalf("expected invalid step ID %q to be rejected", stepID)
			}
		})
	}
}

func TestNewAllowsColonInStepID(t *testing.T) {
	if _, err := New("job", []*Step{{ID: "step:child"}}); err != nil {
		t.Fatalf("step IDs may contain colons: %v", err)
	}
}
