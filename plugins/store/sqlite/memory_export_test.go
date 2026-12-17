package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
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
	if !strings.Contains(lines[1], `"execution_mode":"live"`) {
		t.Fatalf("V3 job record omitted execution provenance: %s", lines[1])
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

func TestExportWorkspaceRejectsRecordLargerThanImportLimit(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-large-record.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-large-record", strings.Repeat("x", memoryImportMaxLineBytes), "workspace-large", "/work/large"); err != nil {
		t.Fatalf("create large job: %v", err)
	}
	var output bytes.Buffer
	if _, err := store.ExportWorkspace(context.Background(), "workspace-large", "/work/large", &output); err == nil ||
		!strings.Contains(err.Error(), "record exceeds") {
		t.Fatalf("expected exporter to reject a record beyond the importer limit, got %v", err)
	}
}

func TestExportWorkspaceRejectsEmptyJobIdentity(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-empty-job-id.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("", "legacy malformed job", "workspace-empty-job", "/work/empty"); err != nil {
		t.Fatalf("create legacy empty-ID job: %v", err)
	}
	var output bytes.Buffer
	if _, err := store.ExportWorkspace(context.Background(), "workspace-empty-job", "/work/empty", &output); err == nil ||
		!strings.Contains(err.Error(), "invalid identity") {
		t.Fatalf("expected exporter to reject empty Job ID instead of producing an unimportable archive, got %v", err)
	}
}

func TestMemoryExportArchiveWriterEnforcesTotalLimit(t *testing.T) {
	var output bytes.Buffer
	writer := &memoryExportArchiveWriter{writer: &output, maxBytes: 3}
	if _, err := writer.Write([]byte("123")); err != nil {
		t.Fatalf("write within limit: %v", err)
	}
	if _, err := writer.Write([]byte("4")); err == nil {
		t.Fatal("expected total archive size limit")
	}
	if output.String() != "123" {
		t.Fatalf("writer emitted bytes beyond limit: %q", output.String())
	}
}

func TestWriteMemoryExportDataRecordEnforcesRecordLimit(t *testing.T) {
	records := memoryImportMaxRecords - 1
	if err := writeMemoryExportDataRecord(io.Discard, &records, memoryExportRecord{Type: "job"}); err != nil {
		t.Fatalf("write final allowed record: %v", err)
	}
	if records != memoryImportMaxRecords {
		t.Fatalf("unexpected record count: %d", records)
	}
	if err := writeMemoryExportDataRecord(io.Discard, &records, memoryExportRecord{Type: "job"}); err == nil {
		t.Fatal("expected record count limit")
	}
}

func TestMemoryExportIdentityBudgetMatchesImporter(t *testing.T) {
	var budget memoryImportIdentityBudget
	if err := budget.add(strings.Repeat("x", memoryImportMaxIdentityFieldBytes)); err != nil {
		t.Fatalf("identity at field limit should be accepted: %v", err)
	}
	if err := budget.add(strings.Repeat("y", memoryImportMaxIdentityFieldBytes+1)); err == nil {
		t.Fatal("expected per-field identity limit")
	}
}

func TestExportWorkspaceRejectsInvalidExecutionMode(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-invalid-mode.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-invalid-mode", "legacy malformed job", "workspace-invalid-mode", "/work/invalid"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	conn, err := store.DB.Conn(context.Background())
	if err != nil {
		t.Fatalf("get dedicated SQLite connection: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), "PRAGMA ignore_check_constraints=ON"); err != nil {
		_ = conn.Close()
		t.Fatalf("temporarily disable CHECK constraints for legacy-corruption fixture: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), "UPDATE jobs SET execution_mode='unknown' WHERE id=?", "job-invalid-mode"); err != nil {
		_ = conn.Close()
		t.Fatalf("set malformed legacy execution mode: %v", err)
	}
	// Release the dedicated connection before ExportWorkspace acquires a
	// connection from the pool. Holding it here can deadlock a single-conn pool.
	if err := conn.Close(); err != nil {
		t.Fatalf("close fixture connection before export: %v", err)
	}
	var output bytes.Buffer
	if _, err := store.ExportWorkspace(context.Background(), "workspace-invalid-mode", "/work/invalid", &output); err == nil ||
		!strings.Contains(err.Error(), "invalid execution_mode") {
		t.Fatalf("expected exporter to reject unimportable execution mode, got %v", err)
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

func TestExportWorkspaceRejectsNilOrCanceledContext(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "export-context.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.ExportWorkspace(nil, "workspace-a", "/work/a", &bytes.Buffer{}); err == nil {
		t.Fatal("expected nil export context to be rejected")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.ExportWorkspace(ctx, "workspace-a", "/work/a", &bytes.Buffer{}); err != context.Canceled {
		t.Fatalf("expected canceled export context, got %v", err)
	}
}
