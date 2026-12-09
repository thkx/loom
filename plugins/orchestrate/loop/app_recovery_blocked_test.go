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
	_, err = a.execWithReplan(context.Background(), d, "publish release")
	if !errors.Is(err, dag.ErrRecoveryBlocked) {
		t.Fatalf("expected recovery-blocked error, got %v", err)
	}
	if plannerCalls != 0 {
		t.Fatalf("planner was called %d times; unknown side effects must never trigger replan", plannerCalls)
	}
}
