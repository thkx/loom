package dag

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/thkx/loom/kernel/session"
)

type planRecorder struct {
	mu   sync.Mutex
	rows map[string]StepRow
}

func newPlanRecorder() *planRecorder {
	return &planRecorder{rows: map[string]StepRow{}}
}

func (r *planRecorder) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[id] = StepRow{
		Agent: agent, Input: input, Status: status, Output: output,
		Error: errMsg, DependsOn: append([]string(nil), dependsOn...),
	}
	return nil
}

func (r *planRecorder) LoadSteps(job string) (map[string]StepRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := make(map[string]StepRow, len(r.rows))
	for id, row := range r.rows {
		rows[id] = row
	}
	return rows, nil
}

type generationOnlyPlanRecorder struct {
	*planRecorder
}

func (r *generationOnlyPlanRecorder) SaveStepAtGeneration(job, id, agent, input, status, output, errMsg string, dependsOn []string, generation int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return errors.New("generation update requires an existing Step row")
	}
	if row.Generation != generation {
		return errors.New("stale Step generation")
	}
	row.Agent = agent
	row.Input = input
	row.Status = status
	row.Output = output
	row.Error = errMsg
	row.DependsOn = append([]string(nil), dependsOn...)
	r.rows[id] = row
	return nil
}

type planCheckingRunner struct {
	recorder *planRecorder
	t        *testing.T
}

func (r planCheckingRunner) Run(_ context.Context, _ *session.Session, input string) (string, error) {
	rows, err := r.recorder.LoadSteps("plan-job")
	if err != nil {
		r.t.Errorf("load persisted plan before agent execution: %v", err)
		return "", err
	}
	if len(rows) != 2 {
		r.t.Errorf("expected the complete two-step plan to be persisted before execution, got %d rows", len(rows))
	}
	later, ok := rows["later"]
	if !ok || later.Agent != "worker" || later.Input != "prepare final report" {
		r.t.Errorf("downstream step metadata missing before first agent execution: present=%v row=%+v", ok, later)
	}
	return "done:" + input, nil
}

func TestExecutorPersistsCompletePlanBeforeRunningAgents(t *testing.T) {
	recorder := newPlanRecorder()
	d, err := New("plan-job", []*Step{
		{ID: "inspect", Agent: "worker", Input: "inspect source"},
		{ID: "later", Agent: "worker", Input: "prepare final report", DependsOn: []string{"inspect"}},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}

	exec := &Executor{
		Agents: map[string]AgentRunner{"worker": planCheckingRunner{recorder: recorder, t: t}},
		Saver:  recorder,
	}
	failed, err := exec.Run(context.Background(), d)
	if err != nil {
		t.Fatalf("run DAG: %v", err)
	}
	if failed != nil {
		t.Fatalf("unexpected failed step: %s", failed.ID)
	}
	rows, err := recorder.LoadSteps("plan-job")
	if err != nil {
		t.Fatalf("load final plan: %v", err)
	}
	if rows["inspect"].Status != string(Done) || rows["later"].Status != string(Done) {
		t.Fatalf("expected both steps to be persisted as done: %+v", rows)
	}
}

func TestExecutorSeedsLegacyPlanBeforeGenerationGuardedUpdates(t *testing.T) {
	recorder := &generationOnlyPlanRecorder{planRecorder: newPlanRecorder()}
	d, err := New("plan-job", []*Step{
		{ID: "inspect", Agent: "worker", Input: "inspect source"},
		{ID: "later", Agent: "worker", Input: "prepare final report", DependsOn: []string{"inspect"}},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}
	exec := &Executor{
		Agents: map[string]AgentRunner{"worker": planCheckingRunner{recorder: recorder.planRecorder, t: t}},
		Saver:  recorder,
	}
	failed, err := exec.Run(context.Background(), d)
	if err != nil {
		t.Fatalf("run DAG with legacy generation saver: %v", err)
	}
	if failed != nil {
		t.Fatalf("unexpected failed step: %s", failed.ID)
	}
	rows, err := recorder.LoadSteps("plan-job")
	if err != nil {
		t.Fatalf("load persisted plan: %v", err)
	}
	if rows["inspect"].Status != string(Done) || rows["later"].Status != string(Done) {
		t.Fatalf("expected both generation-guarded updates to persist: %+v", rows)
	}
}
