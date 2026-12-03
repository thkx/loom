package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

type ExportSummary struct {
	Jobs   int
	Steps  int
	Events int
}

type memoryExportHeader struct {
	Type          string    `json:"type"`
	Version       int       `json:"version"`
	WorkspaceID   string    `json:"workspace_id"`
	WorkspacePath string    `json:"workspace_path,omitempty"`
	ExportedAt    time.Time `json:"exported_at"`
}

type memoryExportRecord struct {
	Type  string              `json:"type"`
	Job   *memoryExportJob    `json:"job,omitempty"`
	Step  *memoryExportStep   `json:"step,omitempty"`
	Event *memoryExportEvent  `json:"event,omitempty"`
}

type memoryExportJob struct {
	ID            string  `json:"id"`
	Task          string  `json:"task"`
	Status        string  `json:"status"`
	WorkspaceID   string  `json:"workspace_id"`
	WorkspacePath string  `json:"workspace_path,omitempty"`
	Spent         float64 `json:"spent"`
	Error         string  `json:"error,omitempty"`
	Result        string  `json:"result,omitempty"`
	CreatedAt     int64   `json:"created_at"`
	EndedAt       *int64  `json:"ended_at,omitempty"`
}

type memoryExportStep struct {
	Job       string `json:"job_id"`
	ID        string `json:"step_id"`
	Agent     string `json:"agent,omitempty"`
	Input     string `json:"input"`
	Status    string `json:"status"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
	DependsOn string `json:"depends_on,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

type memoryExportEvent struct {
	ID        string    `json:"event_id"`
	SessionID string    `json:"session_id"`
	Seq       int       `json:"seq"`
	Kind      string    `json:"kind"`
	Time      time.Time `json:"time"`
	Payload   string    `json:"payload"`
}

// ExportWorkspace writes a versioned JSONL snapshot of one workspace's jobs,
// DAG steps, and raw session events. The FTS index is excluded because it is
// derived data and can be rebuilt from the exported raw event records.
func (s *Store) ExportWorkspace(ctx context.Context, workspaceID, workspacePath string, w io.Writer) (ExportSummary, error) {
	var summary ExportSummary
	if strings.TrimSpace(workspaceID) == "" {
		return summary, errors.New("workspace_id is required")
	}
	if w == nil {
		return summary, errors.New("export writer is required")
	}

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return summary, err
	}
	defer tx.Rollback()

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(memoryExportHeader{
		Type: "header", Version: 1, WorkspaceID: workspaceID,
		WorkspacePath: workspacePath, ExportedAt: time.Now().UTC(),
	}); err != nil {
		return summary, fmt.Errorf("write memory export header: %w", err)
	}

	jobs, err := tx.QueryContext(ctx, `SELECT id, task, status, workspace_id, workspace_path,
		spent, error, result, created_at, ended_at
		FROM jobs WHERE workspace_id=? ORDER BY created_at, id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for jobs.Next() {
		var job memoryExportJob
		var errMsg, result sql.NullString
		var endedAt sql.NullInt64
		if err := jobs.Scan(&job.ID, &job.Task, &job.Status, &job.WorkspaceID, &job.WorkspacePath,
			&job.Spent, &errMsg, &result, &job.CreatedAt, &endedAt); err != nil {
			jobs.Close()
			return summary, err
		}
		if errMsg.Valid {
			job.Error = errMsg.String
		}
		if result.Valid {
			job.Result = result.String
		}
		if endedAt.Valid {
			ended := endedAt.Int64
			job.EndedAt = &ended
		}
		if err := enc.Encode(memoryExportRecord{Type: "job", Job: &job}); err != nil {
			jobs.Close()
			return summary, fmt.Errorf("write job %s: %w", job.ID, err)
		}
		summary.Jobs++
	}
	if err := jobs.Err(); err != nil {
		jobs.Close()
		return summary, err
	}
	if err := jobs.Close(); err != nil {
		return summary, err
	}

	steps, err := tx.QueryContext(ctx, `SELECT s.job, s.id, s.agent, s.input, s.status,
		s.output, s.error, s.depends_on, s.updated_at
		FROM steps s JOIN jobs j ON j.id=s.job
		WHERE j.workspace_id=? ORDER BY s.job, s.id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for steps.Next() {
		var step memoryExportStep
		var agent, output, errMsg, dependsOn sql.NullString
		if err := steps.Scan(&step.Job, &step.ID, &agent, &step.Input, &step.Status,
			&output, &errMsg, &dependsOn, &step.UpdatedAt); err != nil {
			steps.Close()
			return summary, err
		}
		if agent.Valid {
			step.Agent = agent.String
		}
		if output.Valid {
			step.Output = output.String
		}
		if errMsg.Valid {
			step.Error = errMsg.String
		}
		if dependsOn.Valid {
			step.DependsOn = dependsOn.String
		}
		if err := enc.Encode(memoryExportRecord{Type: "step", Step: &step}); err != nil {
			steps.Close()
			return summary, fmt.Errorf("write step %s/%s: %w", step.Job, step.ID, err)
		}
		summary.Steps++
	}
	if err := steps.Err(); err != nil {
		steps.Close()
		return summary, err
	}
	if err := steps.Close(); err != nil {
		return summary, err
	}

	jobExpr := `CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END`
	events, err := tx.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, e.payload
		FROM session_events e JOIN jobs j ON j.id=`+jobExpr+`
		WHERE j.workspace_id=? ORDER BY e.session_id, e.seq`, workspaceID)
	if err != nil {
		return summary, err
	}
	for events.Next() {
		var event memoryExportEvent
		var ts int64
		if err := events.Scan(&event.ID, &event.SessionID, &event.Seq, &event.Kind, &ts, &event.Payload); err != nil {
			events.Close()
			return summary, err
		}
		event.Time = time.UnixMilli(ts)
		if err := enc.Encode(memoryExportRecord{Type: "session_event", Event: &event}); err != nil {
			events.Close()
			return summary, fmt.Errorf("write session event %s: %w", event.ID, err)
		}
		summary.Events++
	}
	if err := events.Err(); err != nil {
		events.Close()
		return summary, err
	}
	if err := events.Close(); err != nil {
		return summary, err
	}

	if err := tx.Commit(); err != nil {
		return summary, err
	}
	return summary, nil
}
