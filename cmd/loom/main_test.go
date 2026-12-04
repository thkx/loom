package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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


func TestWriteFileAtomicallyNoReplacePublishesCompleteFile(t *testing.T) {
	root := t.TempDir()
	outPath := filepath.Join(root, "memory.jsonl")
	err := writeFileAtomicallyNoReplace(outPath, func(out *os.File) error {
		if _, err := out.WriteString("complete archive"); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("publish export: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read published export: %v", err)
	}
	if string(data) != "complete archive" {
		t.Fatalf("unexpected published contents: %q", data)
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat published export: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("published export permissions = %04o, want 0600", info.Mode().Perm())
	}
	matches, err := filepath.Glob(filepath.Join(root, ".memory.jsonl.tmp-*"))
	if err != nil {
		t.Fatalf("find temporary files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files remain after publish: %v", matches)
	}
}

func TestWriteFileAtomicallyNoReplaceCleansUpAfterWriteFailure(t *testing.T) {
	root := t.TempDir()
	outPath := filepath.Join(root, "memory.jsonl")
	writeErr := os.ErrInvalid
	err := writeFileAtomicallyNoReplace(outPath, func(out *os.File) error {
		if _, err := out.WriteString("partial archive"); err != nil {
			return err
		}
		return writeErr
	})
	if !errors.Is(err, writeErr) {
		t.Fatalf("expected injected write error, got %v", err)
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("failed export must not publish final path, stat err=%v", err)
	}
	matches, err := filepath.Glob(filepath.Join(root, ".memory.jsonl.tmp-*"))
	if err != nil {
		t.Fatalf("find temporary files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files remain after failed export: %v", matches)
	}
}

func TestWriteFileAtomicallyNoReplacePreservesExistingFile(t *testing.T) {
	root := t.TempDir()
	outPath := filepath.Join(root, "memory.jsonl")
	if err := os.WriteFile(outPath, []byte("existing archive"), 0o600); err != nil {
		t.Fatalf("create existing export: %v", err)
	}
	err := writeFileAtomicallyNoReplace(outPath, func(out *os.File) error {
		_, err := out.WriteString("replacement archive")
		return err
	})
	if err == nil {
		t.Fatal("expected existing output path to reject publication")
	}
	data, readErr := os.ReadFile(outPath)
	if readErr != nil {
		t.Fatalf("read existing export: %v", readErr)
	}
	if string(data) != "existing archive" {
		t.Fatalf("existing export was modified: %q", data)
	}
	matches, globErr := filepath.Glob(filepath.Join(root, ".memory.jsonl.tmp-*"))
	if globErr != nil {
		t.Fatalf("find temporary files: %v", globErr)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files remain after rejected publish: %v", matches)
	}
}


func TestWriteFileAtomicallyNoReplaceAllowsOnlyOneConcurrentPublisher(t *testing.T) {
	root := t.TempDir()
	outPath := filepath.Join(root, "memory.jsonl")
	start := make(chan struct{})
	errs := make(chan error, 2)
	payloads := []string{"archive from writer A", "archive from writer B"}

	for _, payload := range payloads {
		payload := payload
		go func() {
			<-start
			errs <- writeFileAtomicallyNoReplace(outPath, func(out *os.File) error {
				_, err := out.WriteString(payload)
				return err
			})
		}()
	}
	close(start)

	successes := 0
	for range payloads {
		if err := <-errs; err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successful publishers = %d, want exactly 1", successes)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read published archive: %v", err)
	}
	if string(data) != payloads[0] && string(data) != payloads[1] {
		t.Fatalf("published data is partial or unexpected: %q", data)
	}
	matches, err := filepath.Glob(filepath.Join(root, ".memory.jsonl.tmp-*"))
	if err != nil {
		t.Fatalf("find temporary files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary files remain after concurrent publish: %v", matches)
	}
}
