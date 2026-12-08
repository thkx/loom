package main

import (
	"os"
	"path/filepath"
	"runtime"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestExtractEnvFlagBeforeSubcommand(t *testing.T) {
	path, rest := extractEnvFlag([]string{"-env", "/etc/loom.env", "run", "-task", "hello"}, "loom.env")
	if path != "/etc/loom.env" {
		t.Fatalf("expected explicit env path, got %q", path)
	}
	want := []string{"run", "-task", "hello"}
	if !reflect.DeepEqual(rest, want) {
		t.Fatalf("unexpected remaining args: got %v want %v", rest, want)
	}
}

func TestExtractEnvFlagAfterSubcommand(t *testing.T) {
	path, rest := extractEnvFlag([]string{"-task", "hello", "-env", "/etc/loom.env"}, "loom.env")
	if path != "/etc/loom.env" {
		t.Fatalf("expected explicit env path, got %q", path)
	}
	want := []string{"-task", "hello"}
	if !reflect.DeepEqual(rest, want) {
		t.Fatalf("unexpected remaining args: got %v want %v", rest, want)
	}
}

func TestConfigureControlServerWithoutAddressDisablesApproval(t *testing.T) {
	approver := approval.New(0)
	app := &loop.App{Approver: approver}
	if err := configureControlServer(app, approver, approval.NewAsker(0), ""); err != nil {
		t.Fatalf("configure without control server: %v", err)
	}
	if app.Approver != nil {
		t.Fatal("approval must be disabled when no control server is available")
	}
}

func TestConfigureControlServerRejectsNonLoopbackBeforeTaskStarts(t *testing.T) {
	approver := approval.New(0)
	app := &loop.App{Approver: approver}
	err := configureControlServer(app, approver, approval.NewAsker(0), "0.0.0.0:0")
	if err == nil {
		t.Fatal("expected non-loopback control address to be rejected")
	}
	if app.Approver != nil {
		t.Fatal("failed control server startup must leave approval disabled")
	}
}

func TestMemoryExportCommandIsWorkspaceScopedAndRefusesOverwrite(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	workspacePath, workspaceID, err := resolveWorkspace(root)
	if err != nil {
		t.Fatalf("resolve workspace: %v", err)
	}
	if err := store.JobStart("job-export-current", "current workspace task", workspaceID, workspacePath); err != nil {
		t.Fatalf("create current workspace job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-export-current", SessionID: "job-export-current:step", Seq: 0,
		Kind: "tool_call", Time: time.Unix(123, 0), Payload: `{"result":"raw-memory-evidence"}`,
	}); err != nil {
		t.Fatalf("append current workspace event: %v", err)
	}
	if err := store.JobStart("job-export-other", "other workspace task", "workspace-other", "/work/other"); err != nil {
		t.Fatalf("create other workspace job: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close setup store: %v", err)
	}

	outPath := filepath.Join(root, "memory-export.jsonl")
	args := []string{"-db", dbPath, "-workdir", root, "-out", outPath}
	if err := cmdMemoryExport(args); err != nil {
		t.Fatalf("export workspace memory: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	if !strings.Contains(string(data), "raw-memory-evidence") || !strings.Contains(string(data), "job-export-current") {
		t.Fatalf("export is missing current workspace raw evidence: %s", data)
	}
	if strings.Contains(string(data), "job-export-other") {
		t.Fatalf("export leaked another workspace: %s", data)
	}
	if err := cmdMemoryExport(args); err == nil {
		t.Fatal("expected export command to refuse overwriting an existing file")
	}
}

func TestMemoryPruneEventsDefaultsToDryRunAndRequiresApply(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	workspacePath, workspaceID, err := resolveWorkspace(root)
	if err != nil {
		t.Fatalf("resolve workspace: %v", err)
	}

	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.JobStart("job-prune-current", "current workspace task", workspaceID, workspacePath); err != nil {
		t.Fatalf("create current workspace job: %v", err)
	}
	if err := store.JobStart("job-prune-other", "other workspace task", "workspace-other", "/work/other"); err != nil {
		t.Fatalf("create other workspace job: %v", err)
	}
	cutoff := time.Unix(200, 0)
	for _, event := range []eventlog.Row{
		{ID: "event-prune-old", SessionID: "job-prune-current:step", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"old current workspace event"}`},
		{ID: "event-prune-new", SessionID: "job-prune-current:step", Seq: 1, Kind: "tool_call", Time: cutoff.Add(time.Hour), Payload: `{"text":"new current workspace event"}`},
		{ID: "event-prune-other", SessionID: "job-prune-other:step", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"other workspace event"}`},
	} {
		if err := store.AppendEvent(event); err != nil {
			t.Fatalf("append %s: %v", event.ID, err)
		}
	}
	if err := store.JobEnd("job-prune-current", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete current workspace job: %v", err)
	}
	if err := store.JobEnd("job-prune-other", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete other workspace job: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close setup store: %v", err)
	}

	args := []string{"-db", dbPath, "-workdir", root, "-before", cutoff.Format(time.RFC3339)}
	if err := cmdMemoryPruneEvents(args); err != nil {
		t.Fatalf("dry-run prune: %v", err)
	}

	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen after dry-run: %v", err)
	}
	var count int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", "event-prune-old").Scan(&count); err != nil {
		t.Fatalf("check event after dry-run: %v", err)
	}
	if count != 1 {
		t.Fatalf("dry-run must not delete raw events, count=%d", count)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close after dry-run: %v", err)
	}

	if err := cmdMemoryPruneEvents(append(args, "-apply")); err != nil {
		t.Fatalf("apply prune: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen after prune: %v", err)
	}
	defer store.Close()

	for _, id := range []string{"event-prune-old", "event-prune-new", "event-prune-other"} {
		if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", id).Scan(&count); err != nil {
			t.Fatalf("check event %s: %v", id, err)
		}
		want := 1
		if id == "event-prune-old" {
			want = 0
		}
		if count != want {
			t.Fatalf("event %s count=%d want=%d", id, count, want)
		}
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", "event-prune-old").Scan(&count); err != nil {
		t.Fatalf("check pruned projection: %v", err)
	}
	if count != 0 {
		t.Fatalf("pruned projection remains: count=%d", count)
	}
}

