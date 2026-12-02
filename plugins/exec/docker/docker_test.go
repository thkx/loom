package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveSubRejectsAbsolutePath(t *testing.T) {
	e := &Executor{Root: t.TempDir()}
	if _, err := e.resolveSub("/etc"); err == nil {
		t.Fatal("expected absolute path to be rejected")
	}
}

func TestResolveSubRejectsEscapingRoot(t *testing.T) {
	root := t.TempDir()
	e := &Executor{Root: root}
	if _, err := e.resolveSub("../../etc"); err == nil {
		t.Fatal("expected path escaping root to be rejected")
	}
}

func TestResolveSubEmptyReturnsRootItself(t *testing.T) {
	root := t.TempDir()
	e := &Executor{Root: root}
	sub, err := e.resolveSub("")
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
	e := &Executor{Root: root}
	sub, err := e.resolveSub(filepath.Join("a", "b"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sub != filepath.Join("a", "b") {
		t.Errorf("expected %q, got %q", filepath.Join("a", "b"), sub)
	}
}

func TestResolveSubNonexistentDirErrors(t *testing.T) {
	root := t.TempDir()
	e := &Executor{Root: root}
	if _, err := e.resolveSub("does-not-exist"); err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
}

func TestArgsDefaultsToNoNetworkAndReadOnly(t *testing.T) {
	e := New("/work/proj", "golang:1.23")
	argv := e.args("test-container", "", []string{"go", "test"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "--network none")
	mustContain(t, joined, "--read-only")
	mustContain(t, joined, "--cap-drop ALL")
	mustContain(t, joined, "no-new-privileges")
	mustContain(t, joined, "-v /work/proj:/work")
	mustContain(t, joined, "-w /work")
	mustContain(t, joined, "golang:1.23")
	mustContain(t, joined, "go test")
}

func TestArgsHonorsCustomNetworkAndLimits(t *testing.T) {
	e := New("/work/proj", "node:20")
	e.Network = "bridge"
	e.Memory = "1g"
	e.CPUs = "2"
	e.Pids = 128
	argv := e.args("c2", "", []string{"node", "-e", "1"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "--network bridge")
	mustContain(t, joined, "--memory 1g")
	mustContain(t, joined, "--memory-swap 1g")
	mustContain(t, joined, "--cpus 2")
	mustContain(t, joined, "--pids-limit 128")
}

func TestArgsUsesSubdirAsWorkdir(t *testing.T) {
	e := New("/work/proj", "golang:1.23")
	argv := e.args("c3", "sub/dir", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, "-w /work/sub/dir")
}

func TestArgsMountsGitReadOnlyWhenPresent(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	e := New(root, "golang:1.23")
	argv := e.args("c4", "", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	mustContain(t, joined, filepath.Join(root, ".git")+":/work/.git:ro")
}

func TestArgsNoGitMountWhenAbsent(t *testing.T) {
	root := t.TempDir() // no .git directory created
	e := New(root, "golang:1.23")
	argv := e.args("c5", "", []string{"go", "build"})
	joined := strings.Join(argv, " ")
	if strings.Contains(joined, ":/work/.git:ro") {
		t.Error("expected no .git mount when .git directory is absent")
	}
}

func TestNameDetectsPodman(t *testing.T) {
	e := &Executor{Bin: "podman"}
	if got := e.Name(); got != "podman" {
		t.Errorf("expected podman, got %s", got)
	}
	e2 := &Executor{}
	if got := e2.Name(); got != "docker" {
		t.Errorf("expected default docker, got %s", got)
	}
}

func TestIsolatedReturnsTrue(t *testing.T) {
	e := New("/work", "golang:1.23")
	if !e.Isolated() {
		t.Error("expected docker executor to report Isolated() == true")
	}
}

func TestCheckRejectsEmptyImage(t *testing.T) {
	e := &Executor{Root: t.TempDir()}
	if err := e.Check(context.Background()); err == nil {
		t.Fatal("expected error when Image is not configured")
	}
}

func mustContain(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("expected to find %q in %q", needle, haystack)
	}
}
