package sqlite

import (
	"sync"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestJobEndRejectsNonTerminalStatuses(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-1", "task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}

	for _, status := range []string{"", "queued", "claimed", "running", "unknown"} {
		t.Run(status, func(t *testing.T) {
			if err := store.JobEnd("job-1", status, 0, nil, ""); err == nil {
				t.Fatalf("JobEnd accepted non-terminal status %q", status)
			}
			got, err := store.JobStatus("job-1")
			if err != nil {
				t.Fatalf("read Job status: %v", err)
			}
			if got != "running" {
				t.Fatalf("invalid terminal transition changed Job status to %q", got)
			}
		})
	}

	if err := store.JobEnd("job-1", "done", 0, "result", ""); err != nil {
		t.Fatalf("JobEnd rejected valid terminal status: %v", err)
	}
}

func TestJobEndCannotOverwriteTerminalOrUnstartedJobs(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	for _, status := range []string{"queued", "claimed"} {
		t.Run(status, func(t *testing.T) {
			if _, err := store.DB.Exec("INSERT INTO jobs(id,task,status,created_at) VALUES(?,?,?,?)",
				"job-"+status, "task", status, 1); err != nil {
				t.Fatalf("insert %s Job: %v", status, err)
			}
			if err := store.JobEnd("job-"+status, "done", 0, "unexpected", ""); err == nil {
				t.Fatalf("JobEnd must not finalize a %s Job", status)
			}
			got, err := store.JobStatus("job-" + status)
			if err != nil {
				t.Fatalf("read %s Job status: %v", status, err)
			}
			if got != status {
				t.Fatalf("%s Job status changed to %q", status, got)
			}
		})
	}

	if err := store.JobStart("job-terminal", "task", "", ""); err != nil {
		t.Fatalf("start terminal Job: %v", err)
	}
	if err := store.JobEnd("job-terminal", "done", 0, "original", ""); err != nil {
		t.Fatalf("finish Job: %v", err)
	}
	for _, status := range []string{"failed", "cancelled", "done"} {
		t.Run("terminal-"+status, func(t *testing.T) {
			if err := store.JobEnd("job-terminal", status, 99, "overwritten", "late update"); err == nil {
				t.Fatalf("JobEnd must not overwrite terminal state with %q", status)
			}
			got, err := store.JobStatus("job-terminal")
			if err != nil {
				t.Fatalf("read terminal Job status: %v", err)
			}
			if got != "done" {
				t.Fatalf("terminal Job status changed to %q", got)
			}
			var result, message string
			if err := store.DB.QueryRow("SELECT result,error FROM jobs WHERE id=?", "job-terminal").Scan(&result, &message); err != nil {
				t.Fatalf("read terminal snapshot: %v", err)
			}
			if result != "\"original\"" || message != "" {
				t.Fatalf("terminal snapshot was overwritten: result=%q error=%q", result, message)
			}
		})
	}
}

func TestFailedJobCanBeFinalizedAfterResume(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-resume-finalize", "task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}
	if err := store.JobEnd("job-resume-finalize", "failed", 0, nil, "interrupted"); err != nil {
		t.Fatalf("mark Job failed: %v", err)
	}
	if err := store.JobEnd("job-resume-finalize", "done", 1.5, "resumed result", ""); err != nil {
		t.Fatalf("finalize resumed Job: %v", err)
	}
	got, err := store.JobStatus("job-resume-finalize")
	if err != nil {
		t.Fatalf("read resumed Job status: %v", err)
	}
	if got != "done" {
		t.Fatalf("resumed Job status = %q, want done", got)
	}
}

