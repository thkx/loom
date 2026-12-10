package main

import (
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

func TestInspectExecutionViewReadsExistingJobWithoutModelConfiguration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.JobStart("job-inspect", "Inspect this persisted task.", "workspace", "/workspace"); err != nil {
		store.Close()
		t.Fatalf("start Job: %v", err)
	}
	if err := store.JobEnd("job-inspect", "done", 0, "Verified result.", ""); err != nil {
		store.Close()
		t.Fatalf("finish Job: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close setup store: %v", err)
	}

	data, err := inspectExecutionView(dbPath, "job-inspect")
	if err != nil {
		t.Fatalf("inspect existing Job: %v", err)
	}
	output := string(data)
	for _, expected := range []string{"\"job_id\": \"job-inspect\"", "\"task\": \"Inspect this persisted task.\"", "\"status\": \"done\"", "\"events\": []", "\"delegations\": []"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("execution view JSON is missing %q: %s", expected, output)
		}
	}
	if _, err := inspectExecutionView(dbPath, "missing-job"); err == nil {
		t.Fatal("expected missing Job inspection to fail")
	}
	missingDB := filepath.Join(t.TempDir(), "must-not-be-created.db")
	if _, err := inspectExecutionView(missingDB, "job-1"); err == nil {
		t.Fatal("expected inspection of a missing database to fail")
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("inspect unexpectedly created a missing database: stat err=%v", err)
	}
}

func TestInspectCommandRequiresOneJobID(t *testing.T) {
	if err := cmdInspect(nil); err == nil {
		t.Fatal("expected inspect command without a Job ID to fail")
	}
	if err := cmdInspect([]string{"job-1", "extra"}); err == nil {
		t.Fatal("expected inspect command with extra positional arguments to fail")
	}
}
