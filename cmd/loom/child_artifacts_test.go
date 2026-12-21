package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestChildArtifactHandoffSurvivesRestartAndRequiresExplicitAcceptance(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	parentRoot := filepath.Join(base, "parent")
	childRoot := filepath.Join(base, "child")
	unrelatedRoot := filepath.Join(base, "unrelated")
	for _, root := range []string{parentRoot, childRoot, unrelatedRoot} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const workspaceID = "workspace-artifact-handoff"

	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.JobStart("parent-job", "parent task", workspaceID, parentRoot); err != nil {
		t.Fatalf("create parent job: %v", err)
	}
	if err := store.SetJobExecutionPath("parent-job", parentRoot); err != nil {
		t.Fatalf("assign parent execution path: %v", err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "deliver", Agent: "worker", Objective: "produce the deliverable",
	}}}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"deliver": "child-job"}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "deliver"); err != nil || !created {
		t.Fatalf("create delegated child: created=%v err=%v", created, err)
	}
	if err := store.SetJobExecutionPath("child-job", childRoot); err != nil {
		t.Fatalf("assign child execution path: %v", err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "deliverable.txt"), []byte("verified child output"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-child-1", JobID: "child-job",
		SourcePath: "deliverable.txt", FileName: "deliverable.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture Child artifact: %v", err)
	}
	report := &delegation.Report{
		Version: delegation.ContractVersion, TaskID: "deliver", Agent: "worker",
		Status: delegation.ReportCompleted, Summary: "deliverable captured",
		Artifacts: []delegation.Artifact{{Kind: "file", Ref: ref.ID}},
	}
	if err := store.UpdateDelegationExecution("parent-job", "delegate-call", "deliver", delegation.ExecutionCompleted, report); err != nil {
		t.Fatalf("persist Child report: %v", err)
	}

	// Reopen the database before the Parent consumes the report and artifact. This
	// exercises durable report/ref recovery rather than an in-memory handoff.
	if err := store.Close(); err != nil {
		t.Fatalf("close store before simulated restart: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()

	executions, err := store.ListDelegationExecutions("parent-job", "delegate-call")
	if err != nil || len(executions) != 1 || executions[0].Report == nil {
		t.Fatalf("load persisted delegation report: executions=%+v err=%v", executions, err)
	}
	if len(executions[0].Report.Artifacts) != 1 || executions[0].Report.Artifacts[0].Ref != ref.ID {
		t.Fatalf("persisted report lost artifact reference: %+v", executions[0].Report)
	}

	io := newChildArtifactIO(store, workspaceID)
	collected, err := io.Collect(context.Background(), "child-job")
	if err != nil || len(collected) != 1 || collected[0].Ref != ref.ID {
		t.Fatalf("collect Child artifact refs: %+v, %v", collected, err)
	}
	parentCtx := api.WithJobID(context.Background(), "parent-job")
	encoded, err := io.Read(parentCtx, ref.ID)
	if err != nil {
		t.Fatalf("Parent read direct Child artifact: %v", err)
	}
	var inspected struct {
		RefID   string `json:"ref_id"`
		JobID   string `json:"job_id"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(encoded), &inspected); err != nil {
		t.Fatalf("decode inspected artifact: %v", err)
	}
	if inspected.RefID != ref.ID || inspected.JobID != "child-job" || inspected.Content != "verified child output" {
		t.Fatalf("unexpected inspected artifact: %+v", inspected)
	}

	// Reading and reporting do not publish into the Parent workspace. Only the
	// explicit Accept operation may create a new Parent file.
	if _, err := os.Stat(filepath.Join(parentRoot, "deliverable.txt")); !os.IsNotExist(err) {
		t.Fatalf("artifact appeared in Parent before explicit acceptance: %v", err)
	}
	accepted, err := io.Accept(parentCtx, ref.ID, "deliverable.txt")
	if err != nil {
		t.Fatalf("explicitly accept Child artifact: %v", err)
	}
	if !strings.Contains(accepted, ref.ID) || !strings.Contains(accepted, "deliverable.txt") {
		t.Fatalf("acceptance receipt missing provenance: %s", accepted)
	}
	got, err := os.ReadFile(filepath.Join(parentRoot, "deliverable.txt"))
	if err != nil || string(got) != "verified child output" {
		t.Fatalf("accepted Parent file = %q, %v", got, err)
	}

	entries, err := os.ReadDir(parentRoot)
	if err != nil {
		t.Fatalf("list Parent workspace after acceptance: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".loom-artifact-accept-") {
			t.Fatalf("temporary artifact publication file leaked: %s", entry.Name())
		}
	}

	// O_EXCL must preserve an existing Parent file, including on a repeated accept.
	if err := os.WriteFile(filepath.Join(parentRoot, "existing.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Accept(parentCtx, ref.ID, "existing.txt"); err == nil {
		t.Fatal("acceptance overwrote an existing Parent file")
	}
	existing, err := os.ReadFile(filepath.Join(parentRoot, "existing.txt"))
	if err != nil || string(existing) != "keep me" {
		t.Fatalf("existing Parent file changed: %q, %v", existing, err)
	}
	repeatedReceipt, err := io.Accept(parentCtx, ref.ID, "deliverable.txt")
	if err != nil {
		t.Fatalf("repeated acceptance should recover the existing accepted record: %v", err)
	}
	if repeatedReceipt == "" {
		t.Fatal("repeated acceptance returned an empty receipt")
	}
	got, err = os.ReadFile(filepath.Join(parentRoot, "deliverable.txt"))
	if err != nil || string(got) != "verified child output" {
		t.Fatalf("repeated acceptance changed the accepted file: %q, %v", got, err)
	}

	// A pre-existing target must conflict even when its bytes happen to match.
	if err := os.WriteFile(filepath.Join(parentRoot, "same-content.txt"), []byte("verified child output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Accept(parentCtx, ref.ID, "same-content.txt"); err == nil {
		t.Fatal("acceptance treated a pre-existing same-digest target as crash recovery")
	}

	// A same-workspace artifact from an unrelated Job is not a direct Child and
	// must be rejected by both the inspection and publication boundaries.
	if err := store.JobStart("unrelated-job", "unrelated task", workspaceID, unrelatedRoot); err != nil {
		t.Fatalf("create unrelated job: %v", err)
	}
	if err := store.SetJobExecutionPath("unrelated-job", unrelatedRoot); err != nil {
		t.Fatalf("assign unrelated execution path: %v", err)
	}
	if err := os.WriteFile(filepath.Join(unrelatedRoot, "private.txt"), []byte("not delegated"), 0o600); err != nil {
		t.Fatal(err)
	}
	unrelated, err := store.CaptureArtifactFromWorkspace(context.Background(), unrelatedRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-unrelated-1", JobID: "unrelated-job",
		SourcePath: "private.txt", FileName: "private.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture unrelated artifact: %v", err)
	}
	if _, err := io.Read(parentCtx, unrelated.ID); err == nil {
		t.Fatal("Parent read an artifact from an unrelated Job")
	}
	if _, err := io.Accept(parentCtx, unrelated.ID, "unrelated.txt"); err == nil {
		t.Fatal("Parent accepted an artifact from an unrelated Job")
	}
	if _, err := os.Stat(filepath.Join(parentRoot, "unrelated.txt")); !os.IsNotExist(err) {
		t.Fatalf("unauthorized artifact was published: %v", err)
	}
}

func TestChildArtifactAcceptRecoversCrashAfterPublicationBeforeLedgerConfirmation(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	parentRoot := filepath.Join(base, "parent")
	childRoot := filepath.Join(base, "child")
	for _, root := range []string{parentRoot, childRoot} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const workspaceID = "workspace-acceptance-crash-recovery"
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-job", "parent task", workspaceID, parentRoot); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath("parent-job", parentRoot); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "deliver", Agent: "worker", Objective: "produce the deliverable",
	}}}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"deliver": "child-job"}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "deliver"); err != nil || !created {
		t.Fatalf("create delegated child: created=%v err=%v", created, err)
	}
	if err := store.SetJobExecutionPath("child-job", childRoot); err != nil {
		t.Fatal(err)
	}
	const payload = "crash-safe child output"
	if err := os.WriteFile(filepath.Join(childRoot, "deliverable.txt"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-crash-recovery", JobID: "child-job",
		SourcePath: "deliverable.txt", FileName: "deliverable.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	parentCtx := api.WithJobID(context.Background(), "parent-job")
	crashingIO := newChildArtifactIOWithHooks(store, workspaceID, artifactPublishHooks{
		afterPublished: func() { panic("simulated process crash before ledger confirmation") },
	})
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected simulated crash after durable file publication")
			}
		}()
		_, _ = crashingIO.Accept(parentCtx, ref.ID, "deliverable.txt")
	}()
	got, err := os.ReadFile(filepath.Join(parentRoot, "deliverable.txt"))
	if err != nil || string(got) != payload {
		t.Fatalf("published file after simulated crash = %q, %v", got, err)
	}
	var status string
	if err := store.DB.QueryRow("SELECT status FROM child_artifact_acceptances WHERE artifact_ref=?", ref.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "publishing" {
		t.Fatalf("ledger status after crash = %q, want publishing", status)
	}

	// Simulate process restart: a fresh IO instance recovers only because the
	// matching durable publishing row already exists and the target digest agrees.
	restartedIO := newChildArtifactIO(store, workspaceID)
	receipt, err := restartedIO.Accept(parentCtx, ref.ID, "deliverable.txt")
	if err != nil || !strings.Contains(receipt, ref.ID) {
		t.Fatalf("retry did not recover acceptance: receipt=%q err=%v", receipt, err)
	}
	if err := store.DB.QueryRow("SELECT status FROM child_artifact_acceptances WHERE artifact_ref=?", ref.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "accepted" {
		t.Fatalf("ledger status after recovery = %q, want accepted", status)
	}
	entries, err := os.ReadDir(parentRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".loom-artifact-accept-") {
			t.Fatalf("recovery left temporary publication file: %s", entry.Name())
		}
	}
}

func TestChildArtifactAcceptRecoveryRejectsMatchingSymlinkTarget(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	parentRoot := filepath.Join(base, "parent")
	childRoot := filepath.Join(base, "child")
	for _, root := range []string{parentRoot, childRoot} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const workspaceID = "workspace-acceptance-symlink-target"
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-job", "parent task", workspaceID, parentRoot); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath("parent-job", parentRoot); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "deliver", Agent: "worker", Objective: "produce the deliverable",
	}}}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"deliver": "child-job"}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "deliver"); err != nil || !created {
		t.Fatalf("create delegated child: created=%v err=%v", created, err)
	}
	if err := store.SetJobExecutionPath("child-job", childRoot); err != nil {
		t.Fatal(err)
	}
	const payload = "matching artifact bytes"
	if err := os.WriteFile(filepath.Join(childRoot, "deliverable.txt"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-symlink-recovery", JobID: "child-job",
		SourcePath: "deliverable.txt", FileName: "deliverable.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.BeginChildArtifactAcceptance(context.Background(), workspaceID, "parent-job",
		"child-job", ref.ID, ref.SHA256, "accepted.txt", int64(len(payload))); err != nil {
		t.Fatalf("persist interrupted publication intent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parentRoot, "same-content.txt"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("same-content.txt", filepath.Join(parentRoot, "accepted.txt")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	io := newChildArtifactIO(store, workspaceID)
	ctx := api.WithJobID(context.Background(), "parent-job")
	if _, err := io.Accept(ctx, ref.ID, "accepted.txt"); err == nil {
		t.Fatal("recovery accepted a symlink whose target happened to match the artifact digest")
	}
	var status string
	if err := store.DB.QueryRow("SELECT status FROM child_artifact_acceptances WHERE artifact_ref=?", ref.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "conflict" {
		t.Fatalf("symlink target ledger status = %q, want conflict", status)
	}
	link, err := os.Readlink(filepath.Join(parentRoot, "accepted.txt"))
	if err != nil || link != "same-content.txt" {
		t.Fatalf("symlink target was changed: link=%q err=%v", link, err)
	}
}

func TestChildArtifactAcceptRejectsSymlinkedParentRoot(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	parentRoot := filepath.Join(base, "parent")
	parentLink := filepath.Join(base, "parent-link")
	childRoot := filepath.Join(base, "child")
	for _, root := range []string{parentRoot, childRoot} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(parentRoot, parentLink); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	const workspaceID = "workspace-artifact-symlink-parent"

	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-job", "parent task", workspaceID, parentRoot); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath("parent-job", parentLink); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "deliver", Agent: "worker", Objective: "produce the deliverable",
	}}}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"deliver": "child-job"}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "deliver"); err != nil || !created {
		t.Fatalf("create delegated child: created=%v err=%v", created, err)
	}
	if err := store.SetJobExecutionPath("child-job", childRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "deliverable.txt"), []byte("verified child output"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-child-symlink-parent", JobID: "child-job",
		SourcePath: "deliverable.txt", FileName: "deliverable.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture Child artifact: %v", err)
	}

	io := newChildArtifactIO(store, workspaceID)
	parentCtx := api.WithJobID(context.Background(), "parent-job")
	if _, err := io.Accept(parentCtx, ref.ID, "accepted.txt"); err == nil || !strings.Contains(err.Error(), "real directory") {
		t.Fatalf("expected symlinked Parent root rejection, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(parentRoot, "accepted.txt")); !os.IsNotExist(err) {
		t.Fatalf("artifact was published through symlinked Parent root: %v", err)
	}
}

func TestOpenVerifiedDirectoryRootRejectsSymlinkWithTrailingSeparator(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	link := filepath.Join(base, "link")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	root, err := openVerifiedDirectoryRoot(link + string(os.PathSeparator))
	if err == nil {
		_ = root.Close()
		t.Fatal("expected trailing-separator symlink root rejection")
	}
	if !strings.Contains(err.Error(), "real directory") {
		t.Fatalf("unexpected error for trailing-separator symlink root: %v", err)
	}
}

func TestPublishAcceptedArtifactCrashBeforeLinkLeavesOnlyStagedTemp(t *testing.T) {
	rootPath := t.TempDir()
	root, err := openVerifiedDirectoryRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	var staged string
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected simulated crash after staging")
			}
		}()
		_ = publishAcceptedArtifactWithHooks(context.Background(), root, "result.txt", []byte("complete payload"), artifactPublishHooks{
			afterStaged: func(tempName string) {
				staged = tempName
				panic("simulated process crash after durable staging")
			},
		})
	}()
	if staged == "" || !strings.HasPrefix(staged, ".loom-artifact-accept-") {
		t.Fatalf("staged temp name = %q", staged)
	}
	if _, err := os.Stat(filepath.Join(rootPath, "result.txt")); !os.IsNotExist(err) {
		t.Fatalf("crash before Link must not publish target: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(rootPath, staged))
	if err != nil || string(got) != "complete payload" {
		t.Fatalf("durable staged temp = %q, %v", got, err)
	}
}

func TestPublishAcceptedArtifactCrashAfterLinkDoesNotOverwriteOnRetry(t *testing.T) {
	rootPath := t.TempDir()
	root, err := openVerifiedDirectoryRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	var staged string
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected simulated crash after Link")
			}
		}()
		_ = publishAcceptedArtifactWithHooks(context.Background(), root, "result.txt", []byte("original complete payload"), artifactPublishHooks{
			afterLinked: func(tempName string) {
				staged = tempName
				panic("simulated process crash after atomic publication, before receipt")
			},
		})
	}()
	if staged == "" {
		t.Fatal("expected staged temp name at crash point")
	}
	got, err := os.ReadFile(filepath.Join(rootPath, "result.txt"))
	if err != nil || string(got) != "original complete payload" {
		t.Fatalf("published target after crash = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(rootPath, staged)); err != nil {
		t.Fatalf("crash after Link should leave original temp for manual recovery: %v", err)
	}

	if err := publishAcceptedArtifact(context.Background(), root, "result.txt", []byte("replacement payload")); err == nil {
		t.Fatal("retry unexpectedly overwrote target after ambiguous prior publication")
	}
	got, err = os.ReadFile(filepath.Join(rootPath, "result.txt"))
	if err != nil || string(got) != "original complete payload" {
		t.Fatalf("retry changed previously published target = %q, %v", got, err)
	}
}

func TestPublishAcceptedArtifactCancellationAfterStagingDoesNotPublish(t *testing.T) {
	rootPath := t.TempDir()
	root, err := openVerifiedDirectoryRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err = publishAcceptedArtifactWithHooks(ctx, root, "result.txt", []byte("cancelled payload"), artifactPublishHooks{
		afterStaged: func(string) { cancel() },
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("publish error = %v, want context cancellation", err)
	}
	if _, err := os.Stat(filepath.Join(rootPath, "result.txt")); !os.IsNotExist(err) {
		t.Fatalf("cancelled publication created target: %v", err)
	}
	entries, err := os.ReadDir(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("cancelled publication left staging files: %+v", entries)
	}
}


func TestChildArtifactAcceptCompetingChildrenRecordConflict(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	parentRoot := filepath.Join(base, "parent")
	childRoots := []string{filepath.Join(base, "child-a"), filepath.Join(base, "child-b")}
	for _, root := range append([]string{parentRoot}, childRoots...) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const workspaceID = "workspace-acceptance-competing-children"
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-job", "parent task", workspaceID, parentRoot); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath("parent-job", parentRoot); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "deliver-a", Agent: "worker", Objective: "produce artifact A"},
		{ID: "deliver-b", Agent: "worker", Objective: "produce artifact B"},
	}}
	children := map[string]string{"deliver-a": "child-job-a", "deliver-b": "child-job-b"}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, children); err != nil {
		t.Fatal(err)
	}
	refs := make([]string, 2)
	payloads := []string{"artifact from child A", "different artifact from child B"}
	for i, taskID := range []string{"deliver-a", "deliver-b"} {
		childID := children[taskID]
		if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", taskID); err != nil || !created {
			t.Fatalf("create %s: created=%v err=%v", childID, created, err)
		}
		if err := store.SetJobExecutionPath(childID, childRoots[i]); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(childRoots[i], "deliverable.txt"), []byte(payloads[i]), 0o600); err != nil {
			t.Fatal(err)
		}
		ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoots[i], sqlite.ArtifactCapture{
			WorkspaceID: workspaceID, RefID: "artifact-" + childID, JobID: childID,
			SourcePath: "deliverable.txt", FileName: "deliverable.txt", MaxBytes: 1024,
		})
		if err != nil {
			t.Fatalf("capture %s: %v", childID, err)
		}
		refs[i] = ref.ID
	}

	staged := make(chan struct{}, 2)
	release := make(chan struct{})
	io := newChildArtifactIOWithHooks(store, workspaceID, artifactPublishHooks{
		afterStaged: func(string) {
			staged <- struct{}{}
			<-release
		},
	})
	ctx := api.WithJobID(context.Background(), "parent-job")
	type result struct {
		ref string
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, refID := range refs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, err := io.Accept(ctx, id, "shared-target.txt")
			results <- result{ref: id, err: err}
		}(refID)
	}
	<-staged
	<-staged
	close(release)
	wg.Wait()
	close(results)

	successes := 0
	for result := range results {
		if result.err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successful concurrent accepts = %d, want exactly one", successes)
	}

	statuses := map[string]string{}
	for _, refID := range refs {
		var status string
		if err := store.DB.QueryRow("SELECT status FROM child_artifact_acceptances WHERE artifact_ref=?", refID).Scan(&status); err != nil {
			t.Fatalf("load acceptance status for %s: %v", refID, err)
		}
		statuses[refID] = status
	}
	accepted, conflicted := 0, 0
	for _, status := range statuses {
		switch status {
		case "accepted":
			accepted++
		case "conflict":
			conflicted++
		default:
			t.Fatalf("unexpected terminal acceptance statuses: %+v", statuses)
		}
	}
	if accepted != 1 || conflicted != 1 {
		t.Fatalf("concurrent acceptance ledger = %+v, want one accepted and one conflict", statuses)
	}
	got, err := os.ReadFile(filepath.Join(parentRoot, "shared-target.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != payloads[0] && string(got) != payloads[1] {
		t.Fatalf("published target contains unexpected bytes %q", got)
	}
	entries, err := os.ReadDir(parentRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".loom-artifact-accept-") {
			t.Fatalf("concurrent accept left temporary publication file %q", entry.Name())
		}
	}
}


func TestChildArtifactAcceptConcurrentSameIdentityIsRecoverable(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "loom.db")
	parentRoot := filepath.Join(base, "parent")
	childRoot := filepath.Join(base, "child")
	for _, root := range []string{parentRoot, childRoot} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const workspaceID = "workspace-acceptance-same-identity"
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-job", "parent task", workspaceID, parentRoot); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath("parent-job", parentRoot); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "deliver", Agent: "worker", Objective: "produce one artifact",
	}}}
	if _, err := store.CreateDelegationPlan("parent-job", "delegate-call", plan, map[string]string{"deliver": "child-job"}); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := store.EnsureDelegatedJob("parent-job", "delegate-call", "deliver"); err != nil || !created {
		t.Fatalf("create child: created=%v err=%v", created, err)
	}
	if err := store.SetJobExecutionPath("child-job", childRoot); err != nil {
		t.Fatal(err)
	}
	const payload = "same artifact submitted concurrently"
	if err := os.WriteFile(filepath.Join(childRoot, "deliverable.txt"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := store.CaptureArtifactFromWorkspace(context.Background(), childRoot, sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-same-identity", JobID: "child-job",
		SourcePath: "deliverable.txt", FileName: "deliverable.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	staged := make(chan struct{}, 2)
	release := make(chan struct{})
	io := newChildArtifactIOWithHooks(store, workspaceID, artifactPublishHooks{
		afterStaged: func(string) {
			staged <- struct{}{}
			<-release
		},
	})
	ctx := api.WithJobID(context.Background(), "parent-job")
	type result struct{ err error }
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := io.Accept(ctx, ref.ID, "same-target.txt")
			results <- result{err: err}
		}()
	}
	<-staged
	<-staged
	close(release)
	wg.Wait()
	close(results)

	successes := 0
	for result := range results {
		if result.err == nil {
			successes++
		}
	}
	if successes < 1 {
		t.Fatal("both concurrent requests failed; expected one publication winner")
	}
	var status string
	if err := store.DB.QueryRow("SELECT status FROM child_artifact_acceptances WHERE artifact_ref=?", ref.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "accepted" {
		t.Fatalf("same-identity ledger status = %q, want accepted", status)
	}
	got, err := os.ReadFile(filepath.Join(parentRoot, "same-target.txt"))
	if err != nil || string(got) != payload {
		t.Fatalf("published target = %q, %v", got, err)
	}
	// A retry must be idempotent regardless of which concurrent request won.
	retry, err := newChildArtifactIO(store, workspaceID).Accept(ctx, ref.ID, "same-target.txt")
	if err != nil || !strings.Contains(retry, ref.ID) {
		t.Fatalf("same-identity retry = %q, %v", retry, err)
	}
	entries, err := os.ReadDir(parentRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".loom-artifact-accept-") {
			t.Fatalf("same-identity accept left temporary file %q", entry.Name())
		}
	}
}
