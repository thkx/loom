package memory

import (
	"reflect"
	"testing"
	"time"
)

func validDerivedMemory(id, content, sourceID string, updated time.Time) DerivedMemory {
	return DerivedMemory{
		ID: id, WorkspaceID: "workspace-a", Kind: MemoryKindDecision, Content: content,
		Sources: []MemorySourceRef{{
			WorkspaceID: "workspace-a", Kind: MemorySourceSessionEvent, ID: sourceID,
			ObservedAt: updated.Add(-time.Hour),
		}},
		Revision: 1, Status: DerivedMemoryActive, CreatedAt: updated.Add(-time.Minute), UpdatedAt: updated,
	}
}

func TestDerivedMemoryValidateRequiresWorkspaceBoundSourceLineage(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	valid := validDerivedMemory("memory-1", "decision: use SQLite", "event-1", now)
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid derived memory rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*DerivedMemory)
	}{
		{name: "missing workspace", mutate: func(m *DerivedMemory) { m.WorkspaceID = " " }},
		{name: "missing content", mutate: func(m *DerivedMemory) { m.Content = " " }},
		{name: "unknown memory kind", mutate: func(m *DerivedMemory) { m.Kind = "conversation_dump" }},
		{name: "no source", mutate: func(m *DerivedMemory) { m.Sources = nil }},
		{name: "cross-workspace source", mutate: func(m *DerivedMemory) { m.Sources[0].WorkspaceID = "workspace-b" }},
		{name: "unknown source kind", mutate: func(m *DerivedMemory) { m.Sources[0].Kind = "model_summary" }},
		{name: "duplicate source", mutate: func(m *DerivedMemory) { m.Sources = append(m.Sources, m.Sources[0]) }},
		{name: "invalid revision", mutate: func(m *DerivedMemory) { m.Revision = 0 }},
		{name: "invalid timestamps", mutate: func(m *DerivedMemory) { m.UpdatedAt = m.CreatedAt.Add(-time.Second) }},
		{name: "self supersession", mutate: func(m *DerivedMemory) { m.SupersedesIDs = []string{m.ID} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := valid
			candidate.Sources = append([]MemorySourceRef(nil), valid.Sources...)
			tt.mutate(&candidate)
			if err := candidate.Validate(); err == nil {
				t.Fatal("invalid derived memory unexpectedly validated")
			}
		})
	}
}

func TestMergeExactDuplicatesCreatesAppendOnlyRevision(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	left := validDerivedMemory("memory-a", "Use SQLite for the single-user local store; keep migration reversible.", "event-a", now)
	right := validDerivedMemory("memory-b", "Use SQLite for the single-user local store; keep migration reversible.", "event-b", now.Add(time.Minute))
	right.Revision = 2
	right.Sources = append(right.Sources, MemorySourceRef{
		WorkspaceID: "workspace-a", Kind: MemorySourceArtifact, ID: "artifact-plan",
		ObservedAt: now.Add(-24 * time.Hour),
	})
	leftBefore := left
	rightBefore := right
	mergedAt := now.Add(2 * time.Minute)

	merged, err := MergeExactDuplicates(left, right, "memory-merged", mergedAt)
	if err != nil {
		t.Fatalf("MergeExactDuplicates: %v", err)
	}
	if err := merged.Validate(); err != nil {
		t.Fatalf("merged memory is invalid: %v", err)
	}
	if merged.ID != "memory-merged" || merged.Revision != 3 || merged.Status != DerivedMemoryActive {
		t.Fatalf("unexpected merged identity/revision/status: %+v", merged)
	}
	if merged.Content != left.Content {
		t.Fatalf("exact content changed during deduplication: %q", merged.Content)
	}
	if !reflect.DeepEqual(merged.SupersedesIDs, []string{"memory-a", "memory-b"}) {
		t.Fatalf("supersession lineage = %v", merged.SupersedesIDs)
	}
	if len(merged.Sources) != 3 {
		t.Fatalf("source lineage count = %d, want 3: %+v", len(merged.Sources), merged.Sources)
	}
	if !reflect.DeepEqual(left, leftBefore) || !reflect.DeepEqual(right, rightBefore) {
		t.Fatal("consolidation mutated an input record")
	}
}

func TestMergeExactDuplicatesDoesNotCountCopiedSourceAsIndependentEvidence(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	left := validDerivedMemory("memory-a", "A durable decision", "same-event", now)
	right := validDerivedMemory("memory-b", "A durable decision", "same-event", now.Add(time.Minute))
	right.Sources[0].ObservedAt = left.Sources[0].ObservedAt
	merged, err := MergeExactDuplicates(left, right, "memory-merged", now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("MergeExactDuplicates: %v", err)
	}
	if len(merged.Sources) != 1 {
		t.Fatalf("copied source must remain one evidence lineage, got %d", len(merged.Sources))
	}
}

