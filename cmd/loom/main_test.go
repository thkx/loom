package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/internal/memoryeval"
	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/trace"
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

func TestSetupTracingOpenFailureDisablesPreviousExporter(t *testing.T) {
	var previous bytes.Buffer
	trace.SetDefaultExporter(trace.NewJSONLExporter(&previous))
	t.Cleanup(func() { trace.SetDefaultExporter(trace.NoopExporter{}) })

	// A directory cannot be opened as an append-only trace file.
	t.Setenv("LOOM_TRACE", t.TempDir())
	closeFn := setupTracing()
	closeFn()

	_, span := trace.Start(context.Background(), "after-open-failure")
	span.End(nil)
	if previous.Len() != 0 {
		t.Fatalf("stale exporter received a span after tracing setup failed: %s", previous.String())
	}
}

func TestSetupTracingCreatesPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("LOOM_TRACE", path)

	closeFn := setupTracing()
	closeFn()

	assertTraceFilePrivate(t, path)
}

func TestSetupTracingCloseDisablesFileExporter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("LOOM_TRACE", path)

	closeFn := setupTracing()
	closeFn()

	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat trace file before post-close span: %v", err)
	}
	_, span := trace.Start(context.Background(), "after-close")
	span.End(nil)
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat trace file after post-close span: %v", err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("trace file grew after exporter shutdown: before=%d after=%d", before.Size(), after.Size())
	}
}

func TestSetupTracingRestrictsExistingFilePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := os.WriteFile(path, []byte("existing trace\\n"), 0o644); err != nil {
		t.Fatalf("create existing trace file: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("set permissive mode: %v", err)
	}
	t.Setenv("LOOM_TRACE", path)

	closeFn := setupTracing()
	closeFn()

	assertTraceFilePrivate(t, path)
}

func assertTraceFilePrivate(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat trace file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("trace file permissions = %04o, want 0600", got)
	}
}

