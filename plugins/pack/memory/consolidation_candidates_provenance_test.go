package memory

import (
	"strings"
	"testing"
	"time"
)

func TestGenerateConsolidationCandidatesExposesSourceProvenance(t *testing.T) {
	left := candidateMemory("memory-a", "If budget pressure is measured, consolidate selectively.")
	right := candidateMemory("memory-b", "If budget pressure is measured, consolidate selectively.")
	got, err := GenerateConsolidationCandidates([]DerivedMemory{left, right}, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("candidate count = %d, want 1", len(got))
	}
	wantSource := "source:workspace-a:session_event:event-memory-a"
	wantObserved := "observed_at:" + left.Sources[0].ObservedAt.UTC().Format(time.RFC3339Nano)
	for _, want := range []string{wantSource, wantObserved, "if"} {
		found := false
		for _, literal := range got[0].ProtectedLiterals {
			if literal == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("protected provenance/condition %q missing from %v", want, got[0].ProtectedLiterals)
		}
	}
}

func TestMemoryProtectedLiteralsRetainConditionalLanguage(t *testing.T) {
	got := memoryProtectedLiterals("Only if the budget is measured, the operation may proceed.")
	for _, want := range []string{"only if", "may"} {
		found := false
		for _, literal := range got {
			if strings.TrimSpace(literal) == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("conditional literal %q missing from %v", want, got)
		}
	}
}
