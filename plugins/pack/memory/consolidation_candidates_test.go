package memory

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func candidateMemory(id, content string) DerivedMemory {
	return validDerivedMemory(id, content, "event-"+id, time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
}

func TestGenerateConsolidationCandidatesUsesBoundedLexicalEvidence(t *testing.T) {
	memories := []DerivedMemory{
		candidateMemory("memory-b", "Use SQLite local storage with reversible migration policy."),
		candidateMemory("memory-a", "SQLite local storage should use reversible migration policy."),
	}
	got, err := GenerateConsolidationCandidates(memories, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("candidate count = %d, want 1", len(got))
	}
	if got[0].LeftID != "memory-a" || got[0].RightID != "memory-b" {
		t.Fatalf("candidate IDs are not stable: %+v", got[0])
	}
	if got[0].ExactContentMatch || len(got[0].SharedFeatures) < 2 {
		t.Fatalf("candidate lacks lexical evidence: %+v", got[0])
	}
}

func TestGenerateConsolidationCandidatesHandlesCJKWithoutWhitespace(t *testing.T) {
	memories := []DerivedMemory{
		candidateMemory("memory-a", "长期记忆应该保留来源证据并支持选择性压缩"),
		candidateMemory("memory-b", "选择性压缩长期记忆，同时保留来源证据"),
	}
	got, err := GenerateConsolidationCandidates(memories, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	if len(got) != 1 || len(got[0].SharedFeatures) < 2 {
		t.Fatalf("expected CJK lexical candidate with shared trigrams, got %+v", got)
	}
}

func TestGenerateConsolidationCandidatesAllowsExactContentMatchWithoutFeatures(t *testing.T) {
	content := "the and of"
	got, err := GenerateConsolidationCandidates([]DerivedMemory{
		candidateMemory("memory-a", content), candidateMemory("memory-b", content),
	}, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	if len(got) != 1 || !got[0].ExactContentMatch {
		t.Fatalf("exact duplicate not nominated: %+v", got)
	}
}

func TestGenerateConsolidationCandidatesExposesProtectedLiterals(t *testing.T) {
	content := "Do not change PR #126, commit 31cd01107687431ec9faf16b415bc1463fd31404, budget $60000, or https://example.invalid/a?x=1."
	got, err := GenerateConsolidationCandidates([]DerivedMemory{
		candidateMemory("memory-a", content), candidateMemory("memory-b", content),
	}, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatalf("GenerateConsolidationCandidates: %v", err)
	}
	for _, want := range []string{"#126", "31cd01107687431ec9faf16b415bc1463fd31404", "60000", "https://example.invalid/a?x=1", "not"} {
		found := false
		for _, literal := range got[0].ProtectedLiterals {
			if literal == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("protected literal %q missing from %v", want, got[0].ProtectedLiterals)
		}
	}
}

func TestGenerateConsolidationCandidatesRejectsInvalidOrUnboundedInput(t *testing.T) {
	base := candidateMemory("memory-a", "shared meaningful terms")
	other := candidateMemory("memory-b", "shared meaningful terms")
	tests := []struct {
		name   string
		items  []DerivedMemory
		limits ConsolidationCandidateLimits
	}{
		{
			name: "cross workspace",
			items: []DerivedMemory{base, func() DerivedMemory {
				m := other
				m.WorkspaceID = "workspace-b"
				m.Sources[0].WorkspaceID = "workspace-b"
				return m
			}()},
			limits: DefaultConsolidationCandidateLimits(),
		},
		{
			name: "non active",
			items: []DerivedMemory{base, func() DerivedMemory {
				m := other
				m.Status = DerivedMemoryProvenanceIncomplete
				return m
			}()},
			limits: DefaultConsolidationCandidateLimits(),
		},
		{
			name: "missing provenance",
			items: []DerivedMemory{base, func() DerivedMemory {
				m := other
				m.Sources = nil
				return m
			}()},
			limits: DefaultConsolidationCandidateLimits(),
		},
		{
			name:   "record overflow",
			items:  []DerivedMemory{base, other, candidateMemory("memory-c", "another statement")},
			limits: ConsolidationCandidateLimits{MaxRecords: 2, MaxInputBytes: 1024},
		},
		{
			name:   "byte overflow",
			items:  []DerivedMemory{base, other},
			limits: ConsolidationCandidateLimits{MaxRecords: 2, MaxInputBytes: 10},
		},
		{
			name:   "invalid limits",
			items:  []DerivedMemory{base, other},
			limits: ConsolidationCandidateLimits{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := GenerateConsolidationCandidates(tt.items, tt.limits); err == nil {
				t.Fatal("invalid input unexpectedly accepted")
			}
		})
	}
}

func TestGenerateConsolidationCandidatesDoesNotMutateInputsAndIsDeterministic(t *testing.T) {
	memories := []DerivedMemory{
		candidateMemory("memory-z", "SQLite local storage migration"),
		candidateMemory("memory-a", "SQLite local storage migration"),
		candidateMemory("memory-m", "SQLite local storage migration"),
	}
	before := append([]DerivedMemory(nil), memories...)
	first, err := GenerateConsolidationCandidates(memories, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatal(err)
	}
	second, err := GenerateConsolidationCandidates(memories, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("candidate ordering changed: %#v vs %#v", first, second)
	}
	if !reflect.DeepEqual(memories, before) {
		t.Fatal("candidate generation mutated input memories")
	}
}

func TestGenerateConsolidationCandidatesRequiresSameKind(t *testing.T) {
	left := candidateMemory("memory-a", "SQLite local storage migration")
	right := candidateMemory("memory-b", "SQLite local storage migration")
	right.Kind = MemoryKindConstraint
	got, err := GenerateConsolidationCandidates([]DerivedMemory{left, right}, DefaultConsolidationCandidateLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("incompatible kinds were nominated: %+v", got)
	}
}

func TestGenerateConsolidationCandidatesBoundsProvenanceBytes(t *testing.T) {
	left := candidateMemory("memory-a", "shared meaningful terms")
	right := candidateMemory("memory-b", "shared meaningful terms")
	left.Sources[0].ID = strings.Repeat("x", 128)
	if _, err := GenerateConsolidationCandidates(
		[]DerivedMemory{left, right},
		ConsolidationCandidateLimits{MaxRecords: 2, MaxInputBytes: 100},
	); err == nil {
		t.Fatal("oversized provenance unexpectedly accepted")
	}
}

func TestGenerateConsolidationCandidatesNormalizesUnicodeForFeatures(t *testing.T) {
	pairs := [][]DerivedMemory{
		{
			candidateMemory("memory-a", "Straße   memory policy"),
			candidateMemory("memory-b", "STRASSE memory policy"),
		},
		{
			candidateMemory("memory-c", "ＡＩ　memory policy"),
			candidateMemory("memory-d", "AI memory policy"),
		},
	}
	for _, memories := range pairs {
		got, err := GenerateConsolidationCandidates(memories, DefaultConsolidationCandidateLimits())
		if err != nil {
			t.Fatalf("GenerateConsolidationCandidates: %v", err)
		}
		if len(got) != 1 || len(got[0].SharedFeatures) < 2 {
			t.Errorf("expected normalized lexical candidate, got %+v", got)
		}
	}
}
