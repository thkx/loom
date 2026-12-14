package sqlite

import (
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

func TestRecoverDoesNotReopenStepsForTerminalJobs(t *testing.T) {
	store, err := Open(t.TempDir() + "/loom.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, id := range []string{"interrupted", "completed", "cancelled"} {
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
	// Seed legacy terminal rows directly: current JobEnd correctly rejects
	// completing a Job while one of its Steps is still running. Recovery must
	// nevertheless leave pre-existing terminal Jobs and their stale Steps alone.
	for id, status := range map[string]string{"completed": "done", "cancelled": "cancelled"} {
		if _, err := store.DB.Exec("UPDATE jobs SET status=? WHERE id=?", status, id); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := store.Recover(); err != nil {
		t.Fatal(err)
	}

	want := map[string]struct {
		job  string
		step string
	}{
		"interrupted": {job: "failed", step: "pending"},
		"completed":   {job: "done", step: "running"},
		"cancelled":   {job: "cancelled", step: "running"},
	}
	for id, expected := range want {
		var jobStatus, stepStatus string
		if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", id).Scan(&jobStatus); err != nil {
			t.Fatal(err)
		}
		if err := store.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id='step'", id).Scan(&stepStatus); err != nil {
			t.Fatal(err)
		}
		if jobStatus != expected.job || stepStatus != expected.step {
			t.Errorf("Job %s recovery = job %q, step %q; want %q/%q",
				id, jobStatus, stepStatus, expected.job, expected.step)
		}
	}
}
