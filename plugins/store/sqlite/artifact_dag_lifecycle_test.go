package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

func TestOpenInitializesArtifactSchemaOnRuntimeStore(t *testing.T) {
	store := openArtifactTestStore(t)
	for _, table := range []string{"artifact_blobs", "artifact_refs"} {
		var name string
		if err := store.DB.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name); err != nil {
			t.Fatalf("artifact table %s was not initialized by Open: %v", table, err)
		}
	}
	var executionMode, dependencyFormat string
	if err := store.DB.QueryRow("SELECT execution_mode FROM jobs LIMIT 0").Scan(&executionMode); err != nil && err.Error() == "sql: no rows in result set" {
		t.Fatalf("unexpected query shape: %v", err)
	}
	if err := store.DB.QueryRow("SELECT depends_on_format FROM steps LIMIT 0").Scan(&dependencyFormat); err != nil && err.Error() == "sql: no rows in result set" {
		t.Fatalf("unexpected query shape: %v", err)
	}
	var foreignKeys int
	if err := store.DB.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Fatalf("SQLite foreign_keys pragma = %d, want 1", foreignKeys)
	}
}

func TestSavePlanFailsClosedWhenReplanWouldDeleteArtifactReferencedStep(t *testing.T) {
	store := openArtifactTestStore(t)
	ctx := context.Background()
	const jobID = "job-artifact-plan-guard"
	const workspaceID = "workspace-artifact-plan-guard"
	if err := store.JobStart(jobID, "artifact plan guard", workspaceID, "/workspace/artifact-plan-guard"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.SaveStep(jobID, "old-step", "agent", "", "pending", "", "", nil); err != nil {
		t.Fatalf("create pending step: %v", err)
	}
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: workspaceID,
		RefID:       "artifact-ref-old-step",
		JobID:       jobID,
		StepID:      "old-step",
		SourcePath:  "src/main.go",
		FileName:    "main.go",
		Reader:      strings.NewReader("artifact bytes"),
		MaxBytes:    1024,
	}); err != nil {
		t.Fatalf("capture artifact for old step: %v", err)
	}

	err := store.SavePlan(jobID, []dag.PlanStep{{ID: "replacement-step", Agent: "agent"}})
	if err == nil {
		t.Fatal("SavePlan succeeded after attempting to delete an artifact-referenced Step")
	}

	var oldCount, replacementCount, refCount int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM steps WHERE job=? AND id='old-step'", jobID).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM steps WHERE job=? AND id='replacement-step'", jobID).Scan(&replacementCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE id='artifact-ref-old-step'").Scan(&refCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 1 || replacementCount != 0 || refCount != 1 {
		t.Fatalf("failed replan did not roll back atomically: old=%d replacement=%d refs=%d", oldCount, replacementCount, refCount)
	}
}
