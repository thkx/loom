package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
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
