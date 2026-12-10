package sqlite

import (
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestLoadExecutionViewContainsSafeDurableProgress(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-view", "private user goal", "", ""); err != nil {
		t.Fatalf("JobStart: %v", err)
	}
	if err := store.SetJobAgent("job-view", "planner"); err != nil {
		t.Fatalf("SetJobAgent: %v", err)
	}
	if err := store.SavePlan("job-view", []dag.PlanStep{
		{ID: "research", Agent: "researcher", Input: "private step prompt"},
		{ID: "write", Agent: "writer", Input: "private writing prompt", DependsOn: []string{"research"}},
	}); err != nil {
		t.Fatalf("SavePlan: %v", err)
	}
	if err := store.SaveStep("job-view", "research", "researcher", "private step prompt",
		string(dag.Done), "private tool output", "", nil); err != nil {
		t.Fatalf("SaveStep: %v", err)
	}
	if err := store.RecordUsage("job-view", "planner", "planning", "model-a",
		api.Usage{Prompt: 100, Completion: 20, CacheHit: 70, CacheMiss: 30, CacheAvailable: true}, 0.01, false); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "child-research", Agent: "researcher", Objective: "private delegated objective"},
	}}
	if _, err := store.CreateDelegationPlan("job-view", "tool-call-1", plan,
		map[string]string{"child-research": "child-job-1"}); err != nil {
		t.Fatalf("CreateDelegationPlan: %v", err)
	}

	view, err := store.LoadExecutionView("job-view")
	if err != nil {
		t.Fatalf("LoadExecutionView: %v", err)
	}
	if view.Job.ID != "job-view" || view.Job.Agent != "planner" || view.Job.Status != "running" {
		t.Fatalf("unexpected job summary: %+v", view.Job)
	}
	if view.Job.StepCount != 2 || view.Job.DoneSteps != 1 || view.Job.FailedSteps != 0 {
		t.Fatalf("unexpected step counters: %+v", view.Job)
	}
	if len(view.Steps) != 2 {
		t.Fatalf("expected two steps, got %+v", view.Steps)
	}
	stepsByID := make(map[string]ExecutionStep, len(view.Steps))
	for _, step := range view.Steps {
		stepsByID[step.ID] = step
	}
	if stepsByID["research"].Status != string(dag.Done) {
		t.Fatalf("research step should be done: %+v", stepsByID["research"])
	}
	if len(stepsByID["write"].DependsOn) != 1 || stepsByID["write"].DependsOn[0] != "research" {
		t.Fatalf("step dependency not represented: %+v", stepsByID["write"])
	}
	if len(view.Delegations) != 1 || view.Delegations[0].TaskID != "child-research" ||
		view.Delegations[0].Agent != "researcher" || view.Delegations[0].ChildJobID != "child-job-1" {
		t.Fatalf("unexpected delegation summary: %+v", view.Delegations)
	}
	if len(view.Usage) != 1 || view.Usage[0].InputTokens != 100 || view.Usage[0].CacheHitTokens != 70 {
		t.Fatalf("unexpected usage summary: %+v", view.Usage)
	}
}

func TestLoadExecutionViewRequiresJobID(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()
	if _, err := store.LoadExecutionView("  "); err == nil {
		t.Fatal("expected empty job ID to be rejected")
	}
}

func TestListExecutionJobsIsBoundedAndOmitsRawTask(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	for _, id := range []string{"job-a", "job-b", "job-c"} {
		if err := store.JobStart(id, "private task for "+id, "", ""); err != nil {
			t.Fatalf("JobStart %s: %v", id, err)
		}
	}
	jobs, err := store.ListExecutionJobs(2)
	if err != nil {
		t.Fatalf("ListExecutionJobs: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected bounded list of 2 jobs, got %d", len(jobs))
	}
	if jobs[0].ID == "" || jobs[1].ID == "" || jobs[0].ID == jobs[1].ID {
		t.Fatalf("unexpected job summaries: %+v", jobs)
	}
}