func TestRecoverJobRollsBackJobWhenStepResetFails(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-recovery-atomic", "task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}
	if err := store.SaveStep("job-recovery-atomic", "step-1", "general", "work", "running", "", "", nil); err != nil {
		t.Fatalf("save running Step: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_recovery_step_reset
		BEFORE UPDATE OF status ON steps
		WHEN NEW.status = 'pending'
		BEGIN SELECT RAISE(ABORT, 'injected Step reset failure'); END`); err != nil {
		t.Fatalf("install failure-injection trigger: %v", err)
	}

	if _, err := store.RecoverJob("job-recovery-atomic"); err == nil {
		t.Fatal("RecoverJob succeeded despite injected Step reset failure")
	}

	var jobStatus, stepStatus string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", "job-recovery-atomic").Scan(&jobStatus); err != nil {
		t.Fatalf("read Job status: %v", err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id=?", "job-recovery-atomic", "step-1").Scan(&stepStatus); err != nil {
		t.Fatalf("read Step status: %v", err)
	}
	if jobStatus != "running" || stepStatus != "running" {
		t.Fatalf("failed recovery left partial state: Job=%q Step=%q; want running/running", jobStatus, stepStatus)
	}
}

func TestJobEndKeepsJobAndStepStatesConsistent(t *testing.T) {
	for _, terminal := range []string{"failed", "cancelled"} {
		t.Run(terminal, func(t *testing.T) {
			store, err := Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err := store.JobStart("job-"+terminal, "task", "", ""); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveStep("job-"+terminal, "interrupted", "coder", "work", "running", "", "", nil); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveStep("job-"+terminal, "completed", "coder", "work", "done", "ok", "", nil); err != nil {
				t.Fatal(err)
			}
			if err := store.JobEnd("job-"+terminal, terminal, 0, nil, "stopped"); err != nil {
				t.Fatalf("JobEnd: %v", err)
			}
			var jobStatus, interruptedStatus, completedStatus string
			if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", "job-"+terminal).Scan(&jobStatus); err != nil {
				t.Fatal(err)
			}
			if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='interrupted'", "job-"+terminal).Scan(&interruptedStatus); err != nil {
				t.Fatal(err)
			}
			if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='completed'", "job-"+terminal).Scan(&completedStatus); err != nil {
				t.Fatal(err)
			}
			if jobStatus != terminal || interruptedStatus != "pending" || completedStatus != "done" {
				t.Fatalf("inconsistent terminal snapshot: Job=%q interrupted=%q completed=%q", jobStatus, interruptedStatus, completedStatus)
			}
		})
	}

	t.Run("done rejects running steps", func(t *testing.T) {
		store, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		if err := store.JobStart("job-done-running-step", "task", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveStep("job-done-running-step", "unfinished", "coder", "work", "running", "", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := store.JobEnd("job-done-running-step", "done", 0, nil, ""); err == nil {
			t.Fatal("JobEnd marked Job done while a Step remained running")
		}
		var jobStatus, stepStatus string
		if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='job-done-running-step'").Scan(&jobStatus); err != nil {
			t.Fatal(err)
		}
		if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='job-done-running-step'").Scan(&stepStatus); err != nil {
			t.Fatal(err)
		}
		if jobStatus != "running" || stepStatus != "running" {
			t.Fatalf("rejected completion changed state: Job=%q Step=%q", jobStatus, stepStatus)
		}
	})

	t.Run("step reset failure rolls back Job terminal update", func(t *testing.T) {
		store, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		if err := store.JobStart("job-finish-atomic", "task", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveStep("job-finish-atomic", "running", "coder", "work", "running", "", "", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.Exec(`CREATE TRIGGER reject_finish_step_reset
			BEFORE UPDATE OF status ON steps
			WHEN NEW.status = 'pending'
			BEGIN SELECT RAISE(ABORT, 'injected Step reset failure'); END`); err != nil {
			t.Fatal(err)
		}
		if err := store.JobEnd("job-finish-atomic", "failed", 0, nil, "interrupted"); err == nil {
			t.Fatal("JobEnd succeeded despite injected Step reset failure")
		}
		var jobStatus, stepStatus string
		if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='job-finish-atomic'").Scan(&jobStatus); err != nil {
			t.Fatal(err)
		}
		if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='job-finish-atomic'").Scan(&stepStatus); err != nil {
			t.Fatal(err)
		}
		if jobStatus != "running" || stepStatus != "running" {
			t.Fatalf("failed terminal transaction left partial state: Job=%q Step=%q", jobStatus, stepStatus)
		}
	})
}

func TestJobEndRequiresDelegatedChildrenToBeTerminal(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("parent-job", "coordinate delegated work", "", ""); err != nil {
		t.Fatalf("start parent Job: %v", err)
	}
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "researcher", Objective: "research the API",
		}},
	}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{
		"research": "child-job",
	}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}

	if err := store.JobEnd("parent-job", "done", 0, "premature", ""); err == nil {
		t.Fatal("parent Job completed while delegated task was still planned")
	}
	if status, err := store.JobStatus("parent-job"); err != nil || status != "running" {
		t.Fatalf("rejected planned delegation changed parent status: status=%q err=%v", status, err)
	}

	if _, status, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "research"); err != nil {
		t.Fatalf("materialize child Job: %v", err)
	} else if status != "running" || !created {
		t.Fatalf("child materialization = status %q created %v, want running/true", status, created)
	}
	if err := store.JobEnd("parent-job", "done", 0, "premature", ""); err == nil {
		t.Fatal("parent Job completed while delegated task and child Job were running")
	}

	// Simulate a contradictory persisted snapshot: the delegation report says
	// completed, but the child Job itself is still running. The Job table remains
	// authoritative for whether child execution has actually terminated.
	report := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher",
		Status: delegation.ReportCompleted, Summary: "research complete",
	}
	if err := store.UpdateDelegationExecution("parent-job", "delegate-call", "research", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("persist terminal delegation report fixture: %v", err)
	}
	if err := store.JobEnd("parent-job", "done", 0, "premature", ""); err == nil {
		t.Fatal("parent Job completed while its child Job was still running despite a terminal report")
	}

	if err := store.JobEnd("child-job", "done", 0, "research complete", ""); err != nil {
		t.Fatalf("finish child Job: %v", err)
	}
	if err := store.UpdateDelegationExecution("parent-job", "delegate-call", "research", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("persist terminal child report: %v", err)
	}
	if err := store.JobEnd("parent-job", "done", 0, "all delegated work complete", ""); err != nil {
		t.Fatalf("complete parent after child and report are terminal: %v", err)
	}
}

// TestJobEndConcurrentCompletionHasSingleWinner verifies that two concurrent
// terminal writes cannot both publish a successful terminal snapshot.
func TestJobEndConcurrentCompletionHasSingleWinner(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-concurrent-finish", "task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, result := range []string{"result-a", "result-b"} {
		result := result
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- store.JobEnd("job-concurrent-finish", "done", 1, result, "")
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	successes, failures := 0, 0
	for err := range errs {
		if err == nil {
			successes++
		} else {
			failures++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("concurrent JobEnd results: successes=%d failures=%d; want exactly one winner", successes, failures)
	}

	status, result, message, err := store.JobResult("job-concurrent-finish")
	if err != nil {
		t.Fatalf("read terminal Job snapshot: %v", err)
	}
	if status != "done" {
		t.Fatalf("Job status = %q, want done", status)
	}
	if message != "" {
		t.Fatalf("Job error = %q, want empty", message)
	}
	if string(result) != `"result-a"` && string(result) != `"result-b"` {
		t.Fatalf("unexpected winning result snapshot: %s", result)
	}
}

// TestWorkerFinalizersHaveSingleTerminalWinner verifies that timeout/failure
// and cancellation racing at the worker boundary cannot publish conflicting
// terminal states or leave interrupted Steps marked as running.
func TestWorkerFinalizersHaveSingleTerminalWinner(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.ReserveJob("job-worker-finalize-race", "task", "", ""); err != nil {
		t.Fatalf("reserve Job: %v", err)
	}
	claimed, err := store.ClaimQueuedJob("job-worker-finalize-race")
	if err != nil || !claimed {
		t.Fatalf("claim Job: claimed=%t err=%v", claimed, err)
	}
	if err := store.StartClaimedJob("job-worker-finalize-race"); err != nil {
		t.Fatalf("start Job: %v", err)
	}
	if err := store.SaveStep("job-worker-finalize-race", "interrupted", "coder", "work", "running", "", "", nil); err != nil {
		t.Fatalf("save running Step: %v", err)
	}

	start := make(chan struct{})
	type outcome struct {
		updated bool
		err     error
	}
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	finalizers := []func(string, string) (bool, error){
		store.FailRunningJob,
		store.CancelRunningJob,
	}
	for _, finalize := range finalizers {
		finalize := finalize
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			updated, err := finalize("job-worker-finalize-race", "worker boundary race")
			outcomes <- outcome{updated: updated, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	winners := 0
	for result := range outcomes {
		if result.err != nil {
			t.Fatalf("worker finalizer failed: %v", result.err)
		}
		if result.updated {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("worker finalizer winners = %d, want exactly one", winners)
	}

	var jobStatus, stepStatus string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", "job-worker-finalize-race").Scan(&jobStatus); err != nil {
		t.Fatalf("read Job status: %v", err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='interrupted'", "job-worker-finalize-race").Scan(&stepStatus); err != nil {
		t.Fatalf("read Step status: %v", err)
	}
	if jobStatus != "failed" && jobStatus != "cancelled" {
		t.Fatalf("Job status = %q, want failed or cancelled", jobStatus)
	}
	if stepStatus != "pending" {
		t.Fatalf("interrupted Step status = %q, want pending", stepStatus)
	}
}
