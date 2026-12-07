package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestArtifactExportSnapshotSurvivesConcurrentGC models export reading a
// reference and its blob from one SQLite snapshot while GC removes both.
// The held export snapshot must remain internally consistent; a fresh export
// after GC commits must observe neither row.
func TestArtifactExportSnapshotSurvivesConcurrentGC(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact-export-gc-snapshot.db")
	exportStore, err := Open(path)
	if err != nil {
		t.Fatalf("open export store: %v", err)
	}
	defer exportStore.Close()

	gcStore, err := Open(path)
	if err != nil {
		t.Fatalf("open GC store: %v", err)
	}
	defer gcStore.Close()

	if _, err := exportStore.DB.Exec(`CREATE TABLE artifact_export_gc_probe_blobs (
		workspace_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		payload BLOB NOT NULL,
		PRIMARY KEY(workspace_id, digest)
	)`); err != nil {
		t.Fatalf("create blob probe: %v", err)
	}
	if _, err := exportStore.DB.Exec(`CREATE TABLE artifact_export_gc_probe_refs (
		workspace_id TEXT NOT NULL,
		ref_id TEXT NOT NULL,
		digest TEXT NOT NULL,
		PRIMARY KEY(workspace_id, ref_id)
	)`); err != nil {
		t.Fatalf("create ref probe: %v", err)
	}
	if _, err := exportStore.DB.Exec(
		"INSERT INTO artifact_export_gc_probe_blobs(workspace_id, digest, payload) VALUES(?, ?, ?)",
		"workspace-a", "sha256:payload", []byte("immutable export payload"),
	); err != nil {
		t.Fatalf("insert blob: %v", err)
	}
	if _, err := exportStore.DB.Exec(
		"INSERT INTO artifact_export_gc_probe_refs(workspace_id, ref_id, digest) VALUES(?, ?, ?)",
		"workspace-a", "artifact-ref", "sha256:payload",
	); err != nil {
		t.Fatalf("insert ref: %v", err)
	}

	// The first joined read establishes the export's WAL snapshot and proves
	// that the reference and payload are visible together.
	exportTx, err := exportStore.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin export snapshot: %v", err)
	}
	defer exportTx.Rollback()

	var refID string
	var payload []byte
	if err := exportTx.QueryRow(`SELECT r.ref_id, b.payload
		FROM artifact_export_gc_probe_refs r
		JOIN artifact_export_gc_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=? AND r.ref_id=?`,
		"workspace-a", "artifact-ref",
	).Scan(&refID, &payload); err != nil {
		t.Fatalf("read export snapshot: %v", err)
	}
	if refID != "artifact-ref" || string(payload) != "immutable export payload" {
		t.Fatalf("initial export row = (%q, %q), unexpected", refID, payload)
	}

	// GC can commit while the export holds its read snapshot in WAL mode.
	gcTx, err := gcStore.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin GC transaction: %v", err)
	}
	if _, err := gcTx.Exec(
		"DELETE FROM artifact_export_gc_probe_refs WHERE workspace_id=? AND ref_id=?",
		"workspace-a", "artifact-ref",
	); err != nil {
		_ = gcTx.Rollback()
		t.Fatalf("delete ref during export: %v", err)
	}
	if _, err := gcTx.Exec(`DELETE FROM artifact_export_gc_probe_blobs
		WHERE workspace_id=? AND digest=?
		AND NOT EXISTS (
			SELECT 1 FROM artifact_export_gc_probe_refs
			WHERE workspace_id=? AND digest=?
		)`,
		"workspace-a", "sha256:payload", "workspace-a", "sha256:payload",
	); err != nil {
		_ = gcTx.Rollback()
		t.Fatalf("delete unreferenced blob during export: %v", err)
	}
	if err := gcTx.Commit(); err != nil {
		t.Fatalf("commit GC during export: %v", err)
	}

	// The same export transaction must still see the complete pre-GC pair.
	var snapshotRefID string
	var snapshotPayload []byte
	if err := exportTx.QueryRow(`SELECT r.ref_id, b.payload
		FROM artifact_export_gc_probe_refs r
		JOIN artifact_export_gc_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=? AND r.ref_id=?`,
		"workspace-a", "artifact-ref",
	).Scan(&snapshotRefID, &snapshotPayload); err != nil {
		t.Fatalf("re-read stable export snapshot after GC: %v", err)
	}
	if snapshotRefID != refID || string(snapshotPayload) != string(payload) {
		t.Fatalf("export snapshot changed after GC: (%q, %q)", snapshotRefID, snapshotPayload)
	}
	if err := exportTx.Commit(); err != nil {
		t.Fatalf("finish export snapshot: %v", err)
	}

	// A new export starts after GC's commit and must see no dangling pair.
	freshTx, err := exportStore.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin fresh export: %v", err)
	}
	defer freshTx.Rollback()
	var freshCount int
	if err := freshTx.QueryRow(`SELECT COUNT(*)
		FROM artifact_export_gc_probe_refs r
		JOIN artifact_export_gc_probe_blobs b
		  ON b.workspace_id=r.workspace_id AND b.digest=r.digest
		WHERE r.workspace_id=?`, "workspace-a").Scan(&freshCount); err != nil {
		t.Fatalf("count fresh export rows: %v", err)
	}
	if freshCount != 0 {
		t.Fatalf("fresh export found %d rows after GC, want 0", freshCount)
	}
}
