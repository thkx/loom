package memory

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// GovernanceEventKind identifies an explicit, auditable action over derived
// memory. Events are append-only; current policy state is derived from their
// validated ledger order rather than mutable flags on DerivedMemory.
type GovernanceEventKind string

const (
	GovernancePin              GovernanceEventKind = "pin"
	GovernanceUnpin            GovernanceEventKind = "unpin"
	GovernanceCorrection       GovernanceEventKind = "correction"
	GovernanceClarification    GovernanceEventKind = "clarification"
	GovernanceRetraction       GovernanceEventKind = "retraction"
	GovernanceRelationResolved GovernanceEventKind = "relation_resolved"
	GovernanceConflictOpened   GovernanceEventKind = "conflict_opened"
	GovernanceConflictResolved GovernanceEventKind = "conflict_resolved"
	GovernanceConflictReopened GovernanceEventKind = "conflict_reopened"
)

// GovernanceConflictDisposition records an explicit outcome. It is not a
// confidence score and must never be inferred from memory revision order.
type GovernanceConflictDisposition string

const (
	GovernanceConflictSuperseded GovernanceConflictDisposition = "claim_superseded"
	GovernanceConflictQualified  GovernanceConflictDisposition = "both_qualified"
	GovernanceConflictWithdrawn  GovernanceConflictDisposition = "withdrawn_invalid"
)

// GovernanceEvent is one immutable governance fact. Memory/claim references
// are workspace-scoped and refer to exact immutable identities. ConflictID is
// the episode created/resolved by this event; PriorConflictID links a reopened
// episode to its predecessor.
type GovernanceEvent struct {
	ID                 string
	WorkspaceID        string
	Kind               GovernanceEventKind
	Actor              string
	At                 time.Time
	Reason             string
	TargetMemoryID     string
	TargetClaimID      string
	RelatedMemoryID    string
	RelatedClaimID     string
	ConflictID         string
	PriorConflictID    string
	RelatedEventID     string
	Disposition        GovernanceConflictDisposition
	Evidence           []MemorySourceRef
}

// Validate checks the event's self-contained contract. Existence, workspace
// ownership, claim membership, conflict episode state, and authorization are
// checked by the authoritative store while holding its write transaction.
func (e GovernanceEvent) Validate() error {
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.WorkspaceID) == "" ||
		strings.TrimSpace(e.Actor) == "" || e.At.IsZero() {
		return errors.New("governance event requires ID, workspace, actor, and timestamp")
	}
	if strings.TrimSpace(e.Reason) == "" {
		return errors.New("governance event requires an auditable reason")
	}
	for _, source := range e.Evidence {
		if source.WorkspaceID != e.WorkspaceID || strings.TrimSpace(source.ID) == "" ||
			!validMemorySourceKind(source.Kind) {
			return fmt.Errorf("governance evidence must reference a supported source in workspace %q", e.WorkspaceID)
		}
	}
	switch e.Kind {
	case GovernancePin, GovernanceUnpin, GovernanceRetraction:
		if !nonBlank(e.TargetMemoryID) || hasRelatedTarget(e) || e.ConflictID != "" ||
			e.PriorConflictID != "" || e.RelatedEventID != "" || e.Disposition != "" {
			return errors.New("pin, unpin, and retraction require only a target memory")
		}
	case GovernanceCorrection, GovernanceClarification:
		if !nonBlank(e.TargetMemoryID) || !nonBlank(e.RelatedMemoryID) ||
			e.TargetMemoryID == e.RelatedMemoryID || e.ConflictID != "" ||
			e.PriorConflictID != "" || e.RelatedEventID != "" || e.Disposition != "" {
			return errors.New("correction and clarification require distinct target and successor memories")
		}
		if (e.TargetClaimID == "") != (e.RelatedClaimID == "") {
			return errors.New("claim-level correction/clarification must identify both prior and successor claims")
		}
	case GovernanceRelationResolved:
		if !nonBlank(e.RelatedEventID) || e.TargetMemoryID != "" || e.TargetClaimID != "" ||
			e.RelatedMemoryID != "" || e.RelatedClaimID != "" || e.ConflictID != "" ||
			e.PriorConflictID != "" || e.RelatedEventID != "" || e.Disposition != "" {
			return errors.New("relation resolution requires only the exact prior relation event ID")
		}
	case GovernanceConflictOpened:
		if !validConflictPair(e) || !nonBlank(e.ConflictID) ||
			e.PriorConflictID != "" || e.RelatedEventID != "" || e.Disposition != "" {
			return errors.New("conflict opening requires a new conflict ID and two distinct memory targets")
		}
	case GovernanceConflictResolved:
		if !nonBlank(e.ConflictID) || e.PriorConflictID != "" ||
			e.TargetMemoryID != "" || e.TargetClaimID != "" ||
			e.RelatedMemoryID != "" || e.RelatedClaimID != "" || e.RelatedEventID != "" ||
			!validConflictDisposition(e.Disposition) {
			return errors.New("conflict resolution requires an existing conflict ID and explicit disposition only")
		}
	case GovernanceConflictReopened:
		if !nonBlank(e.ConflictID) || !nonBlank(e.PriorConflictID) ||
			e.ConflictID == e.PriorConflictID || e.TargetMemoryID != "" ||
			e.TargetClaimID != "" || e.RelatedMemoryID != "" ||
			e.RelatedClaimID != "" || e.Disposition != "" {
			return errors.New("conflict reopening requires a new conflict ID linked to a prior conflict episode")
		}
	default:
		return fmt.Errorf("unsupported governance event kind %q", e.Kind)
	}
	return nil
}

