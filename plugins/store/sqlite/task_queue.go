package sqlite

import (
	"fmt"
	"strings"
	"time"
)

// QueuedJob is the durable, not-yet-started portion of the task queue.
// The task text and workspace binding are persisted before a worker claims it.
type QueuedJob struct {
	ID            string
	Task          string
	WorkspaceID   string
	WorkspacePath string
	AgentName     string
	CreatedAt     time.Time
	QueueRowID    int64
}

// QueuedJobCursor identifies a position in the queue's stable FIFO ordering.
type QueuedJobCursor struct {
	CreatedAt int64
	RowID     int64
	// MaxRowID bounds one scan to Jobs that existed when its first page was read.
	// New arrivals are picked up after the bounded scan wraps.
	MaxCreatedAt int64
	MaxRowID     int64
}

// RecoverableJobCursor bounds one recovery scan to the FIFO snapshot present on its first page.
type RecoverableJobCursor struct {
	CreatedAt    int64
	RowID        int64
	MaxCreatedAt int64
	MaxRowID     int64
}

// ReserveJob durably records a task before classification or model execution.
// A duplicate ID is rejected; callers must not silently replace an existing Job.
func (s *Store) ReserveJob(id, task, workspaceID, workspacePath string) error {
	return s.ReserveJobWithAgent(id, task, "general", workspaceID, workspacePath)
}

// ReserveJobWithAgent persists the Agent selection with the queued Job.
func (s *Store) ReserveJobWithAgent(id, task, agentName, workspaceID, workspacePath string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("job ID is required")
	}
	if strings.TrimSpace(task) == "" {
		return fmt.Errorf("task is required")
	}
	if strings.TrimSpace(agentName) == "" {
		return fmt.Errorf("Agent name is required")
	}
	_, err := s.DB.Exec(`INSERT INTO jobs(id,task,status,agent,workspace_id,workspace_path,created_at)
		VALUES(?,?,'queued',?,?,?,?)`, id, task, agentName, workspaceID, workspacePath, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("reserve Job %s: %w", id, err)
	}
	return nil
}

// ClaimQueuedJob atomically reserves one queued Job for a worker without
// marking execution as started. RunReservedTask changes claimed to running only
// after it has acquired the Job execution lock.
// It remains for legacy callers; Worker code must use ClaimQueuedJobForWorkspace
// so the conditional UPDATE enforces the caller's Workspace boundary as well.
func (s *Store) ClaimQueuedJob(id string) (bool, error) {
	return s.claimQueuedJob(id, nil)
}

// ClaimQueuedJobForWorkspace atomically claims a queued Job only when its
// persisted Workspace identity exactly matches the worker's configured scope.
// An empty workspace ID matches only legacy/unscoped Jobs.
func (s *Store) ClaimQueuedJobForWorkspace(id, workspaceID string) (bool, error) {
	return s.claimQueuedJob(id, &workspaceID)
}

func (s *Store) claimQueuedJob(id string, workspaceID *string) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, fmt.Errorf("job ID is required")
	}
	query := "UPDATE jobs SET status='claimed' WHERE id=? AND status='queued' AND execution_mode='live'"
	args := []any{id}
	if workspaceID != nil {
		query += " AND workspace_id=?"
		args = append(args, *workspaceID)
	}
	result, err := s.DB.Exec(query, args...)
	if err != nil {
		return false, fmt.Errorf("claim queued Job %s: %w", id, err)
	}
	claimed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("inspect queued Job claim %s: %w", id, err)
	}
	return claimed == 1, nil
}

// ListQueuedJobs returns durable work in FIFO order. The caller controls the
// batch size so queue inspection cannot accidentally load an unbounded backlog.
func (s *Store) ListQueuedJobs(limit int) ([]QueuedJob, error) {
	return s.listQueuedJobs(nil, limit)
}

// ListQueuedJobsForWorkspace returns queued Jobs for exactly one workspace.
// An empty workspace ID selects only legacy/unscoped Jobs.
func (s *Store) ListQueuedJobsForWorkspace(workspaceID string, limit int) ([]QueuedJob, error) {
	return s.listQueuedJobs(&workspaceID, limit)
}

func (s *Store) listQueuedJobs(workspaceID *string, limit int) ([]QueuedJob, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("queue limit must be positive")
	}
	query := `SELECT id,task,agent,workspace_id,workspace_path,created_at,rowid
		FROM jobs WHERE status='queued' AND execution_mode='live'`
	args := []any{}
	if workspaceID != nil {
		query += " AND workspace_id = ?"
		args = append(args, *workspaceID)
	}
	query += " ORDER BY created_at,rowid LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list queued Jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]QueuedJob, 0)
	for rows.Next() {
		var job QueuedJob
		var createdAt int64
		if err := rows.Scan(&job.ID, &job.Task, &job.AgentName, &job.WorkspaceID, &job.WorkspacePath, &createdAt, &job.QueueRowID); err != nil {
			return nil, fmt.Errorf("scan queued Job: %w", err)
		}
		job.CreatedAt = time.Unix(createdAt, 0)
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate queued Jobs: %w", err)
	}
	return jobs, nil
}

