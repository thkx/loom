package loop

import (
	"context"
	"testing"
	"time"
)

// rejectingLock always fails Acquire -- used to verify that App.Resume gives up
// before touching a.Store (which is nil in this test; reaching it would panic).
type rejectingLock struct{ acquireCalls int }

func (l *rejectingLock) Acquire(_ context.Context, _, _ string) (bool, error) {
	l.acquireCalls++
	return false, nil
}
func (l *rejectingLock) Release(_ context.Context, _, _ string) error { return nil }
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
func (erroringLock) Release(_ context.Context, _, _ string) error { return nil }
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
