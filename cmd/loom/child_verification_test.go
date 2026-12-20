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
		Executor: "*local.Executor", Isolated: false, StartedAt: time.Now().UTC(),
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

	// A non-zero executor exit is a durable failed result and is safe to clean up.
	failedRecord := record
	failedRecord.ID = "executor-verification-failed"
	failedRecord.StartedAt = time.Now().UTC()
	failedRecord.Command = "sh"
	failedRecord.Args = []string{"-c", "exit 7"}
	failedRoot, _, failedCleanup, err := allocator.MaterializeArtifactsVerification(
		ctx, childJobID, childRoot, failedRecord.ID, verificationArtifacts,
	)
	if err != nil {
		t.Fatalf("materialize failed-command verification workspace: %v", err)
	}
	failedResult, err := executeChildArtifactVerification(ctx, store, local.New(failedRoot), failedRecord, failedCleanup)
	if err != nil {
		t.Fatalf("persist non-zero executor result: %v", err)
	}
	if failedResult.Status != "failed" || failedResult.ExitCode != 7 {
		t.Fatalf("non-zero executor exit was not recorded as failed: %+v", failedResult)
	}
	if _, err := os.Stat(failedRoot); !os.IsNotExist(err) {
		t.Fatalf("failed verification workspace should be cleaned after durable result: %v", err)
	}

	// Cancellation and timeout are durable unknown outcomes. The executor may
	// have produced side effects before it stopped, so preserve the snapshot.
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "cancelled", err: context.Canceled},
		{name: "timed-out", err: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unknownRecord := record
			unknownRecord.ID = "executor-verification-" + tc.name
			unknownRecord.StartedAt = time.Now().UTC()
			unknownRecord.Command = "sh"
			unknownRecord.Args = []string{"-c", "printf may-have-side-effect"}
			unknownRoot, _, unknownCleanup, err := allocator.MaterializeArtifactsVerification(
				ctx, childJobID, childRoot, unknownRecord.ID, verificationArtifacts,
			)
			if err != nil {
				t.Fatalf("materialize unknown verification workspace: %v", err)
			}
			result, err := executeChildArtifactVerification(ctx, store, verificationErrorExecutor{err: tc.err}, unknownRecord, unknownCleanup)
			if err != nil {
				t.Fatalf("persist unknown verification result: %v", err)
			}
			if result.Status != "unknown" || result.ExitCode != -1 {
				t.Fatalf("cancellation must remain unresolved: %+v", result)
			}
			if _, err := os.Stat(unknownRoot); err != nil {
				t.Fatalf("unknown verification workspace must be retained: %v", err)
			}
			rows, err := store.ListDelegationVerifications(parentJobID, "delegate-call", "build")
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, row := range rows {
				if row.ID == unknownRecord.ID && row.Status == "unknown" {
					found = true
				}
			}
			if !found {
				t.Fatalf("unknown outcome was not durably recorded: %+v", rows)
			}
			unknownCleanup()
		})
	}

	// Parent cancellation must not cancel the short SQLite terminal write.
	t.Run("parent-context-cancelled", func(t *testing.T) {
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		cancelRecord := record
		cancelRecord.ID = "executor-verification-parent-cancelled"
		cancelRecord.StartedAt = time.Now().UTC()
		cancelRoot, _, cancelCleanup, err := allocator.MaterializeArtifactsVerification(
			ctx, childJobID, childRoot, cancelRecord.ID, verificationArtifacts,
		)
		if err != nil {
			t.Fatalf("materialize parent-cancelled verification workspace: %v", err)
		}
		result, err := executeChildArtifactVerification(cancelCtx, store,
			verificationErrorExecutor{err: context.Canceled, cancel: cancel}, cancelRecord, cancelCleanup)
		if err != nil {
			t.Fatalf("persist unknown result after Parent context cancellation: %v", err)
		}
		if result.Status != "unknown" {
			t.Fatalf("Parent context cancellation must persist unknown, got %q", result.Status)
		}
		if _, err := os.Stat(cancelRoot); err != nil {
			t.Fatalf("parent-cancelled verification workspace must be retained: %v", err)
		}
		cancelCleanup()
	})

	// If the terminal write fails after the command ran, keep both the running
	// intent and its exact snapshot so an operator can reconcile the outcome.
	indeterminateRecord := record
	indeterminateRecord.ID = "executor-verification-indeterminate"
	indeterminateRecord.StartedAt = time.Now().UTC()
	indeterminateRecord.Command = "sh"
	indeterminateRecord.Args = []string{"-c", "printf side-effect-completed"}
	indeterminateRoot, _, indeterminateCleanup, err := allocator.MaterializeArtifactsVerification(
		ctx, childJobID, childRoot, indeterminateRecord.ID, verificationArtifacts,
	)
	if err != nil {
		t.Fatalf("materialize indeterminate verification workspace: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_verification_finalize
		BEFORE UPDATE ON delegation_verifications
		WHEN OLD.id = 'executor-verification-indeterminate'
		BEGIN SELECT RAISE(ABORT, 'forced terminal persistence failure'); END`); err != nil {
		t.Fatalf("install terminal persistence failure trigger: %v", err)
	}
	_, err = executeChildArtifactVerification(ctx, store, local.New(indeterminateRoot), indeterminateRecord, indeterminateCleanup)
	if err == nil {
		t.Fatal("expected terminal persistence failure")
	}
	if _, err := os.Stat(indeterminateRoot); err != nil {
		t.Fatalf("indeterminate verification workspace must be retained: %v", err)
	}
	indeterminateRows, err := store.ListDelegationVerifications(parentJobID, "delegate-call", "build")
	if err != nil {
		t.Fatal(err)
	}
	foundRunning := false
	for _, row := range indeterminateRows {
		if row.ID == indeterminateRecord.ID {
			foundRunning = row.Status == "running" && row.FinishedAt.IsZero()
		}
	}
	if !foundRunning {
		t.Fatalf("failed terminal write must leave durable running intent: %+v", indeterminateRows)
	}
	if _, err := store.DB.Exec("DROP TRIGGER fail_verification_finalize"); err != nil {
		t.Fatalf("drop terminal persistence failure trigger: %v", err)
	}
	indeterminateCleanup()
	if _, err := os.Stat(indeterminateRoot); !os.IsNotExist(err) {
		t.Fatalf("test cleanup of retained workspace failed: %v", err)
	}

	// A rejected Start must not run a command and must release the snapshot.
	startFailureRecord := record
	startFailureRecord.ID = "executor-verification-start-failure"
	startFailureRecord.StartedAt = time.Now().UTC()
	startFailureRecord.Command = ""
	startFailureRoot, _, startFailureCleanup, err := allocator.MaterializeArtifactsVerification(
		ctx, childJobID, childRoot, startFailureRecord.ID, verificationArtifacts,
	)
	if err != nil {
		t.Fatalf("materialize start-failure verification workspace: %v", err)
	}
	if _, err := executeChildArtifactVerification(ctx, store, local.New(startFailureRoot), startFailureRecord, startFailureCleanup); err == nil {
		t.Fatal("expected verification start persistence to reject an empty command")
	}
	if _, err := os.Stat(startFailureRoot); !os.IsNotExist(err) {
		t.Fatalf("workspace must be cleaned when durable start fails: %v", err)
	}
	startFailureRows, err := store.ListDelegationVerifications(parentJobID, "delegate-call", "build")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range startFailureRows {
		if row.ID == startFailureRecord.ID {
			t.Fatal("failed Start must not leave a verification attempt row")
		}
	}

	// A process restart after the durable intent but before terminal persistence
	// must expose the attempt as unknown without deleting its exact snapshot.
	recoveryRecord := record
	recoveryRecord.ID = "executor-verification-recovered-after-restart"
	recoveryRecord.StartedAt = time.Now().UTC()
	recoveryRecord.Command = "sh"
	recoveryRecord.Args = []string{"-c", "printf possibly-started"}
	recoveryRoot, _, _, err := allocator.MaterializeArtifactsVerification(
		ctx, childJobID, childRoot, recoveryRecord.ID, verificationArtifacts,
	)
	if err != nil {
		t.Fatalf("materialize restart-recovery verification workspace: %v", err)
	}
	if _, err := store.StartDelegationVerification(ctx, recoveryRecord); err != nil {
		t.Fatalf("persist interrupted verification intent: %v", err)
	}
	if recovered, err := store.RecoverJob(parentJobID); err != nil || recovered != 1 {
		t.Fatalf("recover interrupted Parent Job: recovered=%d err=%v", recovered, err)
	}
	recoveredRows, err := store.ListDelegationVerifications(parentJobID, "delegate-call", "build")
	if err != nil {
		t.Fatal(err)
	}
	foundUnknown := false
	for _, row := range recoveredRows {
		if row.ID == recoveryRecord.ID {
			foundUnknown = row.Status == "unknown" && row.ExitCode == -1 && !row.FinishedAt.IsZero()
		}
	}
	if !foundUnknown {
		t.Fatalf("restart recovery did not preserve an unknown verification result: %+v", recoveredRows)
	}
	if _, err := os.Stat(recoveryRoot); err != nil {
		t.Fatalf("restart recovery must retain the exact verification snapshot: %v", err)
	}

}

// verificationErrorExecutor simulates an executor that stopped after a
// potentially side-effecting command, returning a context cancellation error.
type verificationErrorExecutor struct {
	err    error
	cancel context.CancelFunc
}

func (e verificationErrorExecutor) Isolated() bool { return false }

func (e verificationErrorExecutor) Run(context.Context, string, string, []string) (string, string, error) {
	if e.cancel != nil {
		e.cancel()
	}
	return "partial output", "", e.err
}
