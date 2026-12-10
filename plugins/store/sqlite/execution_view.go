package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

// ExecutionJob is the safe, presentation-oriented summary of a durable Job.
// User task text, raw errors, results, prompts, and tool payloads are deliberately
// excluded; the UI must not turn operational views into a prompt/output browser.
type ExecutionJob struct {
	ID          string
	Status      string
	Agent       string
	CreatedAt   time.Time
	EndedAt     *time.Time
	SpentUSD    float64
	StepCount   int
	DoneSteps   int
	FailedSteps int
}

// ExecutionStep contains structural progress only. Inputs, outputs, and errors
// remain in the execution store and are not part of this read model.
type ExecutionStep struct {
	ID         string
	Agent      string
	Status     string
	DependsOn  []string
	Generation int64
	UpdatedAt  time.Time
}

// ExecutionDelegation exposes the task graph identity and lifecycle without
// exposing the delegated objective or child report contents.
type ExecutionDelegation struct {
	ToolCallID string
	TaskID     string
	Agent      string
	ChildJobID string
	Status     string
	DependsOn  []string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// ExecutionView is a read-only snapshot assembled from durable execution facts.
// Usage rows are raw model calls grouped once; parent totals are not re-added to
// child totals.
type ExecutionView struct {
	Job         ExecutionJob
	Steps       []ExecutionStep
	Delegations []ExecutionDelegation
	Usage       []UsageAggregate
}

// ListExecutionJobs returns recent Job summaries, newest first. A zero or
// negative limit uses the conservative default; the maximum is capped to keep
// the dashboard query bounded.
func (s *Store) ListExecutionJobs(limit int) ([]ExecutionJob, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.DB.Query(`SELECT j.id,j.status,COALESCE(j.agent,''),j.created_at,j.ended_at,
		COALESCE(j.spent,0),
		(SELECT COUNT(*) FROM steps st WHERE st.job=j.id),
		(SELECT COUNT(*) FROM steps st WHERE st.job=j.id AND st.status='done'),
		(SELECT COUNT(*) FROM steps st WHERE st.job=j.id AND st.status='failed')
		FROM jobs j ORDER BY j.created_at DESC,j.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ExecutionJob
	for rows.Next() {
		job, err := scanExecutionJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// LoadExecutionView assembles one Job's current durable state in a single
// SQLite read transaction. It does not mutate runtime state or infer progress
// percentages from incomplete information.
func (s *Store) LoadExecutionView(jobID string) (ExecutionView, error) {
	if strings.TrimSpace(jobID) == "" {
		return ExecutionView{}, fmt.Errorf("job ID is required")
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return ExecutionView{}, err
	}
	defer tx.Rollback()

	var view ExecutionView
	row := tx.QueryRow(`SELECT j.id,j.status,COALESCE(j.agent,''),j.created_at,j.ended_at,
		COALESCE(j.spent,0),
		(SELECT COUNT(*) FROM steps st WHERE st.job=j.id),
		(SELECT COUNT(*) FROM steps st WHERE st.job=j.id AND st.status='done'),
		(SELECT COUNT(*) FROM steps st WHERE st.job=j.id AND st.status='failed')
		FROM jobs j WHERE j.id=?`, jobID)
	job, err := scanExecutionJob(row)
	if err != nil {
		return ExecutionView{}, err
	}
	view.Job = job

	stepRows, err := tx.Query(`SELECT id,COALESCE(agent,''),status,COALESCE(depends_on,''),generation,updated_at
		FROM steps WHERE job=? ORDER BY updated_at ASC,id ASC`, jobID)
	if err != nil {
		return ExecutionView{}, err
	}
	for stepRows.Next() {
		var step ExecutionStep
		var depends string
		var updated int64
		if err := stepRows.Scan(&step.ID, &step.Agent, &step.Status, &depends, &step.Generation, &updated); err != nil {
			stepRows.Close()
			return ExecutionView{}, err
		}
		if depends != "" {
			step.DependsOn = strings.Split(depends, ",")
		}
		step.UpdatedAt = time.Unix(updated, 0)
		view.Steps = append(view.Steps, step)
	}
	if err := stepRows.Err(); err != nil {
		stepRows.Close()
		return ExecutionView{}, err
	}
	if err := stepRows.Close(); err != nil {
		return ExecutionView{}, err
	}

	delegationRows, err := tx.Query(`SELECT tool_call_id,task_id,task_json,child_job,status,created_at,updated_at
		FROM delegation_tasks WHERE parent_job=? ORDER BY created_at ASC,ordinal ASC`, jobID)
	if err != nil {
		return ExecutionView{}, err
	}
	for delegationRows.Next() {
		var item ExecutionDelegation
		var taskJSON string
		var created, updated int64
		if err := delegationRows.Scan(&item.ToolCallID, &item.TaskID, &taskJSON, &item.ChildJobID, &item.Status, &created, &updated); err != nil {
			delegationRows.Close()
			return ExecutionView{}, err
		}
		var task delegation.Task
		if err := json.Unmarshal([]byte(taskJSON), &task); err != nil {
			delegationRows.Close()
			return ExecutionView{}, fmt.Errorf("decode delegated task %s: %w", item.TaskID, err)
		}
		item.Agent = task.Agent
		item.DependsOn = append([]string(nil), task.DependsOn...)
		item.CreatedAt = time.Unix(created, 0)
		item.UpdatedAt = time.Unix(updated, 0)
		view.Delegations = append(view.Delegations, item)
	}
	if err := delegationRows.Err(); err != nil {
		delegationRows.Close()
		return ExecutionView{}, err
	}
	if err := delegationRows.Close(); err != nil {
		return ExecutionView{}, err
	}

	view.Usage, err = usageAggregates(tx, jobID)
	if err != nil {
		return ExecutionView{}, err
	}
	if err := tx.Commit(); err != nil {
		return ExecutionView{}, err
	}
	return view, nil
}

type usageQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func usageAggregates(q usageQueryer, job string) ([]UsageAggregate, error) {
	query := `SELECT
		COALESCE(job,''), COALESCE(agent,''), COALESCE(route,''), COALESCE(model,''),
		COALESCE(SUM(tok_in),0), COALESCE(SUM(tok_out),0),
		COALESCE(SUM(cache_hit),0), COALESCE(SUM(cache_miss),0),
		COALESCE(SUM(CASE WHEN cache_available=1 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN cache_available=0 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN estimated=1 THEN 1 ELSE 0 END),0),
		COUNT(*), COALESCE(SUM(cost),0)
		FROM usage`
	args := []any{}
	if job != "" {
		query += " WHERE job=?"
		args = append(args, job)
	}
	query += " GROUP BY job,agent,route,model ORDER BY job,agent,route,model"
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UsageAggregate
	for rows.Next() {
		var item UsageAggregate
		if err := rows.Scan(
			&item.Job, &item.Agent, &item.Route, &item.Model,
			&item.InputTokens, &item.OutputTokens,
			&item.CacheHitTokens, &item.CacheMissTokens,
			&item.CacheAvailableCount, &item.CacheUnavailableCount,
			&item.EstimatedCount, &item.CallCount, &item.Cost,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type executionJobScanner interface {
	Scan(dest ...any) error
}

func scanExecutionJob(row executionJobScanner) (ExecutionJob, error) {
	var job ExecutionJob
	var created int64
	var ended sql.NullInt64
	if err := row.Scan(&job.ID, &job.Status, &job.Agent, &created, &ended, &job.SpentUSD,
		&job.StepCount, &job.DoneSteps, &job.FailedSteps); err != nil {
		return ExecutionJob{}, err
	}
	job.CreatedAt = time.Unix(created, 0)
	if ended.Valid {
		value := time.Unix(ended.Int64, 0)
		job.EndedAt = &value
	}
	return job, nil
}
