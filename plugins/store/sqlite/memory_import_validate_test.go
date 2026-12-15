package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func memoryExportFixture(t testing.TB, version int, records ...string) string {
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

func TestValidateMemoryExportUsesFirstSessionSeparatorForOwnership(t *testing.T) {
	job := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","execution_mode":"archive","workspace_id":"workspace-a","created_at":1}}`
	rootEvent := `{"type":"session_event","event":{"event_id":"event-root","session_id":"job-a","seq":0,"kind":"tool_call","time":"2026-12-04T00:00:00Z","payload":"{}"}}`
	childEvent := `{"type":"session_event","event":{"event_id":"event-child","session_id":"job-a:inspect:subtask","seq":0,"kind":"tool_call","time":"2026-12-04T00:00:00Z","payload":"{}"}}`

	archive, err := validateMemoryExport(strings.NewReader(memoryExportFixture(t, 3, job, rootEvent, childEvent)))
	if err != nil {
		t.Fatalf("validate root and nested child sessions: %v", err)
	}
	if archive.Summary.Events != 2 {
		t.Fatalf("expected two events, got %+v", archive.Summary)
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
		{name: "job ID contains session separator", version: 3, records: []string{strings.Replace(validJob, "job-a", "job:a", 1)}},
		{name: "job ID contains NUL", version: 3, records: []string{strings.Replace(validJob, "job-a", "job\\u0000a", 1)}},
		{name: "step ID contains NUL", version: 3, records: []string{validJob, strings.Replace(validStep, "inspect", "bad\\u0000id", 1)}},
		{name: "event ID contains NUL", version: 3, records: []string{validJob, strings.Replace(validEvent, "event-a", "bad\\u0000id", 1)}},
		{name: "session ID contains NUL", version: 3, records: []string{validJob, strings.Replace(validEvent, "job-a:inspect", "job-a:bad\\u0000id", 1)}},
		{name: "wrong workspace", version: 3, records: []string{strings.Replace(validJob, "workspace-a", "workspace-b", 1)}},
		{name: "v3 invalid mode", version: 3, records: []string{strings.Replace(validJob, "archive", "unknown", 1)}},
		{name: "step references unknown job", version: 3, records: []string{validStep}},
		{name: "whitespace-only step ID", version: 3, records: []string{validJob, strings.Replace(validStep, `"step_id":"inspect"`, `"step_id":"   "`, 1)}},
		{name: "whitespace-only event ID", version: 3, records: []string{validJob, strings.Replace(validEvent, `"event_id":"event-a"`, `"event_id":"   "`, 1)}},
		{name: "whitespace-only session ID", version: 3, records: []string{validJob, strings.Replace(validEvent, `"session_id":"job-a:inspect"`, `"session_id":"   "`, 1)}},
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

func TestValidateMemoryExportRejectsInvalidUTF8(t *testing.T) {
	validJob := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1}}`
	invalidID := strings.Replace(validJob, "job-a", string([]byte{'j', 0xff, 'b'}), 1)
	input := memoryExportFixture(t, 3, invalidID)
	if _, err := validateMemoryExport(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Fatalf("expected invalid UTF-8 to be rejected, got %v", err)
	}
}

func TestDecodeMemoryImportJSONRejectsUnpairedUnicodeSurrogates(t *testing.T) {
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{name: "unpaired high surrogate", input: `{"id":"\ud800"}`, valid: false},
		{name: "unpaired low surrogate", input: `{"id":"\udc00"}`, valid: false},
		{name: "high surrogate followed by non-low", input: `{"id":"\ud800\u0041"}`, valid: false},
		{name: "valid surrogate pair", input: `{"id":"\ud83d\ude00"}`, valid: true},
		{name: "literal backslash-u text", input: `{"id":"\\ud800"}`, valid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var value map[string]string
			err := decodeMemoryImportJSON([]byte(tc.input), &value)
			if tc.valid && err != nil {
				t.Fatalf("expected valid JSON string, got %v", err)
			}
			if !tc.valid && err == nil {
				t.Fatal("expected unpaired surrogate to be rejected")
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

func TestValidateMemoryExportAcceptsStoreExport(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "import-preflight.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-a", "task", "workspace-a", "/work/workspace-a"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.SaveStep("job-a", "inspect", "coder", "inspect source", "done", "result", "", nil); err != nil {
		t.Fatalf("save step: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-a", SessionID: "job-a:inspect", Seq: 0, Kind: "tool_call",
		Time: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), Payload: `{"tool":"read_file"}`,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	var output bytes.Buffer
	if _, err := store.ExportWorkspace(context.Background(), "workspace-a", "/work/workspace-a", &output); err != nil {
		t.Fatalf("export workspace: %v", err)
	}
	archive, err := validateMemoryExport(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatalf("validate actual store export: %v", err)
	}
	if archive.Header.Version != 3 || archive.Summary != (ExportSummary{Jobs: 1, Steps: 1, Events: 1}) {
		t.Fatalf("unexpected validated export: header=%+v summary=%+v", archive.Header, archive.Summary)
	}
}

func TestMemoryImportCompositeKeysDoNotCollideOnNUL(t *testing.T) {
	keys := map[memoryImportStepKey]struct{}{}
	keys[memoryImportStepKey{jobID: "a\x00b", stepID: "c"}] = struct{}{}
	keys[memoryImportStepKey{jobID: "a", stepID: "b\x00c"}] = struct{}{}
	if len(keys) != 2 {
		t.Fatalf("distinct composite keys collided: got %d entries", len(keys))
	}
}
func TestValidateMemoryExportRejectsOversizedIdentityField(t *testing.T) {
	job, err := json.Marshal(memoryExportRecord{
		Type: "job",
		Job: &memoryExportJob{
			ID:   strings.Repeat("j", memoryImportMaxIdentityFieldBytes+1),
			Task: "task", Status: "done", WorkspaceID: "workspace-a", CreatedAt: 1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := memoryExportFixture(t, 3, string(job))
	if _, err := validateMemoryExport(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "identity field exceeds") {
		t.Fatalf("expected oversized identity rejection, got %v", err)
	}
}

func TestMemoryImportIdentityBudgetBoundsAggregateRetainedBytes(t *testing.T) {
	budget := memoryImportIdentityBudget{used: memoryImportMaxIdentityBytes - 1}
	if err := budget.add("x"); err != nil {
		t.Fatalf("exact identity budget should be accepted: %v", err)
	}
	if err := budget.add("x"); err == nil || !strings.Contains(err.Error(), "aggregate limit") {
		t.Fatalf("expected aggregate identity budget rejection, got %v", err)
	}
}

func BenchmarkValidateMemoryExportIdentitySet(b *testing.B) {
	const count = 10000
	records := make([]string, 0, count*2)
	for i := 0; i < count; i++ {
		job, err := json.Marshal(memoryExportRecord{
			Type: "job",
			Job: &memoryExportJob{
				ID:          fmt.Sprintf("bench-job-%08d", i),
				Task:        "benchmark",
				Status:      "done",
				WorkspaceID: "workspace-a",
				CreatedAt:   int64(i + 1),
			},
		})
		if err != nil {
			b.Fatal(err)
		}
		records = append(records, string(job))
	}
	for i := 0; i < count; i++ {
		event, err := json.Marshal(memoryExportRecord{
			Type: "session_event",
			Event: &memoryExportEvent{
				ID:        fmt.Sprintf("bench-event-%08d", i),
				SessionID: fmt.Sprintf("bench-job-%08d:step", i),
				Seq:       0,
				Kind:      "benchmark",
				Time:      time.Unix(int64(i+1), 0),
				Payload:   "{}",
			},
		})
		if err != nil {
			b.Fatal(err)
		}
		records = append(records, string(event))
	}
	input := memoryExportFixture(b, 3, records...)
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := validateMemoryExport(strings.NewReader(input)); err != nil {
			b.Fatal(err)
		}
	}
}

func TestValidateMemoryExportRejectsDuplicateJSONKeys(t *testing.T) {
	validJob := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1}}`
	cases := []struct {
		name   string
		record string
	}{
		{name: "record type", record: `{"type":"job","type":"checksum","job":{}}`},
		{name: "nested job identity", record: `{"type":"job","job":{"id":"job-a","id":"job-b","task":"task","status":"done","workspace_id":"workspace-a","created_at":1}}`},
		{name: "case-insensitive field alias", record: `{"type":"job","job":{"id":"job-a","ID":"job-b","task":"task","status":"done","workspace_id":"workspace-a","created_at":1}}`},
		{name: "unicode simple-fold field alias", record: `{"type":"job","job":{"id":"job-a","task":"task","status":"done","ſtatus":"failed","workspace_id":"workspace-a","created_at":1}}`},
		{name: "nested unknown object", record: `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1,"metadata":{"scope":"a","scope":"b"}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := memoryExportFixture(t, 3, tc.record)
			if _, err := validateMemoryExport(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "duplicate JSON object key") {
				t.Fatalf("expected duplicate JSON key rejection, got %v", err)
			}
		})
	}

	t.Run("header version", func(t *testing.T) {
		header := `{"type":"header","version":2,"version":3,"workspace_id":"workspace-a","exported_at":"2026-12-04T00:00:00Z"}` + "\n"
		body := header + validJob + "\n"
		digest := sha256.Sum256([]byte(body))
		trailer, err := json.Marshal(memoryExportRecord{Type: "checksum", Checksum: &memoryExportChecksum{
			Algorithm: "sha256", Digest: hex.EncodeToString(digest[:]), Records: 2,
		}})
		if err != nil {
			t.Fatal(err)
		}
		input := body + string(trailer) + "\n"
		if _, err := validateMemoryExport(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "duplicate JSON object key") {
			t.Fatalf("expected duplicate header key rejection, got %v", err)
		}
	})
}

func TestValidateMemoryExportRejectsOversizedWorkspaceIdentity(t *testing.T) {
	header, err := json.Marshal(memoryExportHeader{
		Type: "header", Version: 3,
		WorkspaceID: strings.Repeat("w", memoryImportMaxIdentityFieldBytes+1),
		ExportedAt:  time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	input := append(header, '\n')
	if _, err := validateMemoryExport(bytes.NewReader(input)); err == nil || !strings.Contains(err.Error(), "identity field exceeds") {
		t.Fatalf("expected oversized workspace identity rejection, got %v", err)
	}
}

func TestDecodeMemoryImportJSONRejectsExcessiveNesting(t *testing.T) {
	const depth = memoryImportMaxJSONDepth + 1
	input := strings.Repeat("[", depth) + "null" + strings.Repeat("]", depth)
	var value any
	if err := decodeMemoryImportJSON([]byte(input), &value); err == nil || !strings.Contains(err.Error(), "JSON nesting exceeds") {
		t.Fatalf("expected excessive JSON nesting to be rejected, got %v", err)
	}
}


func TestValidateMemoryExportRejectsUnknownJSONFields(t *testing.T) {
	validJob := `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1}}`
	cases := []struct {
		name   string
		record string
	}{
		{name: "unknown top-level field", record: `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1},"future_field":true}`},
		{name: "unknown nested job field", record: `{"type":"job","job":{"id":"job-a","task":"task","status":"done","workspace_id":"workspace-a","created_at":1,"future_field":true}}`},
	}
	_ = validJob
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := memoryExportFixture(t, 3, tc.record)
			if _, err := validateMemoryExport(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("expected unknown JSON field rejection, got %v", err)
			}
		})
	}
}
