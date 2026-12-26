package memory

import (
	"fmt"
	"sort"
	"time"
)

// ConsolidationEligibilityContext is an authoritative policy snapshot supplied by
// the caller. CurrentHeadIDs must come from the complete workspace lineage, not
// only the candidate batch. AvailableSources must come from source storage. The
// protected/unresolved sets must include all known pins and unresolved corrections
// or conflicts. An incomplete snapshot fails closed.
type ConsolidationEligibilityContext struct {
	Limits                 ConsolidationCandidateLimits
	PolicySnapshotComplete bool
	CurrentHeadIDs         map[string]struct{}
	AvailableSources       []MemorySourceRef
	ProtectedMemoryIDs     map[string]struct{}
	UnresolvedMemoryIDs    map[string]struct{}
}

type ConsolidationRejectionReason string

const (
	ConsolidationRejectNotCurrentHead          ConsolidationRejectionReason = "not_current_head"
	ConsolidationRejectInactive                ConsolidationRejectionReason = "inactive_memory"
	ConsolidationRejectProtected               ConsolidationRejectionReason = "protected_memory"
	ConsolidationRejectUnresolvedConflict      ConsolidationRejectionReason = "unresolved_correction_or_conflict"
	ConsolidationRejectUnavailableProvenance   ConsolidationRejectionReason = "unavailable_provenance"
	ConsolidationRejectSourceTimestampConflict ConsolidationRejectionReason = "source_timestamp_conflict"
)

type ConsolidationEligibility struct {
	Candidate                 ConsolidationCandidate
	Eligible                  bool
	RejectionReasons          []ConsolidationRejectionReason
	RequiredProtectedLiterals []string
}

