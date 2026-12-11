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