func TestMemoryImportCommandCreatesArchiveInExplicitWorkspace(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	destinationDir := filepath.Join(root, "destination")
	if err := os.Mkdir(sourceDir, 0o700); err != nil {
		t.Fatalf("create source workspace: %v", err)
	}
	if err := os.Mkdir(destinationDir, 0o700); err != nil {
		t.Fatalf("create destination workspace: %v", err)
	}
	sourcePath, sourceID, err := resolveWorkspace(sourceDir)
	if err != nil {
		t.Fatalf("resolve source workspace: %v", err)
	}
	sourceStore, err := sqlite.Open(filepath.Join(root, "source.db"))
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	if err := sourceStore.JobStart("cli-import-job", "historical task", sourceID, sourcePath); err != nil {
		t.Fatalf("create source job: %v", err)
	}
	if err := sourceStore.SaveStep("cli-import-job", "inspect", "coder", "inspect", "pending", "", "", nil); err != nil {
		t.Fatalf("create source step: %v", err)
	}
	if err := sourceStore.AppendEvent(eventlog.Row{
		ID: "cli-import-event", SessionID: "cli-import-job:inspect", Seq: 0,
		Kind: "tool_call", Time: time.Unix(123, 0), Payload: `{"result":"cli-import-evidence"}`,
	}); err != nil {
		t.Fatalf("append source event: %v", err)
	}
	var archive bytes.Buffer
	if _, err := sourceStore.ExportWorkspace(context.Background(), sourceID, sourcePath, &archive); err != nil {
		t.Fatalf("export source workspace: %v", err)
	}
	if err := sourceStore.Close(); err != nil {
		t.Fatalf("close source store: %v", err)
	}
	archivePath := filepath.Join(root, "memory.jsonl")
	if err := os.WriteFile(archivePath, archive.Bytes(), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	destinationDB := filepath.Join(root, "destination.db")
	if err := cmdMemoryImport([]string{"-db", destinationDB, "-workdir", destinationDir, "-in", archivePath}); err != nil {
		t.Fatalf("run memory import command: %v", err)
	}
	if err := cmdMemoryImport([]string{"-db", destinationDB, "-workdir", destinationDir, "-in", archivePath}); err == nil {
		t.Fatal("expected duplicate import into a non-empty destination to be rejected")
	}
	destinationPath, destinationID, err := resolveWorkspace(destinationDir)
	if err != nil {
		t.Fatalf("resolve destination workspace: %v", err)
	}
	store, err := sqlite.Open(destinationDB)
	if err != nil {
		t.Fatalf("open imported store: %v", err)
	}
	defer store.Close()
	mode, err := store.JobExecutionMode("cli-import-job")
	if err != nil || mode != "archive" {
		t.Fatalf("imported job mode=%q err=%v", mode, err)
	}
	var workspaceID, workspacePath string
	if err := store.DB.QueryRow("SELECT workspace_id,workspace_path FROM jobs WHERE id='cli-import-job'").
		Scan(&workspaceID, &workspacePath); err != nil {
		t.Fatalf("read imported workspace metadata: %v", err)
	}
	if workspaceID != destinationID || workspacePath != destinationPath {
		t.Fatalf("import destination mismatch: id=%q path=%q", workspaceID, workspacePath)
	}
	steps, err := store.LoadSteps("cli-import-job")
	if err != nil {
		t.Fatalf("load imported historical steps: %v", err)
	}
	if steps["inspect"].Status != "pending" {
		t.Fatalf("import changed historical step status: %+v", steps["inspect"])
	}
	events, err := store.LoadEvents("cli-import-job:inspect")
	if err != nil || len(events) != 1 || !strings.Contains(events[0].Payload, "cli-import-evidence") {
		t.Fatalf("imported raw event is unavailable: events=%+v err=%v", events, err)
	}
	hits, err := store.SearchEvents(context.Background(), destinationID, "cli-import-evidence", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("imported redacted event projection is not searchable: hits=%+v err=%v", hits, err)
	}
	var jobs, rawEvents int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id=?", "cli-import-job").Scan(&jobs); err != nil {
		t.Fatalf("count imported job after duplicate attempt: %v", err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", "cli-import-event").Scan(&rawEvents); err != nil {
		t.Fatalf("count imported raw event after duplicate attempt: %v", err)
	}
	if jobs != 1 || rawEvents != 1 {
		t.Fatalf("duplicate import changed destination state: jobs=%d raw_events=%d", jobs, rawEvents)
	}
}

func TestMemoryImportCommandRequiresExplicitDestinationAndArchive(t *testing.T) {
	if err := cmdMemoryImport([]string{"-in", "archive.jsonl"}); err == nil {
		t.Fatal("expected explicit destination workspace to be required")
	}
	if err := cmdMemoryImport([]string{"-workdir", t.TempDir()}); err == nil {
		t.Fatal("expected archive path to be required")
	}
}

func TestMemoryImportCommandRejectsNonexistentDestinationBeforeOpeningDatabase(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(root, "missing-workspace")
	archivePath := filepath.Join(root, "memory.jsonl")
	dbPath := filepath.Join(root, "must-not-be-created.db")
	if err := os.WriteFile(archivePath, []byte("not a valid archive"), 0o600); err != nil {
		t.Fatalf("write archive fixture: %v", err)
	}
	err := cmdMemoryImport([]string{
		"-db", dbPath,
		"-workdir", destination,
		"-in", archivePath,
	})
	if err == nil {
		t.Fatal("expected nonexistent destination workspace to be rejected")
	}
	if _, statErr := os.Stat(dbPath); !os.IsNotExist(statErr) {
		t.Fatalf("destination database must not be created before workspace validation, stat err=%v", statErr)
	}
}

func TestWriteFileAtomicallyNoReplaceKeepsExistingOutputAndCleansTemp(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "memory.jsonl")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := writeFileAtomicallyNoReplace(path, func(out *os.File) error {
		_, err := out.WriteString("replacement")
		return err
	})
	if err == nil {
		t.Fatal("expected no-replace publication to fail")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original" {
		t.Fatalf("existing output changed: %q err=%v", data, err)
	}
	matches, err := filepath.Glob(filepath.Join(root, ".memory.jsonl.tmp-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary files remain: %v err=%v", matches, err)
	}
}

