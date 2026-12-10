package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

// ExecutionJob returns persisted metadata. Missing jobs are distinct from storage errors.
func (s *Store) ExecutionJob(_ context.Context, jobID string) (executionview.Job, bool, error) {
	var job executionview.Job
	var result, errMsg sql.NullString
	var startedAt int64
	var endedAt sql.NullInt64
	err := s.DB.QueryRow("SELECT id,task,agent,status,spent,error,result,created_at,ended_at FROM jobs WHERE id=?", jobID).Scan(
		&job.ID, &job.Task, &job.Agent, &job.Status, &job.Spent, &errMsg, &result, &startedAt, &endedAt,
	)
	if err == sql.ErrNoRows {
		return executionview.Job{}, false, nil
	}
	if err != nil {
		return executionview.Job{}, false, fmt.Errorf("query execution job: %w", err)
	}
	job.StartedAt = time.Unix(startedAt, 0)
	if endedAt.Valid {
		ended := time.Unix(endedAt.Int64, 0)
		job.EndedAt = &ended
	}
	if errMsg.Valid {
		job.Error = errMsg.String
	}
	if result.Valid {
		if !json.Valid([]byte(result.String)) {
			return executionview.Job{}, false, fmt.Errorf("job %s has invalid result JSON", jobID)
		}
		job.Result = json.RawMessage(result.String)
	}
	return job, true, nil
}

// ExecutionDelegations lists each persisted invocation in stable creation order.
func (s *Store) ExecutionDelegations(_ context.Context, parentJobID string) ([]executionview.Invocation, error) {
	rows, err := s.DB.Query("SELECT tool_call_id,version,created_at FROM delegation_plans WHERE parent_job=? ORDER BY created_at,tool_call_id", parentJobID)
	if err != nil {
		return nil, fmt.Errorf("query delegation invocations: %w", err)
	}
	defer rows.Close()
	var invocations []executionview.Invocation
	for rows.Next() {
		var invocation executionview.Invocation
		var createdAt int64
		invocation.ParentJobID = parentJobID
		if err := rows.Scan(&invocation.ToolCallID, &invocation.PlanVersion, &createdAt); err != nil {
			return nil, fmt.Errorf("scan delegation invocation: %w", err)
		}
		invocation.CreatedAt = time.Unix(createdAt, 0)
		executions, err := s.ListDelegationExecutions(parentJobID, invocation.ToolCallID)
		if err != nil {
			return nil, fmt.Errorf("load delegation invocation %s: %w", invocation.ToolCallID, err)
		}
		invocation.Executions = executions
		invocations = append(invocations, invocation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate delegation invocations: %w", err)
	}
	return invocations, nil
}

var _ executionview.Store = (*Store)(nil)