func TestMemoryPruneEventsValidatesCutoffAndArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "missing cutoff", args: []string{"-db", "unused.db"}},
		{name: "invalid timestamp", args: []string{"-before", "not-a-time"}},
		{name: "missing timezone", args: []string{"-before", "2026-12-03T10:00:00"}},
		{name: "unexpected positional argument", args: []string{"-before", "2026-12-03T10:00:00Z", "extra"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := cmdMemoryPruneEvents(tt.args); err == nil {
				t.Fatalf("expected invalid arguments to be rejected: %v", tt.args)
			}
		})
	}
}

func TestArtifactCLIExportImportRemapsWorkspace(t *testing.T) {
	sourceRoot := t.TempDir()
	sourceDB := filepath.Join(sourceRoot, "loom.db")
	sourcePath, sourceID, err := resolveWorkspace(sourceRoot)
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(sourceDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("cli-artifact-job", "CLI artifact archive acceptance", sourceID, sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(sourceRoot, "artifacts.loomar")
	if err := cmdArtifactExport([]string{"-db", sourceDB, "-workdir", sourceRoot, "-out", archivePath}); err != nil {
		t.Fatalf("CLI export: %v", err)
	}
	if err := cmdArtifactExport([]string{"-db", sourceDB, "-workdir", sourceRoot, "-out", archivePath}); err == nil {
		t.Fatal("CLI export must refuse to overwrite an existing archive")
	}

	destinationRoot := t.TempDir()
	destinationDB := filepath.Join(destinationRoot, "loom.db")
	args := []string{
		"-db", destinationDB, "-workdir", destinationRoot, "-in", archivePath,
		"-max-archive-bytes", "8388608", "-max-metadata-bytes", "1048576",
		"-max-records", "100", "-max-event-bytes", "1048576",
		"-max-total-event-bytes", "2097152", "-max-blob-bytes", "1048576",
		"-max-total-blob-bytes", "2097152",
	}
	if err := cmdArtifactImport(args); err != nil {
		t.Fatalf("CLI import: %v", err)
	}
	_, destinationID, err := resolveWorkspace(destinationRoot)
	if err != nil {
		t.Fatal(err)
	}
	store, err = sqlite.Open(destinationDB)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var importedWorkspace, mode string
	if err := store.DB.QueryRow(
		"SELECT workspace_id,execution_mode FROM jobs WHERE id=?", "cli-artifact-job",
	).Scan(&importedWorkspace, &mode); err != nil {
		t.Fatal(err)
	}
	if importedWorkspace != destinationID || mode != "archive" {
		t.Fatalf("CLI import workspace/mode = %q/%q, want %q/archive", importedWorkspace, mode, destinationID)
	}
}

func TestArtifactCLIImportRequiresExplicitPositiveLimits(t *testing.T) {
	root := t.TempDir()
	base := []string{
		"-in", filepath.Join(root, "missing.loomar"), "-workdir", root,
		"-max-archive-bytes", "100", "-max-metadata-bytes", "10",
		"-max-records", "10", "-max-event-bytes", "10",
		"-max-total-event-bytes", "20", "-max-blob-bytes", "10",
		"-max-total-blob-bytes", "20",
	}
	if err := cmdArtifactImport([]string{"-in", filepath.Join(root, "missing.loomar"), "-workdir", root}); err == nil ||
		!strings.Contains(err.Error(), "正整数限制") {
		t.Fatalf("expected explicit positive resource limits error, got %v", err)
	}
	negativeMetadata := append([]string(nil), base...)
	for i := range negativeMetadata {
		if negativeMetadata[i] == "-max-metadata-bytes" {
			negativeMetadata[i+1] = "-1"
			break
		}
	}
	if err := cmdArtifactImport(negativeMetadata); err == nil ||
		!strings.Contains(err.Error(), "正整数限制") {
		t.Fatalf("expected negative metadata limit to be rejected, got %v", err)
	}
}


func TestOpenPrivateTraceFileRestrictsNewAndExistingFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file access is governed by ACLs")
	}
	root := t.TempDir()
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{name: "new file", mode: 0},
		{name: "existing permissive file", mode: 0o644},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.name+".jsonl")
			if tc.mode != 0 {
				if err := os.WriteFile(path, []byte("existing trace\n"), tc.mode); err != nil {
					t.Fatalf("create existing trace file: %v", err)
				}
			}
			f, err := openPrivateTraceFile(path)
			if err != nil {
				t.Fatalf("open private trace file: %v", err)
			}
			if err := f.Close(); err != nil {
				t.Fatalf("close trace file: %v", err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("stat trace file: %v", err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("trace file mode = %#o, want 0600", got)
			}
		})
	}
}
