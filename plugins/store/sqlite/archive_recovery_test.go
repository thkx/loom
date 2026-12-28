package sqlite

import (
	"path/filepath"
	"testing"
)

func TestRecoveryDoesNotMutateArchivedHistory(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "archive-recovery.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("archive-job", "imported history", "workspace-a", "/workspace-a"); err != nil {
		t.Fatalf("create archive fixture job: %v", err)
	}
	if err := store.SaveStep("archive-job", "inspect", "coder", "inspect", "running", "", "", nil); err != nil {
		t.Fatalf("create archive fixture step: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='archive' WHERE id='archive-job'"); err != nil {
		t.Fatalf("mark fixture as archive: %v", err)
	}

	if recovered, err := store.RecoverJob("archive-job"); err != nil || recovered != 0 {
		t.Fatalf("RecoverJob must ignore archive history: recovered=%d err=%v", recovered, err)
	}
	if recovered, err := store.Recover(); err != nil || recovered != 0 {
		t.Fatalf("database-wide Recover must ignore archive history: recovered=%d err=%v", recovered, err)
	}
	var jobStatus, stepStatus, mode string
	if err := store.DB.QueryRow("SELECT status,execution_mode FROM jobs WHERE id='archive-job'").Scan(&jobStatus, &mode); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='archive-job' AND id='inspect'").Scan(&stepStatus); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "running" || stepStatus != "running" || mode != "archive" {
		t.Fatalf("archive history was mutated: job=%q step=%q mode=%q", jobStatus, stepStatus, mode)
	}
}

func TestRecoveryStillRepairsLiveJobs(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "live-recovery.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("live-job", "interrupted work", "workspace-a", "/workspace-a"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("live-job", "inspect", "coder", "inspect", "running", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if recovered, err := store.Recover(); err != nil || recovered != 1 {
		t.Fatalf("live job recovery failed: recovered=%d err=%v", recovered, err)
	}
	var jobStatus, stepStatus string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='live-job'").Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT status FROM steps WHERE job='live-job' AND id='inspect'").Scan(&stepStatus); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "failed" || stepStatus != "pending" {
		t.Fatalf("live recovery state mismatch: job=%q step=%q", jobStatus, stepStatus)
	}
}
