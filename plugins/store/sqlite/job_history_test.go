package sqlite

import (
	"strings"
	"testing"
)

func TestListJobSummariesReturnsNewestBoundedMetadata(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	longTask := strings.Repeat("x", 200)
	if err := store.ReserveJobWithAgent("old", longTask, "researcher", "w", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveJobWithAgent("new", "new task", "builder", "w", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimQueuedJob("old"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET status='done',ended_at=created_at+1 WHERE id='old'"); err != nil {
		t.Fatal(err)
	}

	items, err := store.ListJobSummaries(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "new" || items[1].ID != "old" {
		t.Fatalf("history order = %+v", items)
	}
	if len(items[1].Task) != 160 || !strings.HasSuffix(items[1].Task, "...") {
		t.Fatalf("task preview length/content = %d/%q", len(items[1].Task), items[1].Task)
	}
	if items[1].EndedAt == nil || items[1].Status != "done" || items[1].Agent != "researcher" {
		t.Fatalf("completed Job summary = %+v", items[1])
	}
	if _, err := store.ListJobSummaries(101); err == nil {
		t.Fatal("expected over-limit history query to be rejected")
	}
}

func TestListJobSummariesForWorkspaceDoesNotCrossWorkspaceBoundary(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, job := range []struct {
		id, workspace string
	}{
		{"current-a", "workspace-a"},
		{"current-b", "workspace-a"},
		{"foreign", "workspace-b"},
		{"legacy", ""},
	} {
		if err := store.ReserveJobWithAgent(job.id, job.id+" task", "general", job.workspace, "/workspace"); err != nil {
			t.Fatal(err)
		}
	}

	items, err := store.ListJobSummariesForWorkspace("workspace-a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "current-b" || items[1].ID != "current-a" {
		t.Fatalf("workspace-a history = %+v", items)
	}
	legacy, err := store.ListJobSummariesForWorkspace("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != 1 || legacy[0].ID != "legacy" {
		t.Fatalf("unscoped history must not include workspace Jobs: %+v", legacy)
	}
}
