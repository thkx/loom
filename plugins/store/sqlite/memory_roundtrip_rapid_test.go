package sqlite

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"pgregory.net/rapid"
)

func collectMemoryExportRecords(data []byte) ([]memoryExportRecord, error) {
	var records []memoryExportRecord
	_, err := walkMemoryExport(bytes.NewReader(data), func(record memoryExportRecord) error {
		records = append(records, record)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk memory export: %w", err)
	}
	return records, nil
}

func TestRapidMemoryExportImportRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		stepCount := rapid.IntRange(1, 8).Draw(t, "step_count")
		dependencies := make([][]string, stepCount)
		for child := 0; child < stepCount; child++ {
			for parent := 0; parent < child; parent++ {
				if rapid.Bool().Draw(t, fmt.Sprintf("edge_%d_%d", child, parent)) {
					dependencies[child] = append(dependencies[child], fmt.Sprintf("step-%d", parent))
				}
			}
		}

		source, err := Open(":memory:")
		if err != nil {
			t.Fatalf("open source store: %v", err)
		}
		defer source.Close()
		if err := source.JobStart("job-roundtrip", "generated memory round trip", "source-workspace", "/source/workspace"); err != nil {
			t.Fatalf("start source job: %v", err)
		}

		for i := 0; i < stepCount; i++ {
			stepID := fmt.Sprintf("step-%d", i)
			input := fmt.Sprintf("generated input %d", rapid.IntRange(0, 1_000_000).Draw(t, fmt.Sprintf("input_%d", i)))
			output := fmt.Sprintf("generated output %d", rapid.IntRange(0, 1_000_000).Draw(t, fmt.Sprintf("output_%d", i)))
			if err := source.SaveStep("job-roundtrip", stepID, "coder", input, "done", output, "", dependencies[i]); err != nil {
				t.Fatalf("save source step %s: %v", stepID, err)
			}
			if err := source.AppendEvent(eventlog.Row{
				ID: fmt.Sprintf("event-%d", i), SessionID: "job-roundtrip:" + stepID,
				Seq: 0, Kind: "step_result",
				Time:    time.Date(2026, 12, 18, 0, 0, i, 123_000_000, time.UTC),
				Payload: fmt.Sprintf(`{"step":%d,"raw_token":"secret-%d"}`, i, i),
				TraceID: "trace-roundtrip", SpanID: fmt.Sprintf("span-%d", i),
			}); err != nil {
				t.Fatalf("append source event %d: %v", i, err)
			}
		}

		var first bytes.Buffer
		if _, err := source.ExportWorkspace(context.Background(), "source-workspace", "/source/workspace", &first); err != nil {
			t.Fatalf("export source workspace: %v", err)
		}
		if _, err := validateMemoryExport(bytes.NewReader(first.Bytes())); err != nil {
			t.Fatalf("validate source export: %v", err)
		}

		destination, err := Open(":memory:")
		if err != nil {
			t.Fatalf("open destination store: %v", err)
		}
		defer destination.Close()
		summary, err := destination.ImportWorkspace(context.Background(), bytes.NewReader(first.Bytes()),
			"destination-workspace", "/destination/workspace")
		if err != nil {
			t.Fatalf("import generated archive: %v", err)
		}
		if summary != (ExportSummary{Jobs: 1, Steps: stepCount, Events: stepCount}) {
			t.Fatalf("import summary = %+v, want jobs=1 steps=%d events=%d", summary, stepCount, stepCount)
		}

		var second bytes.Buffer
		if _, err := destination.ExportWorkspace(context.Background(), "destination-workspace", "/destination/workspace", &second); err != nil {
			t.Fatalf("re-export imported workspace: %v", err)
		}
		if _, err := validateMemoryExport(bytes.NewReader(second.Bytes())); err != nil {
			t.Fatalf("validate re-export: %v", err)
		}

		sourceRecords, err := collectMemoryExportRecords(first.Bytes())
		if err != nil {
			t.Fatalf("collect source export records: %v", err)
		}
		destinationRecords, err := collectMemoryExportRecords(second.Bytes())
		if err != nil {
			t.Fatalf("collect destination export records: %v", err)
		}
		if len(sourceRecords) != len(destinationRecords) {
			t.Fatalf("record count changed across round trip: source=%d destination=%d", len(sourceRecords), len(destinationRecords))
		}
		for i := range sourceRecords {
			want, got := sourceRecords[i], destinationRecords[i]
			if want.Type != got.Type {
				t.Fatalf("record %d type changed: source=%q destination=%q", i, want.Type, got.Type)
			}
			switch want.Type {
			case "job":
				want.Job.WorkspaceID = "destination-workspace"
				want.Job.WorkspacePath = "/destination/workspace"
				want.Job.ExecutionMode = "archive"
				if !reflect.DeepEqual(want.Job, got.Job) {
					t.Fatalf("job changed across round trip: source-normalized=%+v destination=%+v", want.Job, got.Job)
				}
			case "step":
				if !reflect.DeepEqual(want.Step, got.Step) {
					t.Fatalf("step changed across round trip: source=%+v destination=%+v", want.Step, got.Step)
				}
			case "session_event":
				if !reflect.DeepEqual(want.Event, got.Event) {
					t.Fatalf("raw event changed across round trip: source=%+v destination=%+v", want.Event, got.Event)
				}
			default:
				t.Fatalf("unexpected data record type %q", want.Type)
			}
		}
	})
}
