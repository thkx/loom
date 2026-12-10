package loop

import (
	"context"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestResumeCompletedDAGReturnsDurableResultWithoutReexecution(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("completed-dag", "finish the task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}
	if err := store.SavePlan("completed-dag", []dag.PlanStep{{
		ID: "step", Agent: "worker", Input: "do work",
	}}); err != nil {
		t.Fatalf("save DAG plan: %v", err)
	}
	if err := store.SaveStep("completed-dag", "step", "worker", "do work", "done", "step output", "", nil); err != nil {
		t.Fatalf("save completed step: %v", err)
	}
	if err := store.JobEnd("completed-dag", "done", 1, "durable final answer", ""); err != nil {
		t.Fatalf("finish Job: %v", err)
	}

	app := &App{Store: store}
	got, err := app.Resume(context.Background(), "completed-dag")
	if err != nil {
		t.Fatalf("resume completed DAG: %v", err)
	}
	if got != "durable final answer" {
		t.Fatalf("Resume result = %q, want durable snapshot", got)
	}
}

func TestResumeCancelledJobDoesNotRestartIt(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("cancelled-job", "cancel the task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}
	if err := store.SavePlan("cancelled-job", []dag.PlanStep{{
		ID: "step", Agent: "worker", Input: "do work",
	}}); err != nil {
		t.Fatalf("save DAG plan: %v", err)
	}
	if err := store.JobEnd("cancelled-job", "cancelled", 0, nil, "user cancelled"); err != nil {
		t.Fatalf("cancel Job: %v", err)
	}

	app := &App{Store: store}
	if _, err := app.Resume(context.Background(), "cancelled-job"); err == nil || !strings.Contains(err.Error(), "已被取消") {
		t.Fatalf("expected cancelled Job to be rejected, got %v", err)
	}
	status, _, errMsg, err := store.JobResult("cancelled-job")
	if err != nil {
		t.Fatalf("read Job after rejected Resume: %v", err)
	}
	if status != "cancelled" || errMsg != "user cancelled" {
		t.Fatalf("cancelled Job changed after rejected Resume: status=%q error=%q", status, errMsg)
	}
}
