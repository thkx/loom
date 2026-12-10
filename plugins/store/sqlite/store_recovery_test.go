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

	for _, id := range []string{"interrupted", "still-running"} {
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

	recovered, err := store.RecoverJob("interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}

	var targetStatus, otherStatus, targetStep, otherStep string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='interrupted'").Scan(&targetStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='still-running'").Scan(&otherStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='interrupted' AND id='step'").Scan(&targetStep); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='still-running' AND id='step'").Scan(&otherStep); err != nil {
		t.Fatal(err)
	}
	if targetStatus != "failed" || targetStep != "pending" {
		t.Fatalf("target recovery = job %q, step %q; want failed/pending", targetStatus, targetStep)
	}
	if otherStatus != "running" || otherStep != "running" {
		t.Fatalf("unrelated job was mutated: job %q, step %q; want running/running", otherStatus, otherStep)
	}
}
