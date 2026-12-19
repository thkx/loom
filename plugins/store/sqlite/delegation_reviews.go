package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DelegationReview is a durable Parent-side review of one immutable Child artifact.
// It records an explicit decision but does not itself transition the Child task.
type DelegationReview struct {
	ID             string    `json:"id"`
	ParentJobID    string    `json:"parent_job_id"`
	ToolCallID     string    `json:"tool_call_id"`
	TaskID         string    `json:"task_id"`
	ChildJobID     string    `json:"child_job_id"`
	ArtifactRef    string    `json:"artifact_ref"`
	ArtifactSHA256 string    `json:"artifact_sha256"`
	Criterion      string    `json:"criterion"`
	Outcome        string    `json:"outcome"`
	Evidence       string    `json:"evidence"`
	CreatedAt      time.Time `json:"created_at"`
}

// RecordDelegationReview binds a Parent decision to an exact declared criterion,
// direct Child artifact, and content digest. It fails closed on cross-task refs.
func (s *Store) RecordDelegationReview(
	ctx context.Context,
	id, parentJobID, taskID, artifactRef, criterion, outcome, evidence string,
) (DelegationReview, error) {
	var review DelegationReview
	if ctx == nil {
		return review, errors.New("delegation review context is required")
	}
	if err := ctx.Err(); err != nil {
		return review, err
	}
	values := []struct {
		name, value string
		max         int
	}{
		{"review ID", id, 128}, {"parent Job ID", parentJobID, 256},
		{"task ID", taskID, 128},
		{"artifact ref", artifactRef, 256}, {"criterion", criterion, 4096},
		{"outcome", outcome, 32}, {"evidence", evidence, 8192},
	}
	for _, value := range values {
		if strings.TrimSpace(value.value) == "" {
			return review, fmt.Errorf("%s is required", value.name)
		}
		if len(value.value) > value.max {
			return review, fmt.Errorf("%s exceeds %d bytes", value.name, value.max)
		}
	}
	if outcome != "accepted" && outcome != "rejected" && outcome != "needs_work" {
		return review, fmt.Errorf("unsupported review outcome %q", outcome)
	}

	var workspaceID string
	if err := s.DB.QueryRowContext(ctx, "SELECT workspace_id FROM jobs WHERE id=?", parentJobID).Scan(&workspaceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return review, errors.New("Parent Job was not found")
		}
		return review, fmt.Errorf("load Parent workspace identity: %w", err)
	}
	artifact, _, err := s.ReadArtifact(ctx, workspaceID, artifactRef, 8<<20)
	if err != nil {
		return review, fmt.Errorf("read reviewed Child artifact metadata and verify digest: %w", err)
	}
	var childJobID, toolCallID, taskJSON string
	if err := s.DB.QueryRowContext(ctx, `SELECT child_job,tool_call_id,task_json FROM delegation_tasks
		WHERE parent_job=? AND task_id=? AND child_job=?`, parentJobID, taskID, artifact.JobID).
		Scan(&childJobID, &toolCallID, &taskJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return review, errors.New("artifact does not belong to the requested direct Child task")
		}
		return review, fmt.Errorf("load Parent delegation task for artifact: %w", err)
	}
	if strings.TrimSpace(toolCallID) == "" {
		return review, errors.New("persisted delegation invocation identity is missing")
	}
	var task struct {
		AcceptanceCriteria []string `json:"acceptance_criteria"`
	}
	if err := json.Unmarshal([]byte(taskJSON), &task); err != nil {
		return review, fmt.Errorf("decode persisted delegation acceptance criteria: %w", err)
	}
	matched := false
	for _, declared := range task.AcceptanceCriteria {
		if strings.TrimSpace(declared) == strings.TrimSpace(criterion) {
			matched = true
			break
		}
	}
	if !matched {
		return review, errors.New("review criterion must exactly match a criterion declared in the persisted delegation task")
	}

	if artifact.JobID != childJobID {
		return review, errors.New("artifact does not belong to the Child Job assigned to this task")
	}
	owned, err := s.IsDelegatedChildOf(parentJobID, childJobID)
	if err != nil {
		return review, fmt.Errorf("verify direct Child ownership: %w", err)
	}
	if !owned {
		return review, errors.New("reviewed Job is not a direct Child of the Parent Job")
	}
	if err := ctx.Err(); err != nil {
		return review, err
	}

	now := time.Now().UTC()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return review, fmt.Errorf("begin delegation review transaction: %w", err)
	}
	defer tx.Rollback()
	var currentSHA, currentJob string
	if err := tx.QueryRowContext(ctx, `SELECT r.sha256,COALESCE(r.job_id,'')
		FROM artifact_refs r WHERE r.workspace_id=? AND r.id=?`, workspaceID, artifactRef).Scan(&currentSHA, &currentJob); err != nil {
		return review, fmt.Errorf("recheck reviewed artifact reference: %w", err)
	}
	if currentSHA != artifact.SHA256 || currentJob != childJobID {
		return review, errors.New("reviewed artifact identity changed during review")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO delegation_reviews
		(id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,criterion,outcome,evidence,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		id, parentJobID, toolCallID, taskID, childJobID, artifactRef, artifact.SHA256,
		strings.TrimSpace(criterion), outcome, evidence, now.UnixMilli())
	if err != nil {
		return review, fmt.Errorf("persist Parent delegation review: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return review, fmt.Errorf("commit Parent delegation review: %w", err)
	}
	return DelegationReview{
		ID: id, ParentJobID: parentJobID, ToolCallID: toolCallID, TaskID: taskID,
		ChildJobID: childJobID, ArtifactRef: artifactRef, ArtifactSHA256: artifact.SHA256,
		Criterion: strings.TrimSpace(criterion), Outcome: outcome, Evidence: evidence, CreatedAt: now,
	}, nil
}

// ListDelegationReviews returns immutable review records in creation order.
func (s *Store) ListDelegationReviews(parentJobID, toolCallID, taskID string) ([]DelegationReview, error) {
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(toolCallID) == "" || strings.TrimSpace(taskID) == "" {
		return nil, errors.New("Parent Job ID, tool call ID, and task ID are required")
	}
	rows, err := s.DB.Query(`SELECT id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,
		criterion,outcome,evidence,created_at FROM delegation_reviews
		WHERE parent_job=? AND tool_call_id=? AND task_id=? ORDER BY created_at,id`,
		parentJobID, toolCallID, taskID)
	if err != nil {
		return nil, fmt.Errorf("query Parent delegation reviews: %w", err)
	}
	defer rows.Close()
	var out []DelegationReview
	for rows.Next() {
		var item DelegationReview
		var createdAt int64
		if err := rows.Scan(&item.ID, &item.ParentJobID, &item.ToolCallID, &item.TaskID, &item.ChildJobID,
			&item.ArtifactRef, &item.ArtifactSHA256, &item.Criterion, &item.Outcome, &item.Evidence, &createdAt); err != nil {
			return nil, fmt.Errorf("scan Parent delegation review: %w", err)
		}
		item.CreatedAt = time.UnixMilli(createdAt).UTC()
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate Parent delegation reviews: %w", err)
	}
	return out, nil
}
