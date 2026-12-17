package sqlite

import (
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

func TestSavePlanIsAtomicAndPreservesExistingStepState(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const job = "atomic-plan-job"
	if err := store.SaveStep(job, "completed", "worker", "keep this", string(dag.Done), "already done", "", nil); err != nil {
		t.Fatalf("seed completed step: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_plan_insert BEFORE INSERT ON steps
		WHEN NEW.id = 'boom' BEGIN SELECT RAISE(ABORT, 'injected insert failure'); END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	plan := []dag.PlanStep{
		{ID: "completed", Agent: "worker", Input: "keep this"},
		{ID: "new-before-failure", Agent: "worker", Input: "new work"},
		{ID: "boom", Agent: "worker", Input: "injected failure"},
	}
	if err := store.SavePlan(job, plan); err == nil {
		t.Fatal("expected injected insert failure")
	}
	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load rows after rollback: %v", err)
	}
	if len(rows) != 1 || rows["completed"].Status != string(dag.Done) || rows["completed"].Output != "already done" {
		t.Fatalf("failed transaction changed existing state or left partial rows: %+v", rows)
	}
	if err := store.ValidatePlan(job, len(rows)); err != nil {
		t.Fatalf("failed transaction must not publish a completeness marker: %v", err)
	}

	if _, err := store.DB.Exec("DROP TRIGGER fail_plan_insert"); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if err := store.SavePlan(job, plan[:2]); err != nil {
		t.Fatalf("save complete plan: %v", err)
	}
	rows, err = store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load successful plan: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected two rows after commit, got %d", len(rows))
	}
	if rows["completed"].Status != string(dag.Done) || rows["completed"].Output != "already done" {
		t.Fatalf("atomic plan save overwrote completed state: %+v", rows["completed"])
	}
	if err := store.ValidatePlan(job, len(rows)); err != nil {
		t.Fatalf("validate committed plan: %v", err)
	}
	if err := store.ValidatePlan(job, len(rows)-1); err == nil {
		t.Fatal("expected incomplete marked plan to be rejected")
	}
}
