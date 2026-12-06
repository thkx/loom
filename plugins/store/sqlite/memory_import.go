package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/thkx/loom/kernel/eventlog"
)

// ImportWorkspace imports a Memory Export archive as non-executable history.
// It spools the input to a private temporary file, validates it before opening
// the destination transaction, then replays and revalidates the same bytes
// while inserting. Any parse, checksum, projection, or constraint error rolls
// the entire destination transaction back.
func (s *Store) ImportWorkspace(ctx context.Context, source io.Reader, destinationWorkspaceID, destinationWorkspacePath string) (ExportSummary, error) {
	var summary ExportSummary
	if ctx == nil {
		return summary, errors.New("memory import context is required")
	}
	if err := ctx.Err(); err != nil {
		return summary, err
	}
	if source == nil {
		return summary, errors.New("memory import reader is required")
	}
	if strings.TrimSpace(destinationWorkspaceID) == "" {
		return summary, errors.New("destination workspace ID is required")
	}
	if strings.TrimSpace(destinationWorkspacePath) == "" {
		return summary, errors.New("destination workspace path is required")
	}

	spool, err := os.CreateTemp("", "loom-memory-import-*.jsonl")
	if err != nil {
		return summary, fmt.Errorf("create private memory import spool: %w", err)
	}
	spoolPath := spool.Name()
	defer os.Remove(spoolPath)
	defer spool.Close()

	if _, err := copyMemoryImportSpool(spool, contextReader{ctx: ctx, reader: source}, memoryImportMaxArchiveBytes); err != nil {
		return summary, fmt.Errorf("spool memory import: %w", err)
	}
	if err := spool.Sync(); err != nil {
		return summary, fmt.Errorf("sync memory import spool: %w", err)
	}
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		return summary, err
	}

	preflight, err := validateMemoryExport(contextReader{ctx: ctx, reader: spool})
	if err != nil {
		return summary, fmt.Errorf("validate memory export: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return summary, err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return summary, err
	}
	defer tx.Rollback()

	var existingJobs int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE workspace_id=?", destinationWorkspaceID).Scan(&existingJobs); err != nil {
		return summary, err
	}
	if existingJobs != 0 {
		return summary, errors.New("destination workspace already contains jobs")
	}

	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		return summary, err
	}

	// Prepare the repeated INSERTs once per transaction. This avoids repeated
	// SQL preparation while keeping every row inside the same atomic import.
	jobInsert, err := tx.PrepareContext(ctx, `INSERT INTO jobs(
		id,task,status,execution_mode,workspace_id,workspace_path,
		spent,error,result,created_at,ended_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return summary, fmt.Errorf("prepare imported job insert: %w", err)
	}
	defer jobInsert.Close()
	stepInsert, err := tx.PrepareContext(ctx, `INSERT INTO steps(
		job,id,agent,input,status,output,error,depends_on,updated_at
	) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return summary, fmt.Errorf("prepare imported step insert: %w", err)
	}
	defer stepInsert.Close()
	rawEventInsert, err := tx.PrepareContext(ctx, `INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return summary, fmt.Errorf("prepare imported raw event insert: %w", err)
	}
	defer rawEventInsert.Close()
	projectionInsert, err := tx.PrepareContext(ctx, `INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload)
		VALUES(?,?,?,?,?)`)
	if err != nil {
		return summary, fmt.Errorf("prepare imported search projection insert: %w", err)
	}
	defer projectionInsert.Close()

	collisionCheck, err := tx.PrepareContext(ctx, importJobIDCollisionQuery)
	if err != nil {
		return summary, fmt.Errorf("prepare imported job collision check: %w", err)
	}
	defer collisionCheck.Close()

	applied, err := walkMemoryExport(contextReader{ctx: ctx, reader: spool}, func(record memoryExportRecord) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch record.Type {
		case "job":
			job := record.Job
			if err := ensureImportJobIDUnclaimed(ctx, collisionCheck, job.ID); err != nil {
				return err
			}
			var endedAt any
			if job.EndedAt != nil {
				endedAt = *job.EndedAt
			}
			_, err := jobInsert.ExecContext(ctx,
				job.ID, job.Task, job.Status, "archive", destinationWorkspaceID,
				destinationWorkspacePath, job.Spent, nullableImportString(job.Error),
				nullableImportString(job.Result), job.CreatedAt, endedAt)
			return err

		case "step":
			step := record.Step
			_, err := stepInsert.ExecContext(ctx,
				step.Job, step.ID, step.Agent, step.Input, step.Status,
				step.Output, step.Error, step.DependsOn, step.UpdatedAt)
			return err

		case "session_event":
			event := record.Event
			return appendEventTxPrepared(ctx, rawEventInsert, projectionInsert, eventlog.Row{
				ID: event.ID, SessionID: event.SessionID, Seq: event.Seq,
				Kind: event.Kind, Time: event.Time, Payload: event.Payload,
			})
		default:
			return fmt.Errorf("unsupported record type %q", record.Type)
		}
	})
	if err != nil {
		return summary, err
	}
	if applied.ContentDigest != preflight.ContentDigest || applied.Header.Version != preflight.Header.Version ||
		applied.Header.WorkspaceID != preflight.Header.WorkspaceID || applied.Summary != preflight.Summary {
		return summary, errors.New("memory export changed between preflight and import")
	}

	var actual ExportSummary
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE workspace_id=?", destinationWorkspaceID).Scan(&actual.Jobs); err != nil {
		return summary, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM steps s
		JOIN jobs j ON j.id=s.job WHERE j.workspace_id=?`, destinationWorkspaceID).Scan(&actual.Steps); err != nil {
		return summary, err
	}
	// Match the same exact-or-prefix session ownership rule used by archive
	// validation, but keep the predicates indexable on session_events.session_id.
	const eventJobMatch = `e.session_id=j.id OR
		(e.session_id>=j.id || ':' AND e.session_id<j.id || ';')`
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs j
		CROSS JOIN session_events e
		WHERE j.workspace_id=? AND (`+eventJobMatch+`)`, destinationWorkspaceID).Scan(&actual.Events); err != nil {
		return summary, err
	}
	var projections int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs j
		CROSS JOIN session_events e
		CROSS JOIN session_event_search_projection p
		WHERE j.workspace_id=? AND (`+eventJobMatch+`)
			AND p.event_id=e.id`, destinationWorkspaceID).Scan(&projections); err != nil {
		return summary, err
	}
	if actual != applied.Summary || projections != actual.Events {
		return summary, fmt.Errorf("memory import verification mismatch: records=%+v actual=%+v projections=%d",
			applied.Summary, actual, projections)
	}
	// Cancellation can arrive after the final record callback and during the
	// pre-commit count checks. Do not commit a completed import in that window.
	if err := ctx.Err(); err != nil {
		return summary, err
	}
	if err := tx.Commit(); err != nil {
		return summary, err
	}
	return actual, nil
}

