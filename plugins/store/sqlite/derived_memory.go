package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/plugins/pack/memory"
)

func validatePersistedDerivedMemoryProjection(
	item memory.DerivedMemory,
	storedWorkspaceID, storedID, storedKind, storedStatus string,
	storedRevision int,
	storedCreatedAt, storedUpdatedAt int64,
) error {
	if err := item.Validate(); err != nil {
		return err
	}
	if item.WorkspaceID != storedWorkspaceID || item.ID != storedID ||
		string(item.Kind) != storedKind || string(item.Status) != storedStatus ||
		item.Revision != storedRevision ||
		item.CreatedAt.UTC().UnixMilli() != storedCreatedAt ||
		item.UpdatedAt.UTC().UnixMilli() != storedUpdatedAt {
		return fmt.Errorf("derived memory %q payload does not match its persisted identity or indexed metadata", storedID)
	}
	return nil
}

func ensureDerivedMemorySchema(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS derived_memories (
			workspace_id TEXT NOT NULL,
			id TEXT NOT NULL,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			revision INTEGER NOT NULL CHECK(revision > 0),
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			payload TEXT NOT NULL,
			PRIMARY KEY(workspace_id, id)
		);
		CREATE INDEX IF NOT EXISTS idx_derived_memories_workspace_status
			ON derived_memories(workspace_id, status, updated_at DESC);
		CREATE TABLE IF NOT EXISTS derived_memory_id_reservations (
			workspace_id TEXT NOT NULL,
			memory_id TEXT NOT NULL,
			PRIMARY KEY(workspace_id, memory_id)
		);
		INSERT OR IGNORE INTO derived_memory_id_reservations(workspace_id,memory_id)
			SELECT workspace_id,id FROM derived_memories;
		CREATE TRIGGER IF NOT EXISTS trg_derived_memories_no_update
		BEFORE UPDATE ON derived_memories BEGIN
			SELECT RAISE(ABORT, 'derived memories are append-only');
		END;
	`)
	if err != nil {
		return err
	}
	if err := ensureMemoryGovernanceSchema(db); err != nil {
		return fmt.Errorf("upgrade memory governance schema: %w", err)
	}
	return nil
}

// SaveDerivedMemory appends one immutable workspace-scoped interpretation.
// Active records must still resolve every source to authoritative evidence;
// provenance-incomplete records may intentionally retain unavailable references.
func (s *Store) SaveDerivedMemory(ctx context.Context, item memory.DerivedMemory) error {
	if ctx == nil {
		return errors.New("derived memory context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := item.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(item)
	if err != nil {
		return fmt.Errorf("encode derived memory: %w", err)
	}
	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		return appendDerivedMemoryConn(ctx, conn, item, payload)
	})
}

func appendDerivedMemoryConn(
	ctx context.Context,
	conn *sql.Conn,
	item memory.DerivedMemory,
	payload []byte,
) error {
		for _, source := range item.Sources {
			if item.Status == memory.DerivedMemoryProvenanceIncomplete {
				continue
			}
			switch source.Kind {
			case memory.MemorySourceSessionEvent:
				var sessionID string
				var observedAt int64
				if err := conn.QueryRowContext(ctx, "SELECT session_id, ts FROM session_events WHERE id=?", source.ID).Scan(&sessionID, &observedAt); err != nil {
					return fmt.Errorf("resolve session-event source %q: %w", source.ID, err)
				}
				jobID, _, _ := strings.Cut(sessionID, ":")
				var workspaceID string
				if err := conn.QueryRowContext(ctx, "SELECT workspace_id FROM jobs WHERE id=?", jobID).Scan(&workspaceID); err != nil {
					return fmt.Errorf("resolve source Job for event %q: %w", source.ID, err)
				}
				if jobID == "" || workspaceID != item.WorkspaceID {
					return fmt.Errorf("session-event source %q is not owned by workspace %q", source.ID, item.WorkspaceID)
				}
				if !source.ObservedAt.IsZero() && source.ObservedAt.UTC().UnixMilli() != observedAt {
					return fmt.Errorf("session-event source %q observedAt does not match authoritative source timestamp", source.ID)
				}
			case memory.MemorySourceArtifact:
				var capturedAt int64
				if err := conn.QueryRowContext(ctx, "SELECT captured_at FROM artifact_refs WHERE workspace_id=? AND id=?", item.WorkspaceID, source.ID).Scan(&capturedAt); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						return fmt.Errorf("artifact source %q does not exist in workspace %q", source.ID, item.WorkspaceID)
					}
					return err
				}
				if !source.ObservedAt.IsZero() && source.ObservedAt.UTC().UnixMilli() != capturedAt {
					return fmt.Errorf("artifact source %q observedAt does not match authoritative source timestamp", source.ID)
				}
			}
		}
		if len(item.SupersedesIDs) == 0 && item.Revision != 1 {
			return fmt.Errorf("root derived memory revision must be 1, got %d", item.Revision)
		}
		if len(item.SupersedesIDs) > 0 {
			// Supersession is a single append-only lineage, not a mutable status
			// flag. A new revision may only extend current heads; otherwise an
			// older parent could acquire multiple competing successors.
			rows, err := conn.QueryContext(ctx, `SELECT workspace_id,id,kind,status,revision,created_at,updated_at,payload
				FROM derived_memories WHERE workspace_id=?`, item.WorkspaceID)
			if err != nil {
				return err
			}
			existing := make(map[string]memory.DerivedMemory)
			alreadySuperseded := make(map[string]struct{})
			for rows.Next() {
				var storedWorkspaceID, storedID, storedKind, storedStatus, existingPayload string
				var storedRevision int
				var storedCreatedAt, storedUpdatedAt int64
				if err := rows.Scan(&storedWorkspaceID, &storedID, &storedKind, &storedStatus,
					&storedRevision, &storedCreatedAt, &storedUpdatedAt, &existingPayload); err != nil {
					rows.Close()
					return err
				}
				var record memory.DerivedMemory
				if err := json.Unmarshal([]byte(existingPayload), &record); err != nil {
					rows.Close()
					return fmt.Errorf("decode existing derived memory while validating lineage: %w", err)
				}
				if err := validatePersistedDerivedMemoryProjection(
					record, storedWorkspaceID, storedID, storedKind, storedStatus,
					storedRevision, storedCreatedAt, storedUpdatedAt,
				); err != nil {
					rows.Close()
					return fmt.Errorf("validate existing derived memory %q while checking lineage: %w", storedID, err)
				}
				existing[record.ID] = record
				for _, parentID := range record.SupersedesIDs {
					alreadySuperseded[parentID] = struct{}{}
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
			maxParentRevision := 0
			for _, parentID := range item.SupersedesIDs {
				parent, exists := existing[parentID]
				if !exists {
					return fmt.Errorf("superseded memory %q does not exist in workspace %q", parentID, item.WorkspaceID)
				}
				if _, superseded := alreadySuperseded[parentID]; superseded {
					return fmt.Errorf("superseded memory %q is not a current lineage head", parentID)
				}
				if item.CreatedAt.Before(parent.UpdatedAt) {
					return fmt.Errorf("derived memory creation time %s precedes parent %q update time %s",
						item.CreatedAt.UTC().Format(time.RFC3339Nano), parentID, parent.UpdatedAt.UTC().Format(time.RFC3339Nano))
				}
				if parent.Revision > maxParentRevision {
					maxParentRevision = parent.Revision
				}
			}
			if item.Revision != maxParentRevision+1 {
				return fmt.Errorf("derived memory revision %d must follow parent revision %d", item.Revision, maxParentRevision)
			}
		}
		reservation, err := conn.ExecContext(ctx, `INSERT INTO derived_memory_id_reservations(workspace_id,memory_id)
			VALUES(?,?) ON CONFLICT(workspace_id,memory_id) DO NOTHING`, item.WorkspaceID, item.ID)
		if err != nil {
			return fmt.Errorf("reserve derived memory identity %q: %w", item.ID, err)
		}
		reserved, err := reservation.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect derived memory identity reservation %q: %w", item.ID, err)
		}
		if reserved != 1 {
			return fmt.Errorf("derived memory identity %q was already used in workspace %q", item.ID, item.WorkspaceID)
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO derived_memories(
			workspace_id,id,kind,status,revision,created_at,updated_at,payload
		) VALUES(?,?,?,?,?,?,?,?)`,
			item.WorkspaceID, item.ID, item.Kind, item.Status, item.Revision,
			item.CreatedAt.UTC().UnixMilli(), item.UpdatedAt.UTC().UnixMilli(), string(payload))
		if err != nil {
			return fmt.Errorf("append derived memory %q: %w", item.ID, err)
		}
		return ctx.Err()
}

