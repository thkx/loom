package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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
	Type     string                `json:"type"`
	Job      *memoryExportJob      `json:"job,omitempty"`
	Step     *memoryExportStep     `json:"step,omitempty"`
	Event    *memoryExportEvent    `json:"event,omitempty"`
	Checksum *memoryExportChecksum `json:"checksum,omitempty"`
}

type memoryExportChecksum struct {
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
	Records   int    `json:"records"`
}

type memoryExportJob struct {
	ID            string  `json:"id"`
	Task          string  `json:"task"`
	Status        string  `json:"status"`
	ExecutionMode string  `json:"execution_mode"`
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

type memoryExportArchiveWriter struct {
	writer   io.Writer
	written  int64
	maxBytes int64
}

func (w *memoryExportArchiveWriter) Write(p []byte) (int, error) {
	if w.maxBytes < 0 || int64(len(p)) > w.maxBytes-w.written {
		return 0, fmt.Errorf("memory export archive exceeds %d-byte limit", w.maxBytes)
	}
	n, err := w.writer.Write(p)
	w.written += int64(n)
	if err == nil && n != len(p) {
		return n, io.ErrShortWrite
	}
	return n, err
}

func writeMemoryExportDataRecord(w io.Writer, records *int, record any) error {
	if records == nil {
		return errors.New("memory export record counter is required")
	}
	if *records >= memoryImportMaxRecords {
		return fmt.Errorf("memory export exceeds %d-record limit", memoryImportMaxRecords)
	}
	if err := writeMemoryExportRecord(w, record); err != nil {
		return err
	}
	*records = *records + 1
	return nil
}

// memoryExportLineWriter enforces the importer's per-record bound without
// buffering a second copy of the encoded record.
type memoryExportLineWriter struct {
	writer  io.Writer
	written int
}

func (w *memoryExportLineWriter) Write(p []byte) (int, error) {
	if len(p) > memoryImportMaxLineBytes-w.written {
		return 0, fmt.Errorf("memory export record exceeds %d-byte limit", memoryImportMaxLineBytes)
	}
	n, err := w.writer.Write(p)
	w.written += n
	if err == nil && n != len(p) {
		return n, io.ErrShortWrite
	}
	return n, err
}

// writeMemoryExportRecord emits one bounded JSONL record. The import validator
// uses the same per-record limit, so an exporter must never report success for
// an archive that its paired importer will reject solely due to line length.
func writeMemoryExportRecord(w io.Writer, record any) error {
	lineWriter := &memoryExportLineWriter{writer: w}
	encoder := json.NewEncoder(lineWriter)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(record)
}

// exportLegacyStepDependencies converts structured dependencies to the V2/V3
// comma-delimited representation only when the conversion is lossless.
func exportLegacyStepDependencies(stepID, stored, format string) (string, error) {
	switch format {
	case "legacy_csv":
		return stored, nil
	case "json_array":
		var dependencies []string
		if err := json.Unmarshal([]byte(stored), &dependencies); err != nil {
			return "", fmt.Errorf("decode dependencies for step %q: %w", stepID, err)
		}
		if dependencies == nil {
			return "", fmt.Errorf("decode dependencies for step %q: expected JSON array", stepID)
		}
		for _, dependency := range dependencies {
			if strings.Contains(dependency, ",") {
				return "", fmt.Errorf("cannot export step %q dependencies to V2/V3: dependency ID %q contains comma", stepID, dependency)
			}
		}
		return strings.Join(dependencies, ","), nil
	default:
		return "", fmt.Errorf("step %q has unknown dependency format %q", stepID, format)
	}
}

type memoryExportEvent struct {
	ID        string    `json:"event_id"`
	SessionID string    `json:"session_id"`
	Seq       int       `json:"seq"`
	Kind      string    `json:"kind"`
	Time      time.Time `json:"time"`
	Payload   string    `json:"payload"`
	TraceID   string    `json:"trace_id,omitempty"`
	SpanID    string    `json:"span_id,omitempty"`
}

// ExportWorkspace writes a versioned JSONL snapshot of one workspace's jobs,
// DAG steps, and raw session events. The final checksum record contains a SHA-256
// digest of every preceding JSONL line, including its newline. The FTS index is
// excluded because it is derived data and can be rebuilt from the raw event records.
func (s *Store) ExportWorkspace(ctx context.Context, workspaceID, workspacePath string, w io.Writer) (ExportSummary, error) {
	var summary ExportSummary
	if ctx == nil {
		return summary, errors.New("export context is required")
	}
	if err := ctx.Err(); err != nil {
		return summary, err
	}
	if strings.TrimSpace(workspaceID) == "" || strings.ContainsRune(workspaceID, '\x00') {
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

	archiveWriter := &memoryExportArchiveWriter{writer: w, maxBytes: memoryImportMaxArchiveBytes}
	hasher := sha256.New()
	hashedWriter := io.MultiWriter(archiveWriter, hasher)
	records := 1 // header
	var identityBudget memoryImportIdentityBudget
	if err := identityBudget.add(workspaceID); err != nil {
		return summary, fmt.Errorf("memory export workspace identity: %w", err)
	}
	if err := writeMemoryExportRecord(hashedWriter, memoryExportHeader{
		Type: "header", Version: 3, WorkspaceID: workspaceID,
		WorkspacePath: workspacePath, ExportedAt: time.Now().UTC(),
	}); err != nil {
		return summary, fmt.Errorf("write memory export header: %w", err)
	}

	jobs, err := tx.QueryContext(ctx, `SELECT id, task, status, execution_mode, workspace_id, workspace_path,
		spent, error, result, created_at, ended_at
		FROM jobs WHERE workspace_id=? ORDER BY created_at, id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for jobs.Next() {
		if err := ctx.Err(); err != nil {
			jobs.Close()
			return summary, err
		}
		var job memoryExportJob
		var errMsg, result sql.NullString
		var endedAt sql.NullInt64
		if err := jobs.Scan(&job.ID, &job.Task, &job.Status, &job.ExecutionMode, &job.WorkspaceID, &job.WorkspacePath,
			&job.Spent, &errMsg, &result, &job.CreatedAt, &endedAt); err != nil {
			jobs.Close()
			return summary, err
		}
		if strings.TrimSpace(job.ID) == "" || strings.ContainsAny(job.ID, ":\x00") {
			jobs.Close()
			return summary, fmt.Errorf("job %q has invalid identity for memory export", job.ID)
		}
		if err := identityBudget.add(job.ID); err != nil {
			jobs.Close()
			return summary, fmt.Errorf("job %q: %w", job.ID, err)
		}
		if job.ExecutionMode != "live" && job.ExecutionMode != "archive" {
			jobs.Close()
			return summary, fmt.Errorf("job %q has invalid execution_mode %q for memory export", job.ID, job.ExecutionMode)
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
		if err := writeMemoryExportDataRecord(hashedWriter, &records, memoryExportRecord{Type: "job", Job: &job}); err != nil {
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
		s.output, s.error, s.depends_on, s.depends_on_format, s.updated_at
		FROM steps s JOIN jobs j ON j.id=s.job
		WHERE j.workspace_id=? ORDER BY s.job, s.id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for steps.Next() {
		if err := ctx.Err(); err != nil {
			steps.Close()
			return summary, err
		}
		var step memoryExportStep
		var agent, output, errMsg, dependsOn, dependsOnFormat sql.NullString
		if err := steps.Scan(&step.Job, &step.ID, &agent, &step.Input, &step.Status,
			&output, &errMsg, &dependsOn, &dependsOnFormat, &step.UpdatedAt); err != nil {
			steps.Close()
			return summary, err
		}
		if strings.TrimSpace(step.Job) == "" || strings.TrimSpace(step.ID) == "" ||
			strings.ContainsRune(step.Job, '\x00') || strings.ContainsRune(step.ID, '\x00') {
			steps.Close()
			return summary, fmt.Errorf("step %q/%q has invalid identity for memory export", step.Job, step.ID)
		}
		if err := identityBudget.add(step.Job, step.ID); err != nil {
			steps.Close()
			return summary, fmt.Errorf("step %q/%q: %w", step.Job, step.ID, err)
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
		format := "legacy_csv"
		if dependsOnFormat.Valid {
			format = dependsOnFormat.String
		}
		legacy, err := exportLegacyStepDependencies(step.ID, dependsOn.String, format)
		if err != nil {
			steps.Close()
			return summary, err
		}
		step.DependsOn = legacy
		if err := writeMemoryExportDataRecord(hashedWriter, &records, memoryExportRecord{Type: "step", Step: &step}); err != nil {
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

	jobExpr := `NULLIF(CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END, '')`
	events, err := tx.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, e.payload, e.trace_id, e.span_id
		FROM session_events e JOIN jobs j ON j.id=`+jobExpr+`
		WHERE j.workspace_id=? ORDER BY e.session_id, e.seq`, workspaceID)
	if err != nil {
		return summary, err
	}
	for events.Next() {
		if err := ctx.Err(); err != nil {
			events.Close()
			return summary, err
		}
		var event memoryExportEvent
		var ts int64
		if err := events.Scan(&event.ID, &event.SessionID, &event.Seq, &event.Kind, &ts, &event.Payload, &event.TraceID, &event.SpanID); err != nil {
			events.Close()
			return summary, err
		}
		event.Time = time.UnixMilli(ts)
		if strings.TrimSpace(event.ID) == "" || strings.TrimSpace(event.SessionID) == "" ||
			strings.ContainsRune(event.ID, '\x00') || strings.ContainsRune(event.SessionID, '\x00') ||
			event.Seq < 0 || event.Time.IsZero() {
			events.Close()
			return summary, fmt.Errorf("session event %q has invalid identity or timestamp for memory export", event.ID)
		}
		if err := identityBudget.add(event.ID, event.SessionID); err != nil {
			events.Close()
			return summary, fmt.Errorf("session event %q: %w", event.ID, err)
		}
		if err := writeMemoryExportDataRecord(hashedWriter, &records, memoryExportRecord{Type: "session_event", Event: &event}); err != nil {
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

	// Cancellation may arrive after the final row has been read. Keep the
	// snapshot transaction open until this check so a canceled export does not
	// report success with a checksum trailer.
	if err := ctx.Err(); err != nil {
		return summary, err
	}
	if err := tx.Commit(); err != nil {
		return summary, err
	}
	if err := writeMemoryExportRecord(archiveWriter, memoryExportRecord{Type: "checksum", Checksum: &memoryExportChecksum{
		Algorithm: "sha256", Digest: hex.EncodeToString(hasher.Sum(nil)), Records: records,
	}}); err != nil {
		return summary, fmt.Errorf("write memory export checksum: %w", err)
	}
	return summary, nil
}
