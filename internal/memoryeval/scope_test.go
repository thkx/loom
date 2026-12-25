package memoryeval

import (
	"strings"
	"testing"
)

func TestValidateLabelWorkspaceChecksEveryLabelSet(t *testing.T) {
	query := sampleQuery()
	workspaces := map[string]string{
		"evt-a": "ws-a",
		"evt-b": "ws-a",
		"evt-c": "ws-a",
		"evt-d": "ws-a",
	}
	lookup := func(id string) (string, bool) {
		workspace, ok := workspaces[id]
		return workspace, ok
	}
	if err := ValidateLabelWorkspace(query, lookup); err != nil {
		t.Fatalf("valid workspace-scoped labels rejected: %v", err)
	}
}

func TestValidateLabelWorkspaceRejectsMissingAndCrossWorkspaceLabels(t *testing.T) {
	query := sampleQuery()
	missing := func(id string) (string, bool) {
		if id == "evt-b" {
			return "", false
		}
		return "ws-a", true
	}
	if err := ValidateLabelWorkspace(query, missing); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected missing label rejection, got %v", err)
	}
	crossWorkspace := func(id string) (string, bool) {
		if id == "evt-d" {
			return "ws-b", true
		}
		return "ws-a", true
	}
	if err := ValidateLabelWorkspace(query, crossWorkspace); err == nil || !strings.Contains(err.Error(), "belongs to workspace") {
		t.Fatalf("expected cross-workspace label rejection, got %v", err)
	}
}

func TestValidateLabelWorkspaceRequiresLookup(t *testing.T) {
	if err := ValidateLabelWorkspace(sampleQuery(), nil); err == nil {
		t.Fatal("expected nil lookup rejection")
	}
}
