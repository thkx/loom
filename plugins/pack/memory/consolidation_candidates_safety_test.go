package memory

import "testing"

func TestGenerateConsolidationCandidatesExcludesSupersededInputs(t *testing.T) {
	parent := candidateMemory("memory-parent", "SQLite local storage migration")
	child := candidateMemory("memory-child", "SQLite local storage migration")
	child.SupersedesIDs = []string{parent.ID}
	sibling := candidateMemory("memory-sibling", "SQLite local storage migration")

	got, err := GenerateConsolidationCandidates([]DerivedMemory{parent, child, sibling}, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	if len(got) != 1 || got[0].LeftID != "memory-child" || got[0].RightID != "memory-sibling" {
		t.Fatalf("superseded historical record was nominated: %+v", got)
	}
}

func TestGenerateConsolidationCandidatesRejectsInvalidUTF8(t *testing.T) {
	left := candidateMemory("memory-a", string([]byte{0xff, 'a'}))
	right := candidateMemory("memory-b", "shared meaningful terms")
	if _, err := GenerateConsolidationCandidates([]DerivedMemory{left, right}, DefaultConsolidationCandidateLimits()); err == nil {
		t.Fatal("invalid UTF-8 content unexpectedly accepted")
	}
}
