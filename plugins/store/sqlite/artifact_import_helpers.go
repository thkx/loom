package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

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

const memoryImportJobCollisionBatchSize = 256

// ensureImportJobIDsUnclaimed checks a bounded group of job IDs in one SQLite
// statement. It is shared by archive importers to avoid one collision query
// per imported Job while keeping the check inside the write transaction.
func ensureImportJobIDsUnclaimed(ctx context.Context, tx *sql.Tx, jobIDs []string) error {
	if len(jobIDs) == 0 {
		return nil
	}
	values := strings.TrimSuffix(strings.Repeat("(?),", len(jobIDs)), ",")
	query := `WITH incoming(id) AS (VALUES ` + values + `)
		SELECT incoming.id, CASE
			WHEN EXISTS(SELECT 1 FROM jobs WHERE id=incoming.id) THEN 'jobs'
			WHEN EXISTS(SELECT 1 FROM facts WHERE job=incoming.id) THEN 'facts'
			WHEN EXISTS(SELECT 1 FROM usage WHERE job=incoming.id) THEN 'usage'
			WHEN EXISTS(SELECT 1 FROM decisions WHERE job=incoming.id) THEN 'decisions'
			WHEN EXISTS(SELECT 1 FROM events WHERE job=incoming.id) THEN 'events'
			WHEN EXISTS(SELECT 1 FROM steps WHERE job=incoming.id) THEN 'steps'
			WHEN EXISTS(SELECT 1 FROM artifact_refs WHERE job_id=incoming.id) THEN 'artifact_refs'
			WHEN EXISTS(SELECT 1 FROM session_events WHERE session_id=incoming.id OR
				(session_id>=(incoming.id || ':') AND session_id<(incoming.id || ';'))) THEN 'session_events'
			ELSE NULL END
		FROM incoming`
	args := make([]any, len(jobIDs))
	for i, id := range jobIDs {
		args[i] = id
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("check existing records for imported job IDs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var jobID string
		var table sql.NullString
		if err := rows.Scan(&jobID, &table); err != nil {
			return err
		}
		if !table.Valid {
			continue
		}
		if table.String == "jobs" {
			return fmt.Errorf("destination already contains job ID %q", jobID)
		}
		return fmt.Errorf("destination contains orphaned %s for imported job ID %q", table.String, jobID)
	}
	return rows.Err()
}

func appendEventTxPrepared(ctx context.Context, raw, projection *sql.Stmt, event eventlog.Row) error {
	ts := event.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	result, err := raw.ExecContext(ctx, event.ID, event.SessionID, event.Seq, event.Kind, ts.UnixMilli(), event.Payload, event.TraceID, event.SpanID)
	if err != nil {
		return err
	}
	rowID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	_, err = projection.ExecContext(ctx, rowID, event.ID, event.SessionID, event.Kind, redactMemoryPayload(event.Payload))
	return err
}
