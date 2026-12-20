package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/thkx/loom/internal/jobworkspace"
	"github.com/thkx/loom/plugins/exec/local"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestExecuteChildArtifactVerificationRunsAgainstExactSnapshotOverlay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test command uses the Unix shell")
	}
	ctx := context.Background()
	base := t.TempDir()
	sourceRoot := filepath.Join(base, "source")
	if err := os.Mkdir(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = sourceRoot
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, output)
		}
	}
	run("git", "init")
	run("git", "config", "user.email", "loom-test@example.invalid")
	run("git", "config", "user.name", "Loom Test")
	if err := os.WriteFile(filepath.Join(sourceRoot, "README.md"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("git", "add", ".")
	run("git", "commit", "-m", "baseline")

	store, err := sqlite.Open(filepath.Join(base, "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const (
		parentJobID = "parent-executor-verification"
		childJobID  = "child-executor-verification"
		workspaceID = "workspace-executor-verification"
	)
	if err := store.JobStart(parentJobID, "verify Child output", workspaceID, sourceRoot); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Produce output.",
		AcceptanceCriteria: []string{"the captured output is present and unsubmitted files are absent"},
	}}}
	if _, err := store.CreateDelegationPlan(parentJobID, "delegate-call", plan, map[string]string{"build": childJobID}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob(parentJobID, "delegate-call", "build"); err != nil || !created {
		t.Fatalf("create Child Job: created=%v err=%v", created, err)
	}
	allocator := &jobworkspace.Allocator{Store: store, Root: filepath.Join(base, "job-workspaces")}
	childRoot, err := allocator.Allocate(ctx, childJobID, sourceRoot)
	if err != nil {
		t.Fatalf("allocate Child workspace: %v", err)
	}
	if err := store.SetJobExecutionPath(childJobID, childRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "output.txt"), []byte("captured output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "unsubmitted.txt"), []byte("must stay invisible"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(ctx, childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "executor-verification-artifact", JobID: childJobID,
		SourcePath: "output.txt", FileName: "output.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture Child artifact: %v", err)
	}
	verificationArtifacts := []jobworkspace.VerificationArtifact{{
		Path: ref.SourcePath, Bytes: []byte("captured output"), SHA256: ref.SHA256,
	}}
	verificationRoot, _, cleanup, err := allocator.MaterializeArtifactsVerification(
		ctx, childJobID, childRoot, "executor-verification-attempt", verificationArtifacts,
	)
	if err != nil {
		t.Fatalf("materialize immutable verification workspace: %v", err)
	}

	sum := sha256.Sum256([]byte("captured output"))
	if ref.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("captured artifact digest mismatch: %s", ref.SHA256)
	}
	record := sqlite.DelegationVerification{
		ID: "executor-verification-attempt", ParentJobID: parentJobID, ToolCallID: "delegate-call",
		TaskID: "build", ChildJobID: childJobID, ArtifactRef: ref.ID, ArtifactSHA256: ref.SHA256,
		Artifacts: []sqlite.DelegationVerificationArtifact{{
			Ref: ref.ID, SourcePath: ref.SourcePath, SHA256: ref.SHA256,
		}},
		Criterion: "the captured output is present and unsubmitted files are absent",
		Command:   "sh", Args: []string{"-c", `test "$(cat output.txt)" = "captured output" && test ! -e unsubmitted.txt && printf verified`},
		Executor:  "*local.Executor", Isolated: false, StartedAt: time.Now().UTC(),
	}
	persisted, err := executeChildArtifactVerification(ctx, store, local.New(verificationRoot), record, cleanup)
	if err != nil {
		t.Fatalf("execute snapshot verification: %v", err)
	}
	if persisted.Status != "passed" || persisted.ExitCode != 0 || persisted.Stdout != "verified" {
		t.Fatalf("unexpected persisted executor result: %+v", persisted)
	}
	if persisted.Isolated {
		t.Fatal("local executor must not be reported as isolated")
	}
	runs, err := store.ListDelegationVerifications(parentJobID, "delegate-call", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != record.ID || runs[0].Status != "passed" {
		t.Fatalf("durable verification attempt not reconstructed: %+v", runs)
	}
	if _, err := os.Stat(verificationRoot); !os.IsNotExist(err) {
		t.Fatalf("verification workspace should be cleaned after durable result: %v", err)
	}
}
