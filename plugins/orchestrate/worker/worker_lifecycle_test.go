package worker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestWorkerRunnerErrorMarksClaimedJobFailed(t *testing.T) {
	q := newMemoryQueue("error")
	reported := make(chan error, 1)
	w := &Worker{
		Store: q, Concurrency: 1, PollInterval: time.Millisecond,
		OnError: func(err error) { reported <- err },
		RunJob: func(context.Context, sqlite.QueuedJob) error {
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

func TestWorkerCancellationDrainsRunningJobAndDoesNotRetry(t *testing.T) {
	q := newMemoryQueue("cancel")
	started := make(chan struct{})
	w := &Worker{
		Store: q, Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(ctx context.Context, _ sqlite.QueuedJob) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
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
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not drain the in-flight job")
	}
	if got := q.status("cancel"); got != "cancelled" {
		t.Fatalf("canceled job status = %q, want cancelled (not silently retried)", got)
	}
	if claimed, err := q.ClaimQueuedJobForWorkspace("cancel", ""); err != nil || claimed {
		t.Fatalf("terminal job was claimable again: claimed=%v err=%v", claimed, err)
	}
}

func TestWorkerWithCanceledContextLeavesQueuedJobUnclaimed(t *testing.T) {
	q := newMemoryQueue("not-started")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &Worker{
		Store: q, Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob) error {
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
