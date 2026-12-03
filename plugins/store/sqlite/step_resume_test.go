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


func TestJobExecutionModeMigrationDefaultsLegacyJobsToLive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-mode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE jobs (
		id TEXT PRIMARY KEY, task TEXT NOT NULL, status TEXT NOT NULL,
		spent REAL DEFAULT 0, error TEXT, result TEXT, created_at INTEGER NOT NULL, ended_at INTEGER
	);
	INSERT INTO jobs(id,task,status,created_at) VALUES('legacy','old','failed',1)`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mode, err := store.JobExecutionMode("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if mode != "live" {
		t.Fatalf("legacy job mode = %q, want live", mode)
	}
	if err := store.JobStart("new", "new task", "ws", "/work"); err != nil {
		t.Fatal(err)
	}
	mode, err = store.JobExecutionMode("new")
	if err != nil {
		t.Fatal(err)
	}
	if mode != "live" {
		t.Fatalf("new job mode = %q, want live", mode)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='unexpected' WHERE id='legacy'"); err == nil {
		t.Fatal("legacy schema migration must reject unsupported execution modes")
	}
}

func TestRecoverPreservesArchiveJobsAndSteps(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "recover.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, id := range []string{"live", "archive", "completed"} {
		if err := store.JobStart(id, id, "ws", "/work"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.JobEnd("completed", "done", 0, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("completed", "stale-running-step", "agent", "input", "running", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='archive' WHERE id='archive'"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"live", "archive"} {
		if err := store.SaveStep(id, "step", "agent", "input", "running", "", "", nil); err != nil {
			t.Fatal(err)
		}
	}

	recovered, err := store.Recover()
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered jobs = %d, want 1", recovered)
	}

	var liveStatus, archiveStatus, liveStep, archiveStep, completedStatus, completedStep string
	checks := []struct {
		query string
		dest  *string
	}{
		{"SELECT status FROM jobs WHERE id='live'", &liveStatus},
		{"SELECT status FROM jobs WHERE id='archive'", &archiveStatus},
		{"SELECT status FROM steps WHERE job='live'", &liveStep},
		{"SELECT status FROM steps WHERE job='archive'", &archiveStep},
		{"SELECT status FROM jobs WHERE id='completed'", &completedStatus},
		{"SELECT status FROM steps WHERE job='completed'", &completedStep},
	}
	for _, check := range checks {
		if err := store.DB.QueryRow(check.query).Scan(check.dest); err != nil {
			t.Fatal(err)
		}
	}

	if liveStatus != "failed" || liveStep != "pending" {
		t.Fatalf("live recovery mismatch: job=%q step=%q", liveStatus, liveStep)
	}
	if archiveStatus != "running" || archiveStep != "running" {
		t.Fatalf("archive history was mutated: job=%q step=%q", archiveStatus, archiveStep)
	}
	if completedStatus != "done" || completedStep != "running" {
		t.Fatalf("completed job with stale running step must remain untouched: job=%q step=%q", completedStatus, completedStep)
	}
}


func TestNewSchemaRejectsUnsupportedExecutionMode(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "execution-mode-check.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("job", "task", "ws", "/work"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='unexpected' WHERE id='job'"); err == nil {
		t.Fatal("new schema must reject unsupported execution modes")
	}
}


func TestRecoverRollsBackStepRecoveryWhenJobUpdateFails(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "recover-rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("job", "task", "ws", "/work"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job", "step", "agent", "input", "running", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_job_recovery
		BEFORE UPDATE OF status ON jobs
		WHEN NEW.status = 'failed'
		BEGIN
			SELECT RAISE(ABORT, 'injected job recovery failure');
		END`); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Recover(); err == nil {
		t.Fatal("expected Recover to fail when job recovery is rejected")
	}

	var jobStatus, stepStatus string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='job'").Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='job' AND id='step'").Scan(&stepStatus); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "running" || stepStatus != "running" {
		t.Fatalf("Recover must roll back the earlier step update atomically: job=%q step=%q", jobStatus, stepStatus)
	}
}
