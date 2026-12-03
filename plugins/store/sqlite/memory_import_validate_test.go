package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func memoryExportFixture(t *testing.T, version int, records ...string) string {
	t.Helper()
	header, err := json.Marshal(memoryExportHeader{
		Type: "header", Version: version, WorkspaceID: "workspace-a",
		ExportedAt: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	body.Write(header)
	body.WriteByte('\n')
	for _, record := range records {
		body.WriteString(record)
		body.WriteByte('\n')
	}
	digest := sha256.Sum256(body.Bytes())
	trailer, err := json.Marshal(memoryExportRecord{
		Type: "checksum",
		Checksum: &memoryExportChecksum{
			Algorithm: "sha256", Digest: hex.EncodeToString(digest[:]), Records: len(records) + 1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body.Write(trailer)
	body.WriteByte('\n')
	return body.String()
}

func TestValidateMemoryExportAcceptsV2AndV3(t *testing.T) {
	jobV2 := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1}}`
	jobV3 := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","execution_mode":"live","workspace_id":"workspace-a","created_at":1}}`
	step := `{"type":"step","step":{"job_id":"job-a","step_id":"inspect","input":"inspect","status":"done","updated_at":1}}`
	event := `{"type":"session_event","event":{"event_id":"event-a","session_id":"job-a:inspect","seq":0,"kind":"tool_call","time":"2026-12-04T00:00:00Z","payload":"{}"}}`

	for _, tc := range []struct {
		name    string
		version int
		job     string
	}{
		{name: "v2 legacy without execution mode", version: 2, job: jobV2},
		{name: "v3 with execution mode", version: 3, job: jobV3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := memoryExportFixture(t, tc.version, tc.job, step, event)
			archive, err := validateMemoryExport(strings.NewReader(input))
			if err != nil {
				t.Fatalf("validate export: %v", err)
			}
			if archive.Header.Version != tc.version || archive.Summary.Jobs != 1 ||
				archive.Summary.Steps != 1 || archive.Summary.Events != 1 {
				t.Fatalf("unexpected validated archive: header=%+v jobs=%d steps=%d events=%d",
					archive.Header, archive.Summary.Jobs, archive.Summary.Steps, archive.Summary.Events)
			}
		})
	}
}

func TestValidateMemoryExportRejectsInvalidRecords(t *testing.T) {
	validJob := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","execution_mode":"archive","workspace_id":"workspace-a","created_at":1}}`
	otherJob := `{"type":"job","job":{"id":"job-b","task":"task","status":"done","execution_mode":"live","workspace_id":"workspace-a","created_at":2}}`
	validStep := `{"type":"step","step":{"job_id":"job-a","step_id":"inspect","input":"inspect","status":"done","updated_at":1}}`
	validEvent := `{"type":"session_event","event":{"event_id":"event-a","session_id":"job-a:inspect","seq":0,"kind":"tool_call","time":"2026-12-04T00:00:00Z","payload":"{}"}}`

	tests := []struct {
		name    string
		version int
		records []string
	}{
		{name: "duplicate job", version: 3, records: []string{validJob, validJob}},
		{name: "wrong workspace", version: 3, records: []string{strings.Replace(validJob, "workspace-a", "workspace-b", 1)}},
		{name: "v3 invalid mode", version: 3, records: []string{strings.Replace(validJob, "archive", "unknown", 1)}},
		{name: "step references unknown job", version: 3, records: []string{validStep}},
		{name: "duplicate step", version: 3, records: []string{validJob, validStep, validStep}},
		{name: "event references unknown job", version: 3, records: []string{validEvent}},
		{name: "duplicate event", version: 3, records: []string{validJob, validEvent, validEvent}},
		{name: "duplicate session sequence", version: 3, records: []string{
			validJob, validEvent,
			strings.Replace(validEvent, "event-a", "event-b", 1),
		}},
		{name: "records out of order", version: 3, records: []string{validStep, validJob}},
		{name: "event before job", version: 3, records: []string{validEvent, validJob}},
		{name: "unknown record", version: 3, records: []string{validJob, `{"type":"unknown"}`}},
		{name: "v2 permits absent mode", version: 2, records: []string{strings.Replace(validJob, `,"execution_mode":"archive"`, "", 1)}},
		{name: "event after unrelated job", version: 3, records: []string{validJob, validEvent, otherJob}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := memoryExportFixture(t, tc.version, tc.records...)
			if _, err := validateMemoryExport(strings.NewReader(input)); err == nil {
				t.Fatal("expected invalid archive to be rejected")
			}
		})
	}
}

func TestValidateMemoryExportRejectsCorruptionAndMissingTrailer(t *testing.T) {
	job := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","execution_mode":"live","workspace_id":"workspace-a","created_at":1}}`
	valid := memoryExportFixture(t, 3, job)

	t.Run("checksum mismatch", func(t *testing.T) {
		corrupt := strings.Replace(valid, "task", "evil", 1)
		if _, err := validateMemoryExport(strings.NewReader(corrupt)); err == nil {
			t.Fatal("expected checksum mismatch")
		}
	})
	t.Run("missing checksum", func(t *testing.T) {
		lines := strings.Split(strings.TrimSpace(valid), "\n")
		if _, err := validateMemoryExport(strings.NewReader(strings.Join(lines[:2], "\n") + "\n")); err == nil {
			t.Fatal("expected missing checksum to be rejected")
		}
	})
	t.Run("unterminated record", func(t *testing.T) {
		if _, err := validateMemoryExport(strings.NewReader(strings.TrimSuffix(valid, "\n"))); err == nil {
			t.Fatal("expected unterminated final record to be rejected")
		}
	})
	t.Run("trailing data", func(t *testing.T) {
		if _, err := validateMemoryExport(strings.NewReader(valid + fmt.Sprintln(`{"type":"unexpected"}`))); err == nil {
			t.Fatal("expected trailing data to be rejected")
		}
	})
}
