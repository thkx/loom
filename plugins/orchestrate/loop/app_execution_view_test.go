package loop

import (
	"context"
	"path/filepath"
	"testing"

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
