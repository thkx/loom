package memory

import (
	"fmt"
)

// GovernanceConflictEpisode is the reduced state of one immutable conflict
// episode. Reopening creates a new episode and copies the exact claim pair.
type GovernanceConflictEpisode struct {
	ID              string
	WorkspaceID     string
	TargetMemoryID  string
	TargetClaimID   string
	RelatedMemoryID string
	RelatedClaimID  string
	PriorConflictID string
	Resolved        bool
	Disposition     GovernanceConflictDisposition
}

// GovernanceLedgerState is a deterministic projection of append-ordered
// governance events. It is not itself authoritative until built from the
// complete ledger inside the caller's storage transaction.
type GovernanceLedgerState struct {
	WorkspaceID          string
	PinnedMemoryIDs       map[string]bool
	RetractedMemoryIDs    map[string]bool
	UnresolvedRelations   map[string]GovernanceEvent
	ResolvedRelationIDs   map[string]bool
	Conflicts             map[string]GovernanceConflictEpisode
	EventIDs              map[string]bool
}

// ReduceGovernanceEvents validates and reduces events in append order. It
// deliberately does not sort by At: timestamps may be affected by clock skew,
// while ledger order is the authoritative sequence.
func ReduceGovernanceEvents(events []GovernanceEvent) (GovernanceLedgerState, error) {
	state := GovernanceLedgerState{
		PinnedMemoryIDs:     make(map[string]bool),
		RetractedMemoryIDs:  make(map[string]bool),
		UnresolvedRelations: make(map[string]GovernanceEvent),
		ResolvedRelationIDs: make(map[string]bool),
		Conflicts:           make(map[string]GovernanceConflictEpisode),
		EventIDs:            make(map[string]bool),
	}
	for index, event := range events {
		if err := event.Validate(); err != nil {
			return GovernanceLedgerState{}, fmt.Errorf("governance event %d: %w", index, err)
		}
		if state.WorkspaceID == "" {
			state.WorkspaceID = event.WorkspaceID
		} else if event.WorkspaceID != state.WorkspaceID {
			return GovernanceLedgerState{}, fmt.Errorf("governance event %d belongs to workspace %q, want %q", index, event.WorkspaceID, state.WorkspaceID)
		}
		if state.EventIDs[event.ID] {
			return GovernanceLedgerState{}, fmt.Errorf("duplicate governance event ID %q", event.ID)
		}
		state.EventIDs[event.ID] = true

		switch event.Kind {
		case GovernancePin:
			state.PinnedMemoryIDs[event.TargetMemoryID] = true
		case GovernanceUnpin:
			state.PinnedMemoryIDs[event.TargetMemoryID] = false
		case GovernanceRetraction:
			state.RetractedMemoryIDs[event.TargetMemoryID] = true
		case GovernanceCorrection, GovernanceClarification:
			state.UnresolvedRelations[event.ID] = event
		case GovernanceRelationResolved:
			relation, ok := state.UnresolvedRelations[event.RelatedEventID]
			if !ok || (relation.Kind != GovernanceCorrection && relation.Kind != GovernanceClarification) {
				return GovernanceLedgerState{}, fmt.Errorf("relation resolution %q does not reference an unresolved correction or clarification", event.ID)
			}
			delete(state.UnresolvedRelations, event.RelatedEventID)
			state.ResolvedRelationIDs[event.RelatedEventID] = true
		case GovernanceConflictOpened:
			if _, exists := state.Conflicts[event.ConflictID]; exists {
				return GovernanceLedgerState{}, fmt.Errorf("conflict episode ID %q is already used", event.ConflictID)
			}
			state.Conflicts[event.ConflictID] = GovernanceConflictEpisode{
				ID: event.ConflictID, WorkspaceID: event.WorkspaceID,
				TargetMemoryID: event.TargetMemoryID, TargetClaimID: event.TargetClaimID,
				RelatedMemoryID: event.RelatedMemoryID, RelatedClaimID: event.RelatedClaimID,
			}
		case GovernanceConflictResolved:
			episode, ok := state.Conflicts[event.ConflictID]
			if !ok || episode.Resolved {
				return GovernanceLedgerState{}, fmt.Errorf("conflict episode %q is missing or already resolved", event.ConflictID)
			}
			episode.Resolved = true
			episode.Disposition = event.Disposition
			state.Conflicts[event.ConflictID] = episode
		case GovernanceConflictReopened:
			prior, ok := state.Conflicts[event.PriorConflictID]
			if !ok || !prior.Resolved {
				return GovernanceLedgerState{}, fmt.Errorf("prior conflict episode %q is missing or unresolved", event.PriorConflictID)
			}
			if _, exists := state.Conflicts[event.ConflictID]; exists {
				return GovernanceLedgerState{}, fmt.Errorf("conflict episode ID %q is already used", event.ConflictID)
			}
			state.Conflicts[event.ConflictID] = GovernanceConflictEpisode{
				ID: event.ConflictID, WorkspaceID: prior.WorkspaceID,
				TargetMemoryID: prior.TargetMemoryID, TargetClaimID: prior.TargetClaimID,
				RelatedMemoryID: prior.RelatedMemoryID, RelatedClaimID: prior.RelatedClaimID,
				PriorConflictID: prior.ID,
			}
		}
	}
	return state, nil
}

// ConsolidationBlockReason reports why a memory cannot currently participate
// in automatic consolidation under this reduced governance projection.
func (s GovernanceLedgerState) ConsolidationBlockReason(memoryID string) string {
	if s.RetractedMemoryIDs[memoryID] {
		return "memory is retracted"
	}
	if s.PinnedMemoryIDs[memoryID] {
		return "memory is pinned"
	}
	for _, relation := range s.UnresolvedRelations {
		if relation.TargetMemoryID == memoryID || relation.RelatedMemoryID == memoryID {
			return "memory participates in an unresolved correction or clarification"
		}
	}
	for _, episode := range s.Conflicts {
		if !episode.Resolved && (episode.TargetMemoryID == memoryID || episode.RelatedMemoryID == memoryID) {
			return "memory participates in an unresolved conflict"
		}
	}
	return ""
}
