package dag

import (
	"context"
	"errors"
	"strings"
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

type failAfterPlanWrites struct {
	*planRecorder
	failAt int
	writes int
}

func (s *failAfterPlanWrites) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	s.writes++
	if s.writes == s.failAt {
		return errors.New("injected plan persistence failure")
	}
	return s.planRecorder.SaveStep(job, id, agent, input, status, output, errMsg, dependsOn)
}

type countingPlanRunner struct{ calls int }

func (r *countingPlanRunner) Run(context.Context, *session.Session, string) (string, error) {
	r.calls++
	return "unexpected execution", nil
}

func TestExecutorStopsAfterPartialPlanPersistenceFailure(t *testing.T) {
	recorder := &failAfterPlanWrites{planRecorder: newPlanRecorder(), failAt: 2}
	runner := &countingPlanRunner{}
	d, err := New("partial-plan-job", []*Step{
		{ID: "first", Agent: "worker", Input: "first task"},
		{ID: "second", Agent: "worker", Input: "second task", DependsOn: []string{"first"}},
		{ID: "third", Agent: "worker", Input: "third task", DependsOn: []string{"second"}},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}

	exec := &Executor{Agents: map[string]AgentRunner{"worker": runner}, Saver: recorder}
	_, err = exec.Run(context.Background(), d)
	if err == nil || !strings.Contains(err.Error(), "injected plan persistence failure") {
		t.Fatalf("expected injected plan persistence error, got %v", err)
	}
	if runner.calls != 0 {
		t.Fatalf("agent execution started before plan publication completed: calls=%d", runner.calls)
	}
	rows, err := recorder.LoadSteps("partial-plan-job")
	if err != nil {
		t.Fatalf("load partial persisted plan: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected the failure injection to leave one partial row, got %d", len(rows))
	}
}
