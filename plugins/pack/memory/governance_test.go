package memory

import (
	"strings"
	"testing"
	"time"
)

func validGovernanceEvent(kind GovernanceEventKind) GovernanceEvent {
	return GovernanceEvent{
		ID:          "event-1",
		WorkspaceID: "workspace-1",
		Kind:        kind,
		Actor:       "user:1",
		At:          time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		Reason:      "explicit user decision",
	}
}

func TestGovernanceEventValidateKinds(t *testing.T) {
	tests := []struct {
		name  string
		event GovernanceEvent
	}{
		{"pin", func() GovernanceEvent { e := validGovernanceEvent(GovernancePin); e.TargetMemoryID = "m1"; return e }()},
		{"unpin", func() GovernanceEvent { e := validGovernanceEvent(GovernanceUnpin); e.TargetMemoryID = "m1"; return e }()},
		{"correction", func() GovernanceEvent {
			e := validGovernanceEvent(GovernanceCorrection)
			e.TargetMemoryID = "m1"
			e.RelatedMemoryID = "m2"
			return e
		}()},
		{"clarification", func() GovernanceEvent {
			e := validGovernanceEvent(GovernanceClarification)
			e.TargetMemoryID = "m1"
			e.RelatedMemoryID = "m2"
			return e
		}()},
		{"retraction", func() GovernanceEvent {
			e := validGovernanceEvent(GovernanceRetraction)
			e.TargetMemoryID = "m1"
			return e
		}()},
		{"conflict opened", func() GovernanceEvent {
			e := validGovernanceEvent(GovernanceConflictOpened)
			e.TargetMemoryID = "m1"
			e.RelatedMemoryID = "m2"
			e.ConflictID = "conflict-1"
			return e
		}()},
		{"conflict resolved", func() GovernanceEvent {
			e := validGovernanceEvent(GovernanceConflictResolved)
			e.ConflictID = "conflict-1"
			e.Disposition = GovernanceConflictQualified
			return e
		}()},
		{"conflict reopened", func() GovernanceEvent {
			e := validGovernanceEvent(GovernanceConflictReopened)
			e.ConflictID = "conflict-2"
			e.PriorConflictID = "conflict-1"
			return e
		}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.event.Validate(); err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
		})
	}
}

func TestGovernanceEventValidateRejectsIncompleteAndAmbiguousEvents(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*GovernanceEvent)
	}{
		{"missing actor", func(e *GovernanceEvent) { e.Actor = "" }},
		{"missing reason", func(e *GovernanceEvent) { e.Reason = " " }},
		{"missing timestamp", func(e *GovernanceEvent) { e.At = time.Time{} }},
		{"pin with successor", func(e *GovernanceEvent) { e.Kind = GovernancePin; e.TargetMemoryID = "m1"; e.RelatedMemoryID = "m2" }},
		{"correction without successor", func(e *GovernanceEvent) { e.Kind = GovernanceCorrection; e.TargetMemoryID = "m1" }},
		{"partial claim relation", func(e *GovernanceEvent) {
			e.Kind = GovernanceCorrection
			e.TargetMemoryID = "m1"
			e.RelatedMemoryID = "m2"
			e.TargetClaimID = "c1"
		}},
		{"conflict without ID", func(e *GovernanceEvent) {
			e.Kind = GovernanceConflictOpened
			e.TargetMemoryID = "m1"
			e.RelatedMemoryID = "m2"
		}},
		{"conflict self reference", func(e *GovernanceEvent) {
			e.Kind = GovernanceConflictOpened
			e.TargetMemoryID = "m1"
			e.RelatedMemoryID = "m1"
			e.ConflictID = "c1"
		}},
		{"resolution without disposition", func(e *GovernanceEvent) { e.Kind = GovernanceConflictResolved; e.ConflictID = "c1" }},
		{"reopen same episode", func(e *GovernanceEvent) {
			e.Kind = GovernanceConflictReopened
			e.ConflictID = "c1"
			e.PriorConflictID = "c1"
		}},
		{"unknown kind", func(e *GovernanceEvent) { e.Kind = "automatic_magic" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := validGovernanceEvent(GovernancePin)
			e.TargetMemoryID = "m1"
			tt.mutate(&e)
			if err := e.Validate(); err == nil {
				t.Fatal("Validate() unexpectedly succeeded")
			}
		})
	}
}

func TestValidateGovernanceEventTargetsRequiresWorkspaceAndExactClaims(t *testing.T) {
	memories := map[string]DerivedMemory{
		"m1":      {ID: "m1", WorkspaceID: "workspace-1", Claims: []DerivedMemoryClaim{{ID: "c1"}}},
		"m2":      {ID: "m2", WorkspaceID: "workspace-1", Claims: []DerivedMemoryClaim{{ID: "c2"}}},
		"foreign": {ID: "foreign", WorkspaceID: "workspace-2", Claims: []DerivedMemoryClaim{{ID: "c3"}}},
	}
	e := validGovernanceEvent(GovernanceConflictOpened)
	e.TargetMemoryID = "m1"
	e.TargetClaimID = "c1"
	e.RelatedMemoryID = "m2"
	e.RelatedClaimID = "c2"
	e.ConflictID = "conflict-1"
	if err := ValidateGovernanceEventTargets(e, memories); err != nil {
		t.Fatalf("valid claim-level conflict rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*GovernanceEvent)
	}{
		{"missing target", func(e *GovernanceEvent) { e.TargetMemoryID = "missing" }},
		{"cross workspace target", func(e *GovernanceEvent) { e.RelatedMemoryID = "foreign"; e.RelatedClaimID = "c3" }},
		{"unknown claim", func(e *GovernanceEvent) { e.TargetClaimID = "missing" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := e
			tt.mutate(&candidate)
			err := ValidateGovernanceEventTargets(candidate, memories)
			if err == nil {
				t.Fatal("target validation unexpectedly succeeded")
			}
		})
	}
}

func TestGovernanceEventEvidenceMustStayInWorkspace(t *testing.T) {
	e := validGovernanceEvent(GovernancePin)
	e.TargetMemoryID = "m1"
	e.Evidence = []MemorySourceRef{{WorkspaceID: "workspace-2", Kind: MemorySourceArtifact, ID: "artifact-1"}}
	if err := e.Validate(); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("Validate() error = %v, want workspace rejection", err)
	}
}
