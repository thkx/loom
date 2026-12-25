package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
)

// SearchArtifactMemory searches only the redacted Artifact projection. Returned
// hits carry Artifact provenance and never synthesize SessionEvent identifiers.
func (s *Store) SearchArtifactMemory(ctx context.Context, workspaceID, query string, limit int) ([]api.MemoryHit, error) {
	if ctx == nil {
		return nil, errors.New("artifact memory search context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace_id is required for artifact memory search")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if len(query) > maxMemorySearchQueryBytes {
		return nil, fmt.Errorf("artifact memory search query exceeds %d bytes", maxMemorySearchQueryBytes)
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	strictQuery, relaxedQuery := trigramMatchQueries(query)
	if strictQuery == "" {
		return nil, nil
	}
	search := func(match string) ([]api.MemoryHit, error) {
		rows, err := s.DB.QueryContext(ctx, `SELECT p.workspace_id,p.ref_id,p.sha256,p.source_path,p.file_name,
			r.captured_at,p.content,bm25(artifact_memory_search_fts)
			FROM artifact_memory_search_fts f
			JOIN artifact_memory_search_projection p ON p.rowid=f.rowid
			JOIN artifact_refs r ON r.workspace_id=p.workspace_id AND r.id=p.ref_id
			JOIN artifact_memory_index_policy policy
				ON policy.workspace_id=p.workspace_id AND policy.ref_id=p.ref_id
			WHERE artifact_memory_search_fts MATCH ?
				AND p.workspace_id=? AND policy.enabled=1
				AND policy.policy_version=p.policy_version
				AND p.sha256=r.sha256
				AND p.source_path=r.source_path
				AND p.file_name=r.file_name
			ORDER BY bm25(artifact_memory_search_fts) ASC,p.ref_id ASC
			LIMIT ?`, match, workspaceID, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		hits := make([]api.MemoryHit, 0)
		for rows.Next() {
			var evidence api.ArtifactMemoryEvidence
			var capturedAt int64
			var hit api.MemoryHit
			if err := rows.Scan(&evidence.WorkspaceID, &evidence.RefID, &evidence.SHA256,
				&evidence.SourcePath, &evidence.FileName, &capturedAt, &hit.Payload, &hit.Rank); err != nil {
				return nil, err
			}
			evidence.CapturedAt = time.UnixMilli(capturedAt).UTC()
			hit.EvidenceKind = api.MemoryEvidenceArtifact
			hit.SourceID = "artifact:" + evidence.WorkspaceID + ":" + evidence.RefID
			hit.Artifact = &evidence
			hit.Time = evidence.CapturedAt
			hits = append(hits, hit)
		}
		return hits, rows.Err()
	}

	hits, err := search(strictQuery)
	if err != nil {
		return nil, err
	}
	if len(hits) > 0 || relaxedQuery == "" || relaxedQuery == strictQuery {
		return hits, nil
	}
	return search(relaxedQuery)
}