// LoadDerivedMemories returns only records in the exact requested workspace.
// The JSON payload preserves the complete typed lineage; indexed columns are
// deliberately limited to stable filtering and ordering metadata.
func (s *Store) LoadDerivedMemories(ctx context.Context, workspaceID string) ([]memory.DerivedMemory, error) {
	if ctx == nil {
		return nil, errors.New("derived memory context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace ID is required")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT workspace_id,id,kind,status,revision,created_at,updated_at,payload
		FROM derived_memories WHERE workspace_id=? ORDER BY created_at,id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memory.DerivedMemory
	for rows.Next() {
		var storedWorkspaceID, storedID, storedKind, storedStatus, payload string
		var storedRevision int
		var storedCreatedAt, storedUpdatedAt int64
		if err := rows.Scan(&storedWorkspaceID, &storedID, &storedKind, &storedStatus,
			&storedRevision, &storedCreatedAt, &storedUpdatedAt, &payload); err != nil {
			return nil, err
		}
		var item memory.DerivedMemory
		if err := json.Unmarshal([]byte(payload), &item); err != nil {
			return nil, fmt.Errorf("decode persisted derived memory: %w", err)
		}
		if err := validatePersistedDerivedMemoryProjection(
			item, storedWorkspaceID, storedID, storedKind, storedStatus,
			storedRevision, storedCreatedAt, storedUpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("validate persisted derived memory %q: %w", storedID, err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ApplyDerivedMemorySourceInvalidation atomically persists the deterministic
// lifecycle plan. Source deletion itself is owned by the caller's source-specific
// transaction and is integrated separately for retention and explicit erasure.
func applyDerivedMemorySourceInvalidationConn(
	ctx context.Context,
	conn *sql.Conn,
	workspaceID string,
	sources []memory.MemorySourceRef,
	mode memory.SourceInvalidationMode,
	at time.Time,
) (memory.DerivedMemoryInvalidationPlan, error) {
	var plan memory.DerivedMemoryInvalidationPlan
	rows, err := conn.QueryContext(ctx, `SELECT workspace_id,id,kind,status,revision,created_at,updated_at,payload
		FROM derived_memories WHERE workspace_id=? ORDER BY id`, workspaceID)
	if err != nil {
		return plan, err
	}
	var memories []memory.DerivedMemory
	for rows.Next() {
		var storedWorkspaceID, storedID, storedKind, storedStatus, payload string
		var storedRevision int
		var storedCreatedAt, storedUpdatedAt int64
		if err := rows.Scan(&storedWorkspaceID, &storedID, &storedKind, &storedStatus,
			&storedRevision, &storedCreatedAt, &storedUpdatedAt, &payload); err != nil {
			rows.Close()
			return plan, err
		}
		var item memory.DerivedMemory
		if err := json.Unmarshal([]byte(payload), &item); err != nil {
			rows.Close()
			return plan, err
		}
		if err := validatePersistedDerivedMemoryProjection(
			item, storedWorkspaceID, storedID, storedKind, storedStatus,
			storedRevision, storedCreatedAt, storedUpdatedAt,
		); err != nil {
			rows.Close()
			return plan, fmt.Errorf("validate derived memory %q before invalidation: %w", storedID, err)
		}
		memories = append(memories, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return plan, err
	}
	if err := rows.Close(); err != nil {
		return plan, err
	}
	for _, source := range sources {
		if source.WorkspaceID != workspaceID {
			return plan, fmt.Errorf("source %q belongs to another workspace", source.ID)
		}
	}
	plan, err = memory.PlanDerivedMemorySourceInvalidation(memories, sources, mode, at)
	if err != nil {
		return plan, err
	}
	for _, item := range plan.Successors {
		payload, err := json.Marshal(item)
		if err != nil {
			return plan, err
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO derived_memories(
			workspace_id,id,kind,status,revision,created_at,updated_at,payload
		) VALUES(?,?,?,?,?,?,?,?)`, item.WorkspaceID, item.ID, item.Kind, item.Status,
			item.Revision, item.CreatedAt.UTC().UnixMilli(), item.UpdatedAt.UTC().UnixMilli(), string(payload)); err != nil {
			return plan, fmt.Errorf("append provenance-incomplete memory %q: %w", item.ID, err)
		}
	}
	for _, id := range plan.EraseIDs {
		if _, err := conn.ExecContext(ctx, "DELETE FROM derived_memories WHERE workspace_id=? AND id=?", workspaceID, id); err != nil {
			return plan, fmt.Errorf("erase derived memory %q: %w", id, err)
		}
	}
	return plan, ctx.Err()
}

// ApplyDerivedMemorySourceInvalidation applies a lifecycle plan in its own
// immediate transaction. Source-specific deletion paths call the shared
// connection helper so source and derived rows change atomically.
func (s *Store) ApplyDerivedMemorySourceInvalidation(
	ctx context.Context,
	workspaceID string,
	sources []memory.MemorySourceRef,
	mode memory.SourceInvalidationMode,
	at time.Time,
) (memory.DerivedMemoryInvalidationPlan, error) {
	var plan memory.DerivedMemoryInvalidationPlan
	if ctx == nil {
		return plan, errors.New("derived memory invalidation context is required")
	}
	if strings.TrimSpace(workspaceID) == "" || len(sources) == 0 {
		return plan, errors.New("workspace and at least one source are required")
	}
	err := withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var err error
		plan, err = applyDerivedMemorySourceInvalidationConn(ctx, conn, workspaceID, sources, mode, at)
		return err
	})
	if err != nil {
		return memory.DerivedMemoryInvalidationPlan{}, err
	}
	return plan, nil
}
