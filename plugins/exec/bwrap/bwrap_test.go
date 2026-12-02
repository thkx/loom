package bwrap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveSubRejectsAbsolutePath(t *testing.T) {
	if _, err := resolveSub(t.TempDir(), "/etc"); err == nil {
		t.Fatal("expected absolute path to be rejected")
	}
}

func TestResolveSubRejectsEscapingRoot(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveSub(root, "../../etc"); err == nil {
		t.Fatal("expected path escaping root to be rejected")
	}
}

func TestResolveSubEmptyReturnsRootItself(t *testing.T) {
	root := t.TempDir()
	sub, err := resolveSub(root, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sub != "" {
		t.Errorf("expected empty subpath for root itself, got %q", sub)
	}
}

func TestResolveSubValidSubdir(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	sub, err := resolveSub(root, filepath.Join("a", "b"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sub != filepath.Join("a", "b") {
		t.Errorf("expected %q, got %q", filepath.Join("a", "b"), sub)
	}
}

func TestResolveSubNonexistentDirErrors(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveSub(root, "does-not-exist"); err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
}

func TestArgsDefaultsToUnshareAllAndClearenv(t *testing.T) {
	e := New("/work/proj")
	argv := e.args("", []string{"go", "test"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "--unshare-all")
	mustContain(t, joined, "--clearenv")
	mustContain(t, joined, "--die-with-parent")
	mustContain(t, joined, "--bind /work/proj /work")
	mustContain(t, joined, "--chdir /work")
	mustContain(t, joined, "go test")
	if strings.Contains(joined, "--share-net") {
		t.Error("expected no --share-net when Network is false by default")
	}
}

func TestArgsSharesNetworkWhenEnabled(t *testing.T) {
	e := New("/work/proj")
	e.Network = true
	argv := e.args("", []string{"curl", "https://example.com"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "--share-net")
}

func TestArgsUsesSubdirAsChdir(t *testing.T) {
	e := New("/work/proj")
	argv := e.args("sub/dir", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "--chdir /work/sub/dir")
}

func TestArgsMountsGitReadOnlyWhenPresent(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	e := New(root)
	argv := e.args("", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "--ro-bind "+filepath.Join(root, ".git")+" /work/.git")
}

func TestArgsNoGitMountWhenAbsent(t *testing.T) {
	root := t.TempDir()
	e := New(root)
	argv := e.args("", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	if strings.Contains(joined, "/work/.git") {
		t.Error("expected no .git mount when .git directory is absent")
	}
}

func TestArgsWithSystemdAddsResourceLimits(t *testing.T) {
	e := New("/work/proj")
	e.Memory, e.CPUs, e.Pids = "1g", "2", 128
	e.useSystemd = true
	argv := e.args("", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "systemd-run")
	mustContain(t, joined, "MemoryMax=1G")
	mustContain(t, joined, "CPUQuota=200%")
	mustContain(t, joined, "TasksMax=128")
}

func TestArgsWithoutSystemdSkipsResourceLimits(t *testing.T) {
	e := New("/work/proj")
	e.Memory, e.CPUs, e.Pids = "1g", "2", 128
	e.useSystemd = false // no systemd user session detected
	argv := e.args("", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	if strings.Contains(joined, "systemd-run") {
		t.Error("expected no systemd-run wrapper when useSystemd is false, even with limits configured")
	}
}

func TestIsolatedReturnsTrue(t *testing.T) {
	e := New("/work")
	if !e.Isolated() {
		t.Error("expected bwrap executor to report Isolated() == true")
	}
}

func mustContain(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("expected to find %q in %q", needle, haystack)
	}
}
