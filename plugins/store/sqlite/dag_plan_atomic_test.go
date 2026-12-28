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

func TestSavePlanReplacesSupersededNonTerminalStepsOnReplan(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const job = "replanned-job"
	if err := store.SaveStep(job, "completed", "researcher", "keep", string(dag.Done), "verified result", "", nil); err != nil {
		t.Fatalf("seed completed step: %v", err)
	}
	if err := store.SaveStep(job, "retry", "worker", "old approach", string(dag.Failed), "", "tool failed", nil); err != nil {
		t.Fatalf("seed failed step: %v", err)
	}
	if err := store.SaveStep(job, "obsolete", "worker", "superseded work", string(dag.Pending), "", "", nil); err != nil {
		t.Fatalf("seed obsolete step: %v", err)
	}

	// A planner may retain a failed step ID with a new definition, add new work,
	// and omit obsolete pending work. Completed results must remain untouched.
	plan := []dag.PlanStep{
		{ID: "completed", Agent: "researcher", Input: "keep"},
		{ID: "retry", Agent: "worker", Input: "new approach"},
		{ID: "new", Agent: "writer", Input: "finish the task"},
	}
	if err := store.SavePlan(job, plan); err != nil {
		t.Fatalf("save replanned DAG: %v", err)
	}

	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load replanned steps: %v", err)
	}
	if len(rows) != len(plan) {
		t.Fatalf("expected %d current plan rows, got %d: %+v", len(plan), len(rows), rows)
	}
	if rows["completed"].Status != string(dag.Done) || rows["completed"].Output != "verified result" {
		t.Fatalf("completed step state was not preserved: %+v", rows["completed"])
	}
	if rows["retry"].Input != "new approach" || rows["retry"].Status != string(dag.Pending) {
		t.Fatalf("failed step was not replaced with the new pending definition: %+v", rows["retry"])
	}
	if _, ok := rows["obsolete"]; ok {
		t.Fatal("superseded pending step should have been removed")
	}
	if err := store.ValidatePlan(job, len(rows)); err != nil {
		t.Fatalf("validate replanned DAG: %v", err)
	}
}

func TestSavePlanCannotDropOrRewriteCompletedStep(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const job = "completed-plan-job"
	if err := store.SaveStep(job, "completed", "worker", "original", string(dag.Done), "result", "", nil); err != nil {
		t.Fatalf("seed completed step: %v", err)
	}
	for _, plan := range [][]dag.PlanStep{
		{{ID: "replacement", Agent: "worker", Input: "new"}},
		{{ID: "completed", Agent: "worker", Input: "rewritten"}},
	} {
		if err := store.SavePlan(job, plan); err == nil {
			t.Fatal("expected replan that drops or rewrites a completed step to fail")
		}
	}
	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load steps after rejected replan: %v", err)
	}
	if len(rows) != 1 || rows["completed"].Output != "result" {
		t.Fatalf("rejected replan changed completed state: %+v", rows)
	}
}

func TestValidatePlanRejectsAllStepRowsMissing(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const job = "missing-all-plan-rows"
	plan := []dag.PlanStep{
		{ID: "research", Agent: "researcher", Input: "collect evidence"},
		{ID: "write", Agent: "writer", Input: "write summary", DependsOn: []string{"research"}},
	}
	if err := store.SavePlan(job, plan); err != nil {
		t.Fatalf("save complete plan: %v", err)
	}
	if _, err := store.DB.Exec("DELETE FROM steps WHERE job=?", job); err != nil {
		t.Fatalf("simulate loss of all step rows: %v", err)
	}
	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load damaged plan: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("expected all step rows to be missing, got %d", len(rows))
	}
	if err := store.ValidatePlan(job, len(rows)); err == nil {
		t.Fatal("expected completeness marker to reject an empty step set")
	}
}

func TestResetStepsRejectsRunningStepAtomically(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveStep("job-running", "step-a", "agent", "", "running", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResetSteps("job-running", []string{"step-a"}); err == nil {
		t.Fatal("expected running Step reset to be rejected")
	}
	var status string
	var generation int64
	if err := store.DB.QueryRow("SELECT status,generation FROM steps WHERE job=? AND id=?", "job-running", "step-a").Scan(&status, &generation); err != nil {
		t.Fatal(err)
	}
	if status != "running" || generation != 0 {
		t.Fatalf("rejected reset changed durable Step: status=%q generation=%d", status, generation)
	}
}

func TestSavePlanPreservesGenerationWhenStepIDIsRemovedAndReintroduced(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const job = "reintroduced-step-generation"
	if err := store.SavePlan(job, []dag.PlanStep{{ID: "reused", Agent: "worker", Input: "first definition"}}); err != nil {
		t.Fatalf("save initial plan: %v", err)
	}
	initial, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load initial plan: %v", err)
	}
	if initial["reused"].Generation != 0 {
		t.Fatalf("initial generation = %d, want 0", initial["reused"].Generation)
	}

	// Removing a non-terminal logical Step must retain its generation high-water
	// mark even though the row itself is deleted from the active plan.
	if err := store.SavePlan(job, []dag.PlanStep{{ID: "replacement", Agent: "worker", Input: "intermediate plan"}}); err != nil {
		t.Fatalf("remove reused Step: %v", err)
	}
	removed, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load plan after removal: %v", err)
	}
	if _, exists := removed["reused"]; exists {
		t.Fatal("removed Step unexpectedly remains in the active plan")
	}

	if err := store.SavePlan(job, []dag.PlanStep{{ID: "reused", Agent: "worker", Input: "reintroduced definition"}}); err != nil {
		t.Fatalf("reintroduce Step ID: %v", err)
	}
	reintroduced, err := store.LoadSteps(job)
	if err != nil {
		t.Fatalf("load reintroduced plan: %v", err)
	}
	step := reintroduced["reused"]
	if step.Generation != 1 || step.Input != "reintroduced definition" || step.Status != string(dag.Pending) {
		t.Fatalf("reintroduced Step = %+v, want pending generation 1 with new definition", step)
	}
	if err := store.SaveStepAtGeneration(job, "reused", step.Agent, step.Input, string(dag.Done), "stale result", "", nil, 0); err == nil {
		t.Fatal("stale generation-zero write unexpectedly succeeded after Step ID reuse")
	}
}
