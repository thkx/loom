package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestRecordDelegationReviewBindsCriterionToDirectChildArtifactDigest(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-review")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "build", Agent: "coder", Objective: "Build the feature.", AcceptanceCriteria: []string{"go test ./... passes"}},
		{ID: "other", Agent: "reviewer", Objective: "Review a separate artifact.", AcceptanceCriteria: []string{"security review completed"}},
	}}
	if _, err := store.CreateDelegationPlan("parent-review", "call-review", plan, map[string]string{
		"build": "child-build", "other": "child-other",
	}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-review", "call-review", "build")
	if err != nil {
		t.Fatal(err)
	}
	if childID != "child-build" {
		t.Fatalf("unexpected child identity %q", childID)
	}
	ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "build-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("verified build output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	review, err := store.RecordDelegationReview(context.Background(), "review-1",
		"parent-review", "build", ref.ID,
		"go test ./... passes", "accepted", "Inspected the test report and checked its exit status.")
	if err != nil {
		t.Fatalf("record Parent review: %v", err)
	}
	if review.ArtifactSHA256 != ref.SHA256 || review.ChildJobID != childID || review.Outcome != "accepted" {
		t.Fatalf("review lost immutable artifact provenance: %+v", review)
	}
	loaded, err := store.ListDelegationReviews("parent-review", "call-review", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].ID != review.ID || loaded[0].ArtifactSHA256 != ref.SHA256 {
		t.Fatalf("persisted review differs: %+v", loaded)
	}
}

func TestRecordDelegationReviewRejectsUndeclaredCriterionAndSiblingArtifact(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-review")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "build", Agent: "coder", Objective: "Build.", AcceptanceCriteria: []string{"binary exists"}},
		{ID: "other", Agent: "reviewer", Objective: "Review.", AcceptanceCriteria: []string{"report exists"}},
	}}
	if _, err := store.CreateDelegationPlan("parent-review", "call-review", plan, map[string]string{
		"build": "child-build", "other": "child-other",
	}); err != nil {
		t.Fatal(err)
	}
	buildID, _, _, err := store.EnsureDelegatedJob("parent-review", "call-review", "build")
	if err != nil {
		t.Fatal(err)
	}
	otherID, _, _, err := store.EnsureDelegatedJob("parent-review", "call-review", "other")
	if err != nil {
		t.Fatal(err)
	}
	otherRef, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "sibling-artifact", JobID: otherID,
		SourcePath: "report.txt", FileName: "report.txt",
		Reader: strings.NewReader("sibling output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationReview(context.Background(), "bad-criterion",
		"parent-review", "build", otherRef.ID,
		"not declared", "accepted", "Evidence"); err == nil {
		t.Fatal("expected undeclared criterion to be rejected")
	}
	if _, err := store.RecordDelegationReview(context.Background(), "sibling-ref",
		"parent-review", "build", otherRef.ID,
		"binary exists", "accepted", "Evidence"); err == nil {
		t.Fatal("expected sibling Child artifact to be rejected")
	}
	buildRef, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "build-artifact", JobID: buildID,
		SourcePath: "binary", FileName: "binary",
		Reader: strings.NewReader("build output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationReview(context.Background(), "bad-criterion",
		"parent-review", "build", buildRef.ID,
		"not declared", "accepted", "Evidence"); err == nil || !strings.Contains(err.Error(), "binary exists") {
		t.Fatal("expected undeclared criterion to be rejected for the correct Child artifact")
	}
	if _, err := store.RecordDelegationReview(context.Background(), "bad-outcome",
		"parent-review", "build", buildRef.ID,
		"binary exists", "maybe", "Evidence"); err == nil {
		t.Fatal("expected unsupported outcome to be rejected")
	}
}
