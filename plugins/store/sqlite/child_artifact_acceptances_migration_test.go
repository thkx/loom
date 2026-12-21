package sqlite

import (
	"path/filepath"
	"testing"
)

func TestChildArtifactAcceptanceSchemaPersistsIdentityAndFollowsTaskRetention(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "parent task", "workspace", "/workspace/parent"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at) VALUES('parent','call',1,'{}',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at) VALUES('parent','call','task',0,'child','{}','completed',1,1)`); err != nil {
		t.Fatal(err)
	}
	_, err = store.DB.Exec(`INSERT INTO child_artifact_acceptances(workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		"workspace", "parent", "call", "task", "child", "ref",
		"0123456789012345678901234567890123456789012345678901234567890123", "result.txt", 12, "publishing", 10, 10)
	if err != nil {
		t.Fatalf("insert acceptance intent: %v", err)
	}
	var refID, status string
	var size int64
	if err := store.DB.QueryRow("SELECT artifact_ref,status,size FROM child_artifact_acceptances").Scan(&refID, &status, &size); err != nil {
		t.Fatal(err)
	}
	if refID != "ref" || status != "publishing" || size != 12 {
		t.Fatalf("acceptance snapshot = %q %q %d", refID, status, size)
	}
	if _, err := store.DB.Exec("DELETE FROM delegation_tasks WHERE parent_job='parent' AND tool_call_id='call' AND task_id='task'"); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM child_artifact_acceptances").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("acceptance rows should follow task retention, got %d", remaining)
	}
}

func TestChildArtifactAcceptanceSchemaRejectsMissingOrMismatchedTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance-invalid.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at) VALUES('parent','call',1,'{}',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at) VALUES('parent','call','task',0,'real-child','{}','completed',1,1)`); err != nil {
		t.Fatal(err)
	}
	insert := func(parent, child string) error {
		_, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at) VALUES('workspace',?,?,?, ?, 'ref', ?,'result.txt',1,'publishing',1,1)`,
			parent, "call", "task", child, "0123456789012345678901234567890123456789012345678901234567890123")
		return err
	}
	if err := insert("missing", "child"); err == nil {
		t.Fatal("acceptance without a persisted delegation task unexpectedly succeeded")
	}
	if err := insert("parent", "different-child"); err == nil {
		t.Fatal("acceptance with a Child Job different from the persisted task unexpectedly succeeded")
	}
	if err := insert("parent", "real-child"); err != nil {
		t.Fatalf("acceptance with exact persisted task identity failed: %v", err)
	}
}

func TestChildArtifactAcceptanceSchemaEnforcesImmutableIdentityAndTerminalStates(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance-immutable.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at) VALUES('parent','call',1,'{}',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at) VALUES('parent','call','task',0,'child','{}','completed',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at) VALUES('workspace','parent','call','task','child','ref',?,'result.txt',1,'publishing',1,1)`, "0123456789012345678901234567890123456789012345678901234567890123"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE child_artifact_acceptances SET child_job='other-child'"); err == nil {
		t.Fatal("acceptance identity was mutable")
	}
	if _, err := store.DB.Exec("UPDATE child_artifact_acceptances SET status='accepted'"); err != nil {
		t.Fatalf("publishing -> accepted transition failed: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE child_artifact_acceptances SET status='conflict'"); err == nil {
		t.Fatal("terminal acceptance status was mutable")
	}
}
