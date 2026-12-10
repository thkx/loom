package loop

import (
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/router"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestCancelledChildJobRemainsCancelledAcrossRecovery(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const childID = "cancelled-child"
	if err := store.JobStart(childID, "inspect API", "", ""); err != nil {
		t.Fatalf("start child job: %v", err)
	}

	execution := delegation.Execution{
		ParentJobID: "parent-job",
		ToolCallID:  "delegate-call",
		ChildJobID:  childID,
		Task: delegation.Task{
			ID: "inspect", Agent: "worker", Objective: "inspect API",
		},
	}
	executor := delegatedChildExecutor{app: &App{
		Store:  store,
		Router: &router.Router{},
	}}

	report, err := executor.finishChild(execution, "", session.ErrCanceledByUser, delegation.ReportCancelled)
	if err != nil {
		t.Fatalf("persist cancelled child: %v", err)
	}
	if report.Status != delegation.ReportCancelled {
		t.Fatalf("report status = %q, want cancelled", report.Status)
	}

	status, _, errMsg, err := store.JobResult(childID)
	if err != nil {
		t.Fatalf("read cancelled child snapshot: %v", err)
	}
	if status != "cancelled" || !errors.Is(errors.New(errMsg), session.ErrCanceledByUser) {
		t.Fatalf("child snapshot = (%q, %q), want cancelled/user cancellation", status, errMsg)
	}

	recovered, ok, err := executor.RecoverChild(t.Context(), execution)
	if err != nil {
		t.Fatalf("recover cancelled child: %v", err)
	}
	if !ok || recovered.Status != delegation.ReportCancelled {
		t.Fatalf("recovered report = (%+v, %v), want terminal cancelled report", recovered, ok)
	}
}
