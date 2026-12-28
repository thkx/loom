package worker

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestWorkerRunnerErrorMarksClaimedJobFailed(t *testing.T) {
	q := newMemoryQueue("error")
	reported := make(chan error, 1)
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 1, PollInterval: time.Millisecond,
		OnError: func(err error) { reported <- err },
		RunJob: func(_ context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			return errors.New("provider unavailable")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	waitForStatus(t, q, "error", "failed")
	select {
	case err := <-reported:
		if !strings.Contains(err.Error(), "provider unavailable") {
			t.Fatalf("reported error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not report runner error")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
	if q.status("error") != "failed" {
		t.Fatalf("job status = %q, want failed", q.status("error"))
	}
}

func TestWorkerShutdownDrainsRunningJobWithoutCancellingIt(t *testing.T) {
	q := newMemoryQueue("shutdown")
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(ctx context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			close(started)
			select {
			case <-ctx.Done():
				t.Errorf("worker shutdown cancelled the active Job context: %v", ctx.Err())
			case <-release:
			}
			close(finished)
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not start the job")
	}

	cancel()
	select {
	case err := <-done:
		t.Fatalf("worker returned before draining active Job: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if got := q.status("shutdown"); got != "running" {
		t.Fatalf("active Job status = %q, want running while draining", got)
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("active Job did not finish after release")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not return after draining the active Job")
	}
	if got := q.status("shutdown"); got != "running" {
		t.Fatalf("worker changed runner-owned Job status to %q; runner owns terminal persistence", got)
	}
}

func TestWorkerJobTimeoutBoundsGracefulShutdown(t *testing.T) {
	q := newMemoryQueue("timeout")
	started := make(chan struct{})
	jobResult := make(chan error, 1)
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 1, PollInterval: time.Millisecond, JobTimeout: 25 * time.Millisecond,
		RunJob: func(ctx context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			close(started)
			<-ctx.Done()
			jobResult <- ctx.Err()
			// Some providers normalize a deadline cancellation to Canceled.
			return context.Canceled
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not start the job")
	}

	// Shutdown stops intake but keeps the active Job alive until its own
	// deadline. The deadline then bounds the drain and marks the Job failed.
	cancel()
	select {
	case err := <-jobResult:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Job context error = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Job did not stop at its configured timeout")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Worker did not finish draining after Job timeout")
	}
	if got := q.status("timeout"); got != "failed" {
		t.Fatalf("timed-out Job status = %q, want failed", got)
	}
}

func TestWorkerTimeoutDoesNotReportWhenRunnerAlreadyCompleted(t *testing.T) {
	q := newMemoryQueue("timeout-completed")
	reported := make(chan error, 1)
	started := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 1,
		PollInterval: time.Millisecond, JobTimeout: 25 * time.Millisecond,
		OnError: func(err error) { reported <- err },
		RunJob: func(ctx context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			close(started)
			<-ctx.Done()
			q.mu.Lock()
			q.jobs["timeout-completed"] = "done"
			q.mu.Unlock()
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not start the job")
	}
	waitForStatus(t, q, "timeout-completed", "done")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
	select {
	case err := <-reported:
		t.Fatalf("completed Job reported a timeout: %v", err)
	default:
	}
}

func TestWorkerJobTimeoutFailsWhenRunnerReturnsNil(t *testing.T) {
	q := newMemoryQueue("timeout-nil")
	lock := coord.NewInProcessLock()
	started := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: lock, Concurrency: 1, PollInterval: time.Millisecond, JobTimeout: 25 * time.Millisecond,
		RunJob: func(ctx context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			close(started)
			<-ctx.Done()
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not start the job")
	}
	waitForStatus(t, q, "timeout-nil", "failed")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
	acquired, err := lock.Acquire(context.Background(), "timeout-nil", "after-timeout")
	if err != nil || !acquired {
		t.Fatalf("timed-out Job lease was not released: acquired=%t err=%v", acquired, err)
	}
	if err := lock.Release(context.Background(), "timeout-nil", "after-timeout"); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerRecoveryTimeoutFailsJobWhenRunnerReturnsNil(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recovery-timeout.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	if err := store.ReserveJob("recovery-timeout", "resume task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimQueuedJobForWorkspace("recovery-timeout", "workspace-a")
	if err != nil || !claimed {
		t.Fatalf("claim Job for recovery: claimed=%v err=%v", claimed, err)
	}
	if err := store.StartClaimedJob("recovery-timeout"); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	w := &Worker{
		Store: store, JobLock: coord.NewInProcessLock(), WorkspaceID: "workspace-a", WorkspacePath: root,
		Concurrency: 1, PollInterval: time.Millisecond, JobTimeout: 25 * time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(ctx context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			close(started)
			<-ctx.Done()
			// A recovery runner that returns nil after its deadline must not
			// leave the durable Job in running state.
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("Worker did not start recovery")
	}
	deadline := time.After(2 * time.Second)
	for {
		status, err := store.JobStatus("recovery-timeout")
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if status == "failed" {
			break
		}
		select {
		case <-deadline:
			cancel()
			t.Fatalf("timed-out recovery Job status = %q, want failed", status)
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
}

func TestWorkerWithCanceledContextLeavesQueuedJobUnclaimed(t *testing.T) {
	q := newMemoryQueue("not-started")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(_ context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			t.Fatal("runner must not execute for an already-canceled worker")
			return nil
		},
	}
	if err := w.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
	if got := q.status("not-started"); got != "queued" {
		t.Fatalf("unstarted job status = %q, want queued", got)
	}
}

func waitForStatus(t *testing.T, q *memoryQueue, id, want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for q.status(id) != want {
		select {
		case <-deadline:
			t.Fatalf("job %s status = %q, want %q", id, q.status(id), want)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestWorkerPanicReleasesLeaseBeforeBlockingErrorCallback(t *testing.T) {
	q := newMemoryQueue("panic-callback")
	lock := coord.NewInProcessLock()
	callbackStarted := make(chan struct{})
	unblockCallback := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: lock, Concurrency: 1, PollInterval: time.Millisecond,
		OnError: func(error) {
			close(callbackStarted)
			<-unblockCallback
		},
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			panic("injected worker panic")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	select {
	case <-callbackStarted:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not report the panic")
	}

	// A blocked reporting callback must not retain the Job execution lease.
	acquired, err := lock.Acquire(context.Background(), "panic-callback", "test-owner")
	if err != nil || !acquired {
		close(unblockCallback)
		cancel()
		t.Fatalf("Job lease remained held while OnError was blocked: acquired=%t err=%v", acquired, err)
	}
	if err := lock.Release(context.Background(), "panic-callback", "test-owner"); err != nil {
		t.Fatal(err)
	}

	cancel()
	close(unblockCallback)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not exit after callback was released")
	}
	if got := q.status("panic-callback"); got != "failed" {
		t.Fatalf("panic Job status = %q, want failed", got)
	}
}

func TestWorkerRunnerErrorReleasesLeaseBeforeBlockingErrorCallback(t *testing.T) {
	q := newMemoryQueue("error-callback")
	lock := coord.NewInProcessLock()
	callbackStarted := make(chan struct{})
	unblockCallback := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: lock, Concurrency: 1, PollInterval: time.Millisecond,
		OnError: func(error) {
			close(callbackStarted)
			<-unblockCallback
		},
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			return errors.New("injected runner failure")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	select {
	case <-callbackStarted:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not report the runner error")
	}

	acquired, err := lock.Acquire(context.Background(), "error-callback", "test-owner")
	if err != nil || !acquired {
		close(unblockCallback)
		cancel()
		t.Fatalf("Job lease remained held while OnError was blocked: acquired=%t err=%v", acquired, err)
	}
	if err := lock.Release(context.Background(), "error-callback", "test-owner"); err != nil {
		t.Fatal(err)
	}

	cancel()
	close(unblockCallback)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Worker did not exit after callback was released")
	}
	if got := q.status("error-callback"); got != "failed" {
		t.Fatalf("runner error Job status = %q, want failed", got)
	}
}
