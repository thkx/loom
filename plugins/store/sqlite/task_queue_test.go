package sqlite

import (
	"sync"
	"testing"
)

func TestReserveJobPersistsQueuedTaskBeforeExecution(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("queued-1", "inspect repository", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("reserve Job: %v", err)
	}

	var status, workspaceID, workspacePath string
	if err := store.DB.QueryRow("SELECT status,workspace_id,workspace_path FROM jobs WHERE id=?", "queued-1").
		Scan(&status, &workspaceID, &workspacePath); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || workspaceID != "workspace-1" || workspacePath != "/workspace" {
		t.Fatalf("reserved Job = status %q, workspace %q/%q", status, workspaceID, workspacePath)
	}
	task, err := store.JobTask("queued-1")
	if err != nil {
		t.Fatal(err)
	}
	if task != "inspect repository" {
		t.Fatalf("reserved task = %q", task)
	}
}

func TestReserveJobRejectsInvalidAndDuplicateIdentity(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("", "task", "", ""); err == nil {
		t.Fatal("expected empty Job ID to be rejected")
	}
	if err := store.ReserveJob("job-1", "  ", "", ""); err == nil {
		t.Fatal("expected blank task to be rejected")
	}
	if err := store.ReserveJob("job-1", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveJob("job-1", "replacement", "", ""); err == nil {
		t.Fatal("expected duplicate Job ID to be rejected")
	}
}

func TestClaimQueuedJobIsAtomicAndOneShot(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("job-1", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimedCount := 0
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := store.ClaimQueuedJob("job-1")
			if err != nil {
				errs <- err
				return
			}
			if claimed {
				mu.Lock()
				claimedCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("claim Job: %v", err)
	}
	if claimedCount != 1 {
		t.Fatalf("successful claims = %d, want exactly 1", claimedCount)
	}
	status, _, _, err := store.JobResult("job-1")
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("claimed Job status = %q, want running", status)
	}
}

func TestListQueuedJobsReturnsOnlyQueuedJobsWithinLimit(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, id := range []string{"job-a", "job-b", "job-c"} {
		if err := store.ReserveJob(id, "task "+id, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if claimed, err := store.ClaimQueuedJob("job-b"); err != nil || !claimed {
		t.Fatalf("claim job-b = %v, %v", claimed, err)
	}

	jobs, err := store.ListQueuedJobs(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("queued jobs with limit 1 = %d, want 1", len(jobs))
	}
	if jobs[0].ID != "job-a" && jobs[0].ID != "job-c" {
		t.Fatalf("unexpected queued Job %q", jobs[0].ID)
	}
	all, err := store.ListQueuedJobs(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("queued jobs = %d, want 2", len(all))
	}
	if _, err := store.ListQueuedJobs(0); err == nil {
		t.Fatal("expected non-positive queue limit to be rejected")
	}
}

func TestRecoverLeavesQueuedJobsAvailable(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("queued-1", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Recover(); err != nil {
		t.Fatalf("recover store: %v", err)
	}
	jobs, err := store.ListQueuedJobs(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != "queued-1" {
		t.Fatalf("queued jobs after recovery = %+v, want queued-1 to remain available", jobs)
	}
}