// ValidateGovernanceEventTargets verifies exact memory/claim references against
// a workspace-scoped snapshot. The snapshot is suitable for pure validation;
// persistence callers must build it from authoritative rows in their transaction.
func ValidateGovernanceEventTargets(e GovernanceEvent, memories map[string]DerivedMemory) error {
	if err := e.Validate(); err != nil {
		return err
	}
	for _, id := range []string{e.TargetMemoryID, e.RelatedMemoryID} {
		if id == "" {
			continue
		}
		item, ok := memories[id]
		if !ok {
			return fmt.Errorf("governance target memory %q does not exist", id)
		}
		if item.WorkspaceID != e.WorkspaceID {
			return fmt.Errorf("governance target memory %q belongs to another workspace", id)
		}
	}
	if e.TargetClaimID != "" {
		if err := validateGovernanceClaim(memories[e.TargetMemoryID], e.TargetClaimID); err != nil {
			return fmt.Errorf("target claim: %w", err)
		}
	}
	if e.RelatedClaimID != "" {
		if err := validateGovernanceClaim(memories[e.RelatedMemoryID], e.RelatedClaimID); err != nil {
			return fmt.Errorf("related claim: %w", err)
		}
	}
	return nil
}

func validateGovernanceClaim(item DerivedMemory, claimID string) error {
	for _, claim := range item.Claims {
		if claim.ID == claimID {
			return nil
		}
	}
	return fmt.Errorf("claim %q does not exist in memory %q", claimID, item.ID)
}

func validConflictPair(e GovernanceEvent) bool {
	return nonBlank(e.TargetMemoryID) && nonBlank(e.RelatedMemoryID) &&
		e.TargetMemoryID != e.RelatedMemoryID &&
		((e.TargetClaimID == "" && e.RelatedClaimID == "") ||
			(nonBlank(e.TargetClaimID) && nonBlank(e.RelatedClaimID)))
}

func hasRelatedTarget(e GovernanceEvent) bool {
	return e.TargetClaimID != "" || e.RelatedMemoryID != "" || e.RelatedClaimID != ""
}

func validConflictDisposition(value GovernanceConflictDisposition) bool {
	switch value {
	case GovernanceConflictSuperseded, GovernanceConflictQualified, GovernanceConflictWithdrawn:
		return true
	default:
		return false
	}
}

func nonBlank(value string) bool {
	return strings.TrimSpace(value) != ""
}
