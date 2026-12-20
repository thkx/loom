package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestDelegationVerificationReconciliationIsAppendOnlyAndDoesNotRewriteAttempt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reconciliation.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close reconciliation store: %v", err)
		}
	})
	startDelegationParent(t, store, "parent-reconcile")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-reconcile", "call-reconcile", plan,
		map[string]string{"build": "child-reconcile"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-reconcile", "call-reconcile", "build")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath(childID, filepath.Join(t.TempDir(), "child")); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "reconcile-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := DelegationVerification{
		ID: "verification-reconcile", ParentJobID: "parent-reconcile",
		ToolCallID: "call-reconcile", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*local.Executor", StartedAt: time.Now().UTC(),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationVerificationReconciliation(context.Background(),
		"reconcile-too-early", attempt.ID, "parent-reconcile", "call-reconcile", "build",
		"side_effects_absent", "operator", "Checked process table"); err == nil {
		t.Fatal("running verification must not be reconciled")
	}
	if _, err := store.RecoverJob("parent-reconcile"); err != nil {
		t.Fatal(err)
	}
	before, err := store.ListDelegationVerifications("parent-reconcile", "call-reconcile", "build")
	if err != nil || len(before) != 1 || before[0].Status != "unknown" {
		t.Fatalf("verification should be unknown after recovery: rows=%+v err=%v", before, err)
	}
	for _, scope := range []struct {
		name, parentJobID, toolCallID, taskID string
	}{
		{name: "wrong parent", parentJobID: "another-parent", toolCallID: "call-reconcile", taskID: "build"},
		{name: "wrong tool call", parentJobID: "parent-reconcile", toolCallID: "another-call", taskID: "build"},
		{name: "wrong task", parentJobID: "parent-reconcile", toolCallID: "call-reconcile", taskID: "another-task"},
	} {
		t.Run(scope.name, func(t *testing.T) {
			if _, err := store.RecordDelegationVerificationReconciliation(context.Background(),
				"reconcile-wrong-scope", attempt.ID, scope.parentJobID, scope.toolCallID, scope.taskID,
				"inconclusive", "operator", "Must not cross delegation scope"); err == nil {
				t.Fatal("reconciliation unexpectedly accepted a mismatched Parent scope")
			}
		})
	}
	if _, err := store.RecordDelegationVerificationReconciliation(context.Background(),
		"reconcile-1", attempt.ID, "parent-reconcile", "call-reconcile", "build",
		"side_effects_absent", "operator", "Confirmed no external side effects"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationVerificationReconciliation(context.Background(),
		"reconcile-2", attempt.ID, "parent-reconcile", "call-reconcile", "build",
		"inconclusive", "operator", "A second review could not confirm the outcome"); err != nil {
		t.Fatal(err)
	}
	after, err := store.ListDelegationVerifications("parent-reconcile", "call-reconcile", "build")
	if err != nil || len(after) != 1 || after[0].Status != "unknown" || after[0].ID != before[0].ID {
		t.Fatalf("manual reconciliation rewrote original executor attempt: rows=%+v err=%v", after, err)
	}
	records, err := store.ListDelegationVerificationReconciliations("parent-reconcile", "call-reconcile", "build")
	if err != nil || len(records) != 2 || records[0].Outcome != "side_effects_absent" || records[1].Outcome != "inconclusive" {
		t.Fatalf("append-only reconciliation history = %+v, err=%v", records, err)
	}
	if _, err := store.DB.Exec("UPDATE delegation_verification_reconciliations SET evidence='rewritten' WHERE id='reconcile-1'"); err == nil {
		t.Fatal("reconciliation update unexpectedly succeeded")
	}
	if _, err := store.DB.Exec("DELETE FROM delegation_verification_reconciliations WHERE id='reconcile-1'"); err == nil {
		t.Fatal("reconciliation delete unexpectedly succeeded")
	}
	if _, err := store.RecordDelegationVerificationReconciliation(context.Background(),
		"reconcile-3", "missing-verification", "parent-reconcile", "call-reconcile", "build",
		"inconclusive", "operator", "No record"); err == nil {
		t.Fatal("missing verification must not be reconciled")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatalf("reopen reconciliation store: %v", err)
	}
	persisted, err := store.ListDelegationVerificationReconciliations("parent-reconcile", "call-reconcile", "build")
	if err != nil || len(persisted) != 2 ||
		persisted[0].ID != "reconcile-1" || persisted[1].ID != "reconcile-2" ||
		persisted[0].Evidence != "Confirmed no external side effects" ||
		persisted[1].Outcome != "inconclusive" {
		t.Fatalf("reconciliation history did not survive database reopen: %+v err=%v", persisted, err)
	}
	attempts, err := store.ListDelegationVerifications("parent-reconcile", "call-reconcile", "build")
	if err != nil || len(attempts) != 1 || attempts[0].Status != "unknown" {
		t.Fatalf("reopening after reconciliation changed executor result: %+v err=%v", attempts, err)
	}
}
