package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// ensureDelegationVerificationRunningStatus upgrades databases created before
// in-flight verification attempts were journaled. SQLite cannot alter a CHECK
// constraint in place, so rebuild this leaf table transactionally.
func ensureDelegationVerificationRunningStatus(db *sql.DB) error {
	var definition string
	err := db.QueryRowContext(context.Background(), `SELECT sql FROM sqlite_master
		WHERE type='table' AND name='delegation_verifications'`).Scan(&definition)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return fmt.Errorf("inspect delegation verification schema: %w", err)
	}
	if strings.Contains(definition, "'running'") && strings.Contains(definition, "'unknown'") {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin delegation verification schema upgrade: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE delegation_verifications RENAME TO delegation_verifications_legacy`); err != nil {
		return fmt.Errorf("rename legacy delegation verification table: %w", err)
	}
	if _, err := tx.Exec(`CREATE TABLE delegation_verifications (
	  id TEXT PRIMARY KEY,
	  parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL, task_id TEXT NOT NULL,
	  child_job TEXT NOT NULL, artifact_ref TEXT NOT NULL, artifact_sha256 TEXT NOT NULL,
	  criterion TEXT NOT NULL, command TEXT NOT NULL, args_json TEXT NOT NULL,
	  executor TEXT NOT NULL, isolated INTEGER NOT NULL,
	  status TEXT NOT NULL CHECK (status IN ('running', 'unknown', 'passed', 'failed', 'error')),
	  exit_code INTEGER NOT NULL, stdout TEXT NOT NULL, stderr TEXT NOT NULL,
	  stdout_sha256 TEXT NOT NULL, stderr_sha256 TEXT NOT NULL,
	  stdout_truncated INTEGER NOT NULL, stderr_truncated INTEGER NOT NULL,
	  error TEXT NOT NULL, started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL,
	  FOREIGN KEY (parent_job, tool_call_id, task_id)
	    REFERENCES delegation_tasks(parent_job, tool_call_id, task_id) ON DELETE CASCADE
	)`); err != nil {
		return fmt.Errorf("create upgraded delegation verification table: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO delegation_verifications (
		id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,criterion,
		command,args_json,executor,isolated,status,exit_code,stdout,stderr,stdout_sha256,stderr_sha256,
		stdout_truncated,stderr_truncated,error,started_at,finished_at
	) SELECT id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,criterion,
		command,args_json,executor,isolated,status,exit_code,stdout,stderr,stdout_sha256,stderr_sha256,
		stdout_truncated,stderr_truncated,error,started_at,finished_at
	FROM delegation_verifications_legacy`); err != nil {
		return fmt.Errorf("copy legacy delegation verification records: %w", err)
	}
	if _, err := tx.Exec(`DROP TABLE delegation_verifications_legacy`); err != nil {
		return fmt.Errorf("drop legacy delegation verification table: %w", err)
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_delegation_verifications_task
		ON delegation_verifications(parent_job, tool_call_id, task_id, started_at)`); err != nil {
		return fmt.Errorf("recreate delegation verification index: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delegation verification schema upgrade: %w", err)
	}
	return nil
}
