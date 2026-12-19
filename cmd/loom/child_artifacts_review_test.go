package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestChildArtifactReviewPersistsTrustedParentDecision(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	childRoot := filepath.Join(base, "child")
	if err := os.MkdirAll(childRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	const workspaceID = "workspace-parent-review"
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-review", "parent task", workspaceID, base); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build output.",
		AcceptanceCriteria: []string{"the output file contains the expected result"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-review", "delegate-call", plan, map[string]string{"build": "child-review"}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-review", "delegate-call", "build"); err != nil || !created {
		t.Fatalf("create Child Job: created=%v err=%v", created, err)
	}
	if err := store.SetJobExecutionPath("child-review", childRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "output.txt"), []byte("expected result"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "review-artifact", JobID: "child-review",
		SourcePath: "output.txt", FileName: "output.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	io := newChildArtifactIO(store, workspaceID)
	ctx := api.WithJobID(context.Background(), "parent-review")
	if _, err := io.Review(ctx, "build", ref.ID, "the output file contains the expected result", "accepted", "Read the file and checked its contents."); err == nil {
		t.Fatal("review must require trusted tool-call identity")
	}
	ctx = api.WithToolCallID(ctx, "delegate-call")
	encoded, err := io.Review(ctx, "build", ref.ID, "the output file contains the expected result", "accepted", "Read the file and checked its contents.")
	if err != nil {
		t.Fatalf("record Parent review: %v", err)
	}
	if encoded == "" {
		t.Fatal("review receipt is empty")
	}
	reviews, err := store.ListDelegationReviews("parent-review", "delegate-call", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || reviews[0].ArtifactSHA256 != ref.SHA256 || reviews[0].Outcome != "accepted" {
		t.Fatalf("unexpected persisted review: %+v", reviews)
	}
}
