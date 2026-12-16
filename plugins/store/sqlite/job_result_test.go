package sqlite

import (
	"encoding/json"
	"testing"
)

func TestJobResultReturnsDurableTerminalSnapshot(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("child-1", "inspect API", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	want := map[string]any{"summary": "API behavior verified"}
	if err := store.JobEnd("child-1", "done", 1.25, want, ""); err != nil {
		t.Fatalf("end job: %v", err)
	}

	status, raw, errMsg, err := store.JobResult("child-1")
	if err != nil {
		t.Fatalf("read job result: %v", err)
	}
	if status != "done" || errMsg != "" {
		t.Fatalf("snapshot status/error = %q/%q, want done/empty", status, errMsg)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if got["summary"] != want["summary"] {
		t.Fatalf("result summary = %v, want %v", got["summary"], want["summary"])
	}
}

func TestJobResultReturnsFailureSnapshot(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("child-2", "inspect API", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.JobEnd("child-2", "failed", 0.5, nil, "model timeout"); err != nil {
		t.Fatalf("end job: %v", err)
	}

	status, raw, errMsg, err := store.JobResult("child-2")
	if err != nil {
		t.Fatalf("read job result: %v", err)
	}
	if status != "failed" || errMsg != "model timeout" {
		t.Fatalf("snapshot status/error = %q/%q, want failed/model timeout", status, errMsg)
	}
	if string(raw) != "null" {
		t.Fatalf("failure result JSON = %q, want null", raw)
	}
}

func TestJobResultRejectsUnknownJob(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, _, _, err := store.JobResult("missing"); err == nil {
		t.Fatal("expected missing job to return an error")
	}
}

func TestJobResultRejectsInvalidPersistedJSON(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("child-3", "inspect API", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET status='done', result='not-json' WHERE id='child-3'"); err != nil {
		t.Fatalf("corrupt result fixture: %v", err)
	}
	if _, _, _, err := store.JobResult("child-3"); err == nil {
		t.Fatal("expected invalid persisted JSON to be rejected")
	}
}

func TestJobEndRejectsUnencodableResultWithoutEndingJob(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("child-4", "inspect API", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.JobEnd("child-4", "done", 1, func() {}, ""); err == nil {
		t.Fatal("expected unsupported result value to fail JSON encoding")
	}
	status, _, _, err := store.JobResult("child-4")
	if err != nil {
		t.Fatalf("read job after rejected result: %v", err)
	}
	if status != "running" {
		t.Fatalf("job status = %q after rejected result, want running", status)
	}
}

func TestJobAgentIdentityRoundTrip(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("parent-1", "analyze task", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.SetJobAgent("parent-1", "architect"); err != nil {
		t.Fatalf("set Agent identity: %v", err)
	}
	got, err := store.JobAgent("parent-1")
	if err != nil {
		t.Fatalf("read Agent identity: %v", err)
	}
	if got != "architect" {
		t.Fatalf("Agent identity = %q, want architect", got)
	}
	if err := store.SetJobAgent("missing", "architect"); err == nil {
		t.Fatal("expected missing Job to reject Agent identity")
	}
}

func TestJobEndDoesNotOverwriteTerminalJob(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("terminal-1", "inspect API", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.JobEnd("terminal-1", "cancelled", 0, nil, "cancelled by user"); err != nil {
		t.Fatalf("persist cancellation: %v", err)
	}
	if err := store.JobEnd("terminal-1", "done", 2, "late success", ""); err == nil {
		t.Fatal("expected late terminal write to be rejected")
	}
	status, raw, errMsg, err := store.JobResult("terminal-1")
	if err != nil {
		t.Fatalf("read terminal job: %v", err)
	}
	if status != "cancelled" || errMsg != "cancelled by user" || string(raw) != "null" {
		t.Fatalf("terminal snapshot was overwritten: status=%q result=%q error=%q", status, raw, errMsg)
	}
}

func TestJobEndRejectsMissingJobAndUnsupportedStatus(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobEnd("missing", "done", 0, nil, ""); err == nil {
		t.Fatal("expected missing Job to be rejected")
	}
	if err := store.JobStart("running-1", "inspect API", "workspace-1", "/workspace"); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.JobEnd("running-1", "running", 0, nil, ""); err == nil {
		t.Fatal("expected non-terminal status to be rejected")
	}
	status, _, _, err := store.JobResult("running-1")
	if err != nil {
		t.Fatalf("read still-running Job: %v", err)
	}
	if status != "running" {
		t.Fatalf("Job status = %q, want running", status)
	}
}
