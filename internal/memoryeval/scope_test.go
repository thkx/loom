package memoryeval

import (
	"strings"
	"testing"
)

func TestValidateLabelWorkspaceChecksEveryTypedLabelSet(t *testing.T) {
	query := sampleQuery()
	identities := map[EvidenceRef]EvidenceIdentity{
		eventRef("evt-a"): {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"},
		eventRef("evt-b"): {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"},
		eventRef("evt-c"): {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"},
		eventRef("evt-d"): {Kind: EvidenceKindSessionEvent, WorkspaceID: "ws-a"},
	}
	lookup := func(ref EvidenceRef) (EvidenceIdentity, bool) {
		identity, ok := identities[ref]
		return identity, ok
	}
	if err := ValidateLabelWorkspace(query, lookup); err != nil {
		t.Fatalf("valid workspace-scoped labels rejected: %v", err)
	}
}

func TestValidateLabelWorkspaceRejectsMissingAndCrossWorkspaceLabels(t *testing.T) {
	query := sampleQuery()
	missing := func(ref EvidenceRef) (EvidenceIdentity, bool) {
		if ref == eventRef("evt-b") {
			return EvidenceIdentity{}, false
		}
		return EvidenceIdentity{Kind: ref.Kind, WorkspaceID: "ws-a"}, true
	}
	if err := ValidateLabelWorkspace(query, missing); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected missing label rejection, got %v", err)
	}
	crossWorkspace := func(ref EvidenceRef) (EvidenceIdentity, bool) {
		workspace := "ws-a"
		if ref == eventRef("evt-d") {
			workspace = "ws-b"
		}
		return EvidenceIdentity{Kind: ref.Kind, WorkspaceID: workspace}, true
	}
	if err := ValidateLabelWorkspace(query, crossWorkspace); err == nil || !strings.Contains(err.Error(), "belongs to workspace") {
		t.Fatalf("expected cross-workspace label rejection, got %v", err)
	}
	wrongKind := func(ref EvidenceRef) (EvidenceIdentity, bool) {
		return EvidenceIdentity{Kind: EvidenceKindArtifact, WorkspaceID: "ws-a"}, true
	}
	if err := ValidateLabelWorkspace(query, wrongKind); err == nil || !strings.Contains(err.Error(), "authoritative kind") {
		t.Fatalf("expected mismatched source kind rejection, got %v", err)
	}
}

func TestValidateLabelWorkspaceRequiresLookup(t *testing.T) {
	if err := ValidateLabelWorkspace(sampleQuery(), nil); err == nil {
		t.Fatal("expected nil lookup rejection")
	}
}
