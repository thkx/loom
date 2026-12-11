package sqlite

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// JobSummary is a bounded, non-secret summary for local job history.
type JobSummary struct {
	ID        string     `json:"id"`
	Task      string     `json:"task"`
	Agent     string     `json:"agent"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"created_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// ListJobSummaries returns the newest Jobs first. Task text is truncated so
// history responses remain bounded and do not become a second execution view.
func (s *Store) ListJobSummaries(limit int) ([]JobSummary, error) {
	return s.listJobSummaries(nil, limit)
}

// ListJobSummariesForWorkspace returns history only for the exact workspace
// identity. An empty workspace ID intentionally selects only legacy/unscoped
// Jobs; it never means "all workspaces".
func (s *Store) ListJobSummariesForWorkspace(workspaceID string, limit int) ([]JobSummary, error) {
	return s.listJobSummaries(&workspaceID, limit)
}

func (s *Store) listJobSummaries(workspaceID *string, limit int) ([]JobSummary, error) {
	if limit <= 0 || limit > 100 {
		return nil, fmt.Errorf("job history limit must be between 1 and 100")
	}
	query := `SELECT id,task,agent,status,created_at,ended_at FROM jobs`
	args := []any{}
	if workspaceID != nil {
		query += " WHERE workspace_id = ?"
		args = append(args, *workspaceID)
	}
	query += " ORDER BY created_at DESC,rowid DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list Job summaries: %w", err)
	}
	defer rows.Close()

	out := make([]JobSummary, 0)
	for rows.Next() {
		var item JobSummary
		var createdAt int64
		var endedAt sql.NullInt64
		if err := rows.Scan(&item.ID, &item.Task, &item.Agent, &item.Status, &createdAt, &endedAt); err != nil {
			return nil, fmt.Errorf("scan Job summary: %w", err)
		}
		item.Task = strings.TrimSpace(item.Task)
		if len(item.Task) > 160 {
			item.Task = item.Task[:157] + "..."
		}
		item.CreatedAt = time.Unix(createdAt, 0)
		if endedAt.Valid {
			ended := time.Unix(endedAt.Int64, 0)
			item.EndedAt = &ended
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate Job summaries: %w", err)
	}
	return out, nil
}
