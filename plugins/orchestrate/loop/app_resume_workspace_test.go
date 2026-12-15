package loop

import (
	"context"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestResumeRejectsForeignWorkspaceBeforeRecoveryMutation(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const jobID = "foreign-running-job"
	if err := store.JobStart(jobID, "foreign workspace task", "workspace-a", "/workspace-a"); err != nil {
		t.Fatalf("create foreign running Job: %v", err)
	}

	app := &App{
		WorkspaceID:   "workspace-b",
		WorkspacePath: "/workspace-b",
		Store:         store,
	}
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("Resume must reject a Job owned by another workspace")
	}

	status, _, _, err := store.JobResult(jobID)
	if err != nil {
		t.Fatalf("read foreign Job after rejected Resume: %v", err)
	}
	if status != "running" {
		t.Fatalf("rejected cross-workspace Resume mutated foreign Job status to %q; want running", status)
	}
}
