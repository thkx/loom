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


func TestJobEndCannotOverwriteTerminalState(t *testing.T) {
	for _, terminal := range []string{"done", "cancelled"} {
		t.Run(terminal, func(t *testing.T) {
			store, err := Open(":memory:")
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer store.Close()

			id := "terminal-" + terminal
			if err := store.JobStart(id, "task", "", ""); err != nil {
				t.Fatalf("start job: %v", err)
			}
			if err := store.JobEnd(id, terminal, 1, terminal, ""); err != nil {
				t.Fatalf("persist initial terminal state: %v", err)
			}
			if err := store.JobEnd(id, "done", 2, "late result", ""); err == nil {
				t.Fatal("late terminal write unexpectedly overwrote an already terminal Job")
			}

			status, raw, _, err := store.JobResult(id)
			if err != nil {
				t.Fatalf("read terminal Job: %v", err)
			}
			if status != terminal {
				t.Fatalf("terminal status = %q, want %q", status, terminal)
			}
			var got string
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decode preserved result: %v", err)
			}
			if got != terminal {
				t.Fatalf("terminal result = %q, want %q", got, terminal)
			}
		})
	}
}

func TestJobEndAllowsResumedFailedJobToComplete(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("resumed-job", "task", "", ""); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.JobEnd("resumed-job", "failed", 1, nil, "interrupted"); err != nil {
		t.Fatalf("mark initial failure: %v", err)
	}
	if err := store.JobEnd("resumed-job", "done", 2, "resumed result", ""); err != nil {
		t.Fatalf("complete resumed Job: %v", err)
	}
	status, _, _, err := store.JobResult("resumed-job")
	if err != nil {
		t.Fatalf("read resumed Job: %v", err)
	}
	if status != "done" {
		t.Fatalf("resumed Job status = %q, want done", status)
	}
}
