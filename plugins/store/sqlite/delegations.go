package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

// CreateDelegationPlan atomically stores a parent tool invocation and all of its
// child execution identities. Repeating the same (parent job, tool call) is
// idempotent: the original child job IDs are returned rather than regenerated.
func (s *Store) CreateDelegationPlan(
	parentJobID, toolCallID string,
	plan delegation.Plan,
	childJobIDs map[string]string,
) ([]delegation.Execution, error) {
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(toolCallID) == "" {
		return nil, fmt.Errorf("parent job ID and tool call ID are required")
	}
	if err := delegation.ValidateGraph(plan, len(plan.Tasks)); err != nil {
		return nil, fmt.Errorf("validate delegation plan: %w", err)
	}
	if len(childJobIDs) != len(plan.Tasks) {
		return nil, fmt.Errorf("child job ID count %d does not match task count %d", len(childJobIDs), len(plan.Tasks))
	}
	seenJobs := make(map[string]struct{}, len(childJobIDs))
	for _, task := range plan.Tasks {
		jobID := strings.TrimSpace(childJobIDs[task.ID])
		if jobID == "" {
			return nil, fmt.Errorf("child job ID is required for task %q", task.ID)
		}
		if _, exists := seenJobs[jobID]; exists {
			return nil, fmt.Errorf("duplicate child job ID %q", jobID)
		}
		seenJobs[jobID] = struct{}{}
	}
	for taskID := range childJobIDs {
		found := false
		for _, task := range plan.Tasks {
			if task.ID == taskID {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("child job ID supplied for unknown task %q", taskID)
		}
	}

	planJSON, err := json.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("encode delegation plan: %w", err)
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin delegation plan transaction: %w", err)
	}
	defer tx.Rollback()

	var parentExists int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM jobs WHERE id=?)`, parentJobID).Scan(&parentExists); err != nil {
		return nil, fmt.Errorf("inspect parent job %s: %w", parentJobID, err)
	}
	if parentExists != 1 {
		return nil, fmt.Errorf("parent job %s does not exist; refusing to persist an orphan delegation plan", parentJobID)
	}

	var existingPlan string
	err = tx.QueryRow(`SELECT plan_json FROM delegation_plans WHERE parent_job=? AND tool_call_id=?`, parentJobID, toolCallID).Scan(&existingPlan)
	if err == nil {
		if existingPlan != string(planJSON) {
			return nil, fmt.Errorf("delegation tool call %s for parent %s was already used with a different plan", toolCallID, parentJobID)
		}
		records, err := loadDelegationExecutions(tx, parentJobID, toolCallID)
		if err != nil {
			return nil, err
		}
		if len(records) != len(plan.Tasks) {
			return nil, fmt.Errorf("delegation plan %s/%s is incomplete: expected %d child records, found %d", parentJobID, toolCallID, len(plan.Tasks), len(records))
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit idempotent delegation lookup: %w", err)
		}
		return records, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("inspect existing delegation plan: %w", err)
	}

	now := time.Now().Unix()
	if _, err := tx.Exec(`INSERT INTO delegation_plans(parent_job,tool_call_id,version,plan_json,created_at) VALUES(?,?,?,?,?)`,
		parentJobID, toolCallID, plan.Version, string(planJSON), now); err != nil {
		return nil, fmt.Errorf("insert delegation plan: %w", err)
	}
	for i, task := range plan.Tasks {
		taskJSON, err := json.Marshal(task)
		if err != nil {
			return nil, fmt.Errorf("encode delegation task %s: %w", task.ID, err)
		}
		if _, err := tx.Exec(`INSERT INTO delegation_tasks(parent_job,tool_call_id,task_id,ordinal,child_job,task_json,status,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?)`,
			parentJobID, toolCallID, task.ID, i, childJobIDs[task.ID], string(taskJSON), string(delegation.ExecutionPlanned), now, now); err != nil {
			return nil, fmt.Errorf("insert delegation task %s: %w", task.ID, err)
		}
	}
	records, err := loadDelegationExecutions(tx, parentJobID, toolCallID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit delegation plan: %w", err)
	}
	return records, nil
}

// ListDelegationExecutions returns the durable child records in the original plan order.
func (s *Store) ListDelegationExecutions(parentJobID, toolCallID string) ([]delegation.Execution, error) {
	if strings.TrimSpace(parentJobID) == "" {
		return nil, fmt.Errorf("parent job ID is required")
	}
	return loadDelegationExecutions(s.DB, parentJobID, toolCallID)
}

type delegationQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func loadDelegationExecutions(q delegationQueryer, parentJobID, toolCallID string) ([]delegation.Execution, error) {
	rows, err := q.Query(`SELECT task_json,child_job,status,report_json,created_at,updated_at
		FROM delegation_tasks WHERE parent_job=? AND tool_call_id=? ORDER BY ordinal`, parentJobID, toolCallID)
	if err != nil {
		return nil, fmt.Errorf("query delegation executions: %w", err)
	}
	defer rows.Close()

	var out []delegation.Execution
	for rows.Next() {
		var taskJSON, childJobID, status string
		var reportJSON sql.NullString
		var createdAt, updatedAt int64
		if err := rows.Scan(&taskJSON, &childJobID, &status, &reportJSON, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan delegation execution: %w", err)
		}
		var task delegation.Task
		if err := json.Unmarshal([]byte(taskJSON), &task); err != nil {
			return nil, fmt.Errorf("decode persisted delegation task: %w", err)
		}
		record := delegation.Execution{
			ParentJobID: parentJobID,
			ToolCallID:  toolCallID,
			Task:        task,
			ChildJobID:  childJobID,
			Status:      delegation.ExecutionStatus(status),
			CreatedAt:   time.Unix(createdAt, 0),
			UpdatedAt:   time.Unix(updatedAt, 0),
		}
		if reportJSON.Valid {
			var report delegation.Report
			if err := json.Unmarshal([]byte(reportJSON.String), &report); err != nil {
				return nil, fmt.Errorf("decode persisted delegation report for task %s: %w", task.ID, err)
			}
			record.Report = &report
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate delegation executions: %w", err)
	}
	return out, nil
}

// UpdateDelegationExecution advances one child through its durable lifecycle.
// Terminal reports are validated against the original task and cannot be replaced.
func (s *Store) UpdateDelegationExecution(
	parentJobID, toolCallID, taskID string,
	status delegation.ExecutionStatus,
	report *delegation.Report,
) error {
	if status != delegation.ExecutionRunning &&
		status != delegation.ExecutionCompleted &&
		status != delegation.ExecutionFailed &&
		status != delegation.ExecutionBlocked &&
		status != delegation.ExecutionCancelled {
		return fmt.Errorf("unsupported delegation execution transition target %q", status)
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin delegation execution update: %w", err)
	}
	defer tx.Rollback()

	var taskJSON, oldStatus string
	var oldReport sql.NullString
	err = tx.QueryRow(`SELECT task_json,status,report_json FROM delegation_tasks
		WHERE parent_job=? AND tool_call_id=? AND task_id=?`,
		parentJobID, toolCallID, taskID).Scan(&taskJSON, &oldStatus, &oldReport)
	if err != nil {
		return fmt.Errorf("load delegation task %s: %w", taskID, err)
	}
	var task delegation.Task
	if err := json.Unmarshal([]byte(taskJSON), &task); err != nil {
		return fmt.Errorf("decode delegation task %s: %w", taskID, err)
	}

	terminal := status == delegation.ExecutionCompleted ||
		status == delegation.ExecutionFailed ||
		status == delegation.ExecutionBlocked ||
		status == delegation.ExecutionCancelled
	var reportJSON string
	if terminal {
		if report == nil {
			return fmt.Errorf("terminal delegation status %q requires a child report", status)
		}
		if err := report.Validate(task); err != nil {
			return fmt.Errorf("validate child report: %w", err)
		}
		expected := map[delegation.ExecutionStatus]delegation.ReportStatus{
			delegation.ExecutionCompleted: delegation.ReportCompleted,
			delegation.ExecutionFailed:    delegation.ReportFailed,
			delegation.ExecutionBlocked:   delegation.ReportBlocked,
			delegation.ExecutionCancelled: delegation.ReportCancelled,
		}[status]
		if report.Status != expected {
			return fmt.Errorf("child report status %q does not match execution status %q", report.Status, status)
		}
		encoded, err := json.Marshal(report)
		if err != nil {
			return fmt.Errorf("encode child report: %w", err)
		}
		reportJSON = string(encoded)
	} else if report != nil {
		return fmt.Errorf("non-terminal delegation status %q cannot include a final report", status)
	}

	switch delegation.ExecutionStatus(oldStatus) {
	case delegation.ExecutionPlanned:
		// A planned task may start, be blocked by a failed prerequisite, or be
		// cancelled before launch. Success/failure requires a materialized child.
		if status != delegation.ExecutionRunning &&
			status != delegation.ExecutionBlocked &&
			status != delegation.ExecutionCancelled {
			return fmt.Errorf("delegation task %s cannot transition from planned to %s", taskID, status)
		}
	case delegation.ExecutionRunning:
		// A running task may be re-marked running or transition to a terminal state.
	case delegation.ExecutionCompleted, delegation.ExecutionFailed, delegation.ExecutionBlocked, delegation.ExecutionCancelled:
		if oldStatus == string(status) && oldReport.Valid && oldReport.String == reportJSON {
			return tx.Commit()
		}
		return fmt.Errorf("terminal delegation task %s is immutable (current status %s)", taskID, oldStatus)
	default:
		return fmt.Errorf("persisted delegation task %s has unknown status %q", taskID, oldStatus)
	}

	if oldStatus == string(status) && status == delegation.ExecutionRunning {
		return tx.Commit()
	}
	now := time.Now().Unix()
	var reportValue any
	if terminal {
		reportValue = reportJSON
	}
	result, err := tx.Exec(`UPDATE delegation_tasks SET status=?,report_json=?,updated_at=?
		WHERE parent_job=? AND tool_call_id=? AND task_id=? AND status=?`,
		string(status), reportValue, now, parentJobID, toolCallID, taskID, oldStatus)
	if err != nil {
		return fmt.Errorf("update delegation task %s: %w", taskID, err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect delegation task %s transition: %w", taskID, err)
	}
	if changed != 1 {
		return fmt.Errorf("delegation task %s changed concurrently; refusing stale transition from %s", taskID, oldStatus)
	}
	return tx.Commit()
}

// EnsureDelegatedJob materializes the stable child-job identity reserved by a
// delegation plan. Creation of the jobs row and the planned->running transition
// are one transaction, so a retry cannot observe only half of the transition.
func (s *Store) EnsureDelegatedJob(
	parentJobID, toolCallID, taskID string,
) (childJobID, jobStatus string, created bool, err error) {
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(toolCallID) == "" || strings.TrimSpace(taskID) == "" {
		return "", "", false, fmt.Errorf("parent job ID, tool call ID, and task ID are required")
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return "", "", false, fmt.Errorf("begin delegated job transaction: %w", err)
	}
	defer tx.Rollback()

	var childID, taskJSON, executionStatus string
	if err := tx.QueryRow(`SELECT child_job,task_json,status FROM delegation_tasks
		WHERE parent_job=? AND tool_call_id=? AND task_id=?`,
		parentJobID, toolCallID, taskID).Scan(&childID, &taskJSON, &executionStatus); err != nil {
		return "", "", false, fmt.Errorf("load delegated task %s: %w", taskID, err)
	}
	var task delegation.Task
	if err := json.Unmarshal([]byte(taskJSON), &task); err != nil {
		return "", "", false, fmt.Errorf("decode delegated task %s: %w", taskID, err)
	}

	var workspaceID, workspacePath string
	if err := tx.QueryRow(`SELECT workspace_id,workspace_path FROM jobs WHERE id=?`, parentJobID).
		Scan(&workspaceID, &workspacePath); err != nil {
		return "", "", false, fmt.Errorf("load parent job %s: %w", parentJobID, err)
	}

	var existingTask, existingStatus, existingWorkspaceID, existingWorkspacePath string
	err = tx.QueryRow(`SELECT task,status,workspace_id,workspace_path FROM jobs WHERE id=?`, childID).
		Scan(&existingTask, &existingStatus, &existingWorkspaceID, &existingWorkspacePath)
	if err == nil {
		if existingTask != task.Objective || existingWorkspaceID != workspaceID || existingWorkspacePath != workspacePath {
			return "", "", false, fmt.Errorf("child job ID %s already exists with different task or workspace identity", childID)
		}
		if executionStatus == string(delegation.ExecutionPlanned) {
			if existingStatus != "running" {
				return "", "", false, fmt.Errorf("delegated task %s is planned but child job %s is already %s", taskID, childID, existingStatus)
			}
			now := time.Now().Unix()
			if _, err := tx.Exec(`UPDATE delegation_tasks SET status=?,updated_at=?
				WHERE parent_job=? AND tool_call_id=? AND task_id=? AND status=?`,
				string(delegation.ExecutionRunning), now, parentJobID, toolCallID, taskID, string(delegation.ExecutionPlanned)); err != nil {
				return "", "", false, fmt.Errorf("mark existing child job %s running: %w", childID, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return "", "", false, fmt.Errorf("commit existing delegated job lookup: %w", err)
		}
		return childID, existingStatus, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", "", false, fmt.Errorf("inspect child job %s: %w", childID, err)
	}
	if executionStatus != string(delegation.ExecutionPlanned) {
		return "", "", false, fmt.Errorf("delegated task %s is %s but its child job %s is missing; refusing to recreate it", taskID, executionStatus, childID)
	}

	now := time.Now().Unix()
	if _, err := tx.Exec(`INSERT INTO jobs(id,task,status,workspace_id,workspace_path,created_at)
		VALUES(?,?,?,?,?,?)`, childID, task.Objective, "running", workspaceID, workspacePath, now); err != nil {
		return "", "", false, fmt.Errorf("create child job %s: %w", childID, err)
	}
	if _, err := tx.Exec(`UPDATE delegation_tasks SET status=?,updated_at=?
		WHERE parent_job=? AND tool_call_id=? AND task_id=? AND status=?`,
		string(delegation.ExecutionRunning), now, parentJobID, toolCallID, taskID, string(delegation.ExecutionPlanned)); err != nil {
		return "", "", false, fmt.Errorf("mark delegated task %s running: %w", taskID, err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", false, fmt.Errorf("commit child job %s: %w", childID, err)
	}
	return childID, "running", true, nil
}

// IsDelegatedChildJob reports whether a Job was created as a child of a durable
// delegation invocation. Such Jobs must never receive the parent-only delegation tool.
func (s *Store) IsDelegatedChildJob(jobID string) (bool, error) {
	var exists int
	err := s.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM delegation_tasks WHERE child_job=?)", jobID).Scan(&exists)
	return exists == 1, err
}

// IsDelegatedChildOf reports whether childJobID is a direct child of parentJobID.
 // It is used to enforce parent-scoped access to delegated artifacts.
func (s *Store) IsDelegatedChildOf(parentJobID, childJobID string) (bool, error) {
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(childJobID) == "" {
		return false, fmt.Errorf("parent and child job IDs are required")
	}
	var exists int
	err := s.DB.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM delegation_tasks
		WHERE parent_job=? AND child_job=?
	)`, parentJobID, childJobID).Scan(&exists)
	return exists == 1, err
}
