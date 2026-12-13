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

func TestStepGenerationCASRejectsStaleExecutionAfterReset(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const job = "generation-cas"
	if err := store.JobStart(job, "test generation fencing", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStepAtGeneration(job, "a", "coder", "work", "running", "", "", nil, 0); err != nil {
		t.Fatalf("save initial generation: %v", err)
	}
	generations, err := store.ResetSteps(job, []string{"a"})
	if err != nil {
		t.Fatalf("reset step: %v", err)
	}
	if generations["a"] != 1 {
		t.Fatalf("reset generation = %d, want 1", generations["a"])
	}

	if err := store.SaveStepAtGeneration(job, "a", "coder", "work", "done", "stale result", "", nil, 0); err == nil {
		t.Fatal("stale generation write unexpectedly succeeded")
	}
	if err := store.SaveStepAtGeneration(job, "a", "coder", "work", "done", "current result", "", nil, 1); err != nil {
		t.Fatalf("save current generation: %v", err)
	}
	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatal(err)
	}
	step := rows["a"]
	if step.Generation != 1 || step.Status != "done" || step.Output != "current result" {
		t.Fatalf("unexpected persisted current-generation state: %+v", step)
	}
}

func TestResetStepsIsAtomicWhenAnyStepIsMissing(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const job = "generation-reset-atomic"
	if err := store.JobStart(job, "test atomic reset", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := store.SaveStepAtGeneration(job, id, "coder", "work", "done", "keep until commit", "", nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ResetSteps(job, []string{"a", "missing"}); err == nil {
		t.Fatal("expected reset of missing step to fail")
	}
	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		step := rows[id]
		if step.Generation != 0 || step.Status != "done" || step.Output != "keep until commit" {
			t.Fatalf("partial reset escaped rollback for %s: %+v", id, step)
		}
	}
}


func TestStepGenerationCASDoesNotResurrectDeletedStep(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const job = "generation-cas-deleted"
	if err := store.JobStart(job, "test deleted step fencing", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStepAtGeneration(job, "a", "coder", "old work", "running", "", "", nil, 0); err != nil {
		t.Fatalf("save initial generation: %v", err)
	}
	if _, err := store.DB.Exec("DELETE FROM steps WHERE job=? AND id=?", job, "a"); err != nil {
		t.Fatalf("delete superseded step: %v", err)
	}

	if err := store.SaveStepAtGeneration(job, "a", "coder", "old work", "done", "stale result", "", nil, 0); err == nil {
		t.Fatal("stale generation write unexpectedly recreated a deleted Step")
	}
	rows, err := store.LoadSteps(job)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := rows["a"]; exists {
		t.Fatalf("deleted Step was resurrected by stale write: %+v", rows["a"])
	}
}
