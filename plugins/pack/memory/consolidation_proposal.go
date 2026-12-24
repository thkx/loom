package memory

import (
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"
)

// ValidateConsolidationProposal verifies a proposed semantic consolidation against
// a freshly screened candidate and the authoritative input records. It is a pure
// validation step: it never persists, mutates, or applies the proposal.
//
// The proposal must preserve every protected content literal and the exact union
// of authoritative source references. It must append a new revision superseding
// precisely the two reviewed current heads. Passing validation is not persistence
// approval; callers must still apply the result transactionally and re-check that
// the inputs remain current at commit time.
func ValidateConsolidationProposal(
	memories []DerivedMemory,
	candidate ConsolidationCandidate,
	policy ConsolidationEligibilityContext,
	proposal DerivedMemory,
) error {
	screened, err := ScreenConsolidationCandidates(memories, []ConsolidationCandidate{candidate}, policy)
	if err != nil {
		return fmt.Errorf("screen consolidation candidate: %w", err)
	}
	if len(screened) != 1 || !screened[0].Eligible {
		return errors.New("consolidation proposal requires an eligible-for-review candidate")
	}

	byID := make(map[string]DerivedMemory, len(memories))
	for _, item := range memories {
		byID[item.ID] = item
	}
	left, leftOK := byID[candidate.LeftID]
	right, rightOK := byID[candidate.RightID]
	if !leftOK || !rightOK {
		return errors.New("consolidation proposal references missing input memories")
	}
	if err := proposal.Validate(); err != nil {
		return fmt.Errorf("validate proposed derived memory: %w", err)
	}
	if !utf8.ValidString(proposal.Content) {
		return errors.New("proposed content is not valid UTF-8")
	}
	if proposal.ID == left.ID || proposal.ID == right.ID {
		return errors.New("proposal must use a new derived-memory ID")
	}
	if proposal.WorkspaceID != left.WorkspaceID || proposal.WorkspaceID != right.WorkspaceID ||
		proposal.Kind != left.Kind || proposal.Kind != right.Kind {
		return errors.New("proposal must preserve the input workspace and memory kind")
	}
	if proposal.Status != DerivedMemoryActive {
		return errors.New("proposal must create an active successor")
	}
	if !sameStrings(proposal.SupersedesIDs, []string{candidate.LeftID, candidate.RightID}) {
		return errors.New("proposal must supersede exactly the reviewed input heads")
	}
	maxRevision := left.Revision
	if right.Revision > maxRevision {
		maxRevision = right.Revision
	}
	if proposal.Revision != maxRevision+1 {
		return fmt.Errorf("proposal revision must be %d, got %d", maxRevision+1, proposal.Revision)
	}
	if proposal.CreatedAt.Before(left.UpdatedAt) || proposal.CreatedAt.Before(right.UpdatedAt) {
		return errors.New("proposal creation time must not precede either input update")
	}

	expectedSources, err := mergeMemorySources(left.Sources, right.Sources)
	if err != nil {
		return fmt.Errorf("merge authoritative input provenance: %w", err)
	}
	if !sameMemorySources(proposal.Sources, expectedSources) {
		return errors.New("proposal must preserve the exact union of authoritative source references")
	}

	requiredContentLiterals := make([]string, 0, len(screened[0].RequiredProtectedLiterals))
	for _, literal := range screened[0].RequiredProtectedLiterals {
		if len(literal) >= len("source:") && literal[:len("source:")] == "source:" {
			continue
		}
		if len(literal) >= len("observed_at:") && literal[:len("observed_at:")] == "observed_at:" {
			continue
		}
		requiredContentLiterals = append(requiredContentLiterals, literal)
	}
	preserved := memoryProtectedLiterals(proposal.Content)
	if !containsAllStrings(preserved, requiredContentLiterals) {
		missing := make([]string, 0)
		preservedSet := make(map[string]struct{}, len(preserved))
		for _, value := range preserved {
			preservedSet[value] = struct{}{}
		}
		for _, value := range requiredContentLiterals {
			if _, ok := preservedSet[value]; !ok {
				missing = append(missing, value)
			}
		}
		sort.Strings(missing)
		return fmt.Errorf("proposal dropped protected content literals: %v", missing)
	}
	return nil
}

func sameMemorySources(left, right []MemorySourceRef) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i].WorkspaceID != right[i].WorkspaceID ||
			left[i].Kind != right[i].Kind ||
			left[i].ID != right[i].ID ||
			!left[i].ObservedAt.Equal(right[i].ObservedAt) {
			return false
		}
	}
	return true
}
