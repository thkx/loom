package sqlite

import (
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

func TestRecoverJobDoesNotMutateOtherRunningJobs(t *testing.T) {
	store, err := Open(t.TempDir() + "/loom.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, id := range []string{"interrupted", "still-running", "completed"} {
		if err := store.JobStart(id, "task", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := store.SavePlan(id, []dag.PlanStep{{ID: "step", Agent: "general", Input: "work"}}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveStep(id, "step", "general", "work", "running", "", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	// Preserve a legacy terminal row with a stale running Step. JobEnd now
	// rejects creating this state, but recovery must not mutate old terminal Jobs.
	if _, err := store.DB.Exec("UPDATE jobs SET status='done' WHERE id='completed'"); err != nil {
		t.Fatalf("seed completed Job: %v", err)
	}

	recovered, err := store.RecoverJob("interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}

	var targetStatus, otherStatus, completedStatus, targetStep, otherStep, completedStep string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='interrupted'").Scan(&targetStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='still-running'").Scan(&otherStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='completed'").Scan(&completedStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='interrupted' AND id='step'").Scan(&targetStep); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='still-running' AND id='step'").Scan(&otherStep); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='completed' AND id='step'").Scan(&completedStep); err != nil {
		t.Fatal(err)
	}
	if targetStatus != "failed" || targetStep != "pending" {
		t.Fatalf("target recovery = job %q, step %q; want failed/pending", targetStatus, targetStep)
	}
	if otherStatus != "running" || otherStep != "running" {
		t.Fatalf("unrelated job was mutated: job %q, step %q; want running/running", otherStatus, otherStep)
	}
	if completedStatus != "done" || completedStep != "running" {
		t.Fatalf("completed Job was mutated: job %q, step %q; want done/running", completedStatus, completedStep)
	}
}

func TestRecoverJobRecoversClaimedReservation(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("claimed", "task", "workspace-a", "/workspace-a"); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJobForWorkspace("claimed", "workspace-a"); err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	if _, err := store.RecoverJob("claimed"); err != nil {
		t.Fatal(err)
	}
	status, _, _, err := store.JobResult("claimed")
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("recovered claimed Job status = %q, want failed", status)
	}
}
