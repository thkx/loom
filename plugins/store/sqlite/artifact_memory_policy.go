package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SetArtifactMemoryIndexing records an explicit per-Ref indexing decision.
// Absence of a policy row is always default-off; capture never creates one.
func (s *Store) SetArtifactMemoryIndexing(ctx context.Context, workspaceID, refID string, enabled bool, policyVersion int) error {
	if ctx == nil {
		return errors.New("artifact memory policy context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(refID) == "" {
		return errors.New("artifact memory policy requires workspace and ref IDs")
	}
	if policyVersion <= 0 {
		return errors.New("artifact memory policy version must be positive")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx, `INSERT INTO artifact_memory_index_policy(
		workspace_id,ref_id,enabled,policy_version,updated_at
	) SELECT workspace_id,id,?,?,? FROM artifact_refs
	WHERE workspace_id=? AND id=?
	ON CONFLICT(workspace_id,ref_id) DO UPDATE SET
		enabled=excluded.enabled,
		policy_version=excluded.policy_version,
		updated_at=excluded.updated_at`,
		enabled, policyVersion, time.Now().UnixMilli(), workspaceID, refID)
	if err != nil {
		return fmt.Errorf("set artifact memory indexing policy: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return fmt.Errorf("artifact ref %q does not exist in workspace %q", refID, workspaceID)
	}
	// Every policy mutation invalidates previously extracted content. A later
	// explicit rebuild must re-check eligibility and apply the selected version.
	if _, err := tx.ExecContext(ctx, `DELETE FROM artifact_memory_search_projection
		WHERE workspace_id=? AND ref_id=?`, workspaceID, refID); err != nil {
		return fmt.Errorf("invalidate artifact memory projection: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

// ArtifactMemoryIndexingEnabled returns false when no explicit policy exists.
// It never infers eligibility from capture metadata or Blob media_type.
func (s *Store) ArtifactMemoryIndexingEnabled(ctx context.Context, workspaceID, refID string) (enabled bool, policyVersion int, err error) {
	if ctx == nil {
		return false, 0, errors.New("artifact memory policy context is required")
	}
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(refID) == "" {
		return false, 0, errors.New("artifact memory policy requires workspace and ref IDs")
	}
	err = s.DB.QueryRowContext(ctx, `SELECT enabled,policy_version
		FROM artifact_memory_index_policy WHERE workspace_id=? AND ref_id=?`,
		workspaceID, refID).Scan(&enabled, &policyVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	return enabled, policyVersion, nil
}
