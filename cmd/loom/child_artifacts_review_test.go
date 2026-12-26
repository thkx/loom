package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/internal/jobworkspace"
	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/exec/local"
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

func TestChildArtifactVerificationReviewBindsCompletedAttempt(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	sourceRoot := filepath.Join(base, "source")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = sourceRoot
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\\n%s", args, err, output)
		}
	}
	runGit("git", "init")
	runGit("git", "config", "user.email", "loom-test@example.invalid")
	runGit("git", "config", "user.name", "Loom Test")
	if err := os.WriteFile(filepath.Join(sourceRoot, "README.md"), []byte("baseline\\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("git", "add", ".")
	runGit("git", "commit", "-m", "baseline")
	const workspaceID = "workspace-verification-review"
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-verification-review", "parent task", workspaceID, base); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build output.",
		AcceptanceCriteria: []string{"the output file contains the expected result"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-verification-review", "delegate-call", plan,
		map[string]string{"build": "child-verification-review"}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-verification-review", "delegate-call", "build"); err != nil || !created {
		t.Fatalf("create Child Job: created=%v err=%v", created, err)
	}
	allocator := &jobworkspace.Allocator{Store: store, Root: filepath.Join(base, "verification-workspaces")}
	childRoot, err := allocator.Allocate(context.Background(), "child-verification-review", sourceRoot)
	if err != nil {
		t.Fatalf("allocate Child workspace snapshot: %v", err)
	}
	if err := store.SetJobExecutionPath("child-verification-review", childRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "output.txt"), []byte("expected result"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "verification-review-artifact", JobID: "child-verification-review",
		SourcePath: "output.txt", FileName: "output.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	verificationCtx := context.Background()
	snapshotRoot, _, cleanup, err := allocator.MaterializeArtifactsVerification(verificationCtx,
		"child-verification-review", childRoot, "verification-review-attempt",
		[]jobworkspace.VerificationArtifact{{Path: ref.SourcePath, Bytes: []byte("expected result"), SHA256: ref.SHA256}},
	)
	if err != nil {
		t.Fatalf("materialize exact artifact snapshot: %v", err)
	}
	attempt := sqlite.DelegationVerification{
		ID: "verification-review-attempt", ParentJobID: "parent-verification-review",
		ToolCallID: "delegate-call", TaskID: "build", ChildJobID: "child-verification-review",
		ArtifactRef: ref.ID, ArtifactSHA256: ref.SHA256,
		Artifacts: []sqlite.DelegationVerificationArtifact{{
			Ref: ref.ID, SourcePath: ref.SourcePath, SHA256: ref.SHA256,
		}},
		Criterion: "the output file contains the expected result",
		Command:   "test", Args: []string{"-f", "output.txt"}, Executor: "*local.Executor",
		Isolated: false, StartedAt: time.Now().UTC(),
	}
	completed, err := executeChildArtifactVerification(verificationCtx, store, local.New(snapshotRoot), attempt, cleanup)
	if err != nil {
		t.Fatalf("execute and persist artifact verification: %v", err)
	}
	if completed.Status != "passed" || completed.ExitCode != 0 || completed.Isolated {
		t.Fatalf("unexpected completed verification: %+v", completed)
	}

	io := newChildArtifactIO(store, workspaceID)
	ctx := api.WithJobID(context.Background(), "parent-verification-review")
	receipt, err := io.ReviewVerification(ctx, "build", ref.ID, attempt.ID,
		attempt.Criterion, "accepted", "The completed executor verification passed.")
	if err != nil {
		t.Fatalf("record verification-linked Parent review: %v", err)
	}
	if receipt == "" {
		t.Fatal("verification-linked review receipt is empty")
	}
	reviews, err := store.ListDelegationReviews("parent-verification-review", "delegate-call", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || reviews[0].VerificationID != attempt.ID ||
		reviews[0].ArtifactSHA256 != ref.SHA256 || reviews[0].ArtifactSetSHA256 == "" ||
		reviews[0].Outcome != "accepted" {
		t.Fatalf("review is not bound to the completed verification attempt: %+v", reviews)
	}
}
