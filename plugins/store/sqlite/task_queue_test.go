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
	if status != "claimed" {
		t.Fatalf("claimed Job status = %q, want claimed", status)
	}
	if claimed, err := store.ClaimQueuedJob("job-1"); err != nil || claimed {
		t.Fatalf("second claim = %v, %v; want false without error", claimed, err)
	}
}

func TestListQueuedJobsReturnsOnlyQueuedJobsWithinLimit(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, id := range []string{"job-c", "job-b", "job-a"} {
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
	if len(jobs) != 1 || jobs[0].ID != "job-c" {
		t.Fatalf("first queued Job = %+v, want job-c", jobs)
	}
	all, err := store.ListQueuedJobs(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != "job-c" || all[1].ID != "job-a" {
		t.Fatalf("queued Jobs = %+v, want [job-c job-a]", all)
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

func TestReserveJobWithAgentPersistsAgentSelection(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJobWithAgent("agent-job", "task", "researcher", "workspace", "/workspace"); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ListQueuedJobs(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].AgentName != "researcher" {
		t.Fatalf("queued Job = %+v", jobs)
	}
}

func TestFailRunningJobOnlyChangesRunningJobs(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("running-job", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJob("running-job"); err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	if err := store.StartClaimedJob("running-job"); err != nil {
		t.Fatalf("start claimed Job: %v", err)
	}
	updated, err := store.FailRunningJob("running-job", "worker panic")
	if err != nil || !updated {
		t.Fatalf("fail running = %v, %v", updated, err)
	}
	updated, err = store.FailRunningJob("running-job", "second failure")
	if err != nil || updated {
		t.Fatalf("second failure = %v, %v; terminal state must be immutable", updated, err)
	}
	status, _, _, err := store.JobResult("running-job")
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("status = %q, want failed", status)
	}
}

func TestCancelRunningJobUsesDistinctTerminalStatus(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("cancel-job", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJob("cancel-job"); err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	if err := store.StartClaimedJob("cancel-job"); err != nil {
		t.Fatalf("start claimed Job: %v", err)
	}
	updated, err := store.CancelRunningJob("cancel-job", "shutdown requested")
	if err != nil || !updated {
		t.Fatalf("cancel running = %v, %v", updated, err)
	}
	updated, err = store.CancelRunningJob("cancel-job", "second cancellation")
	if err != nil || updated {
		t.Fatalf("second cancellation = %v, %v; terminal state must be immutable", updated, err)
	}
	status, _, reason, err := store.JobResult("cancel-job")
	if err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || reason != "shutdown requested" {
		t.Fatalf("status/reason = %q/%q, want cancelled/shutdown requested", status, reason)
	}
	if updated, err := store.FailRunningJob("cancel-job", "late failure"); err != nil || updated {
		t.Fatalf("late failure changed cancelled Job: updated=%v err=%v", updated, err)
	}
}

func TestListQueuedJobsForWorkspaceNeverReturnsForeignOrUnscopedJobs(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, job := range []struct {
		id, workspace string
	}{
		{"workspace-a", "a"},
		{"workspace-b", "b"},
		{"legacy", ""},
	} {
		if err := store.ReserveJob(job.id, "task", job.workspace, "/workspace"); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := store.ListQueuedJobsForWorkspace("a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != "workspace-a" {
		t.Fatalf("workspace a queue = %+v", jobs)
	}
	legacy, err := store.ListQueuedJobsForWorkspace("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != 1 || legacy[0].ID != "legacy" {
		t.Fatalf("unscoped queue = %+v; expected only legacy job", legacy)
	}
}

func TestConcurrentWorkspaceClaimsHaveSingleAuthorizedWinner(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("shared-job", "task", "workspace-a", "/workspace-a"); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	authorizedClaims := 0
	foreignClaims := 0
	errs := make(chan error, workers)
	for i := range workers {
		workspaceID := "workspace-a"
		if i%2 == 1 {
			workspaceID = "workspace-b"
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := store.ClaimQueuedJobForWorkspace("shared-job", workspaceID)
			if err != nil {
				errs <- err
				return
			}
			if !claimed {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if workspaceID == "workspace-a" {
				authorizedClaims++
			} else {
				foreignClaims++
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent scoped claim: %v", err)
	}
	if authorizedClaims != 1 || foreignClaims != 0 {
		t.Fatalf("authorized/foreign successful claims = %d/%d, want 1/0", authorizedClaims, foreignClaims)
	}
	status, _, _, err := store.JobResult("shared-job")
	if err != nil {
		t.Fatal(err)
	}
	if status != "claimed" {
		t.Fatalf("claimed Job status = %q, want claimed", status)
	}
}

func TestClaimQueuedJobForWorkspaceChecksScopeAtomically(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, job := range []struct {
		id, workspace string
	}{
		{"workspace-a", "a"},
		{"workspace-b", "b"},
		{"legacy", ""},
	} {
		if err := store.ReserveJob(job.id, "task", job.workspace, "/workspace"); err != nil {
			t.Fatal(err)
		}
	}

	if claimed, err := store.ClaimQueuedJobForWorkspace("workspace-a", "a"); err != nil || !claimed {
		t.Fatalf("matching Workspace claim = %v, %v; want true", claimed, err)
	}
	for _, id := range []string{"workspace-b", "legacy"} {
		if claimed, err := store.ClaimQueuedJobForWorkspace(id, "a"); err != nil || claimed {
			t.Fatalf("foreign/unscoped Job %q claimed by workspace a: claimed=%v err=%v", id, claimed, err)
		}
	}
	if claimed, err := store.ClaimQueuedJobForWorkspace("workspace-a", ""); err != nil || claimed {
		t.Fatalf("unscoped worker claimed named Workspace Job: claimed=%v err=%v", claimed, err)
	}
	if claimed, err := store.ClaimQueuedJobForWorkspace("legacy", ""); err != nil || !claimed {
		t.Fatalf("legacy Job claim = %v, %v; want true", claimed, err)
	}
}

func TestGetOrCreateJobTraceIDIsStableAndInheritsCandidate(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("job-trace", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	first, err := store.GetOrCreateJobTraceID("job-trace", "trace-parent")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.GetOrCreateJobTraceID("job-trace", "different-candidate")
	if err != nil {
		t.Fatal(err)
	}
	if first != "trace-parent" || second != first {
		t.Fatalf("trace IDs = %q then %q, want stable %q", first, second, "trace-parent")
	}
}

func TestGetOrCreateJobTraceIDRejectsMissingJob(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.GetOrCreateJobTraceID("missing", "candidate"); err == nil {
		t.Fatal("expected missing Job error")
	}
}

func TestWorkerFailureCanFinalizeClaimedJobBeforeExecutionStarts(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, tc := range []struct {
		name, terminal, reason string
		cancel                 bool
	}{
		{name: "failed", terminal: "failed", reason: "lock acquisition failed"},
		{name: "cancelled", terminal: "cancelled", reason: "worker shutdown", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "claimed-" + tc.name
			if err := store.ReserveJob(id, "task", "", ""); err != nil {
				t.Fatal(err)
			}
			if claimed, err := store.ClaimQueuedJob(id); err != nil || !claimed {
				t.Fatalf("claim = %v, %v", claimed, err)
			}

			var updated bool
			if tc.cancel {
				updated, err = store.CancelRunningJob(id, tc.reason)
			} else {
				updated, err = store.FailRunningJob(id, tc.reason)
			}
			if err != nil || !updated {
				t.Fatalf("finalize claimed Job = %v, %v", updated, err)
			}
			status, _, reason, err := store.JobResult(id)
			if err != nil {
				t.Fatal(err)
			}
			if status != tc.terminal || reason != tc.reason {
				t.Fatalf("Job result = %q/%q, want %q/%q", status, reason, tc.terminal, tc.reason)
			}
			if tc.cancel {
				if updated, err := store.FailRunningJob(id, "late failure"); err != nil || updated {
					t.Fatalf("late failure overwrote cancelled Job: updated=%v err=%v", updated, err)
				}
			} else {
				if updated, err := store.CancelRunningJob(id, "late cancellation"); err != nil || updated {
					t.Fatalf("late cancellation overwrote failed Job: updated=%v err=%v", updated, err)
				}
			}
		})
	}
}

func TestWorkerFinalizationResetsRunningStepsAtomically(t *testing.T) {
	for _, tc := range []struct {
		name     string
		finalize func(*Store, string) (bool, error)
	}{
		{name: "failed", finalize: func(store *Store, id string) (bool, error) {
			return store.FailRunningJob(id, "worker panic")
		}},
		{name: "cancelled", finalize: func(store *Store, id string) (bool, error) {
			return store.CancelRunningJob(id, "worker shutdown")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			id := "worker-step-" + tc.name
			if err := store.JobStart(id, "task", "", ""); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveStep(id, "interrupted", "coder", "work", "running", "", "", nil); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveStep(id, "completed", "coder", "work", "done", "ok", "", nil); err != nil {
				t.Fatal(err)
			}
			updated, err := tc.finalize(store, id)
			if err != nil || !updated {
				t.Fatalf("worker finalization = %v, %v", updated, err)
			}
			var jobStatus, interruptedStatus, completedStatus string
			if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", id).Scan(&jobStatus); err != nil {
				t.Fatal(err)
			}
			if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='interrupted'", id).Scan(&interruptedStatus); err != nil {
				t.Fatal(err)
			}
			if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='completed'", id).Scan(&completedStatus); err != nil {
				t.Fatal(err)
			}
			if jobStatus != tc.name || interruptedStatus != "pending" || completedStatus != "done" {
				t.Fatalf("inconsistent worker finalization: Job=%q interrupted=%q completed=%q", jobStatus, interruptedStatus, completedStatus)
			}
		})
	}
}

func TestWorkerFinalizationRollsBackJobWhenStepResetFails(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("worker-atomic", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("worker-atomic", "running", "coder", "work", "running", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_worker_step_reset
		BEFORE UPDATE OF status ON steps
		WHEN NEW.status = 'pending'
		BEGIN SELECT RAISE(ABORT, 'injected worker Step reset failure'); END`); err != nil {
		t.Fatal(err)
	}

	if updated, err := store.FailRunningJob("worker-atomic", "worker panic"); err == nil || updated {
		t.Fatalf("worker finalization = %v, %v; want atomic failure", updated, err)
	}
	var jobStatus, stepStatus string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='worker-atomic'").Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='worker-atomic'").Scan(&stepStatus); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "running" || stepStatus != "running" {
		t.Fatalf("failed worker transaction left partial state: Job=%q Step=%q", jobStatus, stepStatus)
	}
}

func TestListRecoverableJobsForWorkspaceIsBoundedAndExcludesUnsafeCandidates(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, job := range []struct {
		id, workspace string
	}{
		{"claimed-a", "workspace-a"},
		{"running-a", "workspace-a"},
		{"queued-a", "workspace-a"},
		{"failed-a", "workspace-a"},
		{"running-b", "workspace-b"},
		{"legacy-running", ""},
	} {
		if err := store.ReserveJob(job.id, "task "+job.id, job.workspace, "/"+job.workspace); err != nil {
			t.Fatal(err)
		}
		if job.id != "queued-a" {
			if claimed, err := store.ClaimQueuedJob(job.id); err != nil || !claimed {
				t.Fatalf("claim %s = %v, %v", job.id, claimed, err)
			}
		}
		if job.id == "running-a" || job.id == "failed-a" || job.id == "running-b" || job.id == "legacy-running" {
			if err := store.StartClaimedJob(job.id); err != nil {
				t.Fatalf("start %s: %v", job.id, err)
			}
		}
		if job.id == "failed-a" {
			if updated, err := store.FailRunningJob(job.id, "ordinary failure"); err != nil || !updated {
				t.Fatalf("fail %s = %v, %v", job.id, updated, err)
			}
		}
	}

	candidates, err := store.ListRecoverableJobsForWorkspace("workspace-a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 || candidates[0].ID != "claimed-a" || candidates[1].ID != "running-a" {
		t.Fatalf("recoverable candidates = %+v; want claimed-a and running-a only", candidates)
	}
	if candidates[0].WorkspaceID != "workspace-a" || candidates[0].Task != "task claimed-a" || candidates[0].AgentName != "general" {
		t.Fatalf("candidate metadata not preserved: %+v", candidates[0])
	}

	bounded, err := store.ListRecoverableJobsForWorkspace("workspace-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(bounded) != 1 || bounded[0].ID != "claimed-a" {
		t.Fatalf("bounded candidates = %+v; want only oldest claimed Job", bounded)
	}
	if _, err := store.ListRecoverableJobsForWorkspace("workspace-a", 0); err == nil {
		t.Fatal("expected non-positive recovery scan limit to be rejected")
	}
}

func TestListQueuedJobsAfterUsesStableFIFOAndScanHighWaterMark(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, id := range []string{"first", "second", "third"} {
		if err := store.ReserveJob(id, "task "+id, "workspace-a", "/workspace"); err != nil {
			t.Fatal(err)
		}
	}

	first, cursor, err := store.ListQueuedJobsForWorkspaceAfter("workspace-a", QueuedJobCursor{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].ID != "first" || first[0].QueueRowID <= 0 {
		t.Fatalf("first page = %+v; want first Job with a populated rowid", first)
	}
	if cursor.MaxRowID < first[0].QueueRowID || cursor.MaxCreatedAt < first[0].CreatedAt.Unix() {
		t.Fatalf("scan high-water mark = (%d,%d), before first row (%d,%d)",
			cursor.MaxCreatedAt, cursor.MaxRowID, first[0].CreatedAt.Unix(), first[0].QueueRowID)
	}

	// Simulate compaction deleting the highest rowid, then SQLite reusing that
	// rowid for a new arrival with a later created_at timestamp.
	if _, err := store.DB.Exec("DELETE FROM jobs WHERE id='third'"); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveJob("fourth", "task fourth", "workspace-a", "/workspace"); err != nil {
		t.Fatal(err)
	}
	var reusedRowID int64
	if err := store.DB.QueryRow("SELECT rowid FROM jobs WHERE id='fourth'").Scan(&reusedRowID); err != nil {
		t.Fatal(err)
	}
	if reusedRowID != cursor.MaxRowID {
		t.Fatalf("new Job rowid = %d, want reused high rowid %d for this regression", reusedRowID, cursor.MaxRowID)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET created_at=created_at+1000 WHERE id='fourth'"); err != nil {
		t.Fatal(err)
	}

	second, cursor, err := store.ListQueuedJobsForWorkspaceAfter("workspace-a", cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || second[0].ID != "second" {
		t.Fatalf("second page = %+v; want second Job", second)
	}
	end, _, err := store.ListQueuedJobsForWorkspaceAfter("workspace-a", cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(end) != 0 {
		t.Fatalf("bounded scan included a post-snapshot arrival: %+v", end)
	}

	// Resetting the cursor begins a new scan and makes the arrival visible.
	wrapped, _, err := store.ListQueuedJobsForWorkspaceAfter("workspace-a", QueuedJobCursor{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrapped) != 3 || wrapped[0].ID != "first" || wrapped[1].ID != "second" || wrapped[2].ID != "fourth" {
		t.Fatalf("wrapped scan = %+v; want [first second fourth]", wrapped)
	}
}

func TestListRecoverableJobsPageUsesStableFIFOScanBoundary(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	for _, id := range []string{"recover-a", "recover-b", "recover-c"} {
		if err := store.ReserveJob(id, "task", "workspace-a", root); err != nil {
			t.Fatal(err)
		}
		if claimed, err := store.ClaimQueuedJobForWorkspace(id, "workspace-a"); err != nil || !claimed {
			t.Fatalf("claim %s = %v, %v", id, claimed, err)
		}
		if err := store.StartClaimedJob(id); err != nil {
			t.Fatal(err)
		}
	}
	var cursor RecoverableJobCursor
	page, cursor, err := store.ListRecoverableJobsForWorkspacePage("workspace-a", cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].ID != "recover-a" {
		t.Fatalf("first page = %+v", page)
	}

	if err := store.ReserveJob("recover-new", "task", "workspace-a", root); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJobForWorkspace("recover-new", "workspace-a"); err != nil || !claimed {
		t.Fatalf("claim new Job = %v, %v", claimed, err)
	}
	if err := store.StartClaimedJob("recover-new"); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"recover-b", "recover-c"} {
		page, cursor, err = store.ListRecoverableJobsForWorkspacePage("workspace-a", cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) != 1 || page[0].ID != want {
			t.Fatalf("next page = %+v, want %s", page, want)
		}
	}
	page, _, err = store.ListRecoverableJobsForWorkspacePage("workspace-a", cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 0 {
		t.Fatalf("bounded scan included late arrival: %+v", page)
	}

	page, _, err = store.ListRecoverableJobsForWorkspacePage("workspace-a", RecoverableJobCursor{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].ID != "recover-a" {
		t.Fatalf("next scan did not restart from oldest candidate: %+v", page)
	}
}

func TestArchivedJobsAreExcludedFromWorkerQueueAndRecovery(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReserveJob("archive-queued", "historical queued job", "workspace-a", "/workspace-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='archive' WHERE id='archive-queued'"); err != nil {
		t.Fatal(err)
	}
	queued, err := store.ListQueuedJobsForWorkspace("workspace-a", 10)
	if err != nil || len(queued) != 0 {
		t.Fatalf("archive job appeared in queued scan: jobs=%+v err=%v", queued, err)
	}
	queuedPage, _, err := store.ListQueuedJobsForWorkspaceAfter("workspace-a", QueuedJobCursor{}, 10)
	if err != nil || len(queuedPage) != 0 {
		t.Fatalf("archive job appeared in paged queue scan: jobs=%+v err=%v", queuedPage, err)
	}
	if claimed, err := store.ClaimQueuedJobForWorkspace("archive-queued", "workspace-a"); err != nil || claimed {
		t.Fatalf("archive job was claimable: claimed=%v err=%v", claimed, err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET status='claimed' WHERE id='archive-queued'"); err != nil {
		t.Fatal(err)
	}
	if err := store.StartClaimedJob("archive-queued"); err == nil {
		t.Fatal("archive job unexpectedly started")
	}
	if finalized, err := store.FailRunningJob("archive-queued", "worker failure"); err != nil || finalized {
		t.Fatalf("worker failure finalizer mutated archive: finalized=%v err=%v", finalized, err)
	}
	if finalized, err := store.CancelRunningJob("archive-queued", "worker cancellation"); err != nil || finalized {
		t.Fatalf("worker cancellation finalizer mutated archive: finalized=%v err=%v", finalized, err)
	}

	if _, err := store.DB.Exec("UPDATE jobs SET status='running' WHERE id='archive-queued'"); err != nil {
		t.Fatal(err)
	}
	legacyRecoverable, err := store.ListRecoverableJobsForWorkspace("workspace-a", 10)
	if err != nil || len(legacyRecoverable) != 0 {
		t.Fatalf("archive job appeared in unpaged recovery scan: jobs=%+v err=%v", legacyRecoverable, err)
	}
	recoverable, err := store.ListRecoverableJobsForWorkspaceAfter("workspace-a", "", 10)
	if err != nil || len(recoverable) != 0 {
		t.Fatalf("archive job appeared in legacy recovery scan: jobs=%+v err=%v", recoverable, err)
	}
	recoverablePage, _, err := store.ListRecoverableJobsForWorkspacePage("workspace-a", RecoverableJobCursor{}, 10)
	if err != nil || len(recoverablePage) != 0 {
		t.Fatalf("archive job appeared in paged recovery scan: jobs=%+v err=%v", recoverablePage, err)
	}
}

// TestWorkerFinalizerRollsBackJobWhenStepResetFails verifies that a failed
// Step reset cannot leave a terminal Job with an interrupted Step still running.
func TestWorkerFinalizerRollsBackJobWhenStepResetFails(t *testing.T) {
	for _, tc := range []struct {
		name     string
		finalize func(*Store, string, string) (bool, error)
	}{
		{name: "failure", finalize: (*Store).FailRunningJob},
		{name: "cancellation", finalize: (*Store).CancelRunningJob},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			jobID := "worker-finalizer-rollback-" + tc.name
			if err := store.JobStart(jobID, "task", "", ""); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveStep(jobID, "interrupted", "coder", "work", "running", "", "", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(`CREATE TRIGGER reject_worker_finalizer_step_reset
				BEFORE UPDATE OF status ON steps
				WHEN NEW.status = 'pending'
				BEGIN SELECT RAISE(ABORT, 'injected worker Step reset failure'); END`); err != nil {
				t.Fatal(err)
			}

			updated, err := tc.finalize(store, jobID, "injected finalizer failure")
			if err == nil || updated {
				t.Fatalf("finalizer result = updated %t, err %v; want rollback error", updated, err)
			}
			var jobStatus, stepStatus string
			if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", jobID).Scan(&jobStatus); err != nil {
				t.Fatal(err)
			}
			if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='interrupted'", jobID).Scan(&stepStatus); err != nil {
				t.Fatal(err)
			}
			if jobStatus != "running" || stepStatus != "running" {
				t.Fatalf("failed finalizer left partial state: Job=%q Step=%q; want running/running", jobStatus, stepStatus)
			}
		})
	}
}
