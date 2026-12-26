package sqlite

import (
	"database/sql"
	"fmt"
)

// ensureDelegationVerificationArtifactSet adds a normalized, immutable manifest
// for every verification attempt. Legacy attempts are represented as a
// one-artifact set whenever their artifact reference is still available.
func ensureDelegationVerificationArtifactSet(db *sql.DB) error {
	for _, column := range []struct {
		name string
		def  string
	}{
		{name: "artifact_set_sha256", def: "TEXT NOT NULL DEFAULT ''"},
		{name: "artifact_count", def: "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := ensureColumn(db, "delegation_verifications", column.name, column.def); err != nil {
			return fmt.Errorf("add %s: %w", column.name, err)
		}
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS delegation_verification_artifacts (
		verification_id TEXT NOT NULL,
		ordinal INTEGER NOT NULL CHECK (ordinal >= 0),
		artifact_ref TEXT NOT NULL,
		source_path TEXT NOT NULL,
		artifact_sha256 TEXT NOT NULL,
		PRIMARY KEY (verification_id, ordinal),
		UNIQUE (verification_id, artifact_ref),
		FOREIGN KEY (verification_id)
			REFERENCES delegation_verifications(id) ON DELETE CASCADE
	)`); err != nil {
		return fmt.Errorf("create verification artifact manifest: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_delegation_verification_artifacts_ref
		ON delegation_verification_artifacts(artifact_ref)`); err != nil {
		return fmt.Errorf("index verification artifact manifest: %w", err)
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin legacy verification artifact backfill: %w", err)
	}
	defer tx.Rollback()
	// A legacy attempt had exactly one artifact. Resolve its captured source path
	// from the same Parent workspace; if the reference was already purged, leave
	// the manifest empty rather than inventing a path or digest.
	if _, err := tx.Exec(`INSERT OR IGNORE INTO delegation_verification_artifacts
		(verification_id,ordinal,artifact_ref,source_path,artifact_sha256)
		SELECT v.id,0,v.artifact_ref,a.source_path,v.artifact_sha256
		FROM delegation_verifications v
		JOIN jobs j ON j.id=v.parent_job
		JOIN artifact_refs a ON a.workspace_id=j.workspace_id AND a.id=v.artifact_ref
		WHERE v.artifact_ref <> ''`); err != nil {
		return fmt.Errorf("backfill legacy verification artifact manifests: %w", err)
	}
	if _, err := tx.Exec(`UPDATE delegation_verifications
		SET artifact_count=(
			SELECT COUNT(*) FROM delegation_verification_artifacts a
			WHERE a.verification_id=delegation_verifications.id
		)
		WHERE artifact_count=0`); err != nil {
		return fmt.Errorf("backfill legacy verification artifact counts: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit verification artifact manifest migration: %w", err)
	}
	return nil
}
