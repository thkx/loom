package sqlite

import (
	"context"
	"errors"
	"strings"
	"time"
)

type SessionEventRetentionPreview struct {
	WorkspaceID string
	Before      time.Time
	Events      int64
}

const sessionEventJobIDExpr = `NULLIF(CASE
	WHEN instr(e.session_id, ':') > 0
	THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
	ELSE e.session_id
END, '')`

const sessionEventRetentionEligible = `
	AND (
		j.execution_mode = 'archive'
		OR (
			j.execution_mode = 'live'
			AND j.status IN ('done','cancelled')
			AND NOT EXISTS (
				SELECT 1 FROM steps s
				WHERE s.job=j.id AND s.status <> 'done'
			)
		)
	)`

func validateSessionEventRetention(workspaceID string, before time.Time) error {
	if strings.TrimSpace(workspaceID) == "" {
		return errors.New("workspace_id is required for session event retention")
	}
	if before.IsZero() {
		return errors.New("retention cutoff is required")
	}
	return nil
}

// PreviewSessionEventRetention counts raw session events older than before in
// exactly one workspace. Events without a matching job are excluded because
// ownership cannot be established safely. Live jobs that are active or have
// unfinished DAG steps and resumable live lifecycle states are protected; archive statuses are historical.
func (s *Store) PreviewSessionEventRetention(ctx context.Context, workspaceID string, before time.Time) (SessionEventRetentionPreview, error) {
	preview := SessionEventRetentionPreview{WorkspaceID: workspaceID, Before: before}
	if err := validateSessionEventRetention(workspaceID, before); err != nil {
		return preview, err
	}

	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*)
		FROM session_events e
		JOIN jobs j ON j.id=`+sessionEventJobIDExpr+`
		WHERE j.workspace_id=? AND e.ts < ?`+sessionEventRetentionEligible,
		workspaceID, before.UnixMilli()).Scan(&preview.Events)
	return preview, err
}

// PruneSessionEventsBefore permanently deletes raw session events older than
// before in one workspace. The delete trigger removes the corresponding
// redacted projection and FTS entry in the same SQLite transaction. Live jobs
// and unfinished steps are protected for resume; archive statuses are historical.
// Jobs, steps, facts, usage, and user-created exports are not deleted.
func (s *Store) PruneSessionEventsBefore(ctx context.Context, workspaceID string, before time.Time) (int64, error) {
	if err := validateSessionEventRetention(workspaceID, before); err != nil {
		return 0, err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx, `DELETE FROM session_events
		WHERE id IN (
			SELECT e.id
			FROM session_events e
			JOIN jobs j ON j.id=`+sessionEventJobIDExpr+`
			WHERE j.workspace_id=? AND e.ts < ?`+sessionEventRetentionEligible+`
		)`, workspaceID, before.UnixMilli())
	if err != nil {
		return 0, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}
