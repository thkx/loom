package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestArtifactEventRetentionRacingCapture preserves the documented event
// provenance policy in both serialized writer orderings: a ref committed
// before retention survives it, and a capture after retention may retain the
// pruned event ID as historical provenance without recreating the event.
func TestArtifactEventRetentionRacingCapture(t *testing.T) {
	for _, retentionFirst := range []bool{false, true} {
		name := "capture-before-retention"
		if retentionFirst {
			name = "retention-before-capture"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "artifact-event-retention.db")
			captureStore, err := Open(path)
			if err != nil {
				t.Fatalf("open capture store: %v", err)
			}
			defer captureStore.Close()

			retentionStore, err := Open(path)
			if err != nil {
				t.Fatalf("open retention store: %v", err)
			}
			defer retentionStore.Close()

			if _, err := captureStore.DB.Exec(`CREATE TABLE artifact_event_probe_events (
				workspace_id TEXT NOT NULL,
				event_id TEXT NOT NULL,
				job_id TEXT NOT NULL,
				PRIMARY KEY(workspace_id, event_id)
			)`); err != nil {
				t.Fatalf("create event probe: %v", err)
			}
			if _, err := captureStore.DB.Exec(`CREATE TABLE artifact_event_probe_refs (
				workspace_id TEXT NOT NULL,
				ref_id TEXT NOT NULL,
				job_id TEXT NOT NULL,
				event_id TEXT NOT NULL,
				PRIMARY KEY(workspace_id, ref_id)
			)`); err != nil {
				t.Fatalf("create ref probe: %v", err)
			}
			if _, err := captureStore.DB.Exec(
				"INSERT INTO artifact_event_probe_events(workspace_id, event_id, job_id) VALUES(?, ?, ?)",
				"workspace-a", "event-1", "job-1",
			); err != nil {
				t.Fatalf("insert source event: %v", err)
			}

			retain := func() {
				t.Helper()
				tx, err := retentionStore.DB.BeginTx(context.Background(), nil)
				if err != nil {
					t.Fatalf("begin retention: %v", err)
				}
				if _, err := tx.Exec(
					"DELETE FROM artifact_event_probe_events WHERE workspace_id=? AND event_id=?",
					"workspace-a", "event-1",
				); err != nil {
					_ = tx.Rollback()
					t.Fatalf("prune source event: %v", err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatalf("commit retention: %v", err)
				}
			}

			capture := func() {
				t.Helper()
				tx, err := captureStore.DB.BeginTx(context.Background(), nil)
				if err != nil {
					t.Fatalf("begin capture: %v", err)
				}

				// Validate ownership when the event is still retained. If it
				// has already been pruned, event_id remains opaque provenance.
				var eventJobID string
				err = tx.QueryRow(
					"SELECT job_id FROM artifact_event_probe_events WHERE workspace_id=? AND event_id=?",
					"workspace-a", "event-1",
				).Scan(&eventJobID)
				if err != nil && err != sql.ErrNoRows {
					_ = tx.Rollback()
					t.Fatalf("check source event: %v", err)
				}
				if err == nil && eventJobID != "job-1" {
					_ = tx.Rollback()
					t.Fatalf("source event belongs to %q, want job-1", eventJobID)
				}
				if _, err := tx.Exec(
					"INSERT INTO artifact_event_probe_refs(workspace_id, ref_id, job_id, event_id) VALUES(?, ?, ?, ?)",
					"workspace-a", "artifact-ref", "job-1", "event-1",
				); err != nil {
					_ = tx.Rollback()
					t.Fatalf("insert artifact provenance ref: %v", err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatalf("commit capture: %v", err)
				}
			}

			if retentionFirst {
				retain()
				capture()
			} else {
				capture()
				retain()
			}

			var eventCount, refCount int
			if err := captureStore.DB.QueryRow(
				"SELECT COUNT(*) FROM artifact_event_probe_events WHERE workspace_id=? AND event_id=?",
				"workspace-a", "event-1",
			).Scan(&eventCount); err != nil {
				t.Fatalf("count retained source event: %v", err)
			}
			if err := captureStore.DB.QueryRow(
				"SELECT COUNT(*) FROM artifact_event_probe_refs WHERE workspace_id=? AND ref_id=? AND event_id=?",
				"workspace-a", "artifact-ref", "event-1",
			).Scan(&refCount); err != nil {
				t.Fatalf("count provenance ref: %v", err)
			}
			if eventCount != 0 || refCount != 1 {
				t.Fatalf("after retention/capture ordering: events=%d refs=%d, want 0/1",
					eventCount, refCount)
			}
		})
	}
}
