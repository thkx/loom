package loop

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestAppExecutionViewUsesConfiguredReadStoreAndEventLog(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "app-execution-view.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "inspect project", "workspace", "/workspace"); err != nil {
		t.Fatal(err)
	}
	app := &App{WorkspaceID: "workspace", Store: store, EventLog: store}
	view, err := app.ExecutionView(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if view.Parent.ID != "parent" || view.Parent.Status != "running" {
		t.Fatalf("unexpected parent snapshot: %#v", view.Parent)
	}
	if len(view.Events) != 0 || len(view.Delegations) != 0 {
		t.Fatalf("new parent job should have an empty event/delegation projection: %#v", view)
	}
}

func TestAppExecutionViewRejectsOtherWorkspace(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "app-execution-view-workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("foreign-parent", "private task", "workspace-other", "/other-workspace"); err != nil {
		t.Fatal(err)
	}
	app := &App{WorkspaceID: "workspace-current", Store: store, EventLog: store}
	if _, err := app.ExecutionView(context.Background(), "foreign-parent"); err == nil {
		t.Fatal("execution view must reject a Job from another workspace")
	}
}

func TestAppLogsClassifierUsageIntoExecutionView(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "app-classifier-usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "unmatched task", "workspace", "/workspace"); err != nil {
		t.Fatal(err)
	}
	app := &App{WorkspaceID: "workspace", Store: store, EventLog: store}
	trace := &intent.ClassificationTrace{
		Request: api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "unmatched task"}}},
		Response: api.Response{
			Model: "classifier-model",
			Usage: api.Usage{Prompt: 12, Completion: 2, TokenUsageAvailable: true},
		},
	}
	if err := app.logClassificationTrace(context.Background(), "parent", trace); err != nil {
		t.Fatalf("log classifier usage: %v", err)
	}
	view, err := app.ExecutionView(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Events) != 1 || view.Events[0].Kind != "model_call" {
		t.Fatalf("expected one classifier model-call event, got %#v", view.Events)
	}
	if !view.Events[0].Usage.TokenUsageAvailable || view.Events[0].Usage.Prompt != 12 || view.Events[0].Usage.Completion != 2 {
		t.Fatalf("classifier usage missing from execution view: %#v", view.Events[0].Usage)
	}
}

func TestAppExecutionViewWithUnscopedAppRejectsWorkspaceBoundJob(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "app-execution-view-unscoped.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("private-parent", "private task", "workspace-private", "/private"); err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store, EventLog: store}
	if _, err := app.ExecutionView(context.Background(), "private-parent"); err == nil {
		t.Fatal("an App without a workspace identity must not read a workspace-bound Job")
	}
	if err := store.JobStart("legacy-parent", "legacy task", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ExecutionView(context.Background(), "legacy-parent"); err != nil {
		t.Fatalf("unscoped App should retain access to legacy unscoped Jobs: %v", err)
	}
}
