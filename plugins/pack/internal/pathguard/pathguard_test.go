package pathguard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveAllowsWorkspacePaths(t *testing.T) {
	root := t.TempDir()
	got, err := Resolve(root, filepath.Join("src", "main.go"))
	if err != nil {
		t.Fatalf("resolve workspace path: %v", err)
	}
	want := filepath.Join(root, "src", "main.go")
	if got != want {
		t.Fatalf("unexpected resolved path: got %q want %q", got, want)
	}
}

func TestResolveRejectsLexicalSiblingPrefixEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(root, filepath.Join("..", "workspace-evil", "secret.txt"))
	if err == nil {
		t.Fatal("expected sibling-prefix traversal to be rejected")
	}
}

func TestResolveRejectsAbsolutePath(t *testing.T) {
	root := t.TempDir()
	_, err := Resolve(root, filepath.Join(string(os.PathSeparator), "etc", "passwd"))
	if err == nil {
		t.Fatal("expected absolute path to be rejected")
	}
}

func TestResolveRejectsSymlinkEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	outside := filepath.Join(parent, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	_, err := Resolve(root, filepath.Join("escape", "secret.txt"))
	if err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
}

func TestResolveRejectsDanglingSymlinkEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "missing-outside"), filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	_, err := Resolve(root, filepath.Join("escape", "new", "secret.txt"))
	if err == nil {
		t.Fatal("expected dangling symlink escape to be rejected")
	}
}

func TestCleanRelativeAllowsWorkspaceRelativeNames(t *testing.T) {
	for input, want := range map[string]string{"": ".", ".": ".", "src/main.go": filepath.Join("src", "main.go"), "src/../main.go": "main.go"} {
		got, err := CleanRelative(input)
		if err != nil || got != want {
			t.Errorf("CleanRelative(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestCleanRelativeRejectsEscapes(t *testing.T) {
	for _, input := range []string{"../secret", "a/../../secret", filepath.Join(string(os.PathSeparator), "etc", "passwd")} {
		if _, err := CleanRelative(input); err == nil {
			t.Errorf("CleanRelative(%q) unexpectedly succeeded", input)
		}
	}
}

func TestOpenVerifiedRootOpensRealDirectory(t *testing.T) {
	rootPath := t.TempDir()
	root, err := OpenVerifiedRoot(rootPath)
	if err != nil {
		t.Fatalf("open verified root: %v", err)
	}
	defer root.Close()
	if _, err := root.Stat("."); err != nil {
		t.Fatalf("stat opened root: %v", err)
	}
}

func TestOpenVerifiedRootRejectsSymlinkRoot(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "workspace-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := OpenVerifiedRoot(link); err == nil {
		t.Fatal("expected symlinked workspace root to be rejected")
	}
}

func TestOpenVerifiedRootRejectsSymlinkRootWithTrailingSeparator(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "workspace-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	withSeparator := link + string(os.PathSeparator)
	if _, err := OpenVerifiedRoot(withSeparator); err == nil {
		t.Fatal("expected symlinked workspace root with trailing separator to be rejected")
	}
}
