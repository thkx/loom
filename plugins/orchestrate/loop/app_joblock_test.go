package loop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/orchestrate/planner"
)

// rejectingLock always fails Acquire -- used to verify that App.Resume gives up
// before touching a.Store (which is nil in this test; reaching it would panic).
type rejectingLock struct{ acquireCalls int }

func (l *rejectingLock) Acquire(_ context.Context, _, _ string) (bool, error) {
	l.acquireCalls++
	return false, nil
}
func (l *rejectingLock) Release(_ context.Context, _, _ string) error                { return nil }
func (l *rejectingLock) Renew(_ context.Context, _, _ string, _ time.Duration) error { return nil }

func TestResumeRejectsWhenJobLockHeldByAnotherProcess(t *testing.T) {
	lock := &rejectingLock{}
	app := &App{JobLock: lock} // Store intentionally left nil: a lock rejection must
	// short-circuit before any Store call, otherwise this test panics on a nil pointer.

	_, err := app.Resume(context.Background(), "job-x")
	if err == nil {
		t.Fatal("expected Resume to fail when JobLock.Acquire reports the job is already held")
	}
	if lock.acquireCalls != 1 {
		t.Errorf("expected exactly one Acquire call, got %d", lock.acquireCalls)
	}
}

// erroringLock makes Acquire itself fail (distinct from "ok=false": this simulates a
// transport/RPC failure talking to a distributed lock backend, not a normal contention case).
type erroringLock struct{}

func (erroringLock) Acquire(_ context.Context, _, _ string) (bool, error) {
	return false, context.DeadlineExceeded
}
func (erroringLock) Release(_ context.Context, _, _ string) error                { return nil }
func (erroringLock) Renew(_ context.Context, _, _ string, _ time.Duration) error { return nil }

func TestResumePropagatesJobLockAcquireError(t *testing.T) {
	app := &App{JobLock: erroringLock{}}

	_, err := app.Resume(context.Background(), "job-x")
	if err == nil {
		t.Fatal("expected Resume to surface a JobLock.Acquire transport error, not swallow it")
	}
}

func TestResumeWithNilJobLockSkipsLockingUnchanged(t *testing.T) {
	// JobLock == nil must preserve the pre-JobLock behavior exactly: Resume proceeds
	// straight to a.Store.JobTask. We can't exercise a full run without a real Store,
	// but we can confirm it does NOT return a lock-related error and instead fails on
	// the (nil) Store call with a non-lock error -- proving it got past the lock gate.
	app := &App{JobLock: nil}

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected a nil-pointer panic from a.Store.JobTask (no Store configured) " +
				"proving Resume did not stop at the (absent) lock check")
		}
	}()
	app.Resume(context.Background(), "job-x")
}

// releaseErrorLock acquires successfully but reports a failure when the caller
// releases the lock. This models a distributed lock backend whose unlock RPC fails.
type releaseErrorLock struct{ releaseErr error }

func (l releaseErrorLock) Acquire(_ context.Context, _, _ string) (bool, error) {
	return true, nil
}
func (l releaseErrorLock) Release(_ context.Context, _, _ string) error {
	return l.releaseErr
}
func (l releaseErrorLock) Renew(_ context.Context, _, _ string, _ time.Duration) error {
	return nil
}

type jobTaskErrorStore struct{ err error }

func (s jobTaskErrorStore) JobStart(string, string, string, string) error     { return nil }
func (s jobTaskErrorStore) JobEnd(string, string, float64, any, string) error { return nil }
func (s jobTaskErrorStore) JobExecutionMode(string) (string, error)           { return "live", nil }
func (s jobTaskErrorStore) JobTask(string) (string, error)                    { return "", s.err }
func (s jobTaskErrorStore) JobWorkspace(string) (string, string, error)       { return "", "", nil }
func (s jobTaskErrorStore) LoadSteps(string) (map[string]dag.StepRow, error) {
	return nil, nil
}
func (s jobTaskErrorStore) SaveStep(string, string, string, string, string, string, string, []string) error {
	return nil
}

