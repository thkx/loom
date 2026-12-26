package code

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

type recordingExec struct {
	dir string
	cmd string
}

func (e *recordingExec) Run(_ context.Context, dir, cmd string, _ []string) (string, string, error) {
	e.dir, e.cmd = dir, cmd
	return "ok", "", nil
}

func findTool(t *testing.T, tools []*api.Tool, name string) *api.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %q not found", name)
	return nil
}

func TestToolsAreFreshAndBoundToPackRootAndExec(t *testing.T) {
	rootA, rootB := t.TempDir(), t.TempDir()
	execA, execB := &recordingExec{}, &recordingExec{}
	packA := &Pack{Root: rootA, Exec: execA}
	packB := &Pack{Root: rootB, Exec: execB}

	toolsA, toolsB := packA.Tools(), packB.Tools()
	for _, name := range []string{"read_file", "write_file", "run_command"} {
		if findTool(t, toolsA, name) == findTool(t, toolsB, name) {
			t.Fatalf("%s tool instance was shared between packs", name)
		}
	}

	writeA := findTool(t, toolsA, "write_file")
	if _, err := writeA.Fn(context.Background(), json.RawMessage(`{"path":"nested/value.txt","content":"A"}`)); err != nil {
		t.Fatalf("write through pack A: %v", err)
	}
	readA := findTool(t, toolsA, "read_file")
	got, err := readA.Fn(context.Background(), json.RawMessage(`{"path":"nested/value.txt"}`))
	if err != nil || got != "A" {
		t.Fatalf("read through pack A = %q, %v; want A, nil", got, err)
	}
	readB := findTool(t, toolsB, "read_file")
	if _, err := readB.Fn(context.Background(), json.RawMessage(`{"path":"nested/value.txt"}`)); err == nil {
		t.Fatal("pack B unexpectedly read pack A's file")
	}
	if _, err := os.Stat(filepath.Join(rootB, "nested", "value.txt")); !os.IsNotExist(err) {
		t.Fatalf("pack B root unexpectedly contains pack A's file: %v", err)
	}

	runA := findTool(t, toolsA, "run_command")
	if _, err := runA.Fn(context.Background(), json.RawMessage(`{"cmd":"test-a","dir":"sub"}`)); err != nil {
		t.Fatalf("run command through pack A: %v", err)
	}
	runB := findTool(t, toolsB, "run_command")
	if _, err := runB.Fn(context.Background(), json.RawMessage(`{"cmd":"test-b","dir":"other"}`)); err != nil {
		t.Fatalf("run command through pack B: %v", err)
	}
	if execA.cmd != "test-a" || execA.dir != "sub" {
		t.Fatalf("pack A executor got cmd=%q dir=%q", execA.cmd, execA.dir)
	}
	if execB.cmd != "test-b" || execB.dir != "other" {
		t.Fatalf("pack B executor got cmd=%q dir=%q", execB.cmd, execB.dir)
	}
}

func TestFileToolsRejectSymlinkEscapeThroughRootOperations(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	tools := (&Pack{Root: root}).Tools()
	read := findTool(t, tools, "read_file")
	if _, err := read.Fn(context.Background(), json.RawMessage(`{"path":"escape/secret.txt"}`)); err == nil {
		t.Fatal("read_file unexpectedly followed symlink outside workspace root")
	}
	write := findTool(t, tools, "write_file")
	if _, err := write.Fn(context.Background(), json.RawMessage(`{"path":"escape/created.txt","content":"outside-write"}`)); err == nil {
		t.Fatal("write_file unexpectedly followed symlink outside workspace root")
	}
	if _, err := os.Stat(filepath.Join(outside, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("write escaped workspace root: %v", err)
	}
}

func TestCodeToolsRejectSymlinkedWorkspaceRoot(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "secret.txt"), []byte("outside-root"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "workspace-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	read := findTool(t, (&Pack{Root: link + string(os.PathSeparator)}).Tools(), "read_file")
	if _, err := read.Fn(context.Background(), json.RawMessage(`{"path":"secret.txt"}`)); err == nil {
		t.Fatal("read_file unexpectedly accepted a symlinked workspace root")
	}
}
