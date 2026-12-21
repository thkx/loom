package sqlite

import (
	"database/sql"
	"fmt"
)

// ensureChildArtifactAcceptanceSchema persists the intent and outcome of
// publishing a Child artifact into its Parent workspace. The task foreign key
// deliberately follows delegation task retention; artifact provenance is
// snapshotted so deleting an Artifact Ref cannot erase an acceptance record.
func ensureChildArtifactAcceptanceSchema(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS child_artifact_acceptances (
		workspace_id TEXT NOT NULL,
		parent_job TEXT NOT NULL,
		tool_call_id TEXT NOT NULL,
		task_id TEXT NOT NULL,
		child_job TEXT NOT NULL,
		artifact_ref TEXT NOT NULL,
		artifact_sha256 TEXT NOT NULL CHECK(length(artifact_sha256)=64),
		target_name TEXT NOT NULL CHECK(length(target_name)>0),
		size INTEGER NOT NULL CHECK(size>=0),
		status TEXT NOT NULL CHECK(status IN ('publishing', 'accepted', 'conflict')),
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY(workspace_id, parent_job, tool_call_id, task_id, child_job, artifact_ref, target_name),
		FOREIGN KEY(parent_job, tool_call_id, task_id)
			REFERENCES delegation_tasks(parent_job, tool_call_id, task_id) ON DELETE CASCADE
	);
	CREATE INDEX IF NOT EXISTS idx_child_artifact_acceptances_parent
		ON child_artifact_acceptances(workspace_id, parent_job, created_at);`)
	if err != nil {
		return fmt.Errorf("create Child artifact acceptance ledger: %w", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS child_artifact_acceptances_child_matches_task
		BEFORE INSERT ON child_artifact_acceptances
		WHEN NOT EXISTS (
			SELECT 1 FROM delegation_tasks
			WHERE parent_job=NEW.parent_job AND tool_call_id=NEW.tool_call_id
				AND task_id=NEW.task_id AND child_job=NEW.child_job
		)
		BEGIN
			SELECT RAISE(ABORT, 'Child Job does not match persisted delegation task');
		END`); err != nil {
		return fmt.Errorf("protect Child artifact acceptance delegation identity: %w", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS child_artifact_acceptances_identity_immutable
		BEFORE UPDATE OF workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,created_at
		ON child_artifact_acceptances
		BEGIN
			SELECT RAISE(ABORT, 'Child artifact acceptance identity is immutable');
		END`); err != nil {
		return fmt.Errorf("protect Child artifact acceptance identity: %w", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS child_artifact_acceptances_status_transition
		BEFORE UPDATE OF status ON child_artifact_acceptances
		WHEN OLD.status <> NEW.status
			AND NOT (OLD.status='publishing' AND NEW.status IN ('accepted','conflict'))
		BEGIN
			SELECT RAISE(ABORT, 'invalid Child artifact acceptance status transition');
		END`); err != nil {
		return fmt.Errorf("protect Child artifact acceptance status transitions: %w", err)
	}
	return nil
}
