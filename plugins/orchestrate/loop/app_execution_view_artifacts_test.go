package loop

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestAppExecutionViewIncludesAcceptedArtifactLedger(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "execution-artifacts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "deliver", "workspace", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("child", "build", "workspace", "/workspace/child"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at)
		VALUES('parent','call-1',1,'{"version":1,"tasks":[{"id":"task-1","agent":"builder","objective":"build"}]}' ,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at)
		VALUES('parent','call-1','task-1',0,'child','{"id":"task-1","agent":"builder","objective":"build"}','completed',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(
		workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
	) VALUES('workspace','parent','call-1','task-1','child','artifact-1',?,'dist/app.tar.gz',128,'accepted',1000,1000)`,
		strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	view, err := (&App{WorkspaceID: "workspace", Store: store, EventLog: store}).ExecutionView(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.AcceptedArtifacts) != 1 {
		t.Fatalf("accepted artifact ledger missing from execution view: %#v", view.AcceptedArtifacts)
	}
	got := view.AcceptedArtifacts[0]
	if got.TargetName != "dist/app.tar.gz" || got.Status != "accepted" ||
		got.ChildJobID != "child" || got.Size != 128 {
		t.Fatalf("unexpected accepted artifact projection: %#v", got)
	}
}
