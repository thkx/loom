package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/thkx/loom/plugins/pack/memory"
)

func ensureMemoryGovernanceSchema(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS memory_governance_events (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL UNIQUE,
			workspace_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			actor TEXT NOT NULL,
			occurred_at INTEGER NOT NULL,
			payload TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_memory_governance_workspace_seq
			ON memory_governance_events(workspace_id, seq);
		CREATE TRIGGER IF NOT EXISTS trg_memory_governance_events_no_update
		BEFORE UPDATE ON memory_governance_events BEGIN
			SELECT RAISE(ABORT, 'memory governance events are append-only');
		END;
	`)
	if err != nil {
		return err
	}
	// Backfill identity reservations from immutable governance references.
	_, err = db.Exec(`INSERT OR IGNORE INTO derived_memory_id_reservations(workspace_id,memory_id)
		SELECT workspace_id,memory_id FROM (
			SELECT workspace_id,json_extract(payload,'$.TargetMemoryID') AS memory_id FROM memory_governance_events
			UNION ALL
			SELECT workspace_id,json_extract(payload,'$.RelatedMemoryID') AS memory_id FROM memory_governance_events
		) WHERE memory_id IS NOT NULL AND trim(memory_id)!=''`)
	return err
}

func loadDerivedMemorySnapshotConn(
	ctx context.Context,
	conn *sql.Conn,
	workspaceID string,
) (map[string]memory.DerivedMemory, error) {
	rows, err := conn.QueryContext(ctx, `SELECT workspace_id,id,kind,status,revision,created_at,updated_at,payload
		FROM derived_memories WHERE workspace_id=? ORDER BY id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]memory.DerivedMemory)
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
			return nil, fmt.Errorf("decode derived memory %q for governance: %w", storedID, err)
		}
		if err := validatePersistedDerivedMemoryProjection(
			item, storedWorkspaceID, storedID, storedKind, storedStatus,
			storedRevision, storedCreatedAt, storedUpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("validate derived memory %q for governance: %w", storedID, err)
		}
		out[item.ID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func loadGovernanceEventsConn(
	ctx context.Context,
	conn *sql.Conn,
	workspaceID string,
) ([]memory.GovernanceEvent, error) {
	rows, err := conn.QueryContext(ctx, `SELECT event_id,workspace_id,kind,actor,occurred_at,payload
		FROM memory_governance_events WHERE workspace_id=? ORDER BY seq`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []memory.GovernanceEvent
	for rows.Next() {
		var storedID, storedWorkspaceID, storedKind, storedActor, payload string
		var storedAt int64
		if err := rows.Scan(&storedID, &storedWorkspaceID, &storedKind, &storedActor, &storedAt, &payload); err != nil {
			return nil, err
		}
		var event memory.GovernanceEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return nil, fmt.Errorf("decode governance event %q: %w", storedID, err)
		}
		if err := event.Validate(); err != nil {
			return nil, fmt.Errorf("validate persisted governance event %q: %w", storedID, err)
		}
		if event.ID != storedID || event.WorkspaceID != storedWorkspaceID ||
			string(event.Kind) != storedKind || event.Actor != storedActor ||
			event.At.UTC().UnixNano() != storedAt {
			return nil, fmt.Errorf("governance event %q payload does not match indexed metadata", storedID)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func validateGovernanceEvidenceConn(
	ctx context.Context,
	conn *sql.Conn,
	event memory.GovernanceEvent,
) error {
	for _, source := range event.Evidence {
		switch source.Kind {
		case memory.MemorySourceSessionEvent:
			var sessionID string
			var observedAt int64
			if err := conn.QueryRowContext(ctx,
				"SELECT session_id,ts FROM session_events WHERE id=?", source.ID,
			).Scan(&sessionID, &observedAt); err != nil {
				return fmt.Errorf("resolve governance session-event evidence %q: %w", source.ID, err)
			}
			jobID, _, _ := strings.Cut(sessionID, ":")
			var workspaceID string
			if err := conn.QueryRowContext(ctx,
				"SELECT workspace_id FROM jobs WHERE id=?", jobID,
			).Scan(&workspaceID); err != nil {
				return fmt.Errorf("resolve governance evidence Job for event %q: %w", source.ID, err)
			}
			if jobID == "" || workspaceID != event.WorkspaceID {
				return fmt.Errorf("governance session-event evidence %q is not owned by workspace %q", source.ID, event.WorkspaceID)
			}
			if !source.ObservedAt.IsZero() && source.ObservedAt.UTC().UnixMilli() != observedAt {
				return fmt.Errorf("governance session-event evidence %q timestamp does not match authoritative source", source.ID)
			}
		case memory.MemorySourceArtifact:
			var capturedAt int64
			if err := conn.QueryRowContext(ctx,
				"SELECT captured_at FROM artifact_refs WHERE workspace_id=? AND id=?",
				event.WorkspaceID, source.ID,
			).Scan(&capturedAt); err != nil {
				return fmt.Errorf("resolve governance artifact evidence %q: %w", source.ID, err)
			}
			if !source.ObservedAt.IsZero() && source.ObservedAt.UTC().UnixMilli() != capturedAt {
				return fmt.Errorf("governance artifact evidence %q timestamp does not match authoritative source", source.ID)
			}
		default:
			return fmt.Errorf("unsupported governance evidence kind %q", source.Kind)
		}
	}
	return nil
}

// AppendGovernanceEvent validates and appends one immutable governance action.
// Actor is an attributable local-process label, not an authenticated principal:
// this store has no identity provider or authorization boundary.
func (s *Store) AppendGovernanceEvent(ctx context.Context, event memory.GovernanceEvent) error {
	if ctx == nil {
		return errors.New("governance event context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := event.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode governance event: %w", err)
	}

	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		memories, err := loadDerivedMemorySnapshotConn(ctx, conn, event.WorkspaceID)
		if err != nil {
			return err
		}
		if err := memory.ValidateGovernanceEventTargets(event, memories); err != nil {
			return err
		}
		if event.Kind == memory.GovernanceCorrection || event.Kind == memory.GovernanceClarification {
			successor := memories[event.RelatedMemoryID]
			foundParent := false
			for _, parentID := range successor.SupersedesIDs {
				if parentID == event.TargetMemoryID {
					foundParent = true
					break
				}
			}
			if !foundParent {
				return fmt.Errorf("governance relation successor %q does not directly supersede target %q",
					event.RelatedMemoryID, event.TargetMemoryID)
			}
		}
		if err := validateGovernanceEvidenceConn(ctx, conn, event); err != nil {
			return err
		}

		events, err := loadGovernanceEventsConn(ctx, conn, event.WorkspaceID)
		if err != nil {
			return err
		}
		next := make([]memory.GovernanceEvent, len(events), len(events)+1)
		copy(next, events)
		next = append(next, event)
		if _, err := memory.ReduceGovernanceEvents(next); err != nil {
			return fmt.Errorf("governance event would create an invalid ledger state: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO memory_governance_events(
			event_id,workspace_id,kind,actor,occurred_at,payload
		) VALUES(?,?,?,?,?,?)`,
			event.ID, event.WorkspaceID, event.Kind, event.Actor,
			event.At.UTC().UnixNano(), string(payload),
		); err != nil {
			return fmt.Errorf("append governance event %q: %w", event.ID, err)
		}
		return ctx.Err()
	})
}

// LoadGovernanceEvents returns the complete append-ordered ledger for one workspace.
// Any malformed row or invalid transition fails closed.
func (s *Store) LoadGovernanceEvents(ctx context.Context, workspaceID string) ([]memory.GovernanceEvent, error) {
	if ctx == nil {
		return nil, errors.New("governance event context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("governance workspace ID is required")
	}
	var events []memory.GovernanceEvent
	err := withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var err error
		events, err = loadGovernanceEventsConn(ctx, conn, workspaceID)
		if err != nil {
			return err
		}
		if _, err := memory.ReduceGovernanceEvents(events); err != nil {
			return fmt.Errorf("reduce governance ledger for workspace %q: %w", workspaceID, err)
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return events, nil
}

// LoadGovernanceState derives the current workspace policy projection from the
// authoritative append-ordered event ledger. It never accepts caller-supplied
// pin or unresolved-relation flags as authority.
func (s *Store) LoadGovernanceState(ctx context.Context, workspaceID string) (memory.GovernanceLedgerState, error) {
	events, err := s.LoadGovernanceEvents(ctx, workspaceID)
	if err != nil {
		return memory.GovernanceLedgerState{}, err
	}
	state, err := memory.ReduceGovernanceEvents(events)
	if err != nil {
		return memory.GovernanceLedgerState{}, fmt.Errorf("reduce governance ledger for workspace %q: %w", workspaceID, err)
	}
	state.WorkspaceID = workspaceID
	return state, nil
}
