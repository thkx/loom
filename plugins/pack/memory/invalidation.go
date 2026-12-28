package memory

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// SourceInvalidationMode distinguishes a source becoming unavailable from an
// explicit erasure request. They have intentionally different consequences:
// unavailability preserves content but marks its provenance incomplete; erasure
// requires deleting every derived revision that could contain the source's data.
type SourceInvalidationMode string

const (
	SourceInvalidationUnavailable SourceInvalidationMode = "unavailable"
	SourceInvalidationErase       SourceInvalidationMode = "erase"
)

// DerivedMemoryInvalidationPlan is a deterministic, side-effect-free plan.
// Successors are append-only revisions; EraseIDs are records that a persistence
// layer must delete transactionally, including superseding descendants.
type DerivedMemoryInvalidationPlan struct {
	Successors []DerivedMemory
	EraseIDs   []string
}

// PlanDerivedMemorySourceInvalidation plans the effect of losing source records.
// Source identity is workspace + kind + ID. The function never edits its inputs
// and never performs persistence or filesystem operations.
func PlanDerivedMemorySourceInvalidation(
	memories []DerivedMemory,
	invalidatedSources []MemorySourceRef,
	mode SourceInvalidationMode,
	at time.Time,
) (DerivedMemoryInvalidationPlan, error) {
	var plan DerivedMemoryInvalidationPlan
	if mode != SourceInvalidationUnavailable && mode != SourceInvalidationErase {
		return plan, fmt.Errorf("unsupported source invalidation mode %q", mode)
	}
	if len(invalidatedSources) == 0 {
		return plan, errors.New("at least one invalidated source is required")
	}
	if mode == SourceInvalidationUnavailable && at.IsZero() {
		return plan, errors.New("source unavailability requires an explicit timestamp")
	}

	invalidated := make(map[memorySourceIdentity]struct{}, len(invalidatedSources))
	for _, source := range invalidatedSources {
		if strings.TrimSpace(source.WorkspaceID) == "" || strings.TrimSpace(source.ID) == "" || !validMemorySourceKind(source.Kind) {
			return plan, errors.New("invalidated source must have workspace, supported kind, and ID")
		}
		key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
		invalidated[key] = struct{}{}
	}

	byID := make(map[string]DerivedMemory, len(memories))
	children := make(map[string][]string, len(memories))
	for _, item := range memories {
		if err := item.Validate(); err != nil {
			return plan, fmt.Errorf("validate derived memory %q: %w", item.ID, err)
		}
		if _, exists := byID[item.ID]; exists {
			return plan, fmt.Errorf("duplicate derived memory ID %q", item.ID)
		}
		byID[item.ID] = item
	}
	for _, item := range memories {
		for _, parentID := range item.SupersedesIDs {
			parent, exists := byID[parentID]
			if !exists {
				return plan, fmt.Errorf("derived memory %q supersedes missing memory %q", item.ID, parentID)
			}
			if parent.WorkspaceID != item.WorkspaceID {
				return plan, fmt.Errorf("derived memory %q supersedes memory %q from another workspace", item.ID, parentID)
			}
			children[parentID] = append(children[parentID], item.ID)
		}
	}
	if err := validateMemorySupersessionGraph(byID, children); err != nil {
		return plan, err
	}

	affected := make(map[string]struct{})
	queue := make([]string, 0)
	for _, item := range memories {
		for _, source := range item.Sources {
			key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
			if _, hit := invalidated[key]; hit {
				affected[item.ID] = struct{}{}
				queue = append(queue, item.ID)
				break
			}
		}
	}
	// Propagate through append-only supersession links. A later revision may
	// have copied source-derived content even if a legacy record no longer
	// repeats every source reference.
	for len(queue) > 0 {
		parentID := queue[0]
		queue = queue[1:]
		for _, childID := range children[parentID] {
			if _, seen := affected[childID]; seen {
				continue
			}
			affected[childID] = struct{}{}
			queue = append(queue, childID)
		}
	}
	if len(affected) == 0 {
		return plan, nil
	}

	if mode == SourceInvalidationErase {
		plan.EraseIDs = make([]string, 0, len(affected))
		for id := range affected {
			plan.EraseIDs = append(plan.EraseIDs, id)
		}
		sort.Strings(plan.EraseIDs)
		return plan, nil
	}

	// Only effective heads receive a successor. Historical parents remain
	// immutable; the new revision makes the current state explicit.
	for id := range affected {
		item, exists := byID[id]
		if !exists || len(children[id]) != 0 || item.Status == DerivedMemoryRetracted {
			continue
		}
		if at.Before(item.UpdatedAt) {
			return DerivedMemoryInvalidationPlan{}, fmt.Errorf("invalidation time precedes derived memory %q update", id)
		}
		if item.Status == DerivedMemoryProvenanceIncomplete {
			continue
		}
		successor := item
		successor.ID = item.ID + "-provenance-incomplete"
		if _, collision := byID[successor.ID]; collision {
			return DerivedMemoryInvalidationPlan{}, fmt.Errorf("generated invalidation ID %q already exists", successor.ID)
		}
		successor.Sources = append([]MemorySourceRef(nil), item.Sources...)
		successor.SupersedesIDs = []string{item.ID}
		successor.Revision = item.Revision + 1
		successor.Status = DerivedMemoryProvenanceIncomplete
		successor.CreatedAt = at
		successor.UpdatedAt = at
		plan.Successors = append(plan.Successors, successor)
	}
	sort.Slice(plan.Successors, func(i, j int) bool {
		return plan.Successors[i].SupersedesIDs[0] < plan.Successors[j].SupersedesIDs[0]
	})
	return plan, nil
}

func validateMemorySupersessionGraph(memories map[string]DerivedMemory, children map[string][]string) error {
	indegree := make(map[string]int, len(memories))
	for id := range memories {
		indegree[id] = 0
	}
	for id, item := range memories {
		for _, parentID := range item.SupersedesIDs {
			if _, exists := memories[parentID]; exists {
				indegree[id]++
			}
		}
	}
	queue := make([]string, 0, len(memories))
	for id, degree := range indegree {
		if degree == 0 {
			queue = append(queue, id)
		}
	}
	sort.Strings(queue)
	visited := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		visited++
		for _, childID := range children[id] {
			degree, exists := indegree[childID]
			if !exists {
				continue
			}
			degree--
			indegree[childID] = degree
			if degree == 0 {
				queue = append(queue, childID)
			}
		}
	}
	if visited != len(memories) {
		return errors.New("derived-memory supersession graph contains a cycle")
	}
	return nil
}
