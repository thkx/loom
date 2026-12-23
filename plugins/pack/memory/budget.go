package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// DerivedMemoryBudgetLimits bounds the stored derived-memory projection for one
// workspace. A zero limit means "not configured"; it does not mean zero capacity.
// Prompt-token budgets are intentionally separate and must use measured model usage.
type DerivedMemoryBudgetLimits struct {
	MaxRecords int
	MaxBytes   int64
}

// DerivedMemoryBudgetUsage reports exact serialized bytes, not rune counts or
// estimated tokens. Protected entries are included in total usage and identified
// separately; this function never evicts or mutates memory.
type DerivedMemoryBudgetUsage struct {
	WorkspaceID      string
	Records          int
	Bytes            int64
	ProtectedRecords int
	ProtectedBytes   int64
	OverRecordLimit  bool
	OverByteLimit    bool
}

// MeasureDerivedMemoryBudget measures a single workspace's retained derived
// records. All statuses count because superseded/retracted records still consume
// storage while their audit history is retained. Protected IDs are supplied by
// policy (for example, explicit user pins and safety/authorization constraints).
func MeasureDerivedMemoryBudget(
	workspaceID string,
	memories []DerivedMemory,
	protectedIDs map[string]struct{},
	limits DerivedMemoryBudgetLimits,
) (DerivedMemoryBudgetUsage, error) {
	usage := DerivedMemoryBudgetUsage{WorkspaceID: workspaceID}
	if strings.TrimSpace(workspaceID) == "" {
		return usage, errors.New("workspace ID is required for derived-memory budget accounting")
	}
	if limits.MaxRecords < 0 || limits.MaxBytes < 0 {
		return usage, errors.New("derived-memory budget limits cannot be negative")
	}

	seen := make(map[string]struct{}, len(memories))
	for _, item := range memories {
		if err := item.Validate(); err != nil {
			return DerivedMemoryBudgetUsage{}, fmt.Errorf("validate derived memory %q: %w", item.ID, err)
		}
		if item.WorkspaceID != workspaceID {
			return DerivedMemoryBudgetUsage{}, fmt.Errorf("derived memory %q belongs to workspace %q, not %q", item.ID, item.WorkspaceID, workspaceID)
		}
		if _, exists := seen[item.ID]; exists {
			return DerivedMemoryBudgetUsage{}, fmt.Errorf("duplicate derived memory ID %q in budget input", item.ID)
		}
		seen[item.ID] = struct{}{}

		encoded, err := json.Marshal(item)
		if err != nil {
			return DerivedMemoryBudgetUsage{}, fmt.Errorf("serialize derived memory %q for budget accounting: %w", item.ID, err)
		}
		size := int64(len(encoded))
		if size > math.MaxInt64-usage.Bytes {
			return DerivedMemoryBudgetUsage{}, errors.New("derived-memory byte usage overflows int64")
		}
		usage.Records++
		usage.Bytes += size
		if _, protected := protectedIDs[item.ID]; protected {
			usage.ProtectedRecords++
			if size > math.MaxInt64-usage.ProtectedBytes {
				return DerivedMemoryBudgetUsage{}, errors.New("protected derived-memory byte usage overflows int64")
			}
			usage.ProtectedBytes += size
		}
	}

	protectedKeys := make([]string, 0, len(protectedIDs))
	for id := range protectedIDs {
		protectedKeys = append(protectedKeys, id)
	}
	sort.Strings(protectedKeys)
	for _, id := range protectedKeys {
		if _, exists := seen[id]; !exists {
			return DerivedMemoryBudgetUsage{}, fmt.Errorf("protected derived memory %q is not present in the measured workspace", id)
		}
	}

	usage.OverRecordLimit = limits.MaxRecords > 0 && usage.Records > limits.MaxRecords
	usage.OverByteLimit = limits.MaxBytes > 0 && usage.Bytes > limits.MaxBytes
	return usage, nil
}
