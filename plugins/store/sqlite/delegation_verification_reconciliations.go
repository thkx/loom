package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DelegationVerificationReconciliation records an operator's follow-up on an
// interrupted verification. It is deliberately separate from the immutable
// executor result and never changes that result's status.
type DelegationVerificationReconciliation struct {
	ID             string    `json:"id"`
	VerificationID string    `json:"verification_id"`
	ParentJobID    string    `json:"parent_job_id"`
	ToolCallID     string    `json:"tool_call_id"`
	TaskID         string    `json:"task_id"`
	ChildJobID     string    `json:"child_job_id"`
	Outcome        string    `json:"outcome"`
	Actor          string    `json:"actor"`
	Evidence       string    `json:"evidence"`
	CreatedAt      time.Time `json:"created_at"`
}

// RecordDelegationVerificationReconciliation appends an operator assessment
// for an unknown attempt. The complete Parent delegation identity is required
// and checked in the same transaction as the insert. It does not authorize
// execution retries or mark the verification as passed/failed.
func (s *Store) RecordDelegationVerificationReconciliation(
	ctx context.Context, id, verificationID, parentJobID, toolCallID, taskID, outcome, actor, evidence string,
) (DelegationVerificationReconciliation, error) {
	var item DelegationVerificationReconciliation
	if ctx == nil {
		return item, errors.New("reconciliation context is required")
	}
	if err := ctx.Err(); err != nil {
		return item, err
	}
	values := []struct {
		name, value string
		max         int
	}{
		{"reconciliation ID", id, 128},
		{"verification ID", verificationID, 128},
		{"Parent Job ID", parentJobID, 128},
		{"tool call ID", toolCallID, 128},
		{"task ID", taskID, 128},
		{"outcome", outcome, 32},
		{"actor", actor, 256},
		{"evidence", evidence, 8192},
	}
	for _, value := range values {
		if strings.TrimSpace(value.value) == "" {
			return item, fmt.Errorf("%s is required", value.name)
		}
		if len(value.value) > value.max {
			return item, fmt.Errorf("%s exceeds %d bytes", value.name, value.max)
		}
	}
	if outcome != "side_effects_absent" && outcome != "side_effects_present" && outcome != "inconclusive" {
		return item, fmt.Errorf("unsupported reconciliation outcome %q", outcome)
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return item, fmt.Errorf("begin verification reconciliation: %w", err)
	}
	defer tx.Rollback()
	item.ParentJobID, item.ToolCallID, item.TaskID = parentJobID, toolCallID, taskID
	if err := tx.QueryRowContext(ctx, `SELECT child_job
		FROM delegation_verifications
		WHERE id=? AND parent_job=? AND tool_call_id=? AND task_id=? AND status='unknown'`,
		verificationID, parentJobID, toolCallID, taskID).Scan(&item.ChildJobID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return item, errors.New("unknown verification attempt was not found for the supplied Parent scope")
		}
		return item, fmt.Errorf("load scoped unknown verification attempt: %w", err)
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO delegation_verification_reconciliations
		(id,verification_id,parent_job,tool_call_id,task_id,child_job,outcome,actor,evidence,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		id, verificationID, item.ParentJobID, item.ToolCallID, item.TaskID, item.ChildJobID,
		outcome, strings.TrimSpace(actor), evidence, now.UnixMilli())
	if err != nil {
		return item, fmt.Errorf("append verification reconciliation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return item, fmt.Errorf("commit verification reconciliation: %w", err)
	}
	item.ID, item.VerificationID = id, verificationID
	item.Outcome, item.Actor, item.Evidence, item.CreatedAt = outcome, strings.TrimSpace(actor), evidence, now
	return item, nil
}

// ListDelegationVerificationReconciliations returns the append-only operator
// assessments for one Parent delegation task in creation order.
func (s *Store) ListDelegationVerificationReconciliations(
	parentJobID, toolCallID, taskID string,
) ([]DelegationVerificationReconciliation, error) {
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(toolCallID) == "" || strings.TrimSpace(taskID) == "" {
		return nil, errors.New("Parent Job ID, tool call ID, and task ID are required")
	}
	rows, err := s.DB.Query(`SELECT id,verification_id,parent_job,tool_call_id,task_id,child_job,
		outcome,actor,evidence,created_at FROM delegation_verification_reconciliations
		WHERE parent_job=? AND tool_call_id=? AND task_id=? ORDER BY created_at,id`,
		parentJobID, toolCallID, taskID)
	if err != nil {
		return nil, fmt.Errorf("query verification reconciliations: %w", err)
	}
	defer rows.Close()
	var out []DelegationVerificationReconciliation
	for rows.Next() {
		var item DelegationVerificationReconciliation
		var createdAt int64
		if err := rows.Scan(&item.ID, &item.VerificationID, &item.ParentJobID, &item.ToolCallID,
			&item.TaskID, &item.ChildJobID, &item.Outcome, &item.Actor, &item.Evidence, &createdAt); err != nil {
			return nil, fmt.Errorf("scan verification reconciliation: %w", err)
		}
		item.CreatedAt = time.UnixMilli(createdAt).UTC()
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate verification reconciliation: %w", err)
	}
	return out, nil
}