func TestMemoryPurgeWorkspaceDefaultsToDryRunAndRequiresApply(t *testing.T) {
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
	if err := store.JobStart("job-purge-current", "current workspace task", workspaceID, workspacePath); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-purge-other", "other workspace task", "workspace-other", "/work/other"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-purge-current", SessionID: "job-purge-current:step", Seq: 0,
		Kind: "tool_call", Time: time.Unix(123, 0), Payload: `{"text":"workspace purge evidence"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureArtifact(context.Background(), sqlite.ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "ref-purge-current", SourcePath: "notes.txt",
		FileName: "notes.txt", Reader: strings.NewReader("workspace artifact"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	args := []string{"-db", dbPath, "-workdir", root}
	if err := cmdMemoryPurgeWorkspace(args); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, query := range []string{
		"SELECT COUNT(*) FROM jobs WHERE id='job-purge-current'",
		"SELECT COUNT(*) FROM session_events WHERE id='event-purge-current'",
		"SELECT COUNT(*) FROM artifact_refs WHERE id='ref-purge-current'",
	} {
		if err := store.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("dry-run mutated data for %q: count=%d", query, count)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	if err := cmdMemoryPurgeWorkspace(append(args, "-apply")); err != nil {
		t.Fatalf("apply: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for query, want := range map[string]int{
		"SELECT COUNT(*) FROM jobs WHERE id='job-purge-current'":             0,
		"SELECT COUNT(*) FROM jobs WHERE id='job-purge-other'":               1,
		"SELECT COUNT(*) FROM session_events WHERE id='event-purge-current'": 0,
		"SELECT COUNT(*) FROM artifact_refs WHERE id='ref-purge-current'":    0,
	} {
		if err := store.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("query %q count=%d want=%d", query, count, want)
		}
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
	if err := store.JobStart("job-prune-current", "current task", workspaceID, workspacePath); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-prune-other", "other task", "workspace-other", "/work/other"); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Unix(200, 0)
	for _, event := range []eventlog.Row{
		{ID: "event-prune-old", SessionID: "job-prune-current:step", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"old"}`},
		{ID: "event-prune-other", SessionID: "job-prune-other:step", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"other"}`},
	} {
		if err := store.AppendEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.JobEnd("job-prune-current", "done", 0, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.JobEnd("job-prune-other", "done", 0, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	args := []string{"-db", dbPath, "-workdir", root, "-before", cutoff.Format(time.RFC3339)}
	if err := cmdMemoryPruneEvents(args); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", "event-prune-old").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("dry-run deleted data: count=%d", count)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	if err := cmdMemoryPruneEvents(append(args, "-apply")); err != nil {
		t.Fatalf("apply: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for id, want := range map[string]int{"event-prune-old": 0, "event-prune-other": 1} {
		if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("event %s count=%d want=%d", id, count, want)
		}
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", "event-prune-old").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("pruned projection remains: %d", count)
	}
}

func TestResolveWorkspaceCanonicalizesSymlinkAndTreatsMoveAsNewIdentity(t *testing.T) {
	parent := t.TempDir()
	original := filepath.Join(parent, "workspace")
	if err := os.Mkdir(original, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "workspace-alias")
	if err := os.Symlink(original, alias); err != nil {
		t.Fatalf("create workspace symlink: %v", err)
	}

	canonicalPath, canonicalID, err := resolveWorkspace(original)
	if err != nil {
		t.Fatalf("resolve canonical workspace: %v", err)
	}
	aliasPath, aliasID, err := resolveWorkspace(alias)
	if err != nil {
		t.Fatalf("resolve symlink alias: %v", err)
	}
	if aliasPath != canonicalPath || aliasID != canonicalID {
		t.Fatalf("symlink alias changed workspace identity: canonical=(%q,%q) alias=(%q,%q)",
			canonicalPath, canonicalID, aliasPath, aliasID)
	}

	moved := filepath.Join(parent, "workspace-moved")
	if err := os.Rename(original, moved); err != nil {
		t.Fatalf("move workspace directory: %v", err)
	}
	movedPath, movedID, err := resolveWorkspace(moved)
	if err != nil {
		t.Fatalf("resolve moved workspace: %v", err)
	}
	if movedPath == canonicalPath {
		t.Fatalf("moved workspace unexpectedly retained old canonical path %q", movedPath)
	}
	if movedID == canonicalID {
		t.Fatalf("moved workspace unexpectedly retained path-derived identity %q", movedID)
	}
}

func TestSQLiteBackupRestorePreservesWorkspaceIdentityAndFiles(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	markerPath := filepath.Join(workspace, "deliverable.txt")
	if err := os.WriteFile(markerPath, []byte("workspace snapshot marker"), 0o600); err != nil {
		t.Fatalf("write workspace marker: %v", err)
	}

	workspacePath, workspaceID, err := resolveWorkspace(workspace)
	if err != nil {
		t.Fatalf("resolve workspace identity: %v", err)
	}
	dbPath := filepath.Join(root, "loom.db")
	backupPath := filepath.Join(root, "restore-point", "loom.db")
	if err := os.Mkdir(filepath.Dir(backupPath), 0o700); err != nil {
		t.Fatalf("create backup directory: %v", err)
	}

	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open source database: %v", err)
	}
	defer func() { _ = store.Close() }()
	if err := store.JobStart("restore-drill-job", "verify restored workspace lineage", workspaceID, workspacePath); err != nil {
		t.Fatalf("create source Job: %v", err)
	}
	if err := store.BackupTo(context.Background(), backupPath); err != nil {
		t.Fatalf("create online backup: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close source database before restore: %v", err)
	}

	// Simulate an operator restoring the database snapshot to its original
	// configured path while keeping the matching workspace files in place.
	oldDBPath := filepath.Join(root, "loom.before-restore.db")
	if err := os.Rename(dbPath, oldDBPath); err != nil {
		t.Fatalf("move old database aside: %v", err)
	}
	if err := os.Rename(backupPath, dbPath); err != nil {
		t.Fatalf("publish restored database at original path: %v", err)
	}

	restored, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open restored database: %v", err)
	}
	defer restored.Close()

	restoredWorkspaceID, restoredWorkspacePath, err := restored.JobWorkspace("restore-drill-job")
	if err != nil {
		t.Fatalf("read restored Job workspace identity: %v", err)
	}
	if restoredWorkspaceID != workspaceID || restoredWorkspacePath != workspacePath {
		t.Fatalf("restored Job workspace identity = (%q, %q), want (%q, %q)",
			restoredWorkspaceID, restoredWorkspacePath, workspaceID, workspacePath)
	}
	task, err := restored.JobTask("restore-drill-job")
	if err != nil {
		t.Fatalf("read restored Job task: %v", err)
	}
	if task != "verify restored workspace lineage" {
		t.Fatalf("restored Job task = %q", task)
	}
	marker, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read restored workspace file: %v", err)
	}
	if string(marker) != "workspace snapshot marker" {
		t.Fatalf("workspace marker = %q", marker)
	}

	var integrity string
	if err := restored.DB.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatalf("check restored database integrity: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("restored database integrity_check = %q", integrity)
	}
	rows, err := restored.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatalf("check restored database foreign keys: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("restored database contains a foreign-key violation")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate restored foreign-key check: %v", err)
	}
}

func TestMemoryCorpusEvalHitIdentityRejectsMismatchedSourceIDs(t *testing.T) {
	tests := []struct {
		name      string
		hit       api.MemoryHit
		wantKind  memoryeval.EvidenceKind
		wantKey   string
		wantError bool
	}{
		{
			name:     "valid SessionEvent",
			hit:      api.MemoryHit{EvidenceKind: api.MemoryEvidenceSessionEvent, SourceID: "event-1", EventID: "event-1", JobID: "job-1", SessionID: "job-1:step"},
			wantKind: memoryeval.EvidenceKindSessionEvent, wantKey: "session_event:event-1",
		},
		{
			name:      "mismatched SessionEvent SourceID",
			hit:       api.MemoryHit{EvidenceKind: api.MemoryEvidenceSessionEvent, SourceID: "event-other", EventID: "event-1", JobID: "job-1", SessionID: "job-1:step"},
			wantError: true,
		},
		{
			name:     "valid Artifact",
			hit:      api.MemoryHit{EvidenceKind: api.MemoryEvidenceArtifact, SourceID: "artifact:workspace-a:ref-1", Artifact: &api.ArtifactMemoryEvidence{WorkspaceID: "workspace-a", RefID: "ref-1"}},
			wantKind: memoryeval.EvidenceKindArtifact, wantKey: "artifact:artifact:workspace-a:ref-1",
		},
		{
			name:      "mismatched Artifact SourceID",
			hit:       api.MemoryHit{EvidenceKind: api.MemoryEvidenceArtifact, SourceID: "artifact:workspace-a:other", Artifact: &api.ArtifactMemoryEvidence{WorkspaceID: "workspace-a", RefID: "ref-1"}},
			wantError: true,
		},
		{
			name:      "foreign Artifact",
			hit:       api.MemoryHit{EvidenceKind: api.MemoryEvidenceArtifact, SourceID: "artifact:workspace-b:ref-1", Artifact: &api.ArtifactMemoryEvidence{WorkspaceID: "workspace-b", RefID: "ref-1"}},
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kind, key, err := memoryCorpusEvalHitIdentity(tt.hit, "workspace-a")
			if (err != nil) != tt.wantError {
				t.Fatalf("identity validation error = %v, wantError %v", err, tt.wantError)
			}
			if err == nil && (kind != tt.wantKind || key != tt.wantKey) {
				t.Fatalf("identity = (%q, %q), want (%q, %q)", kind, key, tt.wantKind, tt.wantKey)
			}
		})
	}
}

func TestMemoryCorpusEvalManifestRejectsDuplicateJSONKeys(t *testing.T) {
	for name, raw := range map[string]string{
		"duplicate top-level key": `{"version":1,"version":1,"workspace_alias":"ws","workspace_id":"private"}`,
		"duplicate nested key":    `{"version":1,"workspace_alias":"ws","workspace_id":"private","query_sources":[{"query_alias":"q1","query_alias":"q2","job_id":"job"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeMemoryCorpusEvalManifest(strings.NewReader(raw)); err == nil {
				t.Fatal("expected duplicate JSON object key to be rejected")
			}
		})
	}
}