const memoryImportMaxArchiveBytes int64 = 512 << 20 // 512 MiB total archive limit.

// copyMemoryImportSpool bounds temporary-disk consumption. It reads one byte
// beyond the limit so oversized input is rejected rather than silently truncated.
func copyMemoryImportSpool(dst io.Writer, src io.Reader, maxBytes int64) (int64, error) {
	if maxBytes < 0 {
		return 0, errors.New("memory import size limit must not be negative")
	}
	n, err := io.Copy(dst, io.LimitReader(src, maxBytes+1))
	if err != nil {
		return n, err
	}
	if n > maxBytes {
		return n, fmt.Errorf("memory import archive exceeds %d-byte limit", maxBytes)
	}
	return n, nil
}

// contextReader stops a multi-stage import between underlying reads when its
// caller cancels. It cannot interrupt a Reader already blocked inside Read.
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func nullableImportString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// ensureImportJobIDUnclaimed prevents an imported job from accidentally adopting
// orphaned rows left in legacy job-scoped tables. The destination may have no jobs
// yet while facts, usage, old events, or session events still reference this ID.
const importJobIDCollisionQuery = `SELECT
	EXISTS(SELECT 1 FROM jobs WHERE id=?),
	EXISTS(SELECT 1 FROM facts WHERE job=?),
	EXISTS(SELECT 1 FROM usage WHERE job=?),
	EXISTS(SELECT 1 FROM decisions WHERE job=?),
	EXISTS(SELECT 1 FROM events WHERE job=?),
	EXISTS(SELECT 1 FROM steps WHERE job=?),
	EXISTS(SELECT 1 FROM session_events WHERE session_id=? OR (session_id>=? AND session_id<?))`

func ensureImportJobIDUnclaimed(ctx context.Context, collisionCheck *sql.Stmt, jobID string) error {
	var jobs, facts, usage, decisions, events, steps, sessionEvents bool
	err := collisionCheck.QueryRowContext(ctx,
		jobID, jobID, jobID, jobID, jobID, jobID, jobID, jobID+":", jobID+";",
	).Scan(&jobs, &facts, &usage, &decisions, &events, &steps, &sessionEvents)
	if err != nil {
		return fmt.Errorf("check existing records for imported job %q: %w", jobID, err)
	}
	for _, check := range []struct {
		table  string
		exists bool
	}{
		{table: "jobs", exists: jobs},
		{table: "facts", exists: facts},
		{table: "usage", exists: usage},
		{table: "decisions", exists: decisions},
		{table: "events", exists: events},
		{table: "steps", exists: steps},
		{table: "session_events", exists: sessionEvents},
	} {
		if !check.exists {
			continue
		}
		if check.table == "jobs" {
			return fmt.Errorf("destination already contains job ID %q", jobID)
		}
		return fmt.Errorf("destination contains orphaned %s for imported job ID %q", check.table, jobID)
	}
	return nil
}
