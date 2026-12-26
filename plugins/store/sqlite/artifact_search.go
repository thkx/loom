package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ArtifactSearchHit exposes searchable provenance only. Artifact bytes remain
// behind ReadArtifact's explicit size limit and are never copied into search hits.
type ArtifactSearchHit struct {
	Ref ArtifactRef
}

// SearchArtifacts performs a result-bounded, workspace-scoped substring search
// over artifact provenance. Matching is ASCII case-insensitive; non-ASCII text
// is matched exactly because SQLite lower() only folds ASCII by default. It
// intentionally does not inspect or index Blob payloads.
func (s *Store) SearchArtifacts(ctx context.Context, workspaceID, query string, limit int) ([]ArtifactSearchHit, error) {
	if ctx == nil {
		return nil, errors.New("artifact search context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace_id is required for artifact search")
	}
	query = asciiLower(strings.TrimSpace(query))
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	rows, err := s.DB.QueryContext(ctx, `SELECT r.workspace_id,r.id,r.sha256,r.job_id,r.step_id,r.event_id,
		r.source_path,r.file_name,r.captured_at,b.size
		FROM artifact_refs r
		JOIN artifact_blobs b ON b.workspace_id=r.workspace_id AND b.sha256=r.sha256
		WHERE r.workspace_id=? AND instr(
			lower(r.file_name || ' ' || r.source_path || ' ' ||
				coalesce(r.job_id,'') || ' ' || coalesce(r.step_id,'') || ' ' ||
				coalesce(r.event_id,'') || ' ' || r.sha256), ?) > 0
		ORDER BY r.captured_at DESC,r.id
		LIMIT ?`, workspaceID, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []ArtifactSearchHit
	for rows.Next() {
		var hit ArtifactSearchHit
		var jobID, stepID, eventID sql.NullString
		var capturedAtMS int64
		if err := rows.Scan(
			&hit.Ref.WorkspaceID, &hit.Ref.ID, &hit.Ref.SHA256,
			&jobID, &stepID, &eventID, &hit.Ref.SourcePath, &hit.Ref.FileName,
			&capturedAtMS, &hit.Ref.Size,
		); err != nil {
			return nil, err
		}
		if jobID.Valid {
			hit.Ref.JobID = jobID.String
		}
		if stepID.Valid {
			hit.Ref.StepID = stepID.String
		}
		if eventID.Valid {
			hit.Ref.EventID = eventID.String
		}
		hit.Ref.CapturedAt = time.UnixMilli(capturedAtMS).UTC()
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

// asciiLower mirrors SQLite's built-in lower() behavior, which folds ASCII
// letters only unless SQLite is built with an optional ICU extension.
func asciiLower(value string) string {
	b := []byte(value)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