func TestReadBoundedPrivateFileAndSHA256(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-input.json")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	data, err := readBoundedPrivateFile(path, 5)
	if err != nil || string(data) != "hello" {
		t.Fatalf("read bounded input = %q, err=%v", data, err)
	}
	if _, err := readBoundedPrivateFile(path, 4); err == nil {
		t.Fatal("expected oversized private input to be rejected")
	}
	got, err := sha256File(path)
	if err != nil {
		t.Fatalf("hash input: %v", err)
	}
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got != want {
		t.Fatalf("SHA-256 = %q, want %q", got, want)
	}
}

func TestMemoryCorpusEvaluateUsesPrivateSnapshotAndReportsFingerprints(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	const workspaceID = "eval-snapshot-workspace"
	const jobID = "eval-snapshot-job"
	const eventID = "eval-snapshot-event"
	const sessionID = "eval-snapshot-job:step"
	if err := store.JobStart(jobID, "evaluation snapshot fixture", workspaceID, "/work/eval-snapshot"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: eventID, SessionID: sessionID, Seq: 1, Kind: "tool_call",
		Time: time.Unix(100, 0), Payload: `{"text":"evalsnapshotmarker retrieval fixture"}`,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close source store: %v", err)
	}

	snapshotPath := filepath.Join(root, "source-snapshot.sqlite")
	readOnlySource, err := sqlite.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("open source for bootstrap snapshot: %v", err)
	}
	if err := readOnlySource.BackupTo(context.Background(), snapshotPath); err != nil {
		t.Fatalf("create bootstrap snapshot: %v", err)
	}
	if err := readOnlySource.Close(); err != nil {
		t.Fatalf("close snapshot source: %v", err)
	}
	if err := os.Chmod(snapshotPath, 0o600); err != nil {
		t.Fatalf("secure bootstrap snapshot: %v", err)
	}
	snapshotDigest, err := sha256File(snapshotPath)
	if err != nil {
		t.Fatalf("hash bootstrap snapshot: %v", err)
	}
	manifestPath := filepath.Join(root, "source-manifest.private.json")
	manifest := fmt.Sprintf(`{"version":1,"workspace_alias":"ws-alias","workspace_id":"eval-snapshot-workspace","generated_at":"2026-12-26T00:00:00Z","database_snapshot_sha256":"%s","query_sources":[{"query_alias":"q-alias","job_id":"eval-snapshot-job"}],"evidence_sources":[{"evidence_alias":"ev-alias","kind":"session_event","job_id":"eval-snapshot-job","event_id":"eval-snapshot-event","session_id":"eval-snapshot-job:step"}]}`, snapshotDigest)
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write private manifest: %v", err)
	}
	datasetPath := filepath.Join(root, "dataset.jsonl")
	dataset := `{"query_id":"q-alias","workspace_id":"synthetic-workspace:ws-alias","query":"evalsnapshotmarker","relevant_evidence":[{"kind":"session_event","id":"ev-alias"}],"category":"integration","split":"evaluation"}` + "\n"
	if err := os.WriteFile(datasetPath, []byte(dataset), 0o600); err != nil {
		t.Fatalf("write anonymous dataset: %v", err)
	}
	reportPath := filepath.Join(root, "report.json")
	if err := cmdMemoryCorpusEvaluate([]string{
		"-snapshot", snapshotPath, "-manifest", manifestPath, "-dataset", datasetPath, "-out", reportPath,
	}); err != nil {
		t.Fatalf("evaluate local corpus: %v", err)
	}
	report, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	for _, field := range []string{
		"\"manifest_sha256\"", "\"dataset_sha256\"", "\"database_snapshot_sha256\"",
		"\"code_revision\"", "\"go_version\"", "\"retriever_version\"",
	} {
		if !strings.Contains(string(report), field) {
			t.Errorf("report is missing metadata field %s: %s", field, report)
		}
	}
	if !strings.Contains(string(report), `"retriever_version": "sqlite-search-events-v1"`) {
		t.Fatalf("default evaluator report does not identify the SessionEvent-only retriever: %s", report)
	}
	for _, privateValue := range []string{workspaceID, jobID, eventID, "evalsnapshotmarker"} {
		if strings.Contains(string(report), privateValue) {
			t.Errorf("private source value %q leaked into report", privateValue)
		}
	}
	info, err := os.Stat(reportPath)
	if err != nil {
		t.Fatalf("stat report: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("report permissions = %04o, want 0600", got)
	}

	if err := os.WriteFile(snapshotPath, []byte("tampered snapshot"), 0o600); err != nil {
		t.Fatalf("tamper snapshot fixture: %v", err)
	}
	mismatchReport := filepath.Join(root, "mismatch-report.json")
	if err := cmdMemoryCorpusEvaluate([]string{
		"-snapshot", snapshotPath, "-manifest", manifestPath, "-dataset", datasetPath, "-out", mismatchReport,
	}); err == nil || !strings.Contains(err.Error(), "fingerprint does not match") {
		t.Fatalf("tampered source snapshot error = %v, want fingerprint mismatch", err)
	}
	if _, err := os.Stat(mismatchReport); !os.IsNotExist(err) {
		t.Fatalf("mismatched snapshot unexpectedly produced a report: stat err=%v", err)
	}
}

