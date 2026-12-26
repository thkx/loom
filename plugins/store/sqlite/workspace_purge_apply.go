package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ApplyWorkspacePurge takes a fresh ownership snapshot while holding SQLite's
// writer reservation, then deletes only rows attributable to that exact
// workspace. Preview results are never accepted as deletion authority.
func (s *Store) ApplyWorkspacePurge(ctx context.Context, workspaceID string) (WorkspacePurgeCounts, error) {
	var counts WorkspacePurgeCounts
	if ctx == nil {
		return counts, errors.New("workspace purge apply context is required")
	}
	if err := ctx.Err(); err != nil {
		return counts, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return counts, errors.New("workspace ID is required for purge apply")
	}

	err := withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		// A connection-local table captures the exact Job ID set before any
		// deletion. It also avoids SQLite's host-parameter limit for large workspaces.
		if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS loom_workspace_purge_job_ids (
			id TEXT PRIMARY KEY
		)`); err != nil {
			return fmt.Errorf("create workspace purge job snapshot: %w", err)
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM loom_workspace_purge_job_ids"); err != nil {
			return fmt.Errorf("reset workspace purge job snapshot: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO loom_workspace_purge_job_ids(id)
			SELECT id FROM jobs WHERE workspace_id=?`, workspaceID); err != nil {
			return fmt.Errorf("capture workspace purge job IDs: %w", err)
		}

		countsByQuery := []struct {
			query string
			args  []any
			dest  *int64
		}{
			{query: `SELECT COUNT(*) FROM loom_workspace_purge_job_ids`, dest: &counts.Jobs},
			{query: `SELECT COUNT(*) FROM steps WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.Steps},
			{query: `SELECT COUNT(*) FROM facts WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.Facts},
			{query: `SELECT COUNT(*) FROM usage WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.Usage},
			{query: `SELECT COUNT(*) FROM decisions WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.Decisions},
			{query: `SELECT COUNT(*) FROM events WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.Events},
			{query: `SELECT COUNT(*) FROM session_events e WHERE ` + sessionEventWorkspaceJobIDExpr + ` IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.SessionEvents},
			{query: `SELECT COUNT(*) FROM dag_plans WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.DAGPlans},
			{query: `SELECT COUNT(*) FROM dag_step_generations WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.DAGStepGenerations},
			{query: `SELECT COUNT(*) FROM delegation_plans WHERE parent_job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.DelegationPlans},
			{query: `SELECT COUNT(*) FROM delegation_tasks WHERE parent_job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.DelegationTasks},
			{query: `SELECT COUNT(*) FROM child_artifact_acceptances WHERE workspace_id=? AND parent_job IN (SELECT id FROM loom_workspace_purge_job_ids)`, args: []any{workspaceID}, dest: &counts.ChildArtifactAcceptances},
			{query: `SELECT COUNT(*) FROM child_artifact_acceptances WHERE workspace_id=? AND parent_job IN (SELECT id FROM loom_workspace_purge_job_ids) AND status='publishing'`, args: []any{workspaceID}, dest: &counts.PublishingChildArtifactAcceptances},
			{query: `SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?`, args: []any{workspaceID}, dest: &counts.ArtifactRefs},
			{query: `SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?`, args: []any{workspaceID}, dest: &counts.ArtifactBlobs},
			{query: `SELECT COUNT(*) FROM delegation_verification_reconciliations WHERE parent_job IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.VerificationReconciliations},
			{query: `SELECT COUNT(*) FROM job_workspace_snapshots WHERE job_id IN (SELECT id FROM loom_workspace_purge_job_ids)`, dest: &counts.WorkspaceSnapshots},
			{query: `SELECT COUNT(*) FROM derived_memories WHERE workspace_id=?`, args: []any{workspaceID}, dest: &counts.DerivedMemories},
			{query: `SELECT COUNT(*) FROM memory_governance_events WHERE workspace_id=?`, args: []any{workspaceID}, dest: &counts.GovernanceEvents},
			{query: `SELECT COUNT(*) FROM derived_memory_id_reservations WHERE workspace_id=?`, args: []any{workspaceID}, dest: &counts.MemoryIDReservations},
		}
		for _, item := range countsByQuery {
			if err := conn.QueryRowContext(ctx, item.query, item.args...).Scan(item.dest); err != nil {
				return fmt.Errorf("count workspace purge targets: %w", err)
			}
		}
		if counts.PublishingChildArtifactAcceptances > 0 {
			return fmt.Errorf("workspace purge blocked: %d child artifact acceptance publication(s) are still pending; retry purge after publication recovery completes", counts.PublishingChildArtifactAcceptances)
		}
		if counts.VerificationReconciliations > 0 {
			return fmt.Errorf("workspace purge blocked: %d immutable verification reconciliation record(s) reference this workspace; append-only audit history must be preserved", counts.VerificationReconciliations)
		}

		// Artifact provenance guards prevent deleting referenced Steps or Jobs.
		// Remove workspace artifact refs/blobs first, then delete the other
		// dependent rows. Raw session event deletion invokes the existing trigger
		// that removes its redacted projection and FTS entry.
		deletes := []struct {
			name  string
			query string
			args  []any
		}{
			{"artifact refs", `DELETE FROM artifact_refs WHERE workspace_id=?`, []any{workspaceID}},
			{"artifact blobs", `DELETE FROM artifact_blobs WHERE workspace_id=?`, []any{workspaceID}},
			{"derived memories", `DELETE FROM derived_memories WHERE workspace_id=?`, []any{workspaceID}},
			{"memory governance events", `DELETE FROM memory_governance_events WHERE workspace_id=?`, []any{workspaceID}},
			{"derived memory identity reservations", `DELETE FROM derived_memory_id_reservations WHERE workspace_id=?`, []any{workspaceID}},
			{"steps", `DELETE FROM steps WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"DAG plans", `DELETE FROM dag_plans WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"DAG step generations", `DELETE FROM dag_step_generations WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"facts", `DELETE FROM facts WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"usage", `DELETE FROM usage WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"decisions", `DELETE FROM decisions WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"legacy events", `DELETE FROM events WHERE job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"session events", `DELETE FROM session_events WHERE id IN (SELECT e.id FROM session_events e WHERE ` + sessionEventWorkspaceJobIDExpr + ` IN (SELECT id FROM loom_workspace_purge_job_ids))`, nil},
			{"delegation tasks", `DELETE FROM delegation_tasks WHERE parent_job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"delegation plans", `DELETE FROM delegation_plans WHERE parent_job IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
			{"jobs", `DELETE FROM jobs WHERE id IN (SELECT id FROM loom_workspace_purge_job_ids)`, nil},
		}
		for _, item := range deletes {
			if _, err := conn.ExecContext(ctx, item.query, item.args...); err != nil {
				return fmt.Errorf("delete workspace %s: %w", item.name, err)
			}
		}
		if _, err := conn.ExecContext(ctx, "DROP TABLE loom_workspace_purge_job_ids"); err != nil {
			return fmt.Errorf("drop workspace purge job snapshot: %w", err)
		}
		return ctx.Err()
	})
	if err != nil {
		return WorkspacePurgeCounts{}, err
	}
	return counts, nil
}