// ScreenConsolidationCandidates determines whether nominated pairs may proceed
// to a separate decision/proposal stage. Eligible means "eligible for review",
// never "safe to merge". It does not perform persistence or modify memory.
//
// The function requires a complete caller-provided policy snapshot because the
// current DerivedMemory schema does not itself encode user pins or unresolved
// correction/conflict state. Missing policy knowledge is not treated as approval.
func ScreenConsolidationCandidates(
	memories []DerivedMemory,
	candidates []ConsolidationCandidate,
	policy ConsolidationEligibilityContext,
) ([]ConsolidationEligibility, error) {
	if !policy.PolicySnapshotComplete {
		return nil, fmt.Errorf("%w: complete policy snapshot is required", errInvalidCandidateInput)
	}
	nominated, err := GenerateConsolidationCandidates(memories, policy.Limits)
	if err != nil {
		return nil, fmt.Errorf("validate bounded screening input: %w", err)
	}
	nominatedPairs := make(map[[2]string]struct{}, len(nominated))
	for _, item := range nominated {
		nominatedPairs[[2]string{item.LeftID, item.RightID}] = struct{}{}
	}

	byID := make(map[string]DerivedMemory, len(memories))
	workspace := ""
	for _, item := range memories {
		if err := item.Validate(); err != nil {
			return nil, fmt.Errorf("%w: memory %q: %v", errInvalidCandidateInput, item.ID, err)
		}
		if workspace == "" {
			workspace = item.WorkspaceID
		} else if item.WorkspaceID != workspace {
			return nil, fmt.Errorf("%w: screening input crosses workspace boundaries", errInvalidCandidateInput)
		}
		if _, exists := byID[item.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate memory ID %q", errInvalidCandidateInput, item.ID)
		}
		byID[item.ID] = item
	}

	available := make(map[memorySourceIdentity]time.Time, len(policy.AvailableSources))
	for _, source := range policy.AvailableSources {
		if source.WorkspaceID != workspace || source.ID == "" || !validMemorySourceKind(source.Kind) {
			return nil, fmt.Errorf("%w: invalid or cross-workspace available source", errInvalidCandidateInput)
		}
		key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
		if prior, exists := available[key]; exists {
			if !prior.IsZero() && !source.ObservedAt.IsZero() && !prior.Equal(source.ObservedAt) {
				return nil, fmt.Errorf("%w: available source has conflicting timestamps", errInvalidCandidateInput)
			}
			if prior.IsZero() && !source.ObservedAt.IsZero() {
				available[key] = source.ObservedAt
			}
			continue
		}
		available[key] = source.ObservedAt
	}

	seenPairs := make(map[[2]string]struct{}, len(candidates))
	results := make([]ConsolidationEligibility, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.LeftID == "" || candidate.RightID == "" || candidate.LeftID >= candidate.RightID {
			return nil, fmt.Errorf("%w: candidate IDs must be distinct and stably ordered", errInvalidCandidateInput)
		}
		pair := [2]string{candidate.LeftID, candidate.RightID}
		if _, exists := seenPairs[pair]; exists {
			return nil, fmt.Errorf("%w: duplicate candidate pair %q/%q", errInvalidCandidateInput, pair[0], pair[1])
		}
		seenPairs[pair] = struct{}{}
		if _, nominated := nominatedPairs[pair]; !nominated {
			return nil, fmt.Errorf("%w: candidate pair was not produced by bounded nomination", errInvalidCandidateInput)
		}
		left, leftOK := byID[candidate.LeftID]
		right, rightOK := byID[candidate.RightID]
		if !leftOK || !rightOK {
			return nil, fmt.Errorf("%w: candidate references an unknown memory", errInvalidCandidateInput)
		}
		if left.WorkspaceID != right.WorkspaceID || left.Kind != right.Kind {
			return nil, fmt.Errorf("%w: candidate crosses workspace or memory-kind boundary", errInvalidCandidateInput)
		}
		exact := left.Content == right.Content
		if candidate.ExactContentMatch != exact {
			return nil, fmt.Errorf("%w: candidate exact-match flag does not match source records", errInvalidCandidateInput)
		}
		shared := intersectSortedFeatures(memoryLexicalFeatures(left.Content), memoryLexicalFeatures(right.Content))
		if !exact && len(shared) < 2 {
			return nil, fmt.Errorf("%w: candidate has insufficient lexical evidence", errInvalidCandidateInput)
		}
		if !sameStrings(candidate.SharedFeatures, shared) {
			return nil, fmt.Errorf("%w: candidate feature evidence does not match source records", errInvalidCandidateInput)
		}

		required := consolidationProtectedLiterals(left, right)
		if !containsAllStrings(candidate.ProtectedLiterals, required) {
			return nil, fmt.Errorf("%w: candidate omitted protected source details", errInvalidCandidateInput)
		}
		result := ConsolidationEligibility{
			Candidate: candidate, Eligible: true,
			RequiredProtectedLiterals: required,
		}
		reject := func(reason ConsolidationRejectionReason) {
			result.Eligible = false
			result.RejectionReasons = append(result.RejectionReasons, reason)
		}

		for _, item := range []DerivedMemory{left, right} {
			if _, current := policy.CurrentHeadIDs[item.ID]; !current {
				reject(ConsolidationRejectNotCurrentHead)
			}
			if item.Status != DerivedMemoryActive {
				reject(ConsolidationRejectInactive)
			}
			if _, pinned := policy.ProtectedMemoryIDs[item.ID]; pinned {
				reject(ConsolidationRejectProtected)
			}
			if _, unresolved := policy.UnresolvedMemoryIDs[item.ID]; unresolved {
				reject(ConsolidationRejectUnresolvedConflict)
			}
			for _, source := range item.Sources {
				key := memorySourceIdentity{kind: source.Kind, workspaceID: source.WorkspaceID, id: source.ID}
				observedAt, ok := available[key]
				if !ok {
					reject(ConsolidationRejectUnavailableProvenance)
					continue
				}
				if !observedAt.IsZero() && !source.ObservedAt.IsZero() && !observedAt.Equal(source.ObservedAt) {
					reject(ConsolidationRejectSourceTimestampConflict)
				}
			}
		}
		if _, err := mergeMemorySources(left.Sources, right.Sources); err != nil {
			reject(ConsolidationRejectSourceTimestampConflict)
		}
		result.RejectionReasons = uniqueRejectionReasons(result.RejectionReasons)
		results = append(results, result)
	}
	return results, nil
}

func consolidationProtectedLiterals(left, right DerivedMemory) []string {
	values := append(memoryProtectedLiterals(left.Content), memoryProtectedLiterals(right.Content)...)
	for _, item := range []DerivedMemory{left, right} {
		for _, source := range item.Sources {
			values = append(values, "source:"+source.WorkspaceID+":"+string(source.Kind)+":"+source.ID)
			if !source.ObservedAt.IsZero() {
				values = append(values, "observed_at:"+source.ObservedAt.UTC().Format(time.RFC3339Nano))
			}
		}
	}
	return uniqueSorted(values)
}

func containsAllStrings(values, required []string) bool {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	for _, value := range required {
		if _, ok := set[value]; !ok {
			return false
		}
	}
	return true
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func uniqueRejectionReasons(values []ConsolidationRejectionReason) []ConsolidationRejectionReason {
	set := make(map[ConsolidationRejectionReason]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	out := make([]ConsolidationRejectionReason, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