func TestMemoryCorpusEvalRetrieverInfo(t *testing.T) {
	tests := []struct {
		name        string
		version     string
		description string
	}{
		{name: "session_event", version: memoryCorpusRetrieverVersionSessionEvent, description: "SessionEvent Store.SearchEvents"},
		{name: "combined", version: memoryCorpusRetrieverVersionCombined, description: "combined Store.Search (SessionEvent + policy-enabled Artifact)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version, description, err := memoryCorpusEvalRetrieverInfo(tt.name)
			if err != nil {
				t.Fatal(err)
			}
			if version != tt.version || description != tt.description {
				t.Fatalf("retriever info = (%q, %q), want (%q, %q)", version, description, tt.version, tt.description)
			}
		})
	}
	if _, _, err := memoryCorpusEvalRetrieverInfo("unknown"); err == nil {
		t.Fatal("expected unsupported retriever to be rejected")
	}
}

func TestMemoryCorpusEvalRetrieverLabelScope(t *testing.T) {
	queries := []memoryeval.Query{{
		QueryID: "q1", Split: "evaluation",
		RelevantEvidence:          []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindSessionEvent, ID: "e1"}},
		PartiallyRelevantEvidence: []memoryeval.EvidenceRef{{Kind: memoryeval.EvidenceKindArtifact, ID: "a1"}},
	}}
	if err := validateMemoryCorpusEvalRetrieverLabels(queries, "evaluation", "session_event"); err == nil {
		t.Fatal("expected Artifact label to be rejected by the SessionEvent-only baseline")
	}
	if err := validateMemoryCorpusEvalRetrieverLabels(queries, "evaluation", "combined"); err != nil {
		t.Fatalf("combined retriever rejected mixed-source labels: %v", err)
	}
	if err := validateMemoryCorpusEvalRetrieverLabels(queries, "development", "session_event"); err != nil {
		t.Fatalf("labels from a different split should not affect this run: %v", err)
	}
	if err := validateMemoryCorpusEvalRetrieverLabels(queries, "evaluation", "unknown"); err == nil {
		t.Fatal("expected unknown retriever to be rejected")
	}
}

