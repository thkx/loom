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

// SearchArtifacts performs a bounded, workspace-scoped substring search over
// artifact provenance. It intentionally does not inspect or index Blob payloads.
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
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	rows, err := s.DB.QueryContext(ctx, `SELECT workspace_id,id,sha256,job_id,step_id,event_id,
		source_path,file_name,captured_at,0
		FROM artifact_refs
		WHERE workspace_id=? AND instr(
			lower(file_name || ' ' || source_path || ' ' ||
				coalesce(job_id,'') || ' ' || coalesce(step_id,'') || ' ' ||
				coalesce(event_id,'') || ' ' || sha256), ?) > 0
		ORDER BY captured_at DESC,id
		LIMIT ?`, workspaceID, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []ArtifactSearchHit
	for rows.Next() {
		var hit ArtifactSearchHit
		var jobID, stepID, eventID sql.NullString
		var capturedAtMS, ignored int64
		if err := rows.Scan(
			&hit.Ref.WorkspaceID, &hit.Ref.ID, &hit.Ref.SHA256,
			&jobID, &stepID, &eventID, &hit.Ref.SourcePath, &hit.Ref.FileName,
			&capturedAtMS, &ignored,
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
