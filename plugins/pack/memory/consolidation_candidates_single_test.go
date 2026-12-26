package memory

import "testing"

func TestGenerateConsolidationCandidatesValidatesSingleInput(t *testing.T) {
	inactive := candidateMemory("memory-a", "valid memory")
	inactive.Status = DerivedMemoryRetracted
	if _, err := GenerateConsolidationCandidates([]DerivedMemory{inactive}, DefaultConsolidationCandidateLimits()); err == nil {
		t.Fatal("single inactive record unexpectedly accepted")
	}

	malformed := candidateMemory("memory-b", string([]byte{0xff}))
	if _, err := GenerateConsolidationCandidates([]DerivedMemory{malformed}, DefaultConsolidationCandidateLimits()); err == nil {
		t.Fatal("single invalid UTF-8 record unexpectedly accepted")
	}
}
