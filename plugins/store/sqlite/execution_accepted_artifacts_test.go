package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

func TestExecutionAcceptedArtifactsListsOnlyParentPublicationRecords(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "accepted-artifacts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("parent-1", "deliver project", "workspace-1", "/workspace-1"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("child-1", "implement", "workspace-1", "/workspace-1/child-1"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("other-parent", "other task", "workspace-2", "/workspace-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at)
		VALUES('parent-1','call-1',1,'{"version":1,"tasks":[{"id":"task-1","agent":"builder","objective":"build"}]}' ,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at)
		VALUES('parent-1','call-1','task-1',0,'child-1','{"id":"task-1","agent":"builder","objective":"build"}','completed',1,1)`); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		parent, workspace, status, target string
		created                           int64
	}{
		{"parent-1", "workspace-1", "accepted", "dist/app.tar.gz", 10},
		{"parent-1", "workspace-1", "conflict", "dist/other.tar.gz", 11},
	} {
		if _, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(
			workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			row.workspace, row.parent, "call-1", "task-1", "child-1", "ref-"+row.target,
			strings.Repeat("a", 64), row.target, 42, row.status, row.created, row.created); err != nil {
			t.Fatal(err)
		}
	}

	items, err := store.ExecutionAcceptedArtifacts(context.Background(), "parent-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected both accepted and conflict records, got %#v", items)
	}
	if items[0].Status != "accepted" || items[0].TargetName != "dist/app.tar.gz" ||
		items[0].ChildJobID != "child-1" || items[0].Size != 42 ||
		items[0].SHA256 != strings.Repeat("a", 64) {
		t.Fatalf("unexpected first publication record: %#v", items[0])
	}
	if items[1].Status != "conflict" || items[1].TargetName != "dist/other.tar.gz" {
		t.Fatalf("unexpected second publication record: %#v", items[1])
	}
	other, err := store.ExecutionAcceptedArtifacts(context.Background(), "other-parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("records from another workspace/parent leaked: %#v", other)
	}
	if _, err := store.ExecutionAcceptedArtifacts(nil, "parent-1"); err == nil {
		t.Fatal("nil context must be rejected")
	}
}

var _ executionview.AcceptedArtifactStore = (*Store)(nil)
