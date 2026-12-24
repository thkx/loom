package memory

import (
	"testing"
	"time"
)

func eligibilityFixture(t *testing.T) ([]DerivedMemory, []ConsolidationCandidate, ConsolidationEligibilityContext) {
	t.Helper()
	left := candidateMemory("memory-a", "Do not change PR #126; retain the exact source evidence.")
	right := candidateMemory("memory-b", "Do not change PR #126; retain the exact source evidence.")
	memories := []DerivedMemory{left, right}
	candidates, err := GenerateConsolidationCandidates(memories, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	policy := ConsolidationEligibilityContext{
		Limits: DefaultConsolidationCandidateLimits(),
		PolicySnapshotComplete: true,
		CurrentHeadIDs: map[string]struct{}{
			left.ID: {}, right.ID: {},
		},
		AvailableSources: []MemorySourceRef{
			left.Sources[0], right.Sources[0],
		},
		ProtectedMemoryIDs:  map[string]struct{}{},
		UnresolvedMemoryIDs: map[string]struct{}{},
	}
	return memories, candidates, policy
}

func TestScreenConsolidationCandidatesAllowsOnlyReviewEligibleExactPair(t *testing.T) {
	memories, candidates, policy := eligibilityFixture(t)
	got, err := ScreenConsolidationCandidates(memories, candidates, policy)
	if err != nil {
		t.Fatalf("ScreenConsolidationCandidates: %v", err)
	}
	if len(got) != 1 || !got[0].Eligible || len(got[0].RejectionReasons) != 0 {
		t.Fatalf("expected one eligible-for-review result, got %+v", got)
	}
	if len(got[0].RequiredProtectedLiterals) == 0 {
		t.Fatal("critical literals and provenance must be carried to the decision stage")
	}
}

func TestScreenConsolidationCandidatesFailsClosedOnPolicyAndProvenanceGaps(t *testing.T) {
	tests := []struct {
		name   string
		mutate func([]DerivedMemory, *ConsolidationEligibilityContext)
		want   ConsolidationRejectionReason
	}{
		{
			name: "not current head",
			mutate: func(_ []DerivedMemory, policy *ConsolidationEligibilityContext) {
				delete(policy.CurrentHeadIDs, "memory-b")
			},
			want: ConsolidationRejectNotCurrentHead,
		},
		{
			name: "protected",
			mutate: func(_ []DerivedMemory, policy *ConsolidationEligibilityContext) {
				policy.ProtectedMemoryIDs["memory-a"] = struct{}{}
			},
			want: ConsolidationRejectProtected,
		},
		{
			name: "unresolved correction",
			mutate: func(_ []DerivedMemory, policy *ConsolidationEligibilityContext) {
				policy.UnresolvedMemoryIDs["memory-b"] = struct{}{}
			},
			want: ConsolidationRejectUnresolvedConflict,
		},
		{
			name: "source unavailable",
			mutate: func(_ []DerivedMemory, policy *ConsolidationEligibilityContext) {
				policy.AvailableSources = policy.AvailableSources[:1]
			},
			want: ConsolidationRejectUnavailableProvenance,
		},
		{
			name: "source timestamp mismatch",
			mutate: func(_ []DerivedMemory, policy *ConsolidationEligibilityContext) {
				policy.AvailableSources[1].ObservedAt = policy.AvailableSources[1].ObservedAt.Add(time.Minute)
			},
			want: ConsolidationRejectSourceTimestampConflict,
		},
		{
			name: "inactive",
			mutate: func(memories []DerivedMemory, _ *ConsolidationEligibilityContext) {
				memories[0].Status = DerivedMemoryRetracted
			},
			want: ConsolidationRejectInactive,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			memories, candidates, policy := eligibilityFixture(t)
			tt.mutate(memories, &policy)
			got, err := ScreenConsolidationCandidates(memories, candidates, policy)
			if err != nil {
				t.Fatalf("ScreenConsolidationCandidates: %v", err)
			}
			if len(got) != 1 || got[0].Eligible {
				t.Fatalf("candidate unexpectedly eligible: %+v", got)
			}
			found := false
			for _, reason := range got[0].RejectionReasons {
				if reason == tt.want {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("rejection reasons %v do not include %q", got[0].RejectionReasons, tt.want)
			}
		})
	}
}

func TestScreenConsolidationCandidatesRejectsIncompletePolicySnapshot(t *testing.T) {
	memories, candidates, policy := eligibilityFixture(t)
	policy.PolicySnapshotComplete = false
	if _, err := ScreenConsolidationCandidates(memories, candidates, policy); err == nil {
		t.Fatal("incomplete policy snapshot unexpectedly accepted")
	}
}

func TestScreenConsolidationCandidatesRejectsForgedCandidateEvidence(t *testing.T) {
	memories, candidates, policy := eligibilityFixture(t)
	candidates[0].ProtectedLiterals = nil
	if _, err := ScreenConsolidationCandidates(memories, candidates, policy); err == nil {
		t.Fatal("candidate omitting protected literals unexpectedly accepted")
	}

	_, candidates, policy = eligibilityFixture(t)
	candidates[0].ExactContentMatch = false
	if _, err := ScreenConsolidationCandidates(memories, candidates, policy); err == nil {
		t.Fatal("forged exact-match flag unexpectedly accepted")
	}
}