func TestMergeExactDuplicatesRejectsUnsafeMerges(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	base := validDerivedMemory("memory-a", "exact statement", "event-a", now)
	tests := []struct {
		name     string
		left     DerivedMemory
		right    DerivedMemory
		mergedID string
		mergedAt time.Time
	}{
		{name: "different workspace", left: base, right: func() DerivedMemory {
			m := validDerivedMemory("memory-b", base.Content, "event-b", now)
			m.WorkspaceID = "workspace-b"
			m.Sources[0].WorkspaceID = "workspace-b"
			return m
		}(), mergedID: "memory-c", mergedAt: now.Add(time.Minute)},
		{name: "different type", left: base, right: func() DerivedMemory {
			m := validDerivedMemory("memory-b", base.Content, "event-b", now)
			m.Kind = MemoryKindConstraint
			return m
		}(), mergedID: "memory-c", mergedAt: now.Add(time.Minute)},
		{name: "different content", left: base, right: validDerivedMemory("memory-b", "similar but not identical", "event-b", now), mergedID: "memory-c", mergedAt: now.Add(time.Minute)},
		{name: "same id", left: base, right: base, mergedID: "memory-c", mergedAt: now.Add(time.Minute)},
		{name: "reused output id", left: base, right: validDerivedMemory("memory-b", base.Content, "event-b", now), mergedID: "memory-a", mergedAt: now.Add(time.Minute)},
		{name: "retracted input", left: func() DerivedMemory { m := base; m.Status = DerivedMemoryRetracted; return m }(), right: validDerivedMemory("memory-b", base.Content, "event-b", now), mergedID: "memory-c", mergedAt: now.Add(time.Minute)},
		{name: "time moves backwards", left: base, right: validDerivedMemory("memory-b", base.Content, "event-b", now.Add(time.Minute)), mergedID: "memory-c", mergedAt: now.Add(30 * time.Second)},
		{name: "missing consolidation time", left: base, right: validDerivedMemory("memory-b", base.Content, "event-b", now), mergedID: "memory-c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := MergeExactDuplicates(tt.left, tt.right, tt.mergedID, tt.mergedAt); err == nil {
				t.Fatal("unsafe merge unexpectedly succeeded")
			}
		})
	}
}

func TestMergeExactDuplicatesRejectsConflictingTimestampForSameSource(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	left := validDerivedMemory("memory-a", "same exact content", "shared-event", now)
	right := validDerivedMemory("memory-b", "same exact content", "shared-event", now)
	right.Sources[0].ObservedAt = right.Sources[0].ObservedAt.Add(time.Second)
	if _, err := MergeExactDuplicates(left, right, "memory-c", now.Add(time.Minute)); err == nil {
		t.Fatal("same immutable source with conflicting timestamps must not merge")
	}
}

func TestMergeExactDuplicatesPreservesCriticalLiteralsVerbatim(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	content := "PR #126 @ 31cd01107687431ec9faf16b415bc1463fd31404; budget $60,000; URL https://example.invalid/a?x=1&y=2; approval is required."
	left := validDerivedMemory("memory-a", content, "event-a", now)
	right := validDerivedMemory("memory-b", content, "event-b", now)
	merged, err := MergeExactDuplicates(left, right, "memory-c", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("MergeExactDuplicates: %v", err)
	}
	if merged.Content != content {
		t.Fatalf("critical literals changed: got %q want %q", merged.Content, content)
	}
}


func TestDerivedMemoryValidateChecksPersistedClaimSourceMapping(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	base := validDerivedMemory("memory-merged", "Keep PR #126 unchanged.", "event-a", now)
	base.Sources = append(base.Sources, MemorySourceRef{
		WorkspaceID: "workspace-a", Kind: MemorySourceArtifact, ID: "artifact-a",
		ObservedAt: now.Add(-2 * time.Hour),
	})
	base.Claims = []DerivedMemoryClaim{{
		ID: "claim-1", Text: "Keep PR #126 unchanged.",
		Sources: append([]MemorySourceRef(nil), base.Sources...),
	}}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid claim provenance rejected: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*DerivedMemory)
	}{
		{name: "source timestamp changed", mutate: func(m *DerivedMemory) {
			m.Claims[0].Sources[0].ObservedAt = m.Claims[0].Sources[0].ObservedAt.Add(time.Second)
		}},
		{name: "claim source outside source set", mutate: func(m *DerivedMemory) {
			m.Claims[0].Sources[0].ID = "invented-event"
		}},
		{name: "not all sources covered", mutate: func(m *DerivedMemory) {
			m.Claims[0].Sources = m.Claims[0].Sources[:1]
		}},
		{name: "claim text absent from content", mutate: func(m *DerivedMemory) {
			m.Claims[0].Text = "Not in final memory"
		}},
		{name: "duplicate claim ID", mutate: func(m *DerivedMemory) {
			m.Claims = append(m.Claims, m.Claims[0])
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := base
			candidate.Sources = append([]MemorySourceRef(nil), base.Sources...)
			candidate.Claims = append([]DerivedMemoryClaim(nil), base.Claims...)
			candidate.Claims[0].Sources = append([]MemorySourceRef(nil), base.Claims[0].Sources...)
			tt.mutate(&candidate)
			if err := candidate.Validate(); err == nil {
				t.Fatal("invalid persisted claim provenance unexpectedly validated")
			}
		})
	}
}
