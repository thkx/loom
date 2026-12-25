package memory

import (
	"reflect"
	"testing"
	"time"
)

func validProposalFixture(t *testing.T) ([]DerivedMemory, ConsolidationCandidate, ConsolidationEligibilityContext, DerivedMemory) {
	t.Helper()
	memories, candidates, policy := eligibilityFixture(t)
	left, right := memories[0], memories[1]
	mergedSources, err := mergeMemorySources(left.Sources, right.Sources)
	if err != nil {
		t.Fatalf("mergeMemorySources: %v", err)
	}
	proposal := DerivedMemory{
		ID: "memory-merged", WorkspaceID: left.WorkspaceID, Kind: left.Kind,
		Content: "Do not change PR #126; retain the exact source evidence.",
		Sources: mergedSources,
		Claims: []DerivedMemoryClaim{{
			ID: "claim-1", Text: "Do not change PR #126; retain the exact source evidence.",
			Sources: append([]MemorySourceRef(nil), mergedSources...),
		}},
		SupersedesIDs: []string{candidates[0].LeftID, candidates[0].RightID},
		Revision:      2, Status: DerivedMemoryActive,
		CreatedAt: left.UpdatedAt.Add(time.Minute), UpdatedAt: left.UpdatedAt.Add(time.Minute),
	}
	return memories, candidates[0], policy, proposal
}

func TestValidateConsolidationProposalAcceptsProtectedAppendOnlySuccessor(t *testing.T) {
	memories, candidate, policy, proposal := validProposalFixture(t)
	if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err != nil {
		t.Fatalf("ValidateConsolidationProposal: %v", err)
	}
}

func TestValidateConsolidationProposalRejectsDroppedProtectedLiterals(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "negation", content: "Change PR #126; retain the exact source evidence."},
		{name: "identifier", content: "Do not change PR #127; retain the exact source evidence."},
		{name: "number", content: "Do not change the project; retain the exact source evidence."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			memories, candidate, policy, proposal := validProposalFixture(t)
			proposal.Content = tt.content
			if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err == nil {
				t.Fatal("proposal dropping a protected literal unexpectedly accepted")
			}
		})
	}
}

func TestValidateConsolidationProposalRejectsProvenanceAndLineageChanges(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*DerivedMemory)
	}{
		{
			name: "missing source",
			mutate: func(proposal *DerivedMemory) {
				proposal.Sources = proposal.Sources[:1]
			},
		},
		{
			name: "changed source timestamp",
			mutate: func(proposal *DerivedMemory) {
				proposal.Sources[0].ObservedAt = proposal.Sources[0].ObservedAt.Add(time.Second)
			},
		},
		{
			name: "wrong parent",
			mutate: func(proposal *DerivedMemory) {
				proposal.SupersedesIDs = []string{"memory-a", "memory-other"}
			},
		},
		{
			name: "wrong revision",
			mutate: func(proposal *DerivedMemory) {
				proposal.Revision++
			},
		},
		{
			name: "not a new ID",
			mutate: func(proposal *DerivedMemory) {
				proposal.ID = "memory-a"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			memories, candidate, policy, proposal := validProposalFixture(t)
			tt.mutate(&proposal)
			if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err == nil {
				t.Fatal("invalid proposal unexpectedly accepted")
			}
		})
	}
}


func TestValidateConsolidationProposalAcceptsEquivalentClaimSourceTimestamp(t *testing.T) {
	memories, candidate, policy, proposal := validProposalFixture(t)
	original := proposal.Claims[0].Sources[0].ObservedAt
	proposal.Claims[0].Sources[0].ObservedAt = original.In(time.FixedZone("equivalent-offset", 3600))
	if !original.Equal(proposal.Claims[0].Sources[0].ObservedAt) {
		t.Fatal("test timestamps must represent the same instant")
	}
	if original == proposal.Claims[0].Sources[0].ObservedAt {
		t.Fatal("test timestamps must have distinct representations")
	}
	if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err != nil {
		t.Fatalf("equivalent claim source timestamp should be accepted: %v", err)
	}
}

func TestValidateConsolidationProposalRejectsIneligibleCandidate(t *testing.T) {
	memories, candidate, policy, proposal := validProposalFixture(t)
	policy.ProtectedMemoryIDs[candidate.LeftID] = struct{}{}
	if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err == nil {
		t.Fatal("proposal for protected memory unexpectedly accepted")
	}
}

func TestValidateConsolidationProposalDoesNotMutateInputs(t *testing.T) {
	memories, candidate, policy, proposal := validProposalFixture(t)
	before := append([]DerivedMemory(nil), memories...)
	if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(memories, before) {
		t.Fatal("proposal validation mutated input memories")
	}
}

func TestValidateConsolidationProposalRequiresCompleteClaimCoverage(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*DerivedMemory)
	}{
		{
			name:   "missing claim",
			mutate: func(proposal *DerivedMemory) { proposal.Claims = nil },
		},
		{
			name: "unsupported content outside claims",
			mutate: func(proposal *DerivedMemory) {
				proposal.Content += " The system supports arbitrary deletion."
			},
		},
		{
			name: "source omitted from all claims",
			mutate: func(proposal *DerivedMemory) {
				proposal.Claims[0].Sources = proposal.Claims[0].Sources[:1]
			},
		},
		{
			name: "invented source",
			mutate: func(proposal *DerivedMemory) {
				proposal.Claims[0].Sources[0].ID = "not-an-input-source"
			},
		},
		{
			name: "claim not in output",
			mutate: func(proposal *DerivedMemory) {
				proposal.Claims[0].Text = "A claim absent from the final content."
			},
		},
		{
			name: "protected literal outside claims",
			mutate: func(proposal *DerivedMemory) {
				proposal.Claims[0].Text = "retain the exact source evidence."
			},
		},
		{
			name: "duplicate claim ID",
			mutate: func(proposal *DerivedMemory) {
				proposal.Claims = append(proposal.Claims, proposal.Claims[0])
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			memories, candidate, policy, proposal := validProposalFixture(t)
			tt.mutate(&proposal)
			if err := ValidateConsolidationProposal(memories, candidate, policy, proposal); err == nil {
				t.Fatal("invalid source-to-claim coverage unexpectedly accepted")
			}
		})
	}
}
