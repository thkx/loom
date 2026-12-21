package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ChildArtifactAcceptance is the durable publication intent/outcome snapshot.
// Task identity is resolved from the persisted direct-child relation.
type ChildArtifactAcceptance struct {
	WorkspaceID    string
	ParentJobID    string
	ToolCallID     string
	TaskID         string
	ChildJobID     string
	ArtifactRefID  string
	ArtifactSHA256 string
	TargetName     string
	Size           int64
	Status         string
	CreatedAt      int64
	UpdatedAt      int64
}

// BeginChildArtifactAcceptance creates or returns the idempotency record for a
// direct Child artifact. The database supplies tool_call_id and task_id.
func (s *Store) BeginChildArtifactAcceptance(ctx context.Context, workspaceID, parentJobID, childJobID, artifactRefID, sha256, targetName string, size int64) (ChildArtifactAcceptance, bool, error) {
	var acceptance ChildArtifactAcceptance
	if ctx == nil {
		return acceptance, false, errors.New("artifact acceptance context is required")
	}
	if err := ctx.Err(); err != nil {
		return acceptance, false, err
	}
	for name, value := range map[string]string{
		"workspace ID": workspaceID, "Parent Job ID": parentJobID,
		"Child Job ID": childJobID, "Artifact Ref ID": artifactRefID,
		"target name": targetName,
	} {
		if strings.TrimSpace(value) == "" {
			return acceptance, false, fmt.Errorf("%s is required", name)
		}
	}
	if len(sha256) != 64 {
		return acceptance, false, errors.New("artifact SHA-256 must contain 64 characters")
	}
	if size < 0 {
		return acceptance, false, errors.New("artifact size cannot be negative")
	}

	created := false
	err := withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var toolCallID, taskID string
		err := conn.QueryRowContext(ctx, `SELECT t.tool_call_id,t.task_id FROM delegation_tasks t
			JOIN jobs p ON p.id=t.parent_job JOIN jobs c ON c.id=t.child_job
			WHERE t.parent_job=? AND t.child_job=? AND p.workspace_id=? AND c.workspace_id=?`,
			parentJobID, childJobID, workspaceID, workspaceID).Scan(&toolCallID, &taskID)
		if err != nil {
			return fmt.Errorf("resolve persisted direct Child delegation: %w", err)
		}
		now := time.Now().UTC().UnixMilli()
		result, err := conn.ExecContext(ctx, `INSERT INTO child_artifact_acceptances(
			workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,'publishing',?,?)
		ON CONFLICT(workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,target_name) DO NOTHING`,
			workspaceID, parentJobID, toolCallID, taskID, childJobID, artifactRefID, sha256, targetName, size, now, now)
		if err != nil {
			return fmt.Errorf("persist artifact acceptance intent: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		created = rows == 1

		err = conn.QueryRowContext(ctx, `SELECT workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,target_name,size,status,created_at,updated_at
			FROM child_artifact_acceptances WHERE workspace_id=? AND parent_job=? AND tool_call_id=? AND task_id=? AND child_job=? AND artifact_ref=? AND target_name=?`,
			workspaceID, parentJobID, toolCallID, taskID, childJobID, artifactRefID, targetName).Scan(
			&acceptance.WorkspaceID, &acceptance.ParentJobID, &acceptance.ToolCallID, &acceptance.TaskID,
			&acceptance.ChildJobID, &acceptance.ArtifactRefID, &acceptance.ArtifactSHA256, &acceptance.TargetName,
			&acceptance.Size, &acceptance.Status, &acceptance.CreatedAt, &acceptance.UpdatedAt)
		if err != nil {
			return fmt.Errorf("load artifact acceptance intent: %w", err)
		}
		if acceptance.ArtifactSHA256 != sha256 || acceptance.Size != size {
			return errors.New("acceptance identity already exists with different content metadata")
		}
		// Claim a target name across distinct Child artifacts in the same
		// Parent workspace. BEGIN IMMEDIATE serializes this check with every
		// competing intent, so equal payload digests cannot hide ownership
		// conflicts and no contender can remain publishing behind a winner.
		if acceptance.Status == "publishing" {
			var competingRef string
			competingErr := conn.QueryRowContext(ctx, `SELECT artifact_ref FROM child_artifact_acceptances
				WHERE workspace_id=? AND parent_job=? AND target_name=? AND status IN ('publishing','accepted')
					AND NOT (tool_call_id=? AND task_id=? AND child_job=? AND artifact_ref=?)
				ORDER BY created_at,artifact_ref LIMIT 1`,
				workspaceID, parentJobID, targetName, toolCallID, taskID, childJobID, artifactRefID).Scan(&competingRef)
			if competingErr == nil {
				if _, err := conn.ExecContext(ctx, `UPDATE child_artifact_acceptances SET status='conflict',updated_at=?
					WHERE workspace_id=? AND parent_job=? AND tool_call_id=? AND task_id=? AND child_job=? AND artifact_ref=? AND target_name=? AND status='publishing'`,
					time.Now().UTC().UnixMilli(), workspaceID, parentJobID, toolCallID, taskID, childJobID, artifactRefID, targetName); err != nil {
					return fmt.Errorf("record competing target-name claim: %w", err)
				}
				acceptance.Status = "conflict"
			} else if !errors.Is(competingErr, sql.ErrNoRows) {
				return fmt.Errorf("check competing target-name claim: %w", competingErr)
			}
		}
		return nil
	})
	if err != nil {
		return ChildArtifactAcceptance{}, false, err
	}
	return acceptance, created, nil
}

