package loop

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestResumeRejectsImportedArchiveWithoutMutatingHistoricalState(t *testing.T) {
	ctx := context.Background()

	source, err := sqlite.Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	defer source.Close()

	if err := source.JobStart("job-archive-resume", "historical task", "source-workspace", "/source"); err != nil {
		t.Fatalf("create source job: %v", err)
	}
	if err := source.SaveStep("job-archive-resume", "step", "coder", "historical input", "pending", "", "", nil); err != nil {
		t.Fatalf("create source step: %v", err)
	}

	if err := source.AppendEvent(eventlog.Row{
		ID: "event-archive-resume", SessionID: "job-archive-resume:step",
		Seq: 1, Kind: "tool.output",
		Time:    time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Payload: `{"content":"historical archive event"}`,
	}); err != nil {
		t.Fatalf("append source event: %v", err)
	}

	var archive bytes.Buffer
	if _, err := source.ExportWorkspace(ctx, "source-workspace", "/source", &archive); err != nil {
		t.Fatalf("export source history: %v", err)
	}

	destination, err := sqlite.Open(filepath.Join(t.TempDir(), "destination.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer destination.Close()

	if _, err := destination.ImportWorkspace(ctx, bytes.NewReader(archive.Bytes()), "destination-workspace", "/destination"); err != nil {
		t.Fatalf("import history: %v", err)
	}

	// Startup recovery must not rewrite imported historical statuses.
	if _, err := destination.Recover(); err != nil {
		t.Fatalf("recover destination store: %v", err)
	}

	app := &App{Store: destination}
	if _, err := app.Resume(ctx, "job-archive-resume"); err == nil || !strings.Contains(err.Error(), "只读历史归档") {
		t.Fatalf("Resume must reject an imported archive before execution, got %v", err)
	}

	var mode, jobStatus, stepStatus string
	if err := destination.DB.QueryRow("SELECT execution_mode,status FROM jobs WHERE id=?", "job-archive-resume").
		Scan(&mode, &jobStatus); err != nil {
		t.Fatalf("read imported job state: %v", err)
	}
	if err := destination.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id=?", "job-archive-resume", "step").
		Scan(&stepStatus); err != nil {
		t.Fatalf("read imported step state: %v", err)
	}
	if mode != "archive" || jobStatus != "running" || stepStatus != "pending" {
		t.Fatalf("archive rejection changed imported history: mode=%q job=%q step=%q", mode, jobStatus, stepStatus)
	}

	// Complete the cross-layer path: imported history remains non-executable,
	// while archive retention can prune its old event and derived search row.
	events, err := destination.LoadEvents("job-archive-resume:step")
	if err != nil || len(events) != 1 {
		t.Fatalf("load imported archive event: events=%+v err=%v", events, err)
	}
	deleted, err := destination.PruneSessionEventsBefore(
		ctx, "destination-workspace", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
	)
	if err != nil || deleted != 1 {
		t.Fatalf("prune imported archive event: deleted=%d err=%v", deleted, err)
	}
	events, err = destination.LoadEvents("job-archive-resume:step")
	if err != nil || len(events) != 0 {
		t.Fatalf("archive event remains after retention: events=%+v err=%v", events, err)
	}
	hits, err := destination.SearchEvents(ctx, "destination-workspace", "historical archive event", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("pruned archive event remains searchable: hits=%+v err=%v", hits, err)
	}
	if err := destination.DB.QueryRow("SELECT status FROM jobs WHERE id=?", "job-archive-resume").Scan(&jobStatus); err != nil || jobStatus != "running" {
		t.Fatalf("retention changed historical job status: status=%q err=%v", jobStatus, err)
	}
	if err := destination.DB.QueryRow("SELECT status FROM steps WHERE job=? AND id=?", "job-archive-resume", "step").Scan(&stepStatus); err != nil || stepStatus != "pending" {
		t.Fatalf("retention changed historical step status: status=%q err=%v", stepStatus, err)
	}
}
