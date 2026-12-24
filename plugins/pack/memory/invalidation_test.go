package memory

import (
	"reflect"
	"testing"
	"time"
)

func TestPlanDerivedMemorySourceUnavailabilityCreatesAppendOnlyIncompleteSuccessor(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	first := validDerivedMemory("memory-a", "A durable decision", "event-a", now)
	second := validDerivedMemory("memory-b", "An unrelated decision", "event-b", now)
	input := []DerivedMemory{first, second}

	plan, err := PlanDerivedMemorySourceInvalidation(
		input,
		[]MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}},
		SourceInvalidationUnavailable,
		now.Add(time.Minute),
	)
	if err != nil {
		t.Fatalf("PlanDerivedMemorySourceInvalidation: %v", err)
	}
	if len(plan.Successors) != 1 || len(plan.EraseIDs) != 0 {
		t.Fatalf("unexpected invalidation plan: %+v", plan)
	}
	successor := plan.Successors[0]
	if successor.Status != DerivedMemoryProvenanceIncomplete || successor.Revision != first.Revision+1 ||
		!reflect.DeepEqual(successor.SupersedesIDs, []string{first.ID}) || successor.Content != first.Content {
		t.Fatalf("unexpected provenance-incomplete successor: %+v", successor)
	}
	if err := successor.Validate(); err != nil {
		t.Fatalf("successor is invalid: %v", err)
	}
	if first.Status != DerivedMemoryActive || first.ID != "memory-a" {
		t.Fatal("source record was mutated")
	}
}

func TestPlanDerivedMemorySourceEraseIncludesSupersedingDescendants(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	first := validDerivedMemory("memory-a", "Sensitive copied content", "event-a", now)
	second := validDerivedMemory("memory-b", "Sensitive copied content", "event-b", now.Add(time.Minute))
	second.SupersedesIDs = []string{first.ID}
	// Simulate a legacy/partial-lineage successor: the supersession edge still
	// requires erasure even though the source reference is not repeated.
	second.Sources = []MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceArtifact, ID: "artifact-b"}}
	third := validDerivedMemory("memory-c", "Sensitive copied content again", "event-c", now.Add(2*time.Minute))
	third.SupersedesIDs = []string{second.ID}
	third.Sources = []MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceArtifact, ID: "artifact-c"}}

	plan, err := PlanDerivedMemorySourceInvalidation(
		[]DerivedMemory{third, first, second},
		[]MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}},
		SourceInvalidationErase,
		time.Time{},
	)
	if err != nil {
		t.Fatalf("PlanDerivedMemorySourceInvalidation: %v", err)
	}
	if !reflect.DeepEqual(plan.EraseIDs, []string{"memory-a", "memory-b", "memory-c"}) {
		t.Fatalf("erase closure = %v", plan.EraseIDs)
	}
	if len(plan.Successors) != 0 {
		t.Fatalf("erasure must not create content-bearing successors: %+v", plan.Successors)
	}
}

func TestPlanDerivedMemorySourceInvalidationRespectsWorkspaceAndSourceKind(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	item := validDerivedMemory("memory-a", "A durable decision", "same-id", now)
	item.Sources[0].Kind = MemorySourceArtifact

	for _, source := range []MemorySourceRef{
		{WorkspaceID: "workspace-b", Kind: MemorySourceArtifact, ID: "same-id"},
		{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "same-id"},
	} {
		plan, err := PlanDerivedMemorySourceInvalidation([]DerivedMemory{item}, []MemorySourceRef{source}, SourceInvalidationErase, time.Time{})
		if err != nil {
			t.Fatalf("PlanDerivedMemorySourceInvalidation: %v", err)
		}
		if len(plan.EraseIDs) != 0 {
			t.Fatalf("unrelated source invalidated memory: %+v", plan)
		}
	}
}

func TestPlanDerivedMemorySourceInvalidationRejectsInvalidInputs(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	item := validDerivedMemory("memory-a", "A durable decision", "event-a", now)
	tests := []struct {
		name    string
		items   []DerivedMemory
		sources []MemorySourceRef
		mode    SourceInvalidationMode
		at      time.Time
	}{
		{name: "unknown mode", items: []DerivedMemory{item}, sources: []MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}}, mode: "guess", at: now},
		{name: "no sources", items: []DerivedMemory{item}, mode: SourceInvalidationErase},
		{name: "invalid source", items: []DerivedMemory{item}, sources: []MemorySourceRef{{Kind: MemorySourceSessionEvent, ID: "event-a"}}, mode: SourceInvalidationErase},
		{name: "missing unavailable timestamp", items: []DerivedMemory{item}, sources: []MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}}, mode: SourceInvalidationUnavailable},
		{name: "time moves backwards", items: []DerivedMemory{item}, sources: []MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}}, mode: SourceInvalidationUnavailable, at: now.Add(-time.Second)},
		{name: "duplicate memory id", items: []DerivedMemory{item, item}, sources: []MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}}, mode: SourceInvalidationErase},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := PlanDerivedMemorySourceInvalidation(tt.items, tt.sources, tt.mode, tt.at); err == nil {
				t.Fatal("invalid invalidation input unexpectedly succeeded")
			}
		})
	}
}

func TestPlanDerivedMemorySourceInvalidationRejectsCrossWorkspaceSupersession(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	parent := validDerivedMemory("memory-parent", "Parent", "event-parent", now)
	parent.WorkspaceID = "workspace-b"
	parent.Sources[0].WorkspaceID = "workspace-b"
	child := validDerivedMemory("memory-child", "Child", "event-child", now.Add(time.Minute))
	child.SupersedesIDs = []string{parent.ID}

	_, err := PlanDerivedMemorySourceInvalidation(
		[]DerivedMemory{parent, child},
		[]MemorySourceRef{{WorkspaceID: "workspace-b", Kind: MemorySourceSessionEvent, ID: "event-parent"}},
		SourceInvalidationErase,
		time.Time{},
	)
	if err == nil {
		t.Fatal("cross-workspace supersession unexpectedly succeeded")
	}
}

func TestPlanDerivedMemorySourceInvalidationRejectsSupersessionCycle(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	first := validDerivedMemory("memory-a", "First", "event-a", now)
	second := validDerivedMemory("memory-b", "Second", "event-b", now.Add(time.Minute))
	first.SupersedesIDs = []string{second.ID}
	second.SupersedesIDs = []string{first.ID}

	_, err := PlanDerivedMemorySourceInvalidation(
		[]DerivedMemory{first, second},
		[]MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-a"}},
		SourceInvalidationErase,
		time.Time{},
	)
	if err == nil {
		t.Fatal("cyclic supersession graph unexpectedly succeeded")
	}
}

func TestPlanDerivedMemorySourceInvalidationRejectsDanglingSupersessionParent(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	child := validDerivedMemory("memory-child", "Copied content", "event-child", now)
	child.SupersedesIDs = []string{"missing-parent"}

	for _, mode := range []SourceInvalidationMode{SourceInvalidationUnavailable, SourceInvalidationErase} {
		t.Run(string(mode), func(t *testing.T) {
			at := time.Time{}
			if mode == SourceInvalidationUnavailable {
				at = now.Add(time.Minute)
			}
			_, err := PlanDerivedMemorySourceInvalidation(
				[]DerivedMemory{child},
				[]MemorySourceRef{{WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: "event-child"}},
				mode,
				at,
			)
			if err == nil {
				t.Fatal("dangling supersession parent unexpectedly accepted")
			}
		})
	}
}
