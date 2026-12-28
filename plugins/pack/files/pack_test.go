package files

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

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

func TestListDirRejectsMalformedArguments(t *testing.T) {
	list := findTool(t, (&Pack{Root: t.TempDir()}).Tools(), "list_dir")
	if _, err := list.Fn(context.Background(), json.RawMessage(`{"path":`)); err == nil {
		t.Fatal("list_dir unexpectedly accepted malformed JSON")
	}
}

func TestToolsAreFreshAndBoundToPackRoot(t *testing.T) {
	rootA, rootB := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(rootA, "only-a.txt"), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "only-b.txt"), []byte("B"), 0o600); err != nil {
		t.Fatal(err)
	}

	toolsA := (&Pack{Root: rootA}).Tools()
	toolsB := (&Pack{Root: rootB}).Tools()
	for _, name := range []string{"list_dir", "stat_path"} {
		if findTool(t, toolsA, name) == findTool(t, toolsB, name) {
			t.Fatalf("%s tool instance was shared between packs", name)
		}
	}

	listA, err := findTool(t, toolsA, "list_dir").Fn(context.Background(), json.RawMessage(`{"path":""}`))
	if err != nil {
		t.Fatalf("list pack A: %v", err)
	}
	if !strings.Contains(listA, "only-a.txt") || strings.Contains(listA, "only-b.txt") {
		t.Fatalf("pack A listing crossed roots: %s", listA)
	}
	listB, err := findTool(t, toolsB, "list_dir").Fn(context.Background(), json.RawMessage(`{"path":""}`))
	if err != nil {
		t.Fatalf("list pack B: %v", err)
	}
	if !strings.Contains(listB, "only-b.txt") || strings.Contains(listB, "only-a.txt") {
		t.Fatalf("pack B listing crossed roots: %s", listB)
	}

	statA, err := findTool(t, toolsA, "stat_path").Fn(context.Background(), json.RawMessage(`{"path":"only-a.txt"}`))
	if err != nil || !strings.Contains(statA, `"exists":true`) {
		t.Fatalf("stat in pack A = %q, %v", statA, err)
	}
	statB, err := findTool(t, toolsB, "stat_path").Fn(context.Background(), json.RawMessage(`{"path":"only-a.txt"}`))
	if err != nil || !strings.Contains(statB, "不存在:") {
		t.Fatalf("pack B stat crossed roots: %q, %v", statB, err)
	}
}

func TestFileToolsRejectSymlinkEscapeThroughRootOperations(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	tools := (&Pack{Root: root}).Tools()
	list := findTool(t, tools, "list_dir")
	if _, err := list.Fn(context.Background(), json.RawMessage(`{"path":"escape"}`)); err == nil {
		t.Fatal("list_dir unexpectedly followed symlink outside workspace root")
	}
	stat := findTool(t, tools, "stat_path")
	if got, err := stat.Fn(context.Background(), json.RawMessage(`{"path":"escape/secret.txt"}`)); err != nil || !strings.Contains(got, "不存在:") {
		t.Fatalf("stat_path escaped workspace root: got %q, err %v", got, err)
	}
}

func TestFilesToolsRejectSymlinkedWorkspaceRoot(t *testing.T) {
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
	list := findTool(t, (&Pack{Root: link}).Tools(), "list_dir")
	if _, err := list.Fn(context.Background(), json.RawMessage(`{"path":""}`)); err == nil {
		t.Fatal("list_dir unexpectedly accepted a symlinked workspace root")
	}
}

func TestFilesToolsRejectSymlinkedWorkspaceRootWithTrailingSeparator(t *testing.T) {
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
	list := findTool(t, (&Pack{Root: link + string(os.PathSeparator)}).Tools(), "list_dir")
	if _, err := list.Fn(context.Background(), json.RawMessage(`{"path":""}`)); err == nil {
		t.Fatal("list_dir unexpectedly accepted a symlinked workspace root with trailing separator")
	}
}
