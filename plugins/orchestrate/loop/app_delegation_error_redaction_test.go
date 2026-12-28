package loop

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestFinishChildRedactsRawExecutionErrorFromDurableJobAndReport(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "child-error-redaction.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const childJobID = "child-error-redaction"
	if err := store.JobStart(childJobID, "run child", "workspace-test", t.TempDir()); err != nil {
		t.Fatal(err)
	}

	const secretBody = "provider response contained PRIVATE-API-DETAIL-DO-NOT-PERSIST"
	report, err := (delegatedChildExecutor{app: &App{Store: store, Router: &router.Router{}}}).finishChild(
		context.Background(),
		delegation.Execution{
			Task:       delegation.Task{ID: "task-1", Agent: "worker"},
			ChildJobID: childJobID,
		},
		"",
		errors.New(secretBody),
		delegation.ReportFailed,
	)
	if err != nil {
		t.Fatalf("finishChild: %v", err)
	}
	if strings.Contains(report.Summary, secretBody) {
		t.Fatalf("child report leaked raw execution error: %q", report.Summary)
	}

	status, _, errMsg, err := store.JobResult(childJobID)
	if err != nil {
		t.Fatalf("read child JobResult: %v", err)
	}
	if status != "failed" {
		t.Fatalf("child Job status = %q, want failed", status)
	}
	if strings.Contains(errMsg, secretBody) {
		t.Fatalf("durable child Job error leaked raw execution error: %q", errMsg)
	}
	if errMsg == "" {
		t.Fatal("durable child Job error category is empty")
	}
}
