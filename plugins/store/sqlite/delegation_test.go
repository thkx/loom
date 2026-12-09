package sqlite

import (
	"path/filepath"
	"testing"
)

func TestDelegationTasksPersistAcrossStoreReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delegation.db")
	store, err := Open(path)
	if err != nil { t.Fatalf("open store: %v", err) }
	if err := store.JobStart("parent-job", "complete the feature", "workspace-1", "/work"); err != nil { t.Fatalf("create parent job: %v", err) }
	if err := store.CreateDelegation("delegation-1", "parent-job", "running"); err != nil { t.Fatalf("create delegation: %v", err) }
	if err := store.JobStart("child-job-1", "inspect API behavior", "workspace-1", "/work"); err != nil { t.Fatalf("create child job: %v", err) }
	task := DelegationTaskRow{DelegationID:"delegation-1", TaskID:"inspect", ChildJobID:"child-job-1", Agent:"researcher", Objective:"Inspect the API behavior.", Status:"running"}
	if err := store.CreateDelegationTask(task); err != nil { t.Fatalf("create delegation task: %v", err) }
	if err := store.UpdateDelegationTask("delegation-1", "inspect", "completed", "serialized child report", ""); err != nil { t.Fatalf("update delegation task: %v", err) }
	if err := store.EndDelegation("delegation-1", "completed"); err != nil { t.Fatalf("end delegation: %v", err) }
	if err := store.Close(); err != nil { t.Fatalf("close store: %v", err) }
	store, err = Open(path)
	if err != nil { t.Fatalf("reopen store: %v", err) }
	defer store.Close()
	rows, err := store.LoadDelegationTasks("delegation-1")
	if err != nil { t.Fatalf("load delegation tasks: %v", err) }
	if len(rows) != 1 { t.Fatalf("expected one persisted task, got %d", len(rows)) }
	got := rows[0]
	if got.TaskID != "inspect" || got.ChildJobID != "child-job-1" || got.Agent != "researcher" || got.Status != "completed" { t.Fatalf("unexpected persisted task: %+v", got) }
	if got.Report != "serialized child report" || got.Error != "" { t.Fatalf("unexpected persisted report/error: %+v", got) }
}

func TestDelegationTaskRejectsDuplicateIdentity(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "delegation-duplicate.db"))
	if err != nil { t.Fatalf("open store: %v", err) }
	defer store.Close()
	if err := store.CreateDelegation("delegation-1", "parent-job", "running"); err != nil { t.Fatalf("create delegation: %v", err) }
	row := DelegationTaskRow{DelegationID:"delegation-1", TaskID:"same", ChildJobID:"child-1", Agent:"worker", Objective:"Do work", Status:"pending"}
	if err := store.CreateDelegationTask(row); err != nil { t.Fatalf("create first task: %v", err) }
	row.ChildJobID = "child-2"
	if err := store.CreateDelegationTask(row); err == nil { t.Fatal("expected duplicate task identity to fail") }
}
