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
	return nil
}