func TestMemoryCorpusReportCommandWritesPrivateAggregateAndRefusesOverwrite(t *testing.T) {
	root := t.TempDir()
	worksheetPath := filepath.Join(root, "annotation-worksheet.json")
	manifestPath := filepath.Join(root, "source-manifest.private.json")
	reportPath := filepath.Join(root, "annotation-report.json")
	worksheet := `{
		"version": 1,
		"workspace_alias": "ws",
		"queries": [{
			"query_alias": "q1",
			"query_seed": "PRIVATE QUERY TEXT",
			"category": "literal",
			"split": "evaluation",
			"candidates": [{
				"evidence_alias": "ev1",
				"kind": "session_event",
				"candidate_relation": "originating_job",
				"excerpt": "PRIVATE SOURCE EXCERPT",
				"label": "relevant"
			}]
		}]
	}`
	manifest := `{
		"version": 1,
		"workspace_alias": "ws",
		"workspace_id": "PRIVATE WORKSPACE ID",
		"generated_at": "2026-12-26T00:00:00Z",
		"query_sources": [{"query_alias":"q1","job_id":"PRIVATE JOB ID"}],
		"evidence_sources": [{
			"evidence_alias":"ev1",
			"kind":"session_event",
			"job_id":"PRIVATE SOURCE JOB",
			"event_id":"PRIVATE EVENT ID",
			"session_id":"PRIVATE SESSION ID"
		}]
	}`
	if err := os.WriteFile(worksheetPath, []byte(worksheet), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	args := []string{"-worksheet", worksheetPath, "-manifest", manifestPath, "-out", reportPath}
	if err := cmdMemoryCorpusReport(args); err != nil {
		t.Fatalf("run corpus report command: %v", err)
	}
	reportBytes, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read aggregate report: %v", err)
	}
	for _, expected := range []string{`"queries": 1`, `"candidates": 1`, `"relevant": 1`, `"split_isolation": "pass"`} {
		if !strings.Contains(string(reportBytes), expected) {
			t.Errorf("aggregate report missing %q: %s", expected, reportBytes)
		}
	}
	for _, privateValue := range []string{
		"PRIVATE QUERY TEXT", "PRIVATE SOURCE EXCERPT", "PRIVATE WORKSPACE ID",
		"PRIVATE JOB ID", "PRIVATE SOURCE JOB", "PRIVATE EVENT ID", "PRIVATE SESSION ID",
	} {
		if strings.Contains(string(reportBytes), privateValue) {
			t.Errorf("aggregate report leaked private value %q", privateValue)
		}
	}
	info, err := os.Stat(reportPath)
	if err != nil {
		t.Fatalf("stat aggregate report: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("aggregate report permissions = %04o, want 0600", got)
	}

	if err := os.WriteFile(reportPath, []byte("preserve-existing-report"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdMemoryCorpusReport(args); err == nil {
		t.Fatal("expected report command to refuse overwriting an existing file")
	}
	preserved, err := os.ReadFile(reportPath)
	if err != nil || string(preserved) != "preserve-existing-report" {
		t.Fatalf("existing report changed: %q err=%v", preserved, err)
	}
}

func TestMemoryCorpusReportCommandRequiresAllPaths(t *testing.T) {
	if err := cmdMemoryCorpusReport([]string{"-worksheet", "worksheet.json", "-manifest", "manifest.json"}); err == nil {
		t.Fatal("expected worksheet, manifest, and output paths to be required")
	}
}


func TestMemoryCorpusBootstrapRetainsExactPrivateSourceSnapshot(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	_, workspaceID, err := resolveWorkspace(workspace)
	if err != nil {
		t.Fatalf("resolve workspace: %v", err)
	}
	dbPath := filepath.Join(root, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	const jobID = "bootstrap-snapshot-job"
	if err := store.JobStart(jobID, "bootstrap snapshot fixture", workspaceID, workspace); err != nil {
		t.Fatalf("start fixture Job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "bootstrap-snapshot-event", SessionID: jobID + ":step", Seq: 1,
		Kind: "assistant_message", Time: time.Unix(200, 0),
		Payload: `{"text":"bootstrap snapshot retrieval evidence"}`,
	}); err != nil {
		t.Fatalf("append fixture event: %v", err)
	}
	if err := store.JobEnd(jobID, "done", 0, map[string]any{"ok": true}, ""); err != nil {
		t.Fatalf("finish fixture Job: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close source store: %v", err)
	}

	outDir := filepath.Join(root, "private-corpus")
	if err := cmdMemoryCorpusBootstrap([]string{
		"-db", dbPath, "-workdir", workspace, "-out", outDir,
	}); err != nil {
		t.Fatalf("bootstrap private corpus: %v", err)
	}
	dirInfo, err := os.Stat(outDir)
	if err != nil {
		t.Fatalf("stat private corpus directory: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("corpus directory permissions = %04o, want 0700", got)
	}
	snapshotPath := filepath.Join(outDir, "source-snapshot.sqlite")
	snapshotInfo, err := os.Stat(snapshotPath)
	if err != nil {
		t.Fatalf("bootstrap snapshot was not retained: %v", err)
	}
	if got := snapshotInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("source snapshot permissions = %04o, want 0600", got)
	}
	digest, err := sha256File(snapshotPath)
	if err != nil {
		t.Fatalf("hash retained source snapshot: %v", err)
	}
	manifestFile, err := os.Open(filepath.Join(outDir, "source-manifest.private.json"))
	if err != nil {
		t.Fatalf("open private manifest: %v", err)
	}
	manifest, decodeErr := decodeMemoryCorpusEvalManifest(manifestFile)
	closeErr := manifestFile.Close()
	if decodeErr != nil {
		t.Fatalf("decode private manifest: %v", decodeErr)
	}
	if closeErr != nil {
		t.Fatalf("close private manifest: %v", closeErr)
	}
	if manifest.DatabaseSnapshotSHA256 != digest {
		t.Fatalf("manifest snapshot digest = %q, want %q", manifest.DatabaseSnapshotSHA256, digest)
	}
	snapshot, err := sqlite.OpenReadOnly(snapshotPath)
	if err != nil {
		t.Fatalf("open retained source snapshot read-only: %v", err)
	}
	defer snapshot.Close()
	gotWorkspace, _, err := snapshot.JobWorkspace(jobID)
	if err != nil || gotWorkspace != workspaceID {
		t.Fatalf("retained snapshot Job workspace = %q, err=%v; want %q", gotWorkspace, err, workspaceID)
	}
}