// ListQueuedJobsForWorkspaceAfter continues a bounded FIFO scan after the
// supplied (created_at,rowid) position. The first page captures the maximum
// existing FIFO tuple, so later arrivals cannot extend one scan indefinitely or
// starve older Jobs that were skipped while their execution lease was held.
func (s *Store) ListQueuedJobsForWorkspaceAfter(workspaceID string, after QueuedJobCursor, limit int) ([]QueuedJob, QueuedJobCursor, error) {
	if limit <= 0 {
		return nil, after, fmt.Errorf("queue limit must be positive")
	}
	if after.MaxRowID == 0 {
		if err := s.DB.QueryRow(`SELECT COALESCE((SELECT created_at FROM jobs
				WHERE status='queued' AND execution_mode='live' AND workspace_id=? ORDER BY created_at DESC,rowid DESC LIMIT 1),0),
			COALESCE((SELECT rowid FROM jobs
				WHERE status='queued' AND execution_mode='live' AND workspace_id=? ORDER BY created_at DESC,rowid DESC LIMIT 1),0)`,
			workspaceID, workspaceID).Scan(&after.MaxCreatedAt, &after.MaxRowID); err != nil {
			return nil, after, fmt.Errorf("capture queued Job scan boundary: %w", err)
		}
	}
	rows, err := s.DB.Query(`SELECT id,task,agent,workspace_id,workspace_path,created_at,rowid
		FROM jobs
		WHERE status='queued' AND execution_mode='live' AND workspace_id=?
			AND (created_at<? OR (created_at=? AND rowid<=?))
			AND (created_at>? OR (created_at=? AND rowid>?))
		ORDER BY created_at,rowid
		LIMIT ?`, workspaceID, after.MaxCreatedAt, after.MaxCreatedAt, after.MaxRowID, after.CreatedAt, after.CreatedAt, after.RowID, limit)
	if err != nil {
		return nil, after, fmt.Errorf("list queued Jobs after cursor: %w", err)
	}
	defer rows.Close()

	jobs := make([]QueuedJob, 0, limit)
	next := after
	for rows.Next() {
		var job QueuedJob
		var createdAt int64
		if err := rows.Scan(&job.ID, &job.Task, &job.AgentName, &job.WorkspaceID, &job.WorkspacePath, &createdAt, &job.QueueRowID); err != nil {
			return nil, after, fmt.Errorf("scan queued Job after cursor: %w", err)
		}
		job.CreatedAt = time.Unix(createdAt, 0)
		jobs = append(jobs, job)
		next.CreatedAt = createdAt
		next.RowID = job.QueueRowID
	}
	if err := rows.Err(); err != nil {
		return nil, after, fmt.Errorf("iterate queued Jobs after cursor: %w", err)
	}
	return jobs, next, nil
}

// ListRecoverableJobsForWorkspacePage returns a bounded FIFO page of abandoned
// Jobs. The first page captures a high-water tuple so newly arriving Jobs cannot
// extend the current scan indefinitely.
func (s *Store) ListRecoverableJobsForWorkspacePage(workspaceID string, after RecoverableJobCursor, limit int) ([]QueuedJob, RecoverableJobCursor, error) {
	if limit <= 0 {
		return nil, after, fmt.Errorf("recovery scan limit must be positive")
	}
	if after.MaxRowID == 0 {
		if err := s.DB.QueryRow(`SELECT COALESCE((SELECT created_at FROM jobs
				WHERE status IN ('claimed','running') AND execution_mode='live' AND workspace_id=? ORDER BY created_at DESC,rowid DESC LIMIT 1),0),
			COALESCE((SELECT rowid FROM jobs
				WHERE status IN ('claimed','running') AND execution_mode='live' AND workspace_id=? ORDER BY created_at DESC,rowid DESC LIMIT 1),0)`,
			workspaceID, workspaceID).Scan(&after.MaxCreatedAt, &after.MaxRowID); err != nil {
			return nil, after, fmt.Errorf("capture recoverable Job scan boundary: %w", err)
		}
	}
	rows, err := s.DB.Query(`SELECT id,task,agent,workspace_id,workspace_path,created_at,rowid
		FROM jobs
		WHERE status IN ('claimed','running') AND execution_mode='live' AND workspace_id=?
			AND (created_at<? OR (created_at=? AND rowid<=?))
			AND (created_at>? OR (created_at=? AND rowid>?))
		ORDER BY created_at,rowid
		LIMIT ?`, workspaceID, after.MaxCreatedAt, after.MaxCreatedAt, after.MaxRowID, after.CreatedAt, after.CreatedAt, after.RowID, limit)
	if err != nil {
		return nil, after, fmt.Errorf("list recoverable Jobs after cursor: %w", err)
	}
	defer rows.Close()
	jobs := make([]QueuedJob, 0, limit)
	next := after
	for rows.Next() {
		var job QueuedJob
		var createdAt int64
		if err := rows.Scan(&job.ID, &job.Task, &job.AgentName, &job.WorkspaceID, &job.WorkspacePath, &createdAt, &job.QueueRowID); err != nil {
			return nil, after, fmt.Errorf("scan recoverable Job after cursor: %w", err)
		}
		job.CreatedAt = time.Unix(createdAt, 0)
		jobs = append(jobs, job)
		next.CreatedAt = createdAt
		next.RowID = job.QueueRowID
	}
	if err := rows.Err(); err != nil {
		return nil, after, fmt.Errorf("iterate recoverable Jobs after cursor: %w", err)
	}
	return jobs, next, nil
}

