package memory

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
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
	if err := validateConsolidationClaimCoverage(proposal, expectedSources, requiredContentLiterals); err != nil {
		return err
	}
	return nil
}

// validateConsolidationClaimCoverage checks the durable source-to-output map.
// A claim must be a verbatim span of the final content and reference only
// authoritative input sources. Every input source must support at least one
// claim, and protected literals must remain inside source-backed claim text.
// This verifies traceability assertions, not semantic entailment.
func validateConsolidationClaimCoverage(
	proposal DerivedMemory,
	expectedSources []MemorySourceRef,
	requiredLiterals []string,
) error {
	if len(proposal.Claims) == 0 {
		return errors.New("consolidation proposal requires source-backed claims")
	}
	authoritative := make(map[memorySourceIdentity]MemorySourceRef, len(expectedSources))
	for _, source := range expectedSources {
		key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
		authoritative[key] = source
	}
	usedSources := make(map[memorySourceIdentity]struct{}, len(expectedSources))
	claimIDs := make(map[string]struct{}, len(proposal.Claims))
	claimTexts := make([]string, 0, len(proposal.Claims))
	for _, claim := range proposal.Claims {
		if strings.TrimSpace(claim.ID) == "" || strings.TrimSpace(claim.Text) == "" || len(claim.Sources) == 0 {
			return errors.New("each consolidation claim requires an ID, text, and at least one source")
		}
		if _, exists := claimIDs[claim.ID]; exists {
			return fmt.Errorf("duplicate consolidation claim ID %q", claim.ID)
		}
		claimIDs[claim.ID] = struct{}{}
		if !strings.Contains(proposal.Content, claim.Text) {
			return fmt.Errorf("claim %q is not an exact span of final derived-memory content", claim.ID)
		}
		claimTexts = append(claimTexts, claim.Text)
		seenClaimSources := make(map[memorySourceIdentity]struct{}, len(claim.Sources))
		for _, source := range claim.Sources {
			key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
			authoritativeSource, ok := authoritative[key]
			if !ok || !authoritativeSource.ObservedAt.Equal(source.ObservedAt) {
				return fmt.Errorf("claim %q references a source outside the authoritative input union", claim.ID)
			}
			if _, duplicate := seenClaimSources[key]; duplicate {
				return fmt.Errorf("claim %q repeats source %q", claim.ID, source.ID)
			}
			seenClaimSources[key] = struct{}{}
			usedSources[key] = struct{}{}
		}
	}
	// Every non-whitespace byte of the final content must belong to at least
	// one source-backed claim. Checking only that claims are substrings would
	// allow unsupported model-generated text to be appended between them.
	covered := make([]bool, len(proposal.Content))
	for _, claimText := range claimTexts {
		for offset := 0; offset < len(proposal.Content); {
			relative := strings.Index(proposal.Content[offset:], claimText)
			if relative < 0 {
				break
			}
			start := offset + relative
			end := start + len(claimText)
			for i := start; i < end; i++ {
				covered[i] = true
			}
			offset = start + 1
		}
	}
	for offset, r := range proposal.Content {
		if unicode.IsSpace(r) {
			continue
		}
		for i := offset; i < offset+utf8.RuneLen(r); i++ {
			if !covered[i] {
				return errors.New("proposal content contains text outside source-backed claims")
			}
		}
	}
	for key, source := range authoritative {
		if _, used := usedSources[key]; !used {
			return fmt.Errorf("authoritative source %q has no supporting claim", source.ID)
		}
	}
	for _, literal := range requiredLiterals {
		if !containsAnySubstring(claimTexts, literal) {
			return fmt.Errorf("protected literal %q is not present in a source-backed claim", literal)
		}
	}
	return nil
}

func containsAnySubstring(values []string, needle string) bool {
	for _, value := range values {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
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
