package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/exec/bwrap"
	"github.com/thkx/loom/plugins/exec/docker"
	"github.com/thkx/loom/plugins/exec/local"
	"github.com/thkx/loom/plugins/exec/seatbelt"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/pack/code"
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

func TestExecutorForRootPreservesSandboxConfiguration(t *testing.T) {
	root := t.TempDir()
	tests := []struct {
		name string
		exec code.Exec
	}{
		{name: "local", exec: &local.Executor{Root: t.TempDir(), Timeout: 17 * time.Second, MaxOut: 1234}},
		{name: "docker", exec: &docker.Executor{Root: t.TempDir(), Bin: "podman", Image: "test-image", Memory: "2g", CPUs: "1.5", Pids: 64, Network: "bridge", Runtime: "runsc", Env: []string{"A=B"}, Timeout: 19 * time.Second, MaxOut: 2345}},
		{name: "bubblewrap", exec: &bwrap.Executor{Root: t.TempDir(), Bin: "bwrap-custom", Memory: "1g", CPUs: "2", Pids: 32, Network: true, Env: []string{"B=C"}, Timeout: 23 * time.Second, MaxOut: 3456}},
		{name: "seatbelt", exec: &seatbelt.Executor{Root: t.TempDir(), DataRoot: "/private/loom-data", Network: true, Env: []string{"C=D"}, Timeout: 29 * time.Second, MaxOut: 4567}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := executorForRoot(tt.exec, root)
			if err != nil {
				t.Fatalf("clone executor for Job root: %v", err)
			}
			if got == tt.exec {
				t.Fatal("Job executor reused the shared executor instance")
			}
			if gotRoot := executorRootForTest(got); gotRoot != root {
				t.Fatalf("Job executor root = %q, want %q", gotRoot, root)
			}
			if originalRoot := executorRootForTest(tt.exec); originalRoot == root {
				t.Fatal("cloning mutated the shared executor root")
			}

			switch original := tt.exec.(type) {
			case *local.Executor:
				want := *original
				want.Root = root
				if !reflect.DeepEqual(got, &want) {
					t.Fatalf("local executor config changed: got %#v want %#v", got, &want)
				}
			case *docker.Executor:
				want := *original
				want.Root = root
				want.Env = append([]string(nil), original.Env...)
				if !reflect.DeepEqual(got, &want) {
					t.Fatalf("docker executor config changed: got %#v want %#v", got, &want)
				}
				original.Env[0] = "MUTATED"
				if got.(*docker.Executor).Env[0] != "A=B" {
					t.Fatal("docker Job executor shares mutable Env with the global executor")
				}
			case *bwrap.Executor:
				want := *original
				want.Root = root
				want.Env = append([]string(nil), original.Env...)
				if !reflect.DeepEqual(got, &want) {
					t.Fatalf("bubblewrap executor config changed: got %#v want %#v", got, &want)
				}
				original.Env[0] = "MUTATED"
				if got.(*bwrap.Executor).Env[0] != "B=C" {
					t.Fatal("bubblewrap Job executor shares mutable Env with the global executor")
				}
			case *seatbelt.Executor:
				want := *original
				want.Root = root
				want.Env = append([]string(nil), original.Env...)
				if !reflect.DeepEqual(got, &want) {
					t.Fatalf("seatbelt executor config changed: got %#v want %#v", got, &want)
				}
				original.Env[0] = "MUTATED"
				if got.(*seatbelt.Executor).Env[0] != "C=D" {
					t.Fatal("seatbelt Job executor shares mutable Env with the global executor")
				}
			default:
				t.Fatalf("unexpected executor type %T", tt.exec)
			}
		})
	}
}

func executorRootForTest(exec code.Exec) string {
	switch current := exec.(type) {
	case *local.Executor:
		return current.Root
	case *docker.Executor:
		return current.Root
	case *bwrap.Executor:
		return current.Root
	case *seatbelt.Executor:
		return current.Root
	default:
		return ""
	}
}

func TestExecutorForRootRejectsInvalidRootsAndUnknownExecutors(t *testing.T) {
	validRoot := t.TempDir()
	exec := &local.Executor{Root: validRoot}
	for _, root := range []string{"", "relative/path", filepath.Join(validRoot, "..", "other")} {
		if _, err := executorForRoot(exec, root); err == nil {
			t.Errorf("executorForRoot accepted invalid root %q", root)
		}
	}
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := executorForRoot(exec, file); err == nil {
		t.Fatal("executorForRoot accepted a file as a workspace root")
	}
	if _, err := executorForRoot(unsupportedExecForTest{}, validRoot); err == nil {
		t.Fatal("executorForRoot accepted an unsupported executor")
	}
}

type unsupportedExecForTest struct{}

func (unsupportedExecForTest) Run(context.Context, string, string, []string) (string, string, error) {
	return "", "", nil
}

