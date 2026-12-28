package memory

import "testing"

func TestMemoryProtectedLiteralsAvoidEnglishSubstringFalsePositives(t *testing.T) {
	got := memoryProtectedLiterals("Another policy should be considered.")
	for _, literal := range got {
		if literal == "no" {
			t.Fatalf("false negation literal detected in ordinary word: %v", got)
		}
	}
}