func TestResumeSurfacesJobLockReleaseErrorAlongsideExecutionError(t *testing.T) {
	taskErr := errors.New("job lookup failed")
	releaseErr := errors.New("unlock transport failed")
	app := &App{
		JobLock: releaseErrorLock{releaseErr: releaseErr},
		Store:   jobTaskErrorStore{err: taskErr},
	}

	_, err := app.Resume(context.Background(), "job-x")
	if !errors.Is(err, taskErr) {
		t.Fatalf("expected original Resume error to remain discoverable, got %v", err)
	}
	if !errors.Is(err, releaseErr) {
		t.Fatalf("expected lock release error to be surfaced, got %v", err)
	}
}

type countingJobLock struct {
	acquires int
	releases int
}

func (l *countingJobLock) Acquire(context.Context, string, string) (bool, error) {
	l.acquires++
	return true, nil
}
func (l *countingJobLock) Release(context.Context, string, string) error {
	l.releases++
	return nil
}
func (l *countingJobLock) Renew(context.Context, string, string, time.Duration) error {
	return nil
}

type failingJobStartStore struct{ jobTaskErrorStore }

func (failingJobStartStore) JobStart(string, string, string, string) error {
	return errors.New("stop after lock acquisition")
}

func TestRunSingleAgentAcquiresJobLockExactlyOnce(t *testing.T) {
	lock := &countingJobLock{}
	app := &App{
		JobLock: lock,
		Store:   failingJobStartStore{},
		Sess:    session.NewRegistry(),
	}
	_, err := app.runSingleAgent(context.Background(), "general", "task")
	if err == nil || err.Error() != "stop after lock acquisition" {
		t.Fatalf("runSingleAgent error = %v, want JobStart sentinel", err)
	}
	if lock.acquires != 1 || lock.releases != 1 {
		t.Fatalf("Job lock acquire/release = %d/%d, want 1/1", lock.acquires, lock.releases)
	}
}

func TestRunDAGAcquiresJobLockAroundNewJob(t *testing.T) {
	lock := &countingJobLock{}
	app := &App{
		JobLock: lock,
		Store:   failingJobStartStore{},
		Sess:    session.NewRegistry(),
		Plan:    &planner.Planner{},
	}
	_, err := app.runDAG(context.Background(), "task")
	if err == nil || err.Error() != "stop after lock acquisition" {
		t.Fatalf("runDAG error = %v, want JobStart sentinel", err)
	}
	if lock.acquires != 1 || lock.releases != 1 {
		t.Fatalf("Job lock acquire/release = %d/%d, want 1/1", lock.acquires, lock.releases)
	}
}

func TestResumeWithLeaseValidatesOwnershipWithoutReacquiring(t *testing.T) {
	lock := &countingJobLock{}
	lease, ok, err := coord.TryAcquireJobLease(context.Background(), lock, "job-x", "worker")
	if err != nil || !ok {
		t.Fatalf("TryAcquireJobLease = (%v, %t, %v)", lease, ok, err)
	}
	app := &App{JobLock: lock, Store: jobTaskErrorStore{err: errors.New("stop after lease validation")}}

	_, err = app.ResumeWithLease(context.Background(), "job-x", lease)
	if err == nil || err.Error() != "找不到任务 job-x: stop after lease validation" {
		t.Fatalf("ResumeWithLease error = %v, want JobTask sentinel", err)
	}
	if lock.acquires != 1 {
		t.Fatalf("ResumeWithLease reacquired the Job lock: acquire count = %d, want 1", lock.acquires)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeWithLeaseRejectsMissingOrWrongJobLease(t *testing.T) {
	app := &App{}
	if _, err := app.ResumeWithLease(context.Background(), "job-x", nil); err == nil {
		t.Fatal("ResumeWithLease accepted a nil lease")
	}
	lock := &countingJobLock{}
	lease, ok, err := coord.TryAcquireJobLease(context.Background(), lock, "other-job", "worker")
	if err != nil || !ok {
		t.Fatalf("TryAcquireJobLease = (%v, %t, %v)", lease, ok, err)
	}
	if _, err := app.ResumeWithLease(context.Background(), "job-x", lease); err == nil {
		t.Fatal("ResumeWithLease accepted a lease for another Job")
	}
	if lock.acquires != 1 {
		t.Fatalf("wrong-job lease path unexpectedly acquired another lock: %d", lock.acquires)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
}