func TestBuildJobScopedToolsBindAllFileOperationsToOneRoot(t *testing.T) {
	sharedRoot := t.TempDir()
	jobRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(sharedRoot, "parent-only.txt"), []byte("parent"), 0o600); err != nil {
		t.Fatal(err)
	}

	tools, err := buildJobScopedTools(&local.Executor{Root: sharedRoot, Timeout: time.Second, MaxOut: 1024}, jobRoot)
	if err != nil {
		t.Fatalf("build Job-scoped tools: %v", err)
	}
	for _, name := range []string{"read_file", "write_file", "run_command", "list_dir", "stat_path"} {
		if tools[name] == nil {
			t.Fatalf("Job-scoped tool %q is missing", name)
		}
	}

	if _, err := tools["write_file"].Fn(context.Background(), []byte(`{"path":"child.txt","content":"child"}`)); err != nil {
		t.Fatalf("write in Job root: %v", err)
	}
	got, err := tools["read_file"].Fn(context.Background(), []byte(`{"path":"child.txt"}`))
	if err != nil || got != "child" {
		t.Fatalf("read in Job root = %q, %v", got, err)
	}
	listing, err := tools["list_dir"].Fn(context.Background(), []byte(`{"path":""}`))
	if err != nil || !strings.Contains(listing, "child.txt") || strings.Contains(listing, "parent-only.txt") {
		t.Fatalf("Job root listing crossed workspace roots: %q, %v", listing, err)
	}
	stat, err := tools["stat_path"].Fn(context.Background(), []byte(`{"path":"child.txt"}`))
	if err != nil || !strings.Contains(stat, `"exists":true`) {
		t.Fatalf("stat in Job root = %q, %v", stat, err)
	}
	if _, err := os.Stat(filepath.Join(sharedRoot, "child.txt")); !os.IsNotExist(err) {
		t.Fatalf("Job write leaked into shared parent root: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(jobRoot, "child.txt")); err != nil || string(got) != "child" {
		t.Fatalf("Job root file = %q, %v", got, err)
	}
}


// TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint exercises two
// independently constructed Child tool sets concurrently. This is a tool-root
// isolation test; the Orchestrator-level concurrent delegation E2E remains separate.
func TestConcurrentJobScopedToolsKeepChildFilesAndListingsDisjoint(t *testing.T) {
	parentRoot := t.TempDir()
	childRoots := []string{t.TempDir(), t.TempDir()}
	if err := os.WriteFile(filepath.Join(parentRoot, "parent-only.txt"), []byte("parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childRoots[1], "peer-secret.txt"), []byte("peer-b"), 0o600); err != nil {
		t.Fatal(err)
	}

	sharedExecutor := &local.Executor{Root: parentRoot, Timeout: time.Second, MaxOut: 1024}
	toolSets := make([]map[string]*api.Tool, len(childRoots))
	for i, root := range childRoots {
		tools, err := buildJobScopedTools(sharedExecutor, root)
		if err != nil {
			t.Fatalf("build Child %d tools: %v", i, err)
		}
		toolSets[i] = tools
	}

	start := make(chan struct{})
	errs := make(chan error, len(toolSets))
	var wg sync.WaitGroup
	for i, tools := range toolSets {
		i, tools := i, tools
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			name := fmt.Sprintf("child-%d.txt", i)
			args, _ := json.Marshal(map[string]string{"path": name, "content": name})
			if _, err := tools["write_file"].Fn(context.Background(), args); err != nil {
				errs <- fmt.Errorf("Child %d write: %w", i, err)
				return
			}
			listing, err := tools["list_dir"].Fn(context.Background(), []byte(`{"path":""}`))
			if err != nil {
				errs <- fmt.Errorf("Child %d list: %w", i, err)
				return
			}
			peerName := fmt.Sprintf("child-%d.txt", 1-i)
			if strings.Contains(listing, peerName) || strings.Contains(listing, "parent-only.txt") {
				errs <- fmt.Errorf("Child %d listing exposed another root: %s", i, listing)
				return
			}
			if i == 0 && strings.Contains(listing, "peer-secret.txt") {
				errs <- fmt.Errorf("Child 0 listing exposed Child 1 secret: %s", listing)
			}
			if _, err := tools["read_file"].Fn(context.Background(), []byte(`{"path":"../peer-secret.txt"}`)); err == nil {
				errs <- fmt.Errorf("Child %d read_file accepted a path outside its root", i)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for i, root := range childRoots {
		name := fmt.Sprintf("child-%d.txt", i)
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != name {
			t.Errorf("Child %d output = %q, %v", i, data, err)
		}
		if _, err := os.Stat(filepath.Join(parentRoot, name)); !os.IsNotExist(err) {
			t.Errorf("Child %d output leaked into Parent root: %v", i, err)
		}
	}
	if _, err := os.Stat(filepath.Join(parentRoot, "parent-only.txt")); err != nil {
		t.Errorf("Parent marker changed or disappeared: %v", err)
	}
}
