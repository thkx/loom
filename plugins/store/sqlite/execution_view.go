package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

// ExecutionJob returns persisted metadata. Missing jobs are distinct from storage errors.
func (s *Store) ExecutionJob(_ context.Context, jobID string) (executionview.Job, bool, error) {
	var job executionview.Job
	var errMsg sql.NullString
	var storedResult sql.NullString
	var startedAt int64
	var endedAt sql.NullInt64
	err := s.DB.QueryRow(`SELECT id,task,agent,status,spent,error,result,created_at,ended_at,
		NOT EXISTS(SELECT 1 FROM usage WHERE usage.job=jobs.id AND usage.cost_known=0)
		FROM jobs WHERE id=?`, jobID).Scan(
		&job.ID, &job.Task, &job.Agent, &job.Status, &job.Spent, &errMsg, &storedResult, &startedAt, &endedAt, &job.CostKnown,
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
	if storedResult.Valid {
		var report string
		if err := json.Unmarshal([]byte(storedResult.String), &report); err == nil {
			job.Report = boundedExecutionReport(report)
		}
	}

	return job, true, nil
}

const maxExecutionReportBytes = 64 << 10

func boundedExecutionReport(report string) string {
	if len(report) <= maxExecutionReportBytes {
		return report
	}
	report = report[:maxExecutionReportBytes]
	for !utf8.ValidString(report) {
		report = report[:len(report)-1]
	}
	return report + "\n\n[report truncated]"
}

// ExecutionDelegations lists each persisted invocation in stable creation order.
func (s *Store) ExecutionDelegations(_ context.Context, parentJobID string) ([]executionview.Invocation, error) {
	rows, err := s.DB.Query("SELECT tool_call_id,version,plan_json,created_at FROM delegation_plans WHERE parent_job=? ORDER BY created_at,tool_call_id", parentJobID)
	if err != nil {
		return nil, fmt.Errorf("query delegation invocations: %w", err)
	}
	type invocationKey struct {
		id        string
		version   int
		plan      delegation.Plan
		createdAt int64
	}
	var keys []invocationKey
	for rows.Next() {
		var key invocationKey
		var planJSON string
		if err := rows.Scan(&key.id, &key.version, &planJSON, &key.createdAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan delegation invocation: %w", err)
		}
		if err := json.Unmarshal([]byte(planJSON), &key.plan); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode delegation plan %s: %w", key.id, err)
		}
		if key.plan.Version != key.version {
			rows.Close()
			return nil, fmt.Errorf("delegation plan %s version column %d does not match payload version %d", key.id, key.version, key.plan.Version)
		}
		if err := delegation.ValidateGraph(key.plan, len(key.plan.Tasks)); err != nil {
			rows.Close()
			return nil, fmt.Errorf("validate persisted delegation plan %s: %w", key.id, err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate delegation invocations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close delegation invocation rows: %w", err)
	}

	invocations := make([]executionview.Invocation, 0, len(keys))
	for _, key := range keys {
		executions, err := s.ListDelegationExecutions(parentJobID, key.id)
		if err != nil {
			return nil, fmt.Errorf("load delegation invocation %s: %w", key.id, err)
		}
		if len(executions) != len(key.plan.Tasks) {
			return nil, fmt.Errorf("delegation %s is incomplete: plan declares %d task(s), found %d execution record(s)",
				key.id, len(key.plan.Tasks), len(executions))
		}
		for _, execution := range executions {
			if err := execution.Task.ValidateIdentity(key.plan); err != nil {
				return nil, fmt.Errorf("validate persisted delegation execution %s: %w", key.id, err)
			}
		}
		invocation := executionview.Invocation{
			ParentJobID: parentJobID,
			ToolCallID:  key.id,
			PlanVersion: key.version,
			TaskCount:   len(key.plan.Tasks),
			CreatedAt:   time.Unix(key.createdAt, 0),
			Executions:  executions,
		}
		for _, execution := range executions {
			verifications, err := s.ListDelegationVerifications(parentJobID, key.id, execution.Task.ID)
			if err != nil {
				return nil, fmt.Errorf("load verifications for delegation %s task %s: %w", key.id, execution.Task.ID, err)
			}
			for _, verification := range verifications {
				artifactRefs := make([]executionview.VerificationArtifactRef, 0, len(verification.Artifacts))
				for _, artifact := range verification.Artifacts {
					artifactRefs = append(artifactRefs, executionview.VerificationArtifactRef{Ref: artifact.Ref, SHA256: artifact.SHA256})
				}
				invocation.Verifications = append(invocation.Verifications, executionview.Verification{
					ID: verification.ID, ParentJobID: verification.ParentJobID, ToolCallID: verification.ToolCallID,
					TaskID: verification.TaskID, ChildJobID: verification.ChildJobID,
					ArtifactRef: verification.ArtifactRef, ArtifactSHA256: verification.ArtifactSHA256,
					ArtifactSetSHA256: verification.ArtifactSetSHA256, ArtifactCount: verification.ArtifactCount,
					ArtifactRefs: artifactRefs, Criterion: verification.Criterion, Command: verification.Command,
					Executor: verification.Executor, Isolated: verification.Isolated,
					Status: verification.Status, ExitCode: verification.ExitCode,
					StdoutSHA256: verification.StdoutSHA256, StderrSHA256: verification.StderrSHA256,
					StdoutTruncated: verification.StdoutTruncated, StderrTruncated: verification.StderrTruncated,
					StartedAt: verification.StartedAt, FinishedAt: verification.FinishedAt,
				})
				reconciliations, err := s.ListDelegationVerificationReconciliations(parentJobID, key.id, execution.Task.ID)
				if err != nil {
					return nil, fmt.Errorf("load reconciliations for verification %s: %w", verification.ID, err)
				}
				for _, reconciliation := range reconciliations {
					if reconciliation.VerificationID != verification.ID {
						continue
					}
					last := len(invocation.Verifications) - 1
					invocation.Verifications[last].Reconciliations = append(
						invocation.Verifications[last].Reconciliations,
						executionview.Reconciliation{
							ID: reconciliation.ID, Outcome: reconciliation.Outcome,
							Actor: reconciliation.Actor, Evidence: reconciliation.Evidence,
							CreatedAt: reconciliation.CreatedAt,
						},
					)
				}
			}
			reviews, err := s.ListDelegationReviews(parentJobID, key.id, execution.Task.ID)
			if err != nil {
				return nil, fmt.Errorf("load reviews for delegation %s task %s: %w", key.id, execution.Task.ID, err)
			}
			for _, review := range reviews {
				invocation.Reviews = append(invocation.Reviews, executionview.Review{
					ID: review.ID, ParentJobID: review.ParentJobID, ToolCallID: review.ToolCallID,
					TaskID: review.TaskID, ChildJobID: review.ChildJobID, ArtifactRef: review.ArtifactRef,
					ArtifactSHA256: review.ArtifactSHA256, VerificationID: review.VerificationID,
					ArtifactSetSHA256: review.ArtifactSetSHA256, Criterion: review.Criterion,
					Outcome: review.Outcome, Evidence: review.Evidence, CreatedAt: review.CreatedAt,
				})
			}
		}
		invocations = append(invocations, invocation)
	}
	return invocations, nil
}

// ExecutionAcceptedArtifacts returns publication records for this Parent Job.
// The record is historical: accepted means publication succeeded at that time,
// not that the destination still exists or has not since changed.
func (s *Store) ExecutionAcceptedArtifacts(ctx context.Context, parentJobID string) ([]executionview.AcceptedArtifact, error) {
	if ctx == nil {
		return nil, fmt.Errorf("accepted artifact query context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT a.tool_call_id,a.task_id,a.child_job,a.artifact_ref,
		a.artifact_sha256,a.target_name,a.size,a.status,a.created_at
		FROM child_artifact_acceptances a
		JOIN jobs p ON p.id=a.parent_job AND p.workspace_id=a.workspace_id
		WHERE a.parent_job=?
		ORDER BY a.created_at,a.tool_call_id,a.task_id,a.target_name`, parentJobID)
	if err != nil {
		return nil, fmt.Errorf("query accepted artifact publication records: %w", err)
	}
	defer rows.Close()

	var out []executionview.AcceptedArtifact
	for rows.Next() {
		var item executionview.AcceptedArtifact
		var createdAt int64
		if err := rows.Scan(
			&item.ToolCallID, &item.TaskID, &item.ChildJobID, &item.ArtifactRef,
			&item.SHA256, &item.TargetName, &item.Size, &item.Status, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan accepted artifact publication record: %w", err)
		}
		item.CreatedAt = time.UnixMilli(createdAt).UTC()
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate accepted artifact publication records: %w", err)
	}
	return out, nil
}

var _ executionview.Store = (*Store)(nil)
var _ executionview.AcceptedArtifactStore = (*Store)(nil)