// SetChildArtifactAcceptanceStatus completes or conflicts a pending publication.
func (s *Store) SetChildArtifactAcceptanceStatus(ctx context.Context, a ChildArtifactAcceptance, status string) error {
	if ctx == nil {
		return errors.New("artifact acceptance context is required")
	}
	if status != "accepted" && status != "conflict" {
		return fmt.Errorf("unsupported artifact acceptance status %q", status)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE child_artifact_acceptances SET status=?,updated_at=?
			WHERE workspace_id=? AND parent_job=? AND tool_call_id=? AND task_id=? AND child_job=? AND artifact_ref=? AND target_name=? AND status='publishing'`,
			status, time.Now().UTC().UnixMilli(), a.WorkspaceID, a.ParentJobID, a.ToolCallID,
			a.TaskID, a.ChildJobID, a.ArtifactRefID, a.TargetName)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 1 {
			return nil
		}
		var current string
		err = conn.QueryRowContext(ctx, `SELECT status FROM child_artifact_acceptances WHERE workspace_id=? AND parent_job=? AND tool_call_id=? AND task_id=? AND child_job=? AND artifact_ref=? AND target_name=?`,
			a.WorkspaceID, a.ParentJobID, a.ToolCallID, a.TaskID, a.ChildJobID, a.ArtifactRefID, a.TargetName).Scan(&current)
		if err != nil {
			return fmt.Errorf("load artifact acceptance status: %w", err)
		}
		if current == status {
			return nil
		}
		return fmt.Errorf("artifact acceptance is already terminal with status %q", current)
	})
}

// ChildArtifactAcceptanceConflict is a historical group of multiple active
// claims for one Parent workspace target. It is diagnostic only; callers must
// not infer which record owns the filesystem entry.
type ChildArtifactAcceptanceConflict struct {
	WorkspaceID string
	ParentJobID string
	TargetName  string
	Acceptances []ChildArtifactAcceptance
}

// FindChildArtifactAcceptanceConflicts reports duplicate publishing/accepted
// target claims for one workspace. It is read-only and does not reconcile rows.
func (s *Store) FindChildArtifactAcceptanceConflicts(ctx context.Context, workspaceID string) ([]ChildArtifactAcceptanceConflict, error) {
	if ctx == nil {
		return nil, errors.New("artifact acceptance audit context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace ID is required for artifact acceptance audit")
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin artifact acceptance audit: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `WITH active AS (
		SELECT workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,
			artifact_sha256,target_name,size,status,created_at,updated_at,
			COUNT(*) OVER (PARTITION BY workspace_id,parent_job,target_name) AS claim_count
		FROM child_artifact_acceptances
		WHERE workspace_id=? AND status IN ('publishing','accepted')
	)
	SELECT workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,
		artifact_sha256,target_name,size,status,created_at,updated_at
	FROM active WHERE claim_count > 1
	ORDER BY parent_job,target_name,created_at,artifact_ref`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("query artifact acceptance conflicts: %w", err)
	}
	defer rows.Close()

	conflicts := make([]ChildArtifactAcceptanceConflict, 0)
	for rows.Next() {
		var a ChildArtifactAcceptance
		if err := rows.Scan(
			&a.WorkspaceID, &a.ParentJobID, &a.ToolCallID, &a.TaskID, &a.ChildJobID,
			&a.ArtifactRefID, &a.ArtifactSHA256, &a.TargetName, &a.Size, &a.Status,
			&a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan artifact acceptance conflict: %w", err)
		}
		last := len(conflicts) - 1
		if last < 0 || conflicts[last].ParentJobID != a.ParentJobID || conflicts[last].TargetName != a.TargetName {
			conflicts = append(conflicts, ChildArtifactAcceptanceConflict{
				WorkspaceID: a.WorkspaceID, ParentJobID: a.ParentJobID, TargetName: a.TargetName,
			})
			last++
		}
		conflicts[last].Acceptances = append(conflicts[last].Acceptances, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate artifact acceptance conflicts: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close artifact acceptance conflict rows: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish artifact acceptance audit: %w", err)
	}
	return conflicts, nil
}
