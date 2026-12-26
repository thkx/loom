package loop

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestFinishJobCompletesWithUnknownUsagePricingAndExposesIncompleteCost(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "unknown-usage-job.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("job-1", "finish despite unknown price", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordUsage("job-1", "agent", "default", "unpriced-model", 12, 4, 0, false, false); err != nil {
		t.Fatal(err)
	}

	app := &App{Store: store}
	if err := app.finishJob("job-1", "done", 99, "completed output", nil); err != nil {
		t.Fatalf("finishJob rejected unknown pricing: %v", err)
	}
	status, result, _, err := store.JobResult("job-1")
	if err != nil {
		t.Fatal(err)
	}
	if status != "done" || string(result) != "\"completed output\"" {
		t.Fatalf("terminal result status=%q result=%s, want done and completed output", status, result)
	}
	job, found, err := store.ExecutionJob(context.Background(), "job-1")
	if err != nil || !found {
		t.Fatalf("read execution job: found=%v err=%v", found, err)
	}
	if job.CostKnown || job.Spent != 0 {
		t.Fatalf("job cost metadata known=%v spent=%f, want incomplete and known subtotal 0", job.CostKnown, job.Spent)
	}
}

func TestFinishChildCompletesWithUnknownUsagePricingAndExposesIncompleteCost(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "unknown-usage-child.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("child-1", "finish child despite unknown price", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordUsage("child-1", "worker", "default", "unpriced-model", 20, 8, 0, false, false); err != nil {
		t.Fatal(err)
	}

	execution := delegation.Execution{
		ChildJobID: "child-1",
		Task:       delegation.Task{ID: "task-1", Agent: "worker", Objective: "complete work"},
	}
	executor := delegatedChildExecutor{app: &App{Store: store}}
	report, err := executor.finishChild(context.Background(), execution, "child output", nil, delegation.ReportCompleted)
	if err != nil {
		t.Fatalf("finishChild rejected unknown pricing: %v", err)
	}
	if report.Status != delegation.ReportCompleted || report.Summary != "child output" {
		t.Fatalf("unexpected child report: %+v", report)
	}
	status, result, _, err := store.JobResult("child-1")
	if err != nil {
		t.Fatal(err)
	}
	if status != "done" || string(result) != "\"child output\"" {
		t.Fatalf("child terminal result status=%q result=%s, want done and child output", status, result)
	}
	job, found, err := store.ExecutionJob(context.Background(), "child-1")
	if err != nil || !found {
		t.Fatalf("read child execution job: found=%v err=%v", found, err)
	}
	if job.CostKnown || job.Spent != 0 {
		t.Fatalf("child cost metadata known=%v spent=%f, want incomplete and known subtotal 0", job.CostKnown, job.Spent)
	}
}
