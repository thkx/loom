package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestReadExecutionViewFromSQLiteAndRenderText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.db")
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("parent", "inspect workspace", "workspace", "/workspace"); err != nil {
		t.Fatal(err)
	}
	log := eventlog.StoreAdapter{Backend: store}
	if err := log.Append(context.Background(), api.SessionEvent{
		ID: "input-1", SessionID: "parent", Seq: 0, Kind: api.EventUserInput,
		Time: time.Unix(100, 0), Payload: json.RawMessage(`{"text":"private user prompt"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	view, err := readExecutionView(path, "parent")
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := renderExecutionView(&output, view, false); err != nil {
		t.Fatal(err)
	}
	got := output.String()
	for _, expected := range []string{"Job parent [running]", "inspect workspace", "Timeline (1 events)", "input received"} {
		if !strings.Contains(got, expected) {
			t.Fatalf("status output missing %q:\n%s", expected, got)
		}
	}
	if strings.Contains(got, "private user prompt") {
		t.Fatalf("status output leaked raw event content: %s", got)
	}
}

func TestRenderExecutionViewShowsVerificationLifecycleAndUnresolvedWarnings(t *testing.T) {
	view := executionview.View{
		Parent: executionview.Job{ID: "parent", Task: "ship feature", Status: "running"},
		UnresolvedAttempts: []executionview.UnresolvedToolAttempt{{
			ToolCallID: "call-1", ToolName: "write_file", Irreversible: true, StartedAt: time.Unix(101, 0),
		}},
		Delegations: []executionview.Delegation{{
			ToolCallID: "delegate-1",
			Children: []executionview.Child{{
				Verifications: []executionview.Verification{
					{ID: "verification-running", Status: "running", Executor: "bubblewrap", Isolated: true, ArtifactCount: 2, Criterion: "tests pass"},
					{ID: "verification-unknown", Status: "unknown", Executor: "seatbelt", Isolated: true, ArtifactCount: 1, Criterion: "binary starts"},
					{ID: "verification-passed", Status: "passed", Executor: "bubblewrap", Isolated: true, ArtifactCount: 2, Criterion: "integration passes"},
				},
				Reviews: []executionview.Review{{ID: "review-1", ParentJobID: "parent", ToolCallID: "delegate-1", TaskID: "task-1", ChildJobID: "child-1", ArtifactRef: "artifact-1", ArtifactSHA256: strings.Repeat("a", 64), Criterion: "tests pass", Outcome: "accepted", Evidence: "CI evidence checked"}},
				Execution: delegation.Execution{
					ParentJobID: "parent", ToolCallID: "delegate-1", ChildJobID: "child-1",
					Task:   delegation.Task{ID: "task-1", Agent: "researcher", Objective: "research"},
					Status: delegation.ExecutionCompleted,
					Report: &delegation.Report{Version: delegation.ContractVersion, TaskID: "task-1", Agent: "researcher", Status: delegation.ReportCompleted, Summary: "research complete"},
				},
			}},
		}},
	}
	var textOutput bytes.Buffer
	if err := renderExecutionView(&textOutput, view, false); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"Tool call delegate-1", "task-1", "research complete",
		"executor verification: verification-running status=running executor=bubblewrap isolated=true artifacts=2",
		"executor verification: verification-unknown status=unknown executor=seatbelt isolated=true artifacts=1",
		"executor verification: verification-passed status=passed",
		"outcome is unresolved; inspect side effects before any retry",
		"review: review-1", "outcome=accepted", "CI evidence checked",
		"unresolved tool attempt call-1",
	} {
		if !strings.Contains(textOutput.String(), expected) {
			t.Fatalf("text output missing %q:\n%s", expected, textOutput.String())
		}
	}
	if strings.Count(textOutput.String(), "outcome is unresolved") != 2 {
		t.Fatalf("expected warning for each running/unknown verification:\n%s", textOutput.String())
	}
	var jsonOutput bytes.Buffer
	if err := renderExecutionView(&jsonOutput, view, true); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(jsonOutput.Bytes()) {
		t.Fatalf("JSON output is invalid: %s", jsonOutput.String())
	}
	for _, expected := range []string{"reviews", "unresolved_tool_attempts", "verification-unknown", "verification-running"} {
		if !strings.Contains(jsonOutput.String(), expected) {
			t.Fatalf("JSON output omitted %q: %s", expected, jsonOutput.String())
		}
	}
}

func TestReadExecutionViewDoesNotCreateMissingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if _, err := readExecutionView(path, "job-1"); err == nil {
		t.Fatal("expected missing database error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("status command created a database for a missing path: stat err=%v", err)
	}
}

func TestReadExecutionViewUsesReadOnlyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "readonly-status.db")
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("parent", "inspect", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	readOnly, err := sqlite.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := readOnly.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readExecutionView(path, "parent"); err != nil {
		t.Fatalf("read status: %v", err)
	}
}
