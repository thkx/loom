package memory

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMeasureDerivedMemoryBudgetCountsSerializedBytesAndProtectedRecords(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	first := validDerivedMemory("memory-1", "保留用户明确要求的约束", "event-1", now)
	second := validDerivedMemory("memory-2", "A verified reusable procedure", "event-2", now.Add(time.Minute))
	second.Status = DerivedMemoryRetracted
	memories := []DerivedMemory{first, second}

	var wantBytes int64
	for _, item := range memories {
		encoded, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		wantBytes += int64(len(encoded))
	}

	usage, err := MeasureDerivedMemoryBudget(
		"workspace-a",
		memories,
		map[string]struct{}{"memory-1": {}},
		DerivedMemoryBudgetLimits{MaxRecords: 1, MaxBytes: wantBytes - 1},
	)
	if err != nil {
		t.Fatalf("MeasureDerivedMemoryBudget: %v", err)
	}
	if usage.Records != 2 || usage.Bytes != wantBytes {
		t.Fatalf("total usage = (%d records, %d bytes), want (2, %d)", usage.Records, usage.Bytes, wantBytes)
	}
	if usage.ProtectedRecords != 1 {
		t.Fatalf("protected records = %d, want 1", usage.ProtectedRecords)
	}
	firstJSON, _ := json.Marshal(first)
	if usage.ProtectedBytes != int64(len(firstJSON)) {
		t.Fatalf("protected bytes = %d, want %d", usage.ProtectedBytes, len(firstJSON))
	}
	if !usage.OverRecordLimit || !usage.OverByteLimit {
		t.Fatalf("budget pressure not reported: %+v", usage)
	}
}

func TestMeasureDerivedMemoryBudgetDoesNotEvictOrMutate(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	item := validDerivedMemory("memory-1", "Keep this exact decision", "event-1", now)
	before := item

	usage, err := MeasureDerivedMemoryBudget("workspace-a", []DerivedMemory{item}, nil, DerivedMemoryBudgetLimits{MaxRecords: 1})
	if err != nil {
		t.Fatalf("MeasureDerivedMemoryBudget: %v", err)
	}
	if usage.OverRecordLimit || usage.OverByteLimit {
		t.Fatalf("usage unexpectedly over limit: %+v", usage)
	}
	if item.Content != before.Content || item.Status != before.Status || item.Sources[0] != before.Sources[0] {
		t.Fatal("budget measurement mutated the source memory")
	}
}

func TestMeasureDerivedMemoryBudgetRejectsInvalidScopeAndIdentity(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	first := validDerivedMemory("memory-1", "A decision", "event-1", now)
	otherWorkspace := validDerivedMemory("memory-2", "Another decision", "event-2", now)
	otherWorkspace.WorkspaceID = "workspace-b"
	otherWorkspace.Sources[0].WorkspaceID = "workspace-b"

	tests := []struct {
		name       string
		workspace  string
		memories   []DerivedMemory
		protected map[string]struct{}
		limits     DerivedMemoryBudgetLimits
	}{
		{name: "missing workspace", memories: []DerivedMemory{first}},
		{name: "cross workspace record", workspace: "workspace-a", memories: []DerivedMemory{otherWorkspace}},
		{name: "duplicate ID", workspace: "workspace-a", memories: []DerivedMemory{first, first}},
		{name: "unknown protected ID", workspace: "workspace-a", memories: []DerivedMemory{first}, protected: map[string]struct{}{"missing": {}}},
		{name: "negative record limit", workspace: "workspace-a", memories: []DerivedMemory{first}, limits: DerivedMemoryBudgetLimits{MaxRecords: -1}},
		{name: "negative byte limit", workspace: "workspace-a", memories: []DerivedMemory{first}, limits: DerivedMemoryBudgetLimits{MaxBytes: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := MeasureDerivedMemoryBudget(tt.workspace, tt.memories, tt.protected, tt.limits); err == nil {
				t.Fatal("invalid budget input unexpectedly succeeded")
			}
		})
	}
}
