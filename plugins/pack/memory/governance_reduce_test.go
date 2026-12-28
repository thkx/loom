package memory

import (
	"strings"
	"testing"
	"time"
)

func governanceEvent(id string, kind GovernanceEventKind) GovernanceEvent {
	return GovernanceEvent{
		ID: id, WorkspaceID: "workspace-1", Kind: kind,
		Actor: "user:1", At: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		Reason: "explicit user decision",
	}
}

func TestReduceGovernanceEventsTracksPinRetractionAndRelations(t *testing.T) {
	pin := governanceEvent("e1", GovernancePin)
	pin.TargetMemoryID = "m1"
	correction := governanceEvent("e2", GovernanceCorrection)
	correction.TargetMemoryID = "m2"
	correction.RelatedMemoryID = "m3"
	resolve := governanceEvent("e3", GovernanceRelationResolved)
	resolve.RelatedEventID = "e2"
	unpin := governanceEvent("e4", GovernanceUnpin)
	unpin.TargetMemoryID = "m1"
	retract := governanceEvent("e5", GovernanceRetraction)
	retract.TargetMemoryID = "m4"

	state, err := ReduceGovernanceEvents([]GovernanceEvent{pin, correction, resolve, unpin, retract})
	if err != nil {
		t.Fatalf("ReduceGovernanceEvents() error = %v", err)
	}
	if state.PinnedMemoryIDs["m1"] {
		t.Fatal("unpin did not clear the current pin state")
	}
	if len(state.UnresolvedRelations) != 0 || !state.ResolvedRelationIDs["e2"] {
		t.Fatal("explicit relation settlement was not reduced")
	}
	if !state.RetractedMemoryIDs["m4"] {
		t.Fatal("retraction state was not retained")
	}
	if got := state.ConsolidationBlockReason("m1"); got != "" {
		t.Fatalf("unprotected memory blocked from consolidation: %q", got)
	}
	if got := state.ConsolidationBlockReason("m4"); got != "memory is retracted" {
		t.Fatalf("retracted memory block = %q", got)
	}
}

func TestReduceGovernanceEventsBlocksUnresolvedRelationsAndPins(t *testing.T) {
	pin := governanceEvent("e1", GovernancePin)
	pin.TargetMemoryID = "m1"
	clarification := governanceEvent("e2", GovernanceClarification)
	clarification.TargetMemoryID = "m2"
	clarification.RelatedMemoryID = "m1"

	state, err := ReduceGovernanceEvents([]GovernanceEvent{pin, clarification})
	if err != nil {
		t.Fatalf("ReduceGovernanceEvents() error = %v", err)
	}
	if got := state.ConsolidationBlockReason("m1"); got != "memory is pinned" {
		t.Fatalf("pinned memory block = %q", got)
	}
	if got := state.ConsolidationBlockReason("m2"); !strings.Contains(got, "unresolved correction") {
		t.Fatalf("unresolved relation block = %q", got)
	}
}

func TestReduceGovernanceEventsValidatesConflictEpisodeTransitions(t *testing.T) {
	opened := governanceEvent("e1", GovernanceConflictOpened)
	opened.ConflictID = "c1"
	opened.TargetMemoryID = "m1"
	opened.TargetClaimID = "claim-a"
	opened.RelatedMemoryID = "m2"
	opened.RelatedClaimID = "claim-b"

	resolved := governanceEvent("e2", GovernanceConflictResolved)
	resolved.ConflictID = "c1"
	resolved.Disposition = GovernanceConflictQualified

	reopened := governanceEvent("e3", GovernanceConflictReopened)
	reopened.ConflictID = "c2"
	reopened.PriorConflictID = "c1"

	state, err := ReduceGovernanceEvents([]GovernanceEvent{opened, resolved, reopened})
	if err != nil {
		t.Fatalf("ReduceGovernanceEvents() error = %v", err)
	}
	prior := state.Conflicts["c1"]
	next := state.Conflicts["c2"]
	if !prior.Resolved || prior.Disposition != GovernanceConflictQualified {
		t.Fatalf("prior episode state = %#v", prior)
	}
	if next.Resolved || next.PriorConflictID != "c1" ||
		next.TargetMemoryID != "m1" || next.TargetClaimID != "claim-a" ||
		next.RelatedMemoryID != "m2" || next.RelatedClaimID != "claim-b" {
		t.Fatalf("reopened episode did not preserve exact claim pair: %#v", next)
	}
	if got := state.ConsolidationBlockReason("m1"); !strings.Contains(got, "unresolved conflict") {
		t.Fatalf("reopened conflict block = %q", got)
	}
}

func TestReduceGovernanceEventsRejectsInvalidHistory(t *testing.T) {
	opened := governanceEvent("e1", GovernanceConflictOpened)
	opened.ConflictID = "c1"
	opened.TargetMemoryID = "m1"
	opened.RelatedMemoryID = "m2"
	resolved := governanceEvent("e2", GovernanceConflictResolved)
	resolved.ConflictID = "c1"
	resolved.Disposition = GovernanceConflictQualified
	reopened := governanceEvent("e3", GovernanceConflictReopened)
	reopened.ConflictID = "c2"
	reopened.PriorConflictID = "c1"

	tests := []struct {
		name   string
		events []GovernanceEvent
	}{
		{"resolve unopened conflict", []GovernanceEvent{resolved}},
		{"resolve twice", []GovernanceEvent{opened, resolved, resolved}},
		{"reopen unresolved conflict", []GovernanceEvent{opened, reopened}},
		{"duplicate event ID", []GovernanceEvent{opened, opened}},
		{"duplicate conflict ID", []GovernanceEvent{opened, func() GovernanceEvent { e := opened; e.ID = "e4"; return e }()}},
		{"cross workspace ledger", []GovernanceEvent{opened, func() GovernanceEvent { e := resolved; e.WorkspaceID = "workspace-2"; return e }()}},
		{"settle unknown relation", []GovernanceEvent{func() GovernanceEvent {
			e := governanceEvent("e5", GovernanceRelationResolved)
			e.RelatedEventID = "missing"
			return e
		}()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ReduceGovernanceEvents(tt.events); err == nil {
				t.Fatal("ReduceGovernanceEvents() unexpectedly accepted invalid history")
			}
		})
	}
}

func TestReduceGovernanceEventsUsesAppendOrderNotTimestamps(t *testing.T) {
	pin := governanceEvent("e1", GovernancePin)
	pin.TargetMemoryID = "m1"
	unpin := governanceEvent("e2", GovernanceUnpin)
	unpin.TargetMemoryID = "m1"
	unpin.At = unpin.At.Add(-time.Hour)

	state, err := ReduceGovernanceEvents([]GovernanceEvent{pin, unpin})
	if err != nil {
		t.Fatalf("ReduceGovernanceEvents() error = %v", err)
	}
	if state.PinnedMemoryIDs["m1"] {
		t.Fatal("reducer sorted by timestamp instead of append order")
	}
}
