package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// WorkspacePurgeCounts contains rows whose ownership can be proven from the
// requested workspace ID and the exact Job IDs stored for that workspace.
type WorkspacePurgeCounts struct {
	Jobs                               int64
	Steps                              int64
	Facts                              int64
	Usage                              int64
	Decisions                          int64
	Events                             int64
	SessionEvents                      int64
	DAGPlans                           int64
	DAGStepGenerations                 int64
	ArtifactRefs                       int64
	ArtifactBlobs                      int64
	DelegationPlans                    int64
	DelegationTasks                    int64
	ChildArtifactAcceptances           int64
	PublishingChildArtifactAcceptances int64
	VerificationReconciliations        int64
	WorkspaceSnapshots                 int64
	DerivedMemories                    int64
	GovernanceEvents                   int64
	MemoryIDReservations               int64
}

// WorkspacePurgeUnattributable reports rows that cannot safely be assigned to
// a workspace. These counts are database-wide diagnostics, not purge targets.
type WorkspacePurgeUnattributable struct {
	JobsWithoutWorkspaceID   int64
	OrphanSteps              int64
	OrphanFacts              int64
	NullUsage                int64
	OrphanUsage              int64
	NullDecisions            int64
	OrphanDecisions          int64
	NullEvents               int64
	OrphanEvents             int64
	EmptyPrefixSessionEvents int64
	OrphanSessionEvents      int64
	OrphanDAGPlans           int64
	OrphanDAGStepGenerations int64
	OrphanDelegationPlans    int64
	OrphanDelegationTasks    int64
}

// WorkspacePurgePreview is a read-only inventory. It is informational only:
// Apply must take a fresh ownership snapshot under BEGIN IMMEDIATE.
type WorkspacePurgePreview struct {
	WorkspaceID    string
	Counts         WorkspacePurgeCounts
	Unattributable WorkspacePurgeUnattributable
}

const sessionEventWorkspaceJobIDExpr = `NULLIF(CASE
	WHEN instr(e.session_id, ':') > 0
	THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
	ELSE e.session_id
END, '')`

