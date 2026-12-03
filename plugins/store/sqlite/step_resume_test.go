package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenMigratesLegacyStepsAndPersistsResumeMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = legacy.Exec(`CREATE TABLE jobs (
		id TEXT PRIMARY KEY, task TEXT NOT NULL, status TEXT NOT NULL,
		spent REAL DEFAULT 0, error TEXT, result TEXT, created_at INTEGER NOT NULL, ended_at INTEGER
	)`)
	if err != nil {
		legacy.Close()
		t.Fatalf("create legacy jobs table: %v", err)
	}
	_, err = legacy.Exec(`CREATE TABLE steps (
		job TEXT NOT NULL,
		id TEXT NOT NULL,
		agent TEXT,
		status TEXT NOT NULL,
		output TEXT,
		error TEXT,
		depends_on TEXT,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (job, id)
	)`)
	if err != nil {
		legacy.Close()
		t.Fatalf("create legacy steps table: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatalf("open and migrate legacy database: %v", err)
	}
	defer store.Close()

	const jobID = "migration-resume-job"
	if err := store.JobStart(jobID, "resume after migration", "workspace-migrated", "/work/project"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.SaveStep(jobID, "implement", "coder", "Apply the requested change.", "pending", "", "", []string{"inspect"}); err != nil {
		t.Fatalf("save step with resume metadata: %v", err)
	}
	workspaceID, workspacePath, err := store.JobWorkspace(jobID)
	if err != nil {
		t.Fatalf("load migrated job workspace: %v", err)
	}
	if workspaceID != "workspace-migrated" || workspacePath != "/work/project" {
		t.Fatalf("workspace identity was not persisted: id=%q path=%q", workspaceID, workspacePath)
	}
	rows, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load migrated step: %v", err)
	}
	step, ok := rows["implement"]
	if !ok {
		t.Fatal("expected implement step to be present")
	}
	if step.Agent != "coder" || step.Input != "Apply the requested change." {
		t.Fatalf("resume metadata was not persisted: %+v", step)
	}
	if len(step.DependsOn) != 1 || step.DependsOn[0] != "inspect" {
		t.Fatalf("step dependencies were not preserved: %+v", step.DependsOn)
	}
}
