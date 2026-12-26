package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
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

func loadAvailableMemorySourcesConn(
	ctx context.Context,
	conn *sql.Conn,
	workspaceID string,
	required []memory.MemorySourceRef,
) ([]memory.MemorySourceRef, error) {
	byKey := make(map[string]memory.MemorySourceRef, len(required))
	for _, source := range required {
		if source.WorkspaceID != workspaceID || strings.TrimSpace(source.ID) == "" {
			return nil, errors.New("consolidation source is empty or outside the target workspace")
		}
		key := string(source.Kind) + "\x00" + source.WorkspaceID + "\x00" + source.ID
		if prior, ok := byKey[key]; ok {
			if !prior.ObservedAt.IsZero() && !source.ObservedAt.IsZero() &&
				prior.ObservedAt.UTC().UnixMilli() != source.ObservedAt.UTC().UnixMilli() {
				return nil, fmt.Errorf("consolidation source %q has conflicting timestamps", source.ID)
			}
			if prior.ObservedAt.IsZero() && !source.ObservedAt.IsZero() {
				// A prior zero timestamp must not let a later duplicate bypass
				// the authoritative source timestamp check.
				var authoritativeAt int64
				switch source.Kind {
				case memory.MemorySourceSessionEvent:
					var sessionID string
					if err := conn.QueryRowContext(ctx,
						"SELECT session_id,ts FROM session_events WHERE id=?", source.ID,
					).Scan(&sessionID, &authoritativeAt); err != nil {
						return nil, fmt.Errorf("resolve consolidation SessionEvent source %q: %w", source.ID, err)
					}
					jobID, _, _ := strings.Cut(sessionID, ":")
					var owner string
					if jobID == "" {
						return nil, fmt.Errorf("consolidation SessionEvent source %q has no Job owner", source.ID)
					}
					if err := conn.QueryRowContext(ctx, "SELECT workspace_id FROM jobs WHERE id=?", jobID).Scan(&owner); err != nil {
						return nil, fmt.Errorf("resolve consolidation source Job %q: %w", jobID, err)
					}
					if owner != workspaceID {
						return nil, fmt.Errorf("consolidation SessionEvent source %q belongs to another workspace", source.ID)
					}
				case memory.MemorySourceArtifact:
					if err := conn.QueryRowContext(ctx,
						"SELECT captured_at FROM artifact_refs WHERE workspace_id=? AND id=?",
						workspaceID, source.ID,
					).Scan(&authoritativeAt); err != nil {
						return nil, fmt.Errorf("resolve consolidation Artifact source %q: %w", source.ID, err)
					}
				default:
					return nil, fmt.Errorf("unsupported consolidation source kind %q", source.Kind)
				}
				if source.ObservedAt.UTC().UnixMilli() != authoritativeAt {
					return nil, fmt.Errorf("consolidation source %q timestamp differs from authoritative evidence", source.ID)
				}
				prior.ObservedAt = source.ObservedAt
				byKey[key] = prior
			}
			continue
		}
		var authoritativeAt int64
		switch source.Kind {
		case memory.MemorySourceSessionEvent:
			var sessionID string
			if err := conn.QueryRowContext(ctx,
				"SELECT session_id,ts FROM session_events WHERE id=?", source.ID,
			).Scan(&sessionID, &authoritativeAt); err != nil {
				return nil, fmt.Errorf("resolve consolidation SessionEvent source %q: %w", source.ID, err)
			}
			jobID, _, _ := strings.Cut(sessionID, ":")
			var owner string
			if jobID == "" {
				return nil, fmt.Errorf("consolidation SessionEvent source %q has no Job owner", source.ID)
			}
			if err := conn.QueryRowContext(ctx, "SELECT workspace_id FROM jobs WHERE id=?", jobID).Scan(&owner); err != nil {
				return nil, fmt.Errorf("resolve consolidation source Job %q: %w", jobID, err)
			}
			if owner != workspaceID {
				return nil, fmt.Errorf("consolidation SessionEvent source %q belongs to another workspace", source.ID)
			}
		case memory.MemorySourceArtifact:
			if err := conn.QueryRowContext(ctx,
				"SELECT captured_at FROM artifact_refs WHERE workspace_id=? AND id=?",
				workspaceID, source.ID,
			).Scan(&authoritativeAt); err != nil {
				return nil, fmt.Errorf("resolve consolidation Artifact source %q: %w", source.ID, err)
			}
		default:
			return nil, fmt.Errorf("unsupported consolidation source kind %q", source.Kind)
		}
		if !source.ObservedAt.IsZero() && source.ObservedAt.UTC().UnixMilli() != authoritativeAt {
			return nil, fmt.Errorf("consolidation source %q timestamp differs from authoritative evidence", source.ID)
		}
		// Preserve the source record's exact timestamp for deterministic
		// proposal validation; a zero timestamp remains explicitly unspecified.
		byKey[key] = memory.MemorySourceRef{
			WorkspaceID: workspaceID, Kind: source.Kind, ID: source.ID, ObservedAt: source.ObservedAt,
		}
	}
	out := make([]memory.MemorySourceRef, 0, len(byKey))
	for _, source := range byKey {
		out = append(out, source)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].WorkspaceID != out[j].WorkspaceID {
			return out[i].WorkspaceID < out[j].WorkspaceID
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func sameConsolidationCandidate(left, right memory.ConsolidationCandidate) bool {
	if left.LeftID != right.LeftID || left.RightID != right.RightID ||
		left.ExactContentMatch != right.ExactContentMatch ||
		len(left.SharedFeatures) != len(right.SharedFeatures) ||
		len(left.ProtectedLiterals) != len(right.ProtectedLiterals) {
		return false
	}
	for i := range left.SharedFeatures {
		if left.SharedFeatures[i] != right.SharedFeatures[i] {
			return false
		}
	}
	for i := range left.ProtectedLiterals {
		if left.ProtectedLiterals[i] != right.ProtectedLiterals[i] {
			return false
		}
	}
	return true
}

// ApplyConsolidationProposal re-derives all policy inputs from authoritative
// SQLite state and appends the successor under one BEGIN IMMEDIATE transaction.
// The caller supplies only a nominated pair and proposed content; caller policy
// snapshots, pin flags, source lists, and current-head claims are never trusted.
func (s *Store) ApplyConsolidationProposal(
	ctx context.Context,
	candidate memory.ConsolidationCandidate,
	proposal memory.DerivedMemory,
) error {
	if ctx == nil {
		return errors.New("consolidation apply context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(candidate.LeftID) == "" || strings.TrimSpace(candidate.RightID) == "" ||
		candidate.LeftID >= candidate.RightID {
		return errors.New("consolidation candidate must identify two distinct ordered memory IDs")
	}
	if err := proposal.Validate(); err != nil {
		return fmt.Errorf("validate consolidation proposal: %w", err)
	}
	payload, err := json.Marshal(proposal)
	if err != nil {
		return fmt.Errorf("encode consolidation proposal: %w", err)
	}

	return withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		limits := memory.DefaultConsolidationCandidateLimits()
		var recordCount int
		if err := conn.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM derived_memories WHERE workspace_id=? AND status=?", proposal.WorkspaceID, memory.DerivedMemoryActive,
		).Scan(&recordCount); err != nil {
			return err
		}
		if recordCount > limits.MaxRecords {
			return fmt.Errorf("consolidation workspace record limit exceeded (%d > %d)", recordCount, limits.MaxRecords)
		}
		memoriesByID, err := loadDerivedMemorySnapshotConn(ctx, conn, proposal.WorkspaceID)
		if err != nil {
			return err
		}
		activeMemories := make([]memory.DerivedMemory, 0, len(memoriesByID))
		superseded := make(map[string]struct{})
		for _, item := range memoriesByID {
			for _, parentID := range item.SupersedesIDs {
				superseded[parentID] = struct{}{}
			}
		}
		currentHeads := make(map[string]struct{})
		for _, item := range memoriesByID {
			if item.Status == memory.DerivedMemoryActive {
				if _, old := superseded[item.ID]; !old {
					currentHeads[item.ID] = struct{}{}
				}
				activeMemories = append(activeMemories, item)
			}
		}

		nominated, err := memory.GenerateConsolidationCandidates(activeMemories, limits)
		if err != nil {
			return fmt.Errorf("generate complete workspace consolidation nominations: %w", err)
		}
		var canonical *memory.ConsolidationCandidate
		for i := range nominated {
			if nominated[i].LeftID == candidate.LeftID && nominated[i].RightID == candidate.RightID {
				canonical = &nominated[i]
				break
			}
		}
		if canonical == nil || !sameConsolidationCandidate(candidate, *canonical) {
			return errors.New("consolidation candidate does not match the current bounded workspace nomination")
		}

		events, err := loadGovernanceEventsConn(ctx, conn, proposal.WorkspaceID)
		if err != nil {
			return err
		}
		governance, err := memory.ReduceGovernanceEvents(events)
		if err != nil {
			return fmt.Errorf("reduce authoritative governance history: %w", err)
		}
		governance.WorkspaceID = proposal.WorkspaceID
		protected := make(map[string]struct{})
		unresolved := make(map[string]struct{})
		for id, pinned := range governance.PinnedMemoryIDs {
			if pinned {
				protected[id] = struct{}{}
			}
		}
		for id, retracted := range governance.RetractedMemoryIDs {
			if retracted {
				protected[id] = struct{}{}
			}
		}
		for _, relation := range governance.UnresolvedRelations {
			unresolved[relation.TargetMemoryID] = struct{}{}
			unresolved[relation.RelatedMemoryID] = struct{}{}
		}
		for _, episode := range governance.Conflicts {
			if !episode.Resolved {
				unresolved[episode.TargetMemoryID] = struct{}{}
				unresolved[episode.RelatedMemoryID] = struct{}{}
			}
		}

		var requiredSources []memory.MemorySourceRef
		for _, item := range activeMemories {
			requiredSources = append(requiredSources, item.Sources...)
		}
		available, err := loadAvailableMemorySourcesConn(ctx, conn, proposal.WorkspaceID, requiredSources)
		if err != nil {
			return err
		}
		policy := memory.ConsolidationEligibilityContext{
			Limits: limits, PolicySnapshotComplete: true,
			CurrentHeadIDs: currentHeads, AvailableSources: available,
			ProtectedMemoryIDs: protected, UnresolvedMemoryIDs: unresolved,
		}
		screened, err := memory.ScreenConsolidationCandidates(activeMemories, []memory.ConsolidationCandidate{*canonical}, policy)
		if err != nil {
			return fmt.Errorf("screen proposal against authoritative workspace state: %w", err)
		}
		if len(screened) != 1 || !screened[0].Eligible {
			if len(screened) == 1 {
				return fmt.Errorf("consolidation proposal is no longer eligible: %v", screened[0].RejectionReasons)
			}
			return errors.New("consolidation proposal is no longer eligible")
		}
		if reason := governance.ConsolidationBlockReason(candidate.LeftID); reason != "" {
			return fmt.Errorf("left consolidation input is governance-blocked: %s", reason)
		}
		if reason := governance.ConsolidationBlockReason(candidate.RightID); reason != "" {
			return fmt.Errorf("right consolidation input is governance-blocked: %s", reason)
		}
		if err := memory.ValidateConsolidationProposal(activeMemories, *canonical, policy, proposal); err != nil {
			return fmt.Errorf("validate authoritative consolidation proposal: %w", err)
		}
		return appendDerivedMemoryConn(ctx, conn, proposal, payload)
	})
}