// PreviewWorkspacePurge counts data that can be attributed to exactly one
// non-empty workspace ID. It never mutates data and reports NULL/orphan rows
// separately rather than guessing their ownership.
func (s *Store) PreviewWorkspacePurge(ctx context.Context, workspaceID string) (WorkspacePurgePreview, error) {
	preview := WorkspacePurgePreview{WorkspaceID: workspaceID}
	if ctx == nil {
		return preview, errors.New("workspace purge preview context is required")
	}
	if err := ctx.Err(); err != nil {
		return preview, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return preview, errors.New("workspace ID is required for purge preview")
	}

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return preview, err
	}
	defer tx.Rollback()

	counts := []struct {
		query string
		dest  *int64
	}{
		{`SELECT COUNT(*) FROM jobs WHERE workspace_id=?`, &preview.Counts.Jobs},
		{`SELECT COUNT(*) FROM steps s JOIN jobs j ON j.id=s.job WHERE j.workspace_id=?`, &preview.Counts.Steps},
		{`SELECT COUNT(*) FROM facts f JOIN jobs j ON j.id=f.job WHERE j.workspace_id=?`, &preview.Counts.Facts},
		{`SELECT COUNT(*) FROM usage u JOIN jobs j ON j.id=u.job WHERE j.workspace_id=?`, &preview.Counts.Usage},
		{`SELECT COUNT(*) FROM decisions d JOIN jobs j ON j.id=d.job WHERE j.workspace_id=?`, &preview.Counts.Decisions},
		{`SELECT COUNT(*) FROM events e JOIN jobs j ON j.id=e.job WHERE j.workspace_id=?`, &preview.Counts.Events},
		{`SELECT COUNT(*) FROM session_events e JOIN jobs j ON j.id=` + sessionEventWorkspaceJobIDExpr + ` WHERE j.workspace_id=?`, &preview.Counts.SessionEvents},
		{`SELECT COUNT(*) FROM dag_plans p JOIN jobs j ON j.id=p.job WHERE j.workspace_id=?`, &preview.Counts.DAGPlans},
		{`SELECT COUNT(*) FROM dag_step_generations g JOIN jobs j ON j.id=g.job WHERE j.workspace_id=?`, &preview.Counts.DAGStepGenerations},
		{`SELECT COUNT(*) FROM delegation_plans p JOIN jobs j ON j.id=p.parent_job WHERE j.workspace_id=?`, &preview.Counts.DelegationPlans},
		{`SELECT COUNT(*) FROM delegation_tasks t JOIN jobs j ON j.id=t.parent_job WHERE j.workspace_id=?`, &preview.Counts.DelegationTasks},
		{`SELECT COUNT(*) FROM child_artifact_acceptances a JOIN jobs j ON j.id=a.parent_job AND j.workspace_id=a.workspace_id WHERE j.workspace_id=?`, &preview.Counts.ChildArtifactAcceptances},
		{`SELECT COUNT(*) FROM child_artifact_acceptances a JOIN jobs j ON j.id=a.parent_job AND j.workspace_id=a.workspace_id WHERE j.workspace_id=? AND a.status='publishing'`, &preview.Counts.PublishingChildArtifactAcceptances},
		{`SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?`, &preview.Counts.ArtifactRefs},
		{`SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?`, &preview.Counts.ArtifactBlobs},
		{`SELECT COUNT(*) FROM delegation_verification_reconciliations r JOIN jobs j ON j.id=r.parent_job WHERE j.workspace_id=?`, &preview.Counts.VerificationReconciliations},
		{`SELECT COUNT(*) FROM job_workspace_snapshots s JOIN jobs j ON j.id=s.job_id WHERE j.workspace_id=?`, &preview.Counts.WorkspaceSnapshots},
		{`SELECT COUNT(*) FROM derived_memories WHERE workspace_id=?`, &preview.Counts.DerivedMemories},
		{`SELECT COUNT(*) FROM memory_governance_events WHERE workspace_id=?`, &preview.Counts.GovernanceEvents},
		{`SELECT COUNT(*) FROM derived_memory_id_reservations WHERE workspace_id=?`, &preview.Counts.MemoryIDReservations},
	}
	for _, item := range counts {
		if err := tx.QueryRowContext(ctx, item.query, workspaceID).Scan(item.dest); err != nil {
			return preview, err
		}
	}

	diagnostics := []struct {
		query string
		dest  *int64
	}{
		{`SELECT COUNT(*) FROM jobs WHERE workspace_id IS NULL OR trim(workspace_id)=''`, &preview.Unattributable.JobsWithoutWorkspaceID},
		{`SELECT COUNT(*) FROM steps s WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=s.job)`, &preview.Unattributable.OrphanSteps},
		{`SELECT COUNT(*) FROM facts f WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=f.job)`, &preview.Unattributable.OrphanFacts},
		{`SELECT COUNT(*) FROM usage WHERE job IS NULL`, &preview.Unattributable.NullUsage},
		{`SELECT COUNT(*) FROM usage u WHERE u.job IS NOT NULL AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=u.job)`, &preview.Unattributable.OrphanUsage},
		{`SELECT COUNT(*) FROM decisions WHERE job IS NULL`, &preview.Unattributable.NullDecisions},
		{`SELECT COUNT(*) FROM decisions d WHERE d.job IS NOT NULL AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=d.job)`, &preview.Unattributable.OrphanDecisions},
		{`SELECT COUNT(*) FROM events WHERE job IS NULL`, &preview.Unattributable.NullEvents},
		{`SELECT COUNT(*) FROM events e WHERE e.job IS NOT NULL AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=e.job)`, &preview.Unattributable.OrphanEvents},
		{`SELECT COUNT(*) FROM session_events e WHERE ` + sessionEventWorkspaceJobIDExpr + ` IS NULL`, &preview.Unattributable.EmptyPrefixSessionEvents},
		{`SELECT COUNT(*) FROM session_events e WHERE ` + sessionEventWorkspaceJobIDExpr + ` IS NOT NULL AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=` + sessionEventWorkspaceJobIDExpr + `)`, &preview.Unattributable.OrphanSessionEvents},
		{`SELECT COUNT(*) FROM dag_plans p WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=p.job)`, &preview.Unattributable.OrphanDAGPlans},
		{`SELECT COUNT(*) FROM dag_step_generations g WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=g.job)`, &preview.Unattributable.OrphanDAGStepGenerations},
		{`SELECT COUNT(*) FROM delegation_plans p WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=p.parent_job)`, &preview.Unattributable.OrphanDelegationPlans},
		{`SELECT COUNT(*) FROM delegation_tasks t WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.id=t.parent_job)`, &preview.Unattributable.OrphanDelegationTasks},
	}
	for _, item := range diagnostics {
		if err := tx.QueryRowContext(ctx, item.query).Scan(item.dest); err != nil {
			return preview, err
		}
	}
	if err := ctx.Err(); err != nil {
		return preview, err
	}
	if err := tx.Commit(); err != nil {
		return preview, err
	}
	return preview, nil
}
