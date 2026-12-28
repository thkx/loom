package sqlite

import (
	"database/sql"
	"fmt"
)

func ensureDelegationVerificationReconciliationSchema(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS delegation_verification_reconciliations (
		id TEXT PRIMARY KEY,
		verification_id TEXT NOT NULL,
		parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL, task_id TEXT NOT NULL,
		child_job TEXT NOT NULL,
		outcome TEXT NOT NULL CHECK (outcome IN ('side_effects_absent', 'side_effects_present', 'inconclusive')),
		actor TEXT NOT NULL, evidence TEXT NOT NULL, created_at INTEGER NOT NULL,
		FOREIGN KEY (verification_id) REFERENCES delegation_verifications(id) ON DELETE RESTRICT,
		FOREIGN KEY (parent_job, tool_call_id, task_id)
			REFERENCES delegation_tasks(parent_job, tool_call_id, task_id) ON DELETE RESTRICT
	);
	CREATE INDEX IF NOT EXISTS idx_delegation_verification_reconciliations_attempt
		ON delegation_verification_reconciliations(verification_id, created_at, id);
	CREATE TRIGGER IF NOT EXISTS delegation_verification_reconciliations_no_update
	BEFORE UPDATE ON delegation_verification_reconciliations
	BEGIN SELECT RAISE(ABORT, 'verification reconciliation records are append-only'); END;
	CREATE TRIGGER IF NOT EXISTS delegation_verification_reconciliations_no_delete
	BEFORE DELETE ON delegation_verification_reconciliations
	BEGIN SELECT RAISE(ABORT, 'verification reconciliation records are append-only'); END;`)
	if err != nil {
		return fmt.Errorf("create append-only verification reconciliation ledger: %w", err)
	}
	return nil
}