// FailRunningJob is a worker safety net for errors or panics that escape the
// normal App lifecycle. The worker may still own a claimed Job when its runner
// fails before RunReservedTask can acquire the execution lock, so both claimed
// and running states are eligible. It never overwrites a terminal state.
func (s *Store) FailRunningJob(id, reason string) (bool, error) {
	return s.finalizeWorkerJob(id, "failed", reason, "worker execution failed")
}

// CancelRunningJob records an explicit cancellation without conflating it with
// execution failure. Both claimed and running Jobs may be cancelled by a worker.
func (s *Store) CancelRunningJob(id, reason string) (bool, error) {
	return s.finalizeWorkerJob(id, "cancelled", reason, "execution cancelled")
}

// finalizeWorkerJob atomically records the worker's terminal outcome and reopens
// any interrupted Steps for a later explicit resume. Completed Steps are untouched.
func (s *Store) finalizeWorkerJob(id, status, reason, defaultReason string) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, fmt.Errorf("job ID is required")
	}
	if strings.TrimSpace(reason) == "" {
		reason = defaultReason
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return false, fmt.Errorf("begin %s Job %s: %w", status, id, err)
	}
	defer tx.Rollback()

	result, err := tx.Exec(`UPDATE jobs SET status=?,error=?,ended_at=?
		WHERE id=? AND status IN ('claimed','running') AND execution_mode='live'`, status, reason, time.Now().Unix(), id)
	if err != nil {
		return false, fmt.Errorf("%s Job %s: %w", status, id, err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("inspect %s Job %s: %w", status, id, err)
	}
	if updated != 1 {
		return false, nil
	}
	if _, err := tx.Exec(`UPDATE steps SET status='pending', updated_at=?
		WHERE job=? AND status='running'`, time.Now().Unix(), id); err != nil {
		return false, fmt.Errorf("reset running Steps for %s Job %s: %w", status, id, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit %s Job %s: %w", status, id, err)
	}
	return true, nil
}

// ListRecoverableJobsForWorkspace returns only potentially abandoned claimed/running
// Jobs for one exact Workspace. The caller must acquire the per-Job execution lock
// and re-read lifecycle state before attempting recovery; this list is only a hint.
// Failed Jobs are deliberately excluded because ordinary execution failures are not
// eligible for automatic retry.
func (s *Store) ListRecoverableJobsForWorkspace(workspaceID string, limit int) ([]QueuedJob, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("recovery scan limit must be positive")
	}
	rows, err := s.DB.Query(`SELECT id,task,agent,workspace_id,workspace_path,created_at
		FROM jobs
		WHERE status IN ('claimed','running') AND execution_mode='live' AND workspace_id=?
		ORDER BY created_at,rowid
		LIMIT ?`, workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recoverable Jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]QueuedJob, 0)
	for rows.Next() {
		var job QueuedJob
		var createdAt int64
		if err := rows.Scan(&job.ID, &job.Task, &job.AgentName, &job.WorkspaceID, &job.WorkspacePath, &createdAt); err != nil {
			return nil, fmt.Errorf("scan recoverable Job: %w", err)
		}
		job.CreatedAt = time.Unix(createdAt, 0)
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recoverable Jobs: %w", err)
	}
	return jobs, nil
}

// ListRecoverableJobsForWorkspaceAfter provides keyset pagination so a locked
// oldest candidate cannot starve later abandoned Jobs on subsequent scans.
func (s *Store) ListRecoverableJobsForWorkspaceAfter(workspaceID, afterID string, limit int) ([]QueuedJob, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("recovery scan limit must be positive")
	}
	rows, err := s.DB.Query(`SELECT id,task,agent,workspace_id,workspace_path,created_at
		FROM jobs
		WHERE status IN ('claimed','running') AND execution_mode='live' AND workspace_id=? AND id>?
		ORDER BY id
		LIMIT ?`, workspaceID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recoverable Jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]QueuedJob, 0)
	for rows.Next() {
		var job QueuedJob
		var createdAt int64
		if err := rows.Scan(&job.ID, &job.Task, &job.AgentName, &job.WorkspaceID, &job.WorkspacePath, &createdAt); err != nil {
			return nil, fmt.Errorf("scan recoverable Job: %w", err)
		}
		job.CreatedAt = time.Unix(createdAt, 0)
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recoverable Jobs: %w", err)
	}
	return jobs, nil
}
