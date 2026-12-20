package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestDelegationVerificationPersistsIndependentExecutorEvidence(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-verification", "call-verification", plan,
		map[string]string{"build": "child-verification"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-verification", "call-verification", "build")
	if err != nil {
		t.Fatal(err)
	}
	childRoot := filepath.Join(t.TempDir(), "child")
	if err := store.SetJobExecutionPath(childID, childRoot); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "verification-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	secondArtifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "verification-report", JobID: childID,
		SourcePath: "reports/result.json", FileName: "result.json",
		Reader: strings.NewReader("{\"ok\":true}"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.ResolveDelegationVerificationTarget(context.Background(),
		"parent-verification", "build", artifact.ID, "go test ./... passes")
	if err != nil {
		t.Fatal(err)
	}
	if target.ChildJobID != childID || target.ExecutionPath != childRoot || target.ArtifactSHA256 != artifact.SHA256 ||
		target.ArtifactPath != artifact.SourcePath || target.ToolCallID != "call-verification" {
		t.Fatalf("verification target = %+v", target)
	}

	started := time.Now().UTC()
	record := DelegationVerification{
		ID: "verification-1", ParentJobID: "parent-verification", ToolCallID: "call-verification",
		TaskID: "build", ChildJobID: childID, ArtifactRef: artifact.ID,
		ArtifactSHA256: artifact.SHA256, Criterion: "go test ./... passes",
		Command: "go", Args: []string{"test", "./..."}, Executor: "*local.Executor",
		Isolated: false, Status: "passed", ExitCode: 0, Stdout: "ok example/package",
		Artifacts: []DelegationVerificationArtifact{
			{Ref: artifact.ID, SourcePath: artifact.SourcePath, SHA256: artifact.SHA256},
			{Ref: secondArtifact.ID, SourcePath: secondArtifact.SourcePath, SHA256: secondArtifact.SHA256},
		},
		StartedAt: started, FinishedAt: started.Add(time.Second),
	}
	if _, err := store.RecordDelegationVerification(context.Background(), record); err == nil {
		t.Fatal("terminal verification unexpectedly inserted without a durable running intent")
	}
	if rows, err := store.ListDelegationVerifications("parent-verification", "call-verification", "build"); err != nil || len(rows) != 0 {
		t.Fatalf("rejected terminal write left a verification record: rows=%+v err=%v", rows, err)
	}
	if _, err := store.StartDelegationVerification(context.Background(), record); err != nil {
		t.Fatalf("persist attempt before execution: %v", err)
	}
	inFlight, err := store.ListDelegationVerifications("parent-verification", "call-verification", "build")
	if err != nil || len(inFlight) != 1 || inFlight[0].Status != "running" || !inFlight[0].FinishedAt.IsZero() {
		t.Fatalf("in-flight attempt was not durably visible: records=%+v err=%v", inFlight, err)
	}
	run, err := store.RecordDelegationVerification(context.Background(), record)
	if err != nil {
		t.Fatal(err)
	}
	if run.StdoutSHA256 == "" || run.StderrSHA256 == "" {
		t.Fatalf("output digests were not recorded: %+v", run)
	}
	loaded, err := store.ListDelegationVerifications("parent-verification", "call-verification", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].ID != run.ID || loaded[0].ArtifactSHA256 != artifact.SHA256 ||
		loaded[0].Executor != "*local.Executor" || loaded[0].Isolated || loaded[0].Status != "passed" ||
		len(loaded[0].Args) != 2 || loaded[0].Args[1] != "./..." ||
		loaded[0].ArtifactCount != 2 || len(loaded[0].Artifacts) != 2 || loaded[0].ArtifactSetSHA256 == "" ||
		loaded[0].Artifacts[0].Ref != artifact.ID || loaded[0].Artifacts[1].Ref != secondArtifact.ID {
		t.Fatalf("persisted verification differs: %+v", loaded)
	}
}

func TestResolveDelegationVerificationRejectsUndeclaredCriterion(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build.",
		AcceptanceCriteria: []string{"binary exists"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-verification", "call-verification", plan,
		map[string]string{"build": "child-verification"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-verification", "call-verification", "build")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "verification-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveDelegationVerificationTarget(context.Background(),
		"parent-verification", "build", ref.ID, "a criterion not in the persisted plan"); err == nil {
		t.Fatal("verification unexpectedly accepted an undeclared criterion")
	}
}

func TestRecoverJobMarksUnfinishedVerificationUnknown(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-interrupted-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-interrupted-verification", "call-interrupted", plan,
		map[string]string{"build": "child-interrupted"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-interrupted-verification", "call-interrupted", "build")
	if err != nil {
		t.Fatal(err)
	}
	childRoot := filepath.Join(t.TempDir(), "child")
	if err := store.SetJobExecutionPath(childID, childRoot); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "interrupted-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	attempt := DelegationVerification{
		ID: "verification-interrupted", ParentJobID: "parent-interrupted-verification",
		ToolCallID: "call-interrupted", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*local.Executor", StartedAt: started,
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	if recovered, err := store.RecoverJob("parent-interrupted-verification"); err != nil || recovered != 1 {
		t.Fatalf("recover Parent Job: recovered=%d err=%v", recovered, err)
	}
	rows, err := store.ListDelegationVerifications("parent-interrupted-verification", "call-interrupted", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "unknown" || rows[0].FinishedAt.IsZero() ||
		!strings.Contains(rows[0].Error, "process restarted") {
		t.Fatalf("interrupted verification was not reconciled to unknown: %+v", rows)
	}
	if recovered, err := store.RecoverJob("parent-interrupted-verification"); err != nil || recovered != 0 {
		t.Fatalf("second recovery should not mutate a terminal Parent Job: recovered=%d err=%v", recovered, err)
	}
}

func TestRecoverJobLeavesCompletedParentVerificationUntouched(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-completed-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-completed-verification", "call-completed", plan,
		map[string]string{"build": "child-completed"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-completed-verification", "call-completed", "build")
	if err != nil {
		t.Fatal(err)
	}
	childRoot := filepath.Join(t.TempDir(), "child")
	if err := store.SetJobExecutionPath(childID, childRoot); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "completed-parent-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := DelegationVerification{
		ID: "verification-completed-parent", ParentJobID: "parent-completed-verification",
		ToolCallID: "call-completed", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*local.Executor", StartedAt: time.Now().UTC(),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET status='done' WHERE id=?", "parent-completed-verification"); err != nil {
		t.Fatal(err)
	}
	if recovered, err := store.RecoverJob("parent-completed-verification"); err != nil || recovered != 0 {
		t.Fatalf("completed Parent Job must not be recovered: recovered=%d err=%v", recovered, err)
	}
	rows, err := store.ListDelegationVerifications("parent-completed-verification", "call-completed", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "running" || !rows[0].FinishedAt.IsZero() {
		t.Fatalf("completed Parent recovery unexpectedly mutated the attempt: %+v", rows)
	}
}

func TestJobEndMarksUnfinishedVerificationUnknownAtomically(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-terminal-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-terminal-verification", "call-terminal", plan,
		map[string]string{"build": "child-terminal"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-terminal-verification", "call-terminal", "build")
	if err != nil {
		t.Fatal(err)
	}
	childRoot := filepath.Join(t.TempDir(), "child")
	if err := store.SetJobExecutionPath(childID, childRoot); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "terminal-parent-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := DelegationVerification{
		ID: "verification-terminal-parent", ParentJobID: "parent-terminal-verification",
		ToolCallID: "call-terminal", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*local.Executor", StartedAt: time.Now().UTC(),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	if err := store.JobEnd("parent-terminal-verification", "failed", 0, nil, "verification result persistence failed"); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListDelegationVerifications("parent-terminal-verification", "call-terminal", "build")
	if err != nil {
		t.Fatal(err)
	}
	const reason = "parent Job reached terminal state before verification result was committed"
	if len(rows) != 1 || rows[0].Status != "unknown" || rows[0].FinishedAt.IsZero() || rows[0].Error != reason {
		t.Fatalf("JobEnd did not atomically preserve the unresolved outcome: %+v", rows)
	}
}

// TestJobEndRollsBackWhenVerificationFinalizationFails proves the Parent Job
// terminal transition and verification reconciliation share one transaction.
func TestJobEndRollsBackWhenVerificationFinalizationFails(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-rollback-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-rollback-verification", "call-rollback", plan,
		map[string]string{"build": "child-rollback"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-rollback-verification", "call-rollback", "build")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath(childID, filepath.Join(t.TempDir(), "child")); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "rollback-parent-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := DelegationVerification{
		ID: "verification-rollback-parent", ParentJobID: "parent-rollback-verification",
		ToolCallID: "call-rollback", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*local.Executor", StartedAt: time.Now().UTC(),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_verification_finalization
		BEFORE UPDATE ON delegation_verifications
		WHEN NEW.status='unknown'
		BEGIN SELECT RAISE(ABORT, 'injected verification finalization failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := store.JobEnd("parent-rollback-verification", "failed", 0, nil, "verification result persistence failed"); err == nil {
		t.Fatal("JobEnd unexpectedly succeeded despite verification finalization failure")
	}
	var jobStatus string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", "parent-rollback-verification").Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "running" {
		t.Fatalf("Parent Job terminal transition was not rolled back: status=%q", jobStatus)
	}
	rows, err := store.ListDelegationVerifications("parent-rollback-verification", "call-rollback", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "running" || !rows[0].FinishedAt.IsZero() {
		t.Fatalf("verification attempt changed despite failed atomic finalization: %+v", rows)
	}
}

func TestDelegationReviewBindsCompletedVerificationArtifactSet(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-review-verification")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-review-verification", "call-review-verification", plan,
		map[string]string{"build": "child-review-verification"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-review-verification", "call-review-verification", "build")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath(childID, filepath.Join(t.TempDir(), "child")); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "reviewed-build-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "reviewed-build-report", JobID: childID,
		SourcePath: "reports/result.json", FileName: "result.json",
		Reader: strings.NewReader("{\"ok\":true}"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now().UTC()
	attempt := DelegationVerification{
		ID: "reviewed-verification", ParentJobID: "parent-review-verification",
		ToolCallID: "call-review-verification", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Artifacts: []DelegationVerificationArtifact{
			{Ref: artifact.ID, SourcePath: artifact.SourcePath, SHA256: artifact.SHA256},
			{Ref: report.ID, SourcePath: report.SourcePath, SHA256: report.SHA256},
		},
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*test.Executor", Status: "passed", ExitCode: 0,
		StartedAt: started, FinishedAt: started.Add(time.Second),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}

	review, err := store.RecordDelegationVerificationReview(context.Background(),
		"review-linked-to-verification", "parent-review-verification", "build", artifact.ID,
		attempt.ID, "go test ./... passes", "accepted", "Reviewed the artifact and the recorded test result.")
	if err != nil {
		t.Fatalf("record verification-linked review: %v", err)
	}
	if review.VerificationID != attempt.ID || review.ArtifactSetSHA256 == "" ||
		review.ArtifactSHA256 != artifact.SHA256 || review.Outcome != "accepted" {
		t.Fatalf("review did not retain verification provenance: %+v", review)
	}
	loaded, err := store.ListDelegationReviews("parent-review-verification", "call-review-verification", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].VerificationID != attempt.ID ||
		loaded[0].ArtifactSetSHA256 != review.ArtifactSetSHA256 {
		t.Fatalf("persisted verification-linked review differs: %+v", loaded)
	}
	if _, err := store.RecordDelegationVerificationReview(context.Background(),
		"review-wrong-verification", "parent-review-verification", "build", artifact.ID,
		"missing-verification", "go test ./... passes", "accepted", "Should fail."); err == nil {
		t.Fatal("review accepted an unknown verification attempt")
	}
	if _, err := store.RecordDelegationVerificationReview(context.Background(),
		"review-wrong-criterion", "parent-review-verification", "build", artifact.ID,
		attempt.ID, "different criterion", "accepted", "Should fail."); err == nil {
		t.Fatal("review accepted a verification for a different criterion")
	}
	if _, err := store.RecordDelegationVerificationReview(context.Background(),
		"review-unverified-artifact", "parent-review-verification", "build", "not-in-manifest",
		attempt.ID, "go test ./... passes", "accepted", "Should fail."); err == nil {
		t.Fatal("review accepted an artifact outside the verification manifest")
	}
}

func TestRecordDelegationVerificationRejectsChangedSecondaryArtifact(t *testing.T) {
	store := openDelegationStore(t)
	startDelegationParent(t, store, "parent-secondary-artifact")
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-secondary-artifact", "call-secondary", plan,
		map[string]string{"build": "child-secondary"}); err != nil {
		t.Fatal(err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-secondary-artifact", "call-secondary", "build")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath(childID, filepath.Join(t.TempDir(), "child")); err != nil {
		t.Fatal(err)
	}
	primary, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "secondary-primary", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	secondary, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace", RefID: "secondary-report", JobID: childID,
		SourcePath: "reports/result.json", FileName: "result.json",
		Reader: strings.NewReader("{\"ok\":true}"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	attempt := DelegationVerification{
		ID: "verification-secondary-artifact", ParentJobID: "parent-secondary-artifact",
		ToolCallID: "call-secondary", TaskID: "build", ChildJobID: childID,
		ArtifactRef: primary.ID, ArtifactSHA256: primary.SHA256,
		Artifacts: []DelegationVerificationArtifact{
			{Ref: primary.ID, SourcePath: primary.SourcePath, SHA256: primary.SHA256},
			{Ref: secondary.ID, SourcePath: secondary.SourcePath, SHA256: secondary.SHA256},
		},
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*test.Executor", Status: "passed", ExitCode: 0,
		StartedAt: started, FinishedAt: started.Add(time.Second),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		t.Fatal(err)
	}
	// Simulate replacement of a non-primary artifact while the executor runs.
	// Simulate corruption of the stored secondary payload without violating
	// the immutable artifact reference and blob foreign-key relationship.
	if _, err := store.DB.Exec("UPDATE artifact_blobs SET payload=? WHERE workspace_id=? AND sha256=?",
		[]byte("tampered report"), "workspace", secondary.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationVerification(context.Background(), attempt); err == nil {
		t.Fatal("verification finalized after a secondary artifact changed")
	}
	rows, err := store.ListDelegationVerifications("parent-secondary-artifact", "call-secondary", "build")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "running" || !rows[0].FinishedAt.IsZero() {
		t.Fatalf("rejected finalization did not preserve unresolved attempt: %+v", rows)
	}
}
