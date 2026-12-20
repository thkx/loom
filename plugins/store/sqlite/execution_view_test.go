package sqlite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

func TestExecutionViewRebuildsFromSQLiteAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "execution-view.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.JobStart("parent", "ship a feature", "workspace", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobAgent("parent", "coordinator"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobEnd("parent", "done", 1.5, "Final report survives a database reopen.", ""); err != nil {
		t.Fatal(err)
	}
	firstPlan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "research", Agent: "researcher", Objective: "research the feature", AcceptanceCriteria: []string{"research evidence is complete"}},
	}}
	secondPlan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "implement", Agent: "coder", Objective: "implement the feature"},
	}}
	for _, item := range []struct {
		call  string
		plan  delegation.Plan
		child string
	}{
		{call: "call-research", plan: firstPlan, child: "child-research"},
		{call: "call-implement", plan: secondPlan, child: "child-implement"},
	} {
		if _, err := store.CreateDelegationPlan("parent", item.call, item.plan, map[string]string{item.plan.Tasks[0].ID: item.child}); err != nil {
			t.Fatal(err)
		}
		if id, _, _, err := store.EnsureDelegatedJob("parent", item.call, item.plan.Tasks[0].ID); err != nil || id != item.child {
			t.Fatalf("ensure child job: id=%q err=%v", id, err)
		}
	}
	report := delegation.Report{Version: delegation.ContractVersion, TaskID: "research", Agent: "researcher", Status: delegation.ReportCompleted, Summary: "research completed"}
	if err := store.JobEnd("child-research", "done", 1.25, map[string]string{"result": "ok"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDelegationExecution("parent", "call-research", "research", delegation.ExecutionCompleted, &report); err != nil {
		t.Fatal(err)
	}
	childRoot := filepath.Join(t.TempDir(), "child-research")
	if err := os.MkdirAll(childRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoot, "result.txt"), []byte("reviewed result"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobExecutionPath("child-research", childRoot); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.CaptureArtifactFromWorkspace(ctx, childRoot, ArtifactCapture{
		WorkspaceID: "workspace", RefID: "artifact-research", JobID: "child-research",
		SourcePath:  "result.txt", FileName: "result.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	review, err := store.RecordDelegationReview(ctx, "review-research", "parent", "research", artifact.ID,
		"research the feature", "accepted", "Parent checked the captured result.")
	if err == nil {
		t.Fatal("expected undeclared criterion to be rejected")
	}
	review, err = store.RecordDelegationReview(ctx, "review-research", "parent", "research", artifact.ID,
		"research evidence is complete", "accepted", "Parent checked the captured result.")
	if err != nil {
		t.Fatal(err)
	}
	if review.ArtifactSHA256 != artifact.SHA256 {
		t.Fatalf("review digest = %q, artifact digest = %q", review.ArtifactSHA256, artifact.SHA256)
	}

	verificationStarted := time.Now().UTC()
	verification := DelegationVerification{
		ID:             "verification-research", ParentJobID: "parent", ToolCallID: "call-research",
		TaskID:         "research", ChildJobID: "child-research", ArtifactRef: artifact.ID,
		ArtifactSHA256: artifact.SHA256,
		Artifacts:      []DelegationVerificationArtifact{{Ref: artifact.ID, SourcePath: artifact.SourcePath, SHA256: artifact.SHA256}},
		Criterion:      "research evidence is complete", Command: "go", Args: []string{"test", "./..."},
		Executor:       "*local.Executor", Isolated: false, Status: "passed", ExitCode: 0,
		Stdout:         "ok example/research", StartedAt: verificationStarted, FinishedAt: verificationStarted.Add(time.Second),
	}
	if _, err := store.StartDelegationVerification(ctx, verification); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDelegationVerification(ctx, verification); err != nil {
		t.Fatal(err)
	}
	linkedReview, err := store.RecordDelegationVerificationReview(ctx, "review-verification-research",
		"parent", "research", artifact.ID, verification.ID, "research evidence is complete",
		"accepted", "Parent checked the exact artifact and completed executor verification.")
	if err != nil {
		t.Fatal(err)
	}

	log := eventlog.StoreAdapter{Backend: store}
	for i, id := range []string{"call-research", "call-implement"} {
		payload, _ := json.Marshal(map[string]string{"id": id, "name": "delegate_tasks"})
		if err := log.Append(ctx, api.SessionEvent{ID: "parent-event-" + id, SessionID: "parent", Seq: i, Kind: api.EventToolAttemptStarted, Time: time.Unix(int64(i+1), 0), Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Append(ctx, api.SessionEvent{ID: "child-event", SessionID: "child-research", Seq: 0, Kind: api.EventUserInput, Time: time.Now(), Payload: json.RawMessage(`{"text":"not included in summary"}`)}); err != nil {
		t.Fatal(err)
	}

	firstView, err := (executionview.Builder{Store: store, Log: log}).Build(ctx, "parent")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	secondView, err := (executionview.Builder{Store: reopened, Log: eventlog.StoreAdapter{Backend: reopened}}).Build(ctx, "parent")
	if err != nil {
		t.Fatal(err)
	}
	if secondView.Parent.Report != "Final report survives a database reopen." {
		t.Fatalf("durable parent report = %q", secondView.Parent.Report)
	}
	if len(secondView.Delegations) != 2 || len(secondView.Events) != 2 {
		t.Fatalf("unexpected reconstructed view: %#v", secondView)
	}
	if secondView.Delegations[0].ToolCallID != "call-research" || secondView.Delegations[1].ToolCallID != "call-implement" {
		t.Fatalf("delegations are not in parent event order: %#v", secondView.Delegations)
	}
	completed := secondView.Delegations[0].Children[0]
	if completed.Job == nil || completed.Job.Status != "done" || completed.Execution.Report == nil {
		t.Fatalf("completed child state/report missing: %#v", completed)
	}
	running := secondView.Delegations[1].Children[0]
	if running.Job == nil || running.Job.Status != "running" || running.Execution.Report != nil {
		t.Fatalf("running child state was misrepresented: %#v", running)
	}
	if len(completed.Events) != 1 {
		t.Fatalf("child event history missing: %#v", completed.Events)
	}
	if len(completed.Reviews) != 2 || completed.Reviews[0].ID != "review-research" ||
		completed.Reviews[0].ArtifactSHA256 == "" || completed.Reviews[0].Outcome != "accepted" {
		t.Fatalf("persisted reviews were not reconstructed after database reopen: %#v", completed.Reviews)
	}
	var reconstructedLinkedReview *executionview.Review
	for i := range completed.Reviews {
		if completed.Reviews[i].ID == linkedReview.ID {
			reconstructedLinkedReview = &completed.Reviews[i]
		}
	}
	if reconstructedLinkedReview == nil || reconstructedLinkedReview.VerificationID != verification.ID ||
		reconstructedLinkedReview.ArtifactSetSHA256 != linkedReview.ArtifactSetSHA256 {
		t.Fatalf("verification-linked Parent review provenance was lost: %#v", completed.Reviews)
	}
	if len(completed.Verifications) != 1 || completed.Verifications[0].ID != "verification-research" ||
		completed.Verifications[0].ArtifactSHA256 != artifact.SHA256 || completed.Verifications[0].Status != "passed" ||
		completed.Verifications[0].Executor != "*local.Executor" || completed.Verifications[0].Isolated ||
		completed.Verifications[0].ArtifactSetSHA256 != linkedReview.ArtifactSetSHA256 ||
		completed.Verifications[0].ArtifactCount != 1 || len(completed.Verifications[0].ArtifactRefs) != 1 {
		t.Fatalf("independent verification was not reconstructed after database reopen: %#v", completed.Verifications)
	}
	if len(secondView.IntegrityIssues) != 0 {
		t.Fatalf("unexpected integrity issues: %v", secondView.IntegrityIssues)
	}
	if firstView.Parent.ID != secondView.Parent.ID || firstView.Delegations[0].Children[0].Execution.ChildJobID != secondView.Delegations[0].Children[0].Execution.ChildJobID {
		t.Fatal("execution view identity changed after reopening the database")
	}
}

func TestBoundedExecutionReportPreservesUTF8AndMarksTruncation(t *testing.T) {
	input := strings.Repeat("界", maxExecutionReportBytes)
	got := boundedExecutionReport(input)
	if !utf8.ValidString(got) {
		t.Fatal("truncated report is not valid UTF-8")
	}
	marker := "\n\n[report truncated]"
	if !strings.HasSuffix(got, marker) {
		t.Fatalf("truncation marker missing")
	}
	if len(strings.TrimSuffix(got, marker)) > maxExecutionReportBytes {
		t.Fatalf("report prefix exceeds %d bytes", maxExecutionReportBytes)
	}
}
