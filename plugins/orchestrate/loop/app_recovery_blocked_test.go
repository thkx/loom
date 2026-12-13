package loop

import (
	"context"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/orchestrate/planner"
)

func TestExecWithReplanDoesNotReplanRecoveryBlockedStep(t *testing.T) {
	d, err := dag.New("job-recovery-blocked", []*dag.Step{{
		ID: "publish", Agent: "worker", Status: dag.Failed,
		Error: "[recovery-blocked] tool outcome unknown; operator reconciliation required",
	}})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}
	plannerCalls := 0
	a := &App{
		Host: plugin.NewHost(),
		Sess: session.NewRegistry(),
		Plan: &planner.Planner{Call: func(context.Context, api.Request) (*api.Response, error) {
			plannerCalls++
			return &api.Response{Content: "[]"}, nil
		}},
		MaxReplan: 2,
	}
	exec := &dag.Executor{}
	if err := exec.Prepare(d); err != nil {
		t.Fatalf("prepare DAG: %v", err)
	}
	_, err = a.execWithReplan(context.Background(), d, "publish release", exec)
	if !errors.Is(err, dag.ErrRecoveryBlocked) {
		t.Fatalf("expected recovery-blocked error, got %v", err)
	}
	if plannerCalls != 0 {
		t.Fatalf("planner was called %d times; unknown side effects must never trigger replan", plannerCalls)
	}
}

func TestExecWithReplanDoesNotReplanPersistenceBlockedStep(t *testing.T) {
	d, err := dag.New("job-persistence-blocked", []*dag.Step{{
		ID: "publish", Agent: "worker", Status: dag.Failed,
		Error: "[persistence-blocked] step succeeded but durable state could not be saved",
	}})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}
	plannerCalls := 0
	a := &App{
		Host: plugin.NewHost(),
		Sess: session.NewRegistry(),
		Plan: &planner.Planner{Call: func(context.Context, api.Request) (*api.Response, error) {
			plannerCalls++
			return &api.Response{Content: "[]"}, nil
		}},
		MaxReplan: 2,
	}
	exec := &dag.Executor{}
	if err := exec.Prepare(d); err != nil {
		t.Fatalf("prepare DAG: %v", err)
	}
	_, err = a.execWithReplan(context.Background(), d, "publish release", exec)
	if !errors.Is(err, dag.ErrPersistenceBlocked) {
		t.Fatalf("expected persistence-blocked error, got %v", err)
	}
	if plannerCalls != 0 {
		t.Fatalf("planner was called %d times; persistence failures must never trigger automatic replan", plannerCalls)
	}
}

func TestExecWithReplanDoesNotReplanAroundBlockedParallelFailure(t *testing.T) {
	d, err := dag.New("job-parallel-blocked", []*dag.Step{
		{ID: "ordinary", Agent: "worker", Status: dag.Failed, Error: "ordinary agent failure"},
		{ID: "blocked", Agent: "worker", Status: dag.Failed, Error: "[recovery-blocked] external side effect outcome is unknown"},
	})
	if err != nil {
		t.Fatalf("create DAG: %v", err)
	}
	plannerCalls := 0
	a := &App{
		Plan: &planner.Planner{Call: func(context.Context, api.Request) (*api.Response, error) {
			plannerCalls++
			return &api.Response{Content: "[]"}, nil
		}},
		MaxReplan: 2,
	}
	exec := &dag.Executor{}
	if err := exec.Prepare(d); err != nil {
		t.Fatalf("prepare DAG: %v", err)
	}
	_, err = a.execWithReplan(context.Background(), d, "publish release", exec)
	if !errors.Is(err, dag.ErrRecoveryBlocked) {
		t.Fatalf("expected recovery-blocked error, got %v", err)
	}
	if plannerCalls != 0 {
		t.Fatalf("planner was called %d times while another Step remained recovery-blocked", plannerCalls)
	}
}
