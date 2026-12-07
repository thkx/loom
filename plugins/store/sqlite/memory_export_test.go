package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func TestExportWorkspaceWritesOnlySelectedWorkspace(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for _, job := range []struct {
		id, workspace string
	}{
		{"job-export-a", "workspace-a"},
		{"job-export-b", "workspace-b"},
	} {
		if err := store.JobStart(job.id, "task "+job.id, job.workspace, "/work/"+job.workspace); err != nil {
			t.Fatalf("create job %s: %v", job.id, err)
		}
		if err := store.SaveStep(job.id, "inspect", "coder", "inspect source", "done", "step result", "", nil); err != nil {
			t.Fatalf("save step %s: %v", job.id, err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: "event-" + job.id, SessionID: job.id + ":inspect", Seq: 0,
			Kind: "tool_call", Time: time.Unix(123, 0),
			Payload: `{"tool":"read_file","result":"raw source evidence"}`,
		}); err != nil {
			t.Fatalf("append event %s: %v", job.id, err)
		}
	}

	var output bytes.Buffer
	summary, err := store.ExportWorkspace(context.Background(), "workspace-a", "/work/workspace-a", &output)
	if err != nil {
		t.Fatalf("export workspace: %v", err)
	}
	if summary.Jobs != 1 || summary.Steps != 1 || summary.Events != 1 {
		t.Fatalf("unexpected export counts: %+v", summary)
	}

	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected header + job + step + event + checksum, got %d lines: %s", len(lines), output.String())
	}
	var header map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatalf("decode export header: %v", err)
	}
	if header["type"] != "header" || header["version"] != float64(3) || header["workspace_id"] != "workspace-a" {
		t.Fatalf("unexpected export header: %+v", header)
	}
	var jobRecord struct {
		Type string `json:"type"`
		Job  struct {
			ID            string `json:"id"`
			ExecutionMode string `json:"execution_mode"`
		} `json:"job"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &jobRecord); err != nil {
		t.Fatalf("decode job record: %v", err)
	}
	if jobRecord.Type != "job" || jobRecord.Job.ID != "job-export-a" || jobRecord.Job.ExecutionMode != "live" {
		t.Fatalf("export omitted live execution mode: %+v", jobRecord)
	}
	for _, line := range lines[1:4] {
		if strings.Contains(line, "job-export-b") || strings.Contains(line, "workspace-b") {
			t.Fatalf("export leaked another workspace: %s", line)
		}
	}
	var eventRecord struct {
		Type  string `json:"type"`
		Event struct {
			ID      string `json:"event_id"`
			Payload string `json:"payload"`
		} `json:"event"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &eventRecord); err != nil {
		t.Fatalf("decode event record: %v", err)
	}
	if eventRecord.Type != "session_event" || eventRecord.Event.ID != "event-job-export-a" ||
		eventRecord.Event.Payload != `{"tool":"read_file","result":"raw source evidence"}` {
		t.Fatalf("raw event payload/provenance changed during export: %+v", eventRecord)
	}

	var checksumRecord struct {
		Type     string `json:"type"`
		Checksum struct {
			Algorithm string `json:"algorithm"`
			Digest    string `json:"digest"`
			Records   int    `json:"records"`
		} `json:"checksum"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &checksumRecord); err != nil {
		t.Fatalf("decode checksum record: %v", err)
	}
	wantDigest := sha256.Sum256([]byte(strings.Join(lines[:4], "\n") + "\n"))
	if checksumRecord.Type != "checksum" || checksumRecord.Checksum.Algorithm != "sha256" ||
		checksumRecord.Checksum.Digest != hex.EncodeToString(wantDigest[:]) || checksumRecord.Checksum.Records != 4 {
		t.Fatalf("invalid export checksum trailer: %+v", checksumRecord)
	}
}

func TestExportWorkspaceSessionOwnershipMatchesSharedParser(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-session-ownership.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-a", "task", "workspace-a", "/work/workspace-a"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	for i, sessionID := range []string{"job-a", "job-a:inspect:subtask"} {
		if got := eventlog.JobIDFromSessionID(sessionID); got != "job-a" {
			t.Fatalf("shared parser returned %q for %q", got, sessionID)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: "event-" + string(rune('a'+i)), SessionID: sessionID, Seq: 0,
			Kind: "tool_call", Time: time.Unix(123, 0), Payload: `{}`,
		}); err != nil {
			t.Fatalf("append event for %q: %v", sessionID, err)
		}
	}

	var output bytes.Buffer
	summary, err := store.ExportWorkspace(context.Background(), "workspace-a", "/work/workspace-a", &output)
	if err != nil {
		t.Fatalf("export workspace: %v", err)
	}
	if summary.Events != 2 {
		t.Fatalf("expected root and child events to be exported, got %+v", summary)
	}
	for _, sessionID := range []string{"job-a", "job-a:inspect:subtask"} {
		if !strings.Contains(output.String(), `"session_id":"`+sessionID+`"`) {
			t.Fatalf("export omitted session %q: %s", sessionID, output.String())
		}
	}
}

func TestExportWorkspaceRequiresScopeAndWriter(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-errors.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.ExportWorkspace(context.Background(), "", "", &bytes.Buffer{}); err == nil {
		t.Fatal("expected empty workspace ID to be rejected")
	}
	if _, err := store.ExportWorkspace(context.Background(), "workspace-a", "", nil); err == nil {
		t.Fatal("expected nil export writer to be rejected")
	}
}

func TestExportWorkspacePreservesArchiveExecutionMode(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-archive.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for _, job := range []struct {
		id   string
		mode string
	}{
		{id: "job-export-live", mode: "live"},
		{id: "job-export-archive", mode: "archive"},
	} {
		if err := store.JobStart(job.id, "task "+job.id, "workspace-a", "/work/workspace-a"); err != nil {
			t.Fatalf("create job %s: %v", job.id, err)
		}
		if _, err := store.DB.Exec("UPDATE jobs SET execution_mode=? WHERE id=?", job.mode, job.id); err != nil {
			t.Fatalf("set execution mode for %s: %v", job.id, err)
		}
	}

	var output bytes.Buffer
	if _, err := store.ExportWorkspace(context.Background(), "workspace-a", "/work/workspace-a", &output); err != nil {
		t.Fatalf("export workspace: %v", err)
	}

	var modes = map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var record struct {
			Type string `json:"type"`
			Job  struct {
				ID            string `json:"id"`
				ExecutionMode string `json:"execution_mode"`
			} `json:"job"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode export record: %v", err)
		}
		if record.Type == "job" {
			modes[record.Job.ID] = record.Job.ExecutionMode
		}
	}
	if modes["job-export-live"] != "live" || modes["job-export-archive"] != "archive" {
		t.Fatalf("execution modes were not preserved: %+v", modes)
	}
}
