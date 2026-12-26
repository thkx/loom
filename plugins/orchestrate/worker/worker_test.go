package worker

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/plugins/store/sqlite"
)

type memoryQueue struct {
	mu           sync.Mutex
	jobs         map[string]string
	workspaceIDs map[string]string
}

func newMemoryQueue(ids ...string) *memoryQueue {
	q := &memoryQueue{jobs: make(map[string]string), workspaceIDs: make(map[string]string)}
	for _, id := range ids {
		q.jobs[id] = "queued"
	}
	return q
}

func (q *memoryQueue) ListQueuedJobsForWorkspace(workspaceID string, limit int) ([]sqlite.QueuedJob, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]sqlite.QueuedJob, 0, limit)
	for id, status := range q.jobs {
		if status == "queued" && q.workspaceIDs[id] == workspaceID {
			out = append(out, sqlite.QueuedJob{ID: id, Task: "task", AgentName: "general", WorkspaceID: q.workspaceIDs[id]})
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (q *memoryQueue) ClaimQueuedJobForWorkspace(id, workspaceID string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[id] != "queued" || q.workspaceIDs[id] != workspaceID {
		return false, nil
	}
	q.jobs[id] = "running"
	return true, nil
}

func (q *memoryQueue) FailRunningJob(id, _ string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[id] != "running" {
		return false, nil
	}
	q.jobs[id] = "failed"
	return true, nil
}

func (q *memoryQueue) CancelRunningJob(id, _ string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[id] != "running" {
		return false, nil
	}
	q.jobs[id] = "cancelled"
	return true, nil
}

func (q *memoryQueue) status(id string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.jobs[id]
}

func (q *memoryQueue) JobStatus(id string) (string, error) {
	return q.status(id), nil
}

func TestWorkerQueueCursorSkipsLockedFIFOHead(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "queue-cursor.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, id := range []string{"a-locked", "z-runnable"} {
		if err := store.ReserveJob(id, "task", "workspace-a", root); err != nil {
			t.Fatal(err)
		}
	}
	lock := coord.NewInProcessLock()
	blocker, acquired, err := coord.TryAcquireJobLease(context.Background(), lock, "a-locked", "other-worker")
	if err != nil || !acquired {
		t.Fatalf("hold oldest Job lease: acquired=%v err=%v", acquired, err)
	}
	defer blocker.Release()

	started := make(chan string, 1)
	w := &Worker{
		Store: store, JobLock: lock, WorkspaceID: "workspace-a",
		Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(_ context.Context, job sqlite.QueuedJob, _ *coord.JobLease) error {
			started <- job.ID
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case id := <-started:
		if id != "z-runnable" {
			cancel()
			t.Fatalf("started Job = %q, want z-runnable after skipping locked FIFO head", id)
		}
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("Worker starved the later unlocked Job behind the locked FIFO head")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
	status, err := store.JobStatus("a-locked")
	if err != nil {
		t.Fatal(err)
	}
	if status != "queued" {
		t.Fatalf("locked head status = %q, want queued", status)
	}
	status, err = store.JobStatus("z-runnable")
	if err != nil {
		t.Fatal(err)
	}
	if status != "claimed" {
		t.Fatalf("later Job status = %q, want claimed before the runner owns lifecycle transitions", status)
	}
}

func TestWorkerBoundsConcurrencyAndDrainsOnCancel(t *testing.T) {
	q := newMemoryQueue("a", "b", "c")
	started := make(chan struct{}, 3)
	finished := make(chan struct{}, 3)
	release := make(chan struct{})
	var mu sync.Mutex
	active, maximum := 0, 0
	w := &Worker{Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 2, BatchSize: 3, PollInterval: time.Millisecond, RunJob: func(ctx context.Context, job sqlite.QueuedJob, _ *coord.JobLease) error {
		mu.Lock()
		active++
		if active > maximum {
			maximum = active
		}
		mu.Unlock()
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		mu.Lock()
		active--
		mu.Unlock()
		finished <- struct{}{}
		return nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-started
	<-started
	select {
	case <-started:
		t.Fatal("worker exceeded concurrency limit")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	for i := 0; i < 3; i++ {
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			t.Fatal("jobs did not finish")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v", err)
	}
	mu.Lock()
	gotMax := maximum
	mu.Unlock()
	if gotMax > 2 {
		t.Fatalf("maximum concurrency = %d", gotMax)
	}
}

func TestWorkerStopsIntakeAndDrainsClaimedJobOnShutdown(t *testing.T) {
	q := newMemoryQueue("first")
	started := make(chan struct{})
	release := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(),
		Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(ctx context.Context, job sqlite.QueuedJob, lease *coord.JobLease) error {
			if !lease.ValidFor(job.ID) {
				return errors.New("runner received an invalid Job lease")
			}
			if job.ID != "first" {
				return fmt.Errorf("unexpected Job dispatched after shutdown: %s", job.ID)
			}
			close(started)
			<-release
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("running Job context was cancelled during graceful shutdown: %w", err)
			}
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
		t.Fatal("Worker did not start the first Job")
	}
	q.mu.Lock()
	q.jobs["second"] = "queued"
	q.workspaceIDs["second"] = ""
	q.mu.Unlock()
	cancel()
	select {
	case err := <-done:
		close(release)
		t.Fatalf("Worker returned before the claimed Job drained: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Worker did not return after the claimed Job drained")
	}
	if got := q.status("second"); got != "queued" {
		t.Fatalf("second Job status after shutdown = %q, want queued", got)
	}
	if got := q.status("first"); got != "running" {
		t.Fatalf("first Job status after successful drain = %q, want running", got)
	}
}

func TestWorkerPanicMarksClaimedJobFailed(t *testing.T) {
	q := newMemoryQueue("panic")
	w := &Worker{Store: q, JobLock: coord.NewInProcessLock(), Concurrency: 1, PollInterval: time.Millisecond, RunJob: func(_ context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
		panic("unexpected")
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	deadline := time.After(2 * time.Second)
	for q.status("panic") != "failed" {
		select {
		case <-deadline:
			t.Fatal("panic job was not marked failed")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v", err)
	}
}

func TestSeparateWorkersShareAtomicSQLiteClaim(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "shared.db")
	storeA, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer storeA.Close()
	storeB, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer storeB.Close()

	if err := storeA.ReserveJob("shared", "task", "workspace-a", t.TempDir()); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	runner := func(_ context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}
	sharedLock := coord.NewInProcessLock()
	workers := []*Worker{
		{Store: storeA, JobLock: sharedLock, WorkspaceID: "workspace-a", Concurrency: 1, PollInterval: 2 * time.Millisecond, RunJob: runner},
		{Store: storeB, JobLock: sharedLock, WorkspaceID: "workspace-a", Concurrency: 1, PollInterval: 2 * time.Millisecond, RunJob: runner},
	}
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	done := make(chan error, len(workers))
	for _, w := range workers {
		go func(w *Worker, ctx context.Context) { done <- w.Run(ctx) }(w, map[*Worker]context.Context{workers[0]: ctxA, workers[1]: ctxB}[w])
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("neither Worker claimed the queued Job")
	}
	time.Sleep(75 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		close(release)
		t.Fatalf("Runner calls across separate SQLite connections = %d, want exactly 1", got)
	}
	close(release)
	cancelA()
	cancelB()
	for range workers {
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Worker.Run error = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Worker did not stop")
		}
	}
}

func TestSeparateWorkersExecuteDifferentJobsConcurrently(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "parallel.db")
	storeA, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer storeA.Close()
	storeB, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer storeB.Close()

	root := t.TempDir()
	for _, id := range []string{"parallel-a", "parallel-b"} {
		if err := storeA.ReserveJob(id, "task", "workspace-a", root); err != nil {
			t.Fatal(err)
		}
	}

	started := make(chan string, 2)
	release := make(chan struct{})
	runner := func(_ context.Context, job sqlite.QueuedJob, _ *coord.JobLease) error {
		started <- job.ID
		<-release
		return nil
	}
	sharedLock := coord.NewInProcessLock()
	workers := []*Worker{
		{Store: storeA, JobLock: sharedLock, WorkspaceID: "workspace-a", Concurrency: 1, PollInterval: 2 * time.Millisecond, RunJob: runner},
		{Store: storeB, JobLock: sharedLock, WorkspaceID: "workspace-a", Concurrency: 1, PollInterval: 2 * time.Millisecond, RunJob: runner},
	}
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	done := make(chan error, len(workers))
	go func() { done <- workers[0].Run(ctxA) }()
	go func() { done <- workers[1].Run(ctxB) }()

	seen := map[string]bool{}
	for range workers {
		select {
		case id := <-started:
			if seen[id] {
				close(release)
				t.Fatalf("Job %q was started by more than one Worker", id)
			}
			seen[id] = true
		case <-time.After(2 * time.Second):
			close(release)
			cancelA()
			cancelB()
			t.Fatalf("only %d distinct Jobs started; want both Workers to execute separate Jobs", len(seen))
		}
	}
	if !seen["parallel-a"] || !seen["parallel-b"] {
		close(release)
		t.Fatalf("unexpected dispatched Jobs: %v", seen)
	}
	close(release)
	cancelA()
	cancelB()
	for range workers {
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Worker.Run error = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Worker did not stop after draining its active Job")
		}
	}
}

func TestNewWorkerDoesNotAutomaticallyRetryPreviouslyRunningJob(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "crashed-worker.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("interrupted", "publish release", "workspace-a", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimQueuedJobForWorkspace("interrupted", "workspace-a")
	if err != nil || !claimed {
		t.Fatalf("simulate prior Worker claim: claimed=%v err=%v", claimed, err)
	}
	if err := store.StartClaimedJob("interrupted"); err != nil {
		t.Fatalf("simulate execution start: %v", err)
	}

	var calls atomic.Int32
	w := &Worker{
		Store: store, JobLock: coord.NewInProcessLock(), WorkspaceID: "workspace-a", Concurrency: 1, PollInterval: 2 * time.Millisecond,
		RunJob: func(_ context.Context, _ sqlite.QueuedJob, _ *coord.JobLease) error {
			calls.Add(1)
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	time.Sleep(75 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}

	status, _, _, err := store.JobResult("interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("interrupted Job status = %q, want running for explicit recovery", status)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("new Worker automatically retried interrupted Job %d times; want 0", got)
	}
}

func TestWorkerClaimsOnlyJobsInConfiguredWorkspace(t *testing.T) {
	q := newMemoryQueue("local", "foreign", "legacy")
	q.workspaceIDs["local"] = "workspace-a"
	q.workspaceIDs["foreign"] = "workspace-b"
	started := make(chan string, 2)
	w := &Worker{
		Store: q, JobLock: coord.NewInProcessLock(), WorkspaceID: "workspace-a", Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(_ context.Context, job sqlite.QueuedJob, _ *coord.JobLease) error {
			started <- job.ID
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case id := <-started:
		if id != "local" {
			t.Fatalf("worker dispatched %q, want local workspace Job", id)
		}
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("worker did not dispatch local workspace Job")
	}
	deadline := time.After(50 * time.Millisecond)
	select {
	case id := <-started:
		t.Fatalf("worker dispatched unexpected Job %q", id)
	case <-deadline:
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("worker Run error = %v", err)
	}
	if q.status("foreign") != "queued" || q.status("legacy") != "queued" {
		t.Fatalf("foreign or unscoped Job was mutated: foreign=%s legacy=%s", q.status("foreign"), q.status("legacy"))
	}
}

func TestWorkerHoldsJobLockFromBeforeClaimThroughRunnerReturn(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "locked-worker.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("locked", "task", "workspace-a", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	workerLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	contenderLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	w := &Worker{
		Store: store, JobLock: workerLock, WorkspaceID: "workspace-a",
		Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(_ context.Context, job sqlite.QueuedJob, lease *coord.JobLease) error {
			if lease == nil || !lease.ValidFor(job.ID) {
				t.Errorf("runner received no valid Job lease for %q", job.ID)
			}
			status, err := store.JobStatus(job.ID)
			if err != nil {
				t.Errorf("read claimed Job status: %v", err)
			} else if status != "claimed" {
				t.Errorf("Job status inside runner = %q, want claimed until App starts it", status)
			}
			close(started)
			<-release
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
		t.Fatal("Worker did not start the claimed Job")
	}
	ok, err := contenderLock.Acquire(context.Background(), "locked", "contender")
	if err != nil {
		close(release)
		cancel()
		t.Fatalf("contender lock attempt: %v", err)
	}
	if ok {
		_ = contenderLock.Release(context.Background(), "locked", "contender")
		close(release)
		cancel()
		t.Fatal("another process acquired the Job lock while runner was active")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ok, err = contenderLock.Acquire(context.Background(), "locked", "contender")
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !ok {
		cancel()
		t.Fatal("Worker did not release Job lock after runner returned")
	}
	if err := contenderLock.Release(context.Background(), "locked", "contender"); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
}

func TestWorkerLeavesQueuedJobUntouchedWhenJobLockIsHeld(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "contended-worker.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("contended", "task", "workspace-a", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	blocker, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	workerLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := blocker.Acquire(context.Background(), "contended", "existing-owner")
	if err != nil || !ok {
		t.Fatalf("acquire blocking Job lock = %t, %v", ok, err)
	}
	var calls atomic.Int32
	w := &Worker{
		Store: store, JobLock: workerLock, WorkspaceID: "workspace-a",
		Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			calls.Add(1)
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	time.Sleep(60 * time.Millisecond)
	status, err := store.JobStatus("contended")
	if err != nil {
		t.Fatal(err)
	}
	if status != "queued" {
		t.Fatalf("Job status while lock is held = %q, want queued", status)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("runner calls while lock is held = %d, want 0", got)
	}
	if err := blocker.Release(context.Background(), "contended", "existing-owner"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for calls.Load() == 0 {
		select {
		case <-deadline:
			cancel()
			t.Fatal("Worker did not claim the Job after the lock became available")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
}

func TestWorkerReleasesLeaseAndFailsJobAfterRunnerPanic(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "panic-worker.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("panic-job", "task", "workspace-a", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	workerLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	contenderLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &Worker{
		Store: store, JobLock: workerLock, WorkspaceID: "workspace-a",
		Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			panic("simulated runner panic")
		},
	}
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		status, statusErr := store.JobStatus("panic-job")
		if statusErr != nil {
			t.Fatal(statusErr)
		}
		if status == "failed" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	status, err := store.JobStatus("panic-job")
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		cancel()
		<-done
		t.Fatalf("Job status after runner panic = %q, want failed", status)
	}

	acquired := false
	lockDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(lockDeadline) {
		acquired, err = contenderLock.Acquire(context.Background(), "panic-job", "contender")
		if err != nil {
			t.Fatal(err)
		}
		if acquired {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !acquired {
		cancel()
		<-done
		t.Fatal("Worker did not release Job lease after runner panic")
	}
	if err := contenderLock.Release(context.Background(), "panic-job", "contender"); err != nil {
		t.Fatal(err)
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
}

func TestWorkerRecoversAbandonedJobsOnlyAfterLeaseAndWorkspaceRecheck(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recovery-worker.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	for _, job := range []struct {
		id          string
		workspaceID string
		start       bool
	}{
		{id: "running-a", workspaceID: "workspace-a", start: true},
		{id: "claimed-a", workspaceID: "workspace-a"},
		{id: "locked-a", workspaceID: "workspace-a", start: true},
		{id: "foreign-b", workspaceID: "workspace-b", start: true},
	} {
		if err := store.ReserveJob(job.id, "task", job.workspaceID, root); err != nil {
			t.Fatal(err)
		}
		claimed, err := store.ClaimQueuedJobForWorkspace(job.id, job.workspaceID)
		if err != nil || !claimed {
			t.Fatalf("claim %s: claimed=%v err=%v", job.id, claimed, err)
		}
		if job.start {
			if err := store.StartClaimedJob(job.id); err != nil {
				t.Fatalf("start %s: %v", job.id, err)
			}
		}
	}

	lock := coord.NewInProcessLock()
	blocker, ok, err := coord.TryAcquireJobLease(context.Background(), lock, "locked-a", "another-worker")
	if err != nil || !ok {
		t.Fatalf("hold competing lease: acquired=%v err=%v", ok, err)
	}
	defer blocker.Release()

	recovered := make(chan string, 4)
	w := &Worker{
		Store: store, JobLock: lock, WorkspaceID: "workspace-a", WorkspacePath: root,
		Concurrency: 1, BatchSize: 8, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			return errors.New("queued runner must not be used in this test")
		},
		ResumeJob: func(_ context.Context, job sqlite.QueuedJob, lease *coord.JobLease) error {
			if lease == nil || !lease.ValidFor(job.ID) {
				return errors.New("recovery callback received no valid lease")
			}
			n, err := store.RecoverJob(job.ID)
			if err != nil {
				return err
			}
			if n != 1 {
				return errors.New("recovery did not transition exactly one abandoned Job")
			}
			recovered <- job.ID
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case id := <-recovered:
			seen[id] = true
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("Worker did not recover both abandoned local Jobs")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
	if !seen["running-a"] || !seen["claimed-a"] {
		t.Fatalf("recovered Jobs = %v, want running-a and claimed-a", seen)
	}
	for id, want := range map[string]string{
		"running-a": "failed", "claimed-a": "failed", "locked-a": "running", "foreign-b": "running",
	} {
		got, err := store.JobStatus(id)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("Job %s status = %q, want %q", id, got, want)
		}
	}
}

func TestWorkerSkipsRecoveryWhenWorkspacePathDoesNotMatch(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recovery-workspace.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	jobRoot := t.TempDir()
	workerRoot := t.TempDir()
	if err := store.ReserveJob("wrong-root", "task", "workspace-a", jobRoot); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimQueuedJobForWorkspace("wrong-root", "workspace-a")
	if err != nil || !claimed {
		t.Fatalf("claim abandoned Job: claimed=%v err=%v", claimed, err)
	}
	if err := store.StartClaimedJob("wrong-root"); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	w := &Worker{
		Store: store, JobLock: coord.NewInProcessLock(), WorkspaceID: "workspace-a", WorkspacePath: workerRoot,
		Concurrency: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			calls.Add(1)
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("recovery callback calls = %d, want 0 for workspace path mismatch", got)
	}
	status, err := store.JobStatus("wrong-root")
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("mismatched Job status = %q, want running (no mutation)", status)
	}
}

func TestWorkerRecoveryCursorSkipsLockedCandidateAndRevisitsItAfterScanWrap(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recovery-cursor.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, id := range []string{"a-locked", "z-recoverable"} {
		if err := store.ReserveJob(id, "task", "workspace-a", root); err != nil {
			t.Fatal(err)
		}
		claimed, err := store.ClaimQueuedJobForWorkspace(id, "workspace-a")
		if err != nil || !claimed {
			t.Fatalf("claim %s: claimed=%v err=%v", id, claimed, err)
		}
		if err := store.StartClaimedJob(id); err != nil {
			t.Fatal(err)
		}
	}
	lock := coord.NewInProcessLock()
	blocker, ok, err := coord.TryAcquireJobLease(context.Background(), lock, "a-locked", "another-worker")
	if err != nil || !ok {
		t.Fatalf("hold first candidate lease: acquired=%v err=%v", ok, err)
	}

	recovered := make(chan string, 2)
	w := &Worker{
		Store: store, JobLock: lock, WorkspaceID: "workspace-a", WorkspacePath: root,
		Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(_ context.Context, job sqlite.QueuedJob, _ *coord.JobLease) error {
			if _, err := store.RecoverJob(job.ID); err != nil {
				return err
			}
			recovered <- job.ID
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case id := <-recovered:
		if id != "z-recoverable" {
			cancel()
			_ = blocker.Release()
			t.Fatalf("first recovered Job = %q, want z-recoverable", id)
		}
	case <-time.After(2 * time.Second):
		cancel()
		_ = blocker.Release()
		t.Fatal("later recoverable Job was starved by the locked first candidate")
	}
	if err := blocker.Release(); err != nil {
		t.Fatalf("release blocker: %v", err)
	}
	select {
	case id := <-recovered:
		if id != "a-locked" {
			cancel()
			t.Fatalf("revisited recovered Job = %q, want a-locked after scan wrapped", id)
		}
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("locked candidate was not revisited after the bounded recovery scan wrapped")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
}

func TestWorkerRecoveryRequiresExplicitWorkspacePath(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recovery-no-root.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	w := &Worker{
		Store: store, JobLock: coord.NewInProcessLock(), WorkspaceID: "workspace-a",
		Concurrency: 1, PollInterval: time.Millisecond,
		RunJob:    func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
	}
	err = w.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "explicit workspace path") {
		t.Fatalf("Worker.Run error = %v, want explicit workspace path validation error", err)
	}
}

func TestWorkerRecoveryRequiresRecoveryStore(t *testing.T) {
	root := t.TempDir()
	w := &Worker{
		Store: newMemoryQueue(), JobLock: coord.NewInProcessLock(),
		WorkspaceID: "workspace-a", WorkspacePath: root,
		RunJob:    func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
	}
	err := w.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "RecoveryStore") {
		t.Fatalf("Worker.Run error = %v, want RecoveryStore validation error", err)
	}
}

func TestWorkerMarksFailedRecoveryAttemptAndDoesNotHotRetry(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recovery-failure.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	if err := store.ReserveJob("recovery-fails", "task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimQueuedJobForWorkspace("recovery-fails", "workspace-a")
	if err != nil || !claimed {
		t.Fatalf("claim abandoned Job: claimed=%v err=%v", claimed, err)
	}
	if err := store.StartClaimedJob("recovery-fails"); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	w := &Worker{
		Store: store, JobLock: coord.NewInProcessLock(), WorkspaceID: "workspace-a", WorkspacePath: root,
		Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			calls.Add(1)
			return errors.New("recovery precondition failed")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	deadline := time.After(2 * time.Second)
	for {
		status, err := store.JobStatus("recovery-fails")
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
			t.Fatal("failed recovery attempt was not persisted")
		case <-time.After(time.Millisecond):
		}
	}
	time.Sleep(30 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Worker.Run error = %v, want context.Canceled", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("automatic recovery calls = %d, want exactly 1 after failure", got)
	}
	status, err := store.JobStatus("recovery-fails")
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("Job status = %q, want failed", status)
	}
}

type failFirstReleaseLocker struct {
	mu          sync.Mutex
	inner       *coord.InProcessLock
	releaseCall int
	jobID       string
	holder      string
}

func (l *failFirstReleaseLocker) Acquire(ctx context.Context, jobID, holder string) (bool, error) {
	return l.inner.Acquire(ctx, jobID, holder)
}

func (l *failFirstReleaseLocker) Release(ctx context.Context, jobID, holder string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.releaseCall++
	l.jobID, l.holder = jobID, holder
	if l.releaseCall == 1 {
		return errors.New("injected release failure")
	}
	return l.inner.Release(ctx, jobID, holder)
}

func (l *failFirstReleaseLocker) Renew(ctx context.Context, jobID, holder string, ttl time.Duration) error {
	return l.inner.Renew(ctx, jobID, holder, ttl)
}

func TestWorkerReturnsWhenLeaseReleaseCallbackBlocks(t *testing.T) {
	q := newMemoryQueue("blocked-callback")
	locker := &failFirstReleaseLocker{inner: coord.NewInProcessLock()}
	callbackStarted := make(chan struct{})
	unblockCallback := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: locker, Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		OnError: func(error) {
			close(callbackStarted)
			<-unblockCallback
		},
	}

	runDone := make(chan error, 1)
	go func() { runDone <- w.Run(context.Background()) }()
	select {
	case <-callbackStarted:
	case <-time.After(time.Second):
		t.Fatal("OnError callback was not invoked")
	}
	select {
	case err := <-runDone:
		if err == nil || !strings.Contains(err.Error(), "injected release failure") {
			t.Fatalf("Worker.Run error = %v, want lease release failure", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Worker.Run blocked on the user-supplied OnError callback")
	}
	close(unblockCallback)
}

type claimErrorQueue struct {
	*memoryQueue
}

func (q *claimErrorQueue) ClaimQueuedJobForWorkspace(string, string) (bool, error) {
	return false, errors.New("injected claim failure")
}

func TestWorkerReleaseFailureDoesNotWaitForClaimErrorCallback(t *testing.T) {
	q := &claimErrorQueue{memoryQueue: newMemoryQueue("claim-error")}
	locker := &failFirstReleaseLocker{inner: coord.NewInProcessLock()}
	callbackStarted := make(chan struct{}, 2)
	unblockCallback := make(chan struct{})
	w := &Worker{
		Store: q, JobLock: locker, Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			t.Fatal("runner must not execute after claim failure")
			return nil
		},
		OnError: func(error) {
			callbackStarted <- struct{}{}
			<-unblockCallback
		},
	}

	runDone := make(chan error, 1)
	go func() { runDone <- w.Run(context.Background()) }()
	select {
	case <-callbackStarted:
	case <-time.After(time.Second):
		t.Fatal("lease release error callback was not invoked")
	}
	select {
	case err := <-runDone:
		if err == nil || !strings.Contains(err.Error(), "injected release failure") {
			t.Fatalf("Worker.Run error = %v, want lease release failure", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Worker.Run blocked on the claim error callback after lease release failed")
	}
	close(unblockCallback)
}

type failFinalizationStore struct {
	*sqlite.Store
}

func (s *failFinalizationStore) FailRunningJob(string, string) (bool, error) {
	return false, errors.New("injected terminal persistence failure")
}

func TestWorkerStopsRecoveryWhenFailureCannotBePersisted(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "terminal-persistence.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	if err := store.ReserveJob("persist-fails", "task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimQueuedJobForWorkspace("persist-fails", "workspace-a")
	if err != nil || !claimed {
		t.Fatalf("claim abandoned Job: claimed=%v err=%v", claimed, err)
	}
	if err := store.StartClaimedJob("persist-fails"); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	w := &Worker{
		Store: &failFinalizationStore{Store: store}, JobLock: coord.NewInProcessLock(),
		WorkspaceID: "workspace-a", WorkspacePath: root,
		Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error { return nil },
		ResumeJob: func(context.Context, sqlite.QueuedJob, *coord.JobLease) error {
			calls.Add(1)
			return errors.New("injected recovery failure")
		},
	}
	err = w.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "injected terminal persistence failure") {
		t.Fatalf("Worker.Run error = %v, want terminal persistence failure", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("recovery calls = %d, want exactly 1 after terminal persistence failure", got)
	}
	status, err := store.JobStatus("persist-fails")
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("Job status = %q, want running because terminal write failed", status)
	}
}

func TestWorkerStopsIntakeWhenLeaseReleaseFails(t *testing.T) {
	q := newMemoryQueue("first", "second")
	locker := &failFirstReleaseLocker{inner: coord.NewInProcessLock()}
	started := make(chan string, 2)
	w := &Worker{
		Store: q, JobLock: locker, Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(_ context.Context, job sqlite.QueuedJob, _ *coord.JobLease) error {
			started <- job.ID
			return nil
		},
	}

	err := w.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "injected release failure") {
		t.Fatalf("Worker.Run error = %v, want lease release failure", err)
	}
	first := <-started
	if got := q.status(first); got != "running" {
		t.Fatalf("first Job status = %q, want running", got)
	}
	other := "first"
	if first == other {
		other = "second"
	}
	if got := q.status(other); got != "queued" {
		t.Fatalf("second Job status = %q, want queued after fatal release failure", got)
	}

	locker.mu.Lock()
	jobID, holder, calls := locker.jobID, locker.holder, locker.releaseCall
	locker.mu.Unlock()
	if calls != 1 {
		t.Fatalf("release attempts = %d, want exactly one (no unsafe generic retry)", calls)
	}
	if ok, err := locker.inner.Acquire(context.Background(), jobID, "contender"); err != nil || ok {
		t.Fatalf("failed-release lock state: acquired=%t err=%v, want still held", ok, err)
	}
	if err := locker.inner.Release(context.Background(), jobID, holder); err != nil {
		t.Fatalf("test cleanup release: %v", err)
	}
}
