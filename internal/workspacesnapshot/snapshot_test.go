package workspacesnapshot

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildCreatesMetadataFreeCommittedSnapshot(t *testing.T) {
	root := initRepo(t)
	writeFile(t, filepath.Join(root, ".gitignore"), "ignored-secret\n")
	runGit(t, root, "add", ".gitignore")
	runGit(t, root, "commit", "-m", "add ignore rule")
	writeFile(t, filepath.Join(root, "ignored-secret"), "must not be copied")
	writeFile(t, filepath.Join(root, "src", "main.go"), "package main\n")
	runGit(t, root, "add", "src/main.go")
	runGit(t, root, "commit", "-m", "add source")
	commit := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))

	dest := filepath.Join(filepath.Dir(root), "child-snapshot")
	got, err := Build(context.Background(), root, dest, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.SourceCommit != commit {
		t.Fatalf("source commit = %q, want %q", got.Manifest.SourceCommit, commit)
	}
	if got.Manifest.FileCount != 3 {
		t.Fatalf("file count = %d, want 3", got.Manifest.FileCount)
	}
	if got.Manifest.Digest == "" {
		t.Fatal("manifest digest is empty")
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); !os.IsNotExist(err) {
		t.Fatalf("snapshot unexpectedly contains .git: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "ignored-secret")); !os.IsNotExist(err) {
		t.Fatalf("ignored file was copied: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "src", "main.go")); err != nil || string(data) != "package main\n" {
		t.Fatalf("snapshot content = %q, err=%v", data, err)
	}
	if got.Manifest.TotalBytes != int64(len("committed")+len("ignored-secret\n")+len("package main\n")) {
		t.Fatalf("total bytes = %d", got.Manifest.TotalBytes)
	}
}

func TestInspectDoesNotCreateExecutionDirectory(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Manifest.SourceCommit == "" || snapshot.Manifest.Digest == "" {
		t.Fatalf("incomplete snapshot identity: %+v", snapshot.Manifest)
	}
	if snapshot.Manifest.FileCount != len(snapshot.Entries) {
		t.Fatalf("file count = %d, entries = %d", snapshot.Manifest.FileCount, len(snapshot.Entries))
	}
	entries, err := os.ReadDir(filepath.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(root) {
		t.Fatalf("Inspect created filesystem output: %v", entries)
	}
}

func TestMaterializeUsesPersistedCommitAfterSourceHEADMoves(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "later.txt"), "later commit")
	runGit(t, root, "add", "later.txt")
	runGit(t, root, "commit", "-m", "advance source HEAD")

	dest := filepath.Join(filepath.Dir(root), "child-from-inspected-commit")
	if err := Materialize(context.Background(), snapshot, dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "tracked.txt")); err != nil || string(data) != "committed" {
		t.Fatalf("materialized original content = %q, err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "later.txt")); !os.IsNotExist(err) {
		t.Fatalf("materialization followed moved HEAD instead of inspected commit: %v", err)
	}
}

func TestMaterializeRequiresExactGitRepositoryRoot(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	// Use the inspected canonical root as the base. On macOS /var is commonly
	// presented through the /private/var symlink; using the original temp path
	// here would exercise path spelling normalization rather than the exact-root
	// guard this test is intended to cover.
	subdir := filepath.Join(snapshot.Manifest.SourceRoot, "nested")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot.Manifest.SourceRoot = subdir
	dest := filepath.Join(filepath.Dir(root), "child-wrong-source-root")
	if err := Materialize(context.Background(), snapshot, dest, Limits{}); err == nil || !strings.Contains(err.Error(), "exact Git repository root") {
		t.Fatalf("Materialize error = %v, want exact Git repository root rejection", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("invalid source root created destination: %v", err)
	}
}

func TestMaterializeRejectsManifestNotMatchingSourceCommit(t *testing.T) {
	root := initRepo(t)
	snapshot, err := Inspect(context.Background(), root, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Entries[0].Path = "redirected.txt"
	snapshot.Manifest.Digest = manifestDigest(snapshot.Manifest.SourceCommit, snapshot.Entries)
	dest := filepath.Join(filepath.Dir(root), "child-invalid-manifest")
	if err := Materialize(context.Background(), snapshot, dest, Limits{}); err == nil || !strings.Contains(err.Error(), "differs from source commit") {
		t.Fatalf("Materialize error = %v, want source-commit manifest mismatch", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("invalid manifest created destination: %v", err)
	}
}

func TestBuildRejectsDirtyWorkspace(t *testing.T) {
	for _, change := range []string{"tracked", "untracked"} {
		t.Run(change, func(t *testing.T) {
			root := initRepo(t)
			if change == "tracked" {
				writeFile(t, filepath.Join(root, "tracked.txt"), "changed")
			} else {
				writeFile(t, filepath.Join(root, "new.txt"), "new")
			}
			dest := filepath.Join(filepath.Dir(root), "child")
			if _, err := Build(context.Background(), root, dest, Limits{}); err == nil || !strings.Contains(err.Error(), "dirty") {
				t.Fatalf("Build error = %v, want dirty-workspace error", err)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("destination should not be created: %v", err)
			}
		})
	}
}

func TestBuildRejectsSymlink(t *testing.T) {
	root := initRepo(t)
	if err := os.Symlink("tracked.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "link")
	runGit(t, root, "commit", "-m", "add symlink")
	_, err := Build(context.Background(), root, filepath.Join(filepath.Dir(root), "child"), Limits{})
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("Build error = %v, want symlink rejection", err)
	}
}

func TestBuildRejectsSubmodule(t *testing.T) {
	parent := t.TempDir()
	childRepo := filepath.Join(parent, "subrepo")
	if err := os.Mkdir(childRepo, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, childRepo, "init", "-q")
	runGit(t, childRepo, "config", "user.email", "loom-test@example.invalid")
	runGit(t, childRepo, "config", "user.name", "Loom Test")
	writeFile(t, filepath.Join(childRepo, "sub.txt"), "submodule")
	runGit(t, childRepo, "add", "sub.txt")
	runGit(t, childRepo, "commit", "-m", "submodule source")
	root := filepath.Join(parent, "parentrepo")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "-q")
	runGit(t, root, "config", "user.email", "loom-test@example.invalid")
	runGit(t, root, "config", "user.name", "Loom Test")
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", childRepo, "vendor/sub")
	runGit(t, root, "commit", "-m", "add submodule")
	_, err := Build(context.Background(), root, filepath.Join(parent, "child"), Limits{})
	if err == nil || !strings.Contains(err.Error(), "submodule") {
		t.Fatalf("Build error = %v, want submodule rejection", err)
	}
}

func TestBuildRejectsGitLFSPointer(t *testing.T) {
	root := initRepo(t)
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:0123456789abcdef\nsize 4\n"
	writeFile(t, filepath.Join(root, "large.bin"), pointer)
	runGit(t, root, "add", "large.bin")
	runGit(t, root, "commit", "-m", "add LFS pointer")
	if _, err := Inspect(context.Background(), root, Limits{}); err == nil || !strings.Contains(err.Error(), "Git LFS pointer") {
		t.Fatalf("Inspect error = %v, want early LFS rejection", err)
	}
	dest := filepath.Join(filepath.Dir(root), "child")
	_, err := Build(context.Background(), root, dest, Limits{})
	if err == nil || !strings.Contains(err.Error(), "Git LFS pointer") {
		t.Fatalf("Build error = %v, want LFS rejection", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("LFS rejection created destination: %v", err)
	}
}

func TestBuildEnforcesFileAndTreeLimits(t *testing.T) {
	root := initRepo(t)
	writeFile(t, filepath.Join(root, "payload"), strings.Repeat("x", 128))
	runGit(t, root, "add", "payload")
	runGit(t, root, "commit", "-m", "add payload")
	for name, limits := range map[string]Limits{
		"file": {MaxFileBytes: 32},
		"tree": {MaxTreeListBytes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			dest := filepath.Join(filepath.Dir(root), "child-"+name)
			if _, err := Build(context.Background(), root, dest, limits); err == nil {
				t.Fatal("Build unexpectedly succeeded")
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("partial destination was not removed: %v", err)
			}
		})
	}
}

func TestBuildRequiresDestinationOutsideWorkspace(t *testing.T) {
	root := initRepo(t)
	_, err := Build(context.Background(), root, filepath.Join(root, "child"), Limits{})
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("Build error = %v, want destination-boundary rejection", err)
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "-q")
	runGit(t, root, "config", "user.email", "loom-test@example.invalid")
	runGit(t, root, "config", "user.name", "Loom Test")
	writeFile(t, filepath.Join(root, "tracked.txt"), "committed")
	runGit(t, root, "add", "tracked.txt")
	runGit(t, root, "commit", "-m", "initial")
	return root
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return string(out)
}

func TestValidObjectID(t *testing.T) {
	for _, value := range []string{
		strings.Repeat("a", 40),
		strings.Repeat("B", 64),
	} {
		if !validObjectID(value) {
			t.Errorf("validObjectID(%q) = false", value)
		}
	}
	for _, value := range []string{"", "abc", strings.Repeat("g", 40), strings.Repeat("a", 41), "--help"} {
		if validObjectID(value) {
			t.Errorf("validObjectID(%q) = true", value)
		}
	}
}

func TestValidateTreePathRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", "/absolute", "../escape", "a/../escape", "a//b", ".git/config", "a\\b", "CON", "nul.txt", "COM1.log", "CONIN$", "conout$.txt", "CLOCK$", "COM¹.log", "LPT³", "name:", "trailing.", "trailing "} {
		t.Run(strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
			if err := validateTreePath(name); err == nil {
				t.Fatalf("validateTreePath(%q) unexpectedly succeeded", name)
			}
		})
	}
}

func TestValidateTreePathRejectsInvalidUTF8(t *testing.T) {
	name := string([]byte{'b', 'a', 'd', 0xff})
	if err := validateTreePath(name); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("validateTreePath(%q) = %v, want invalid UTF-8 error", name, err)
	}
}

func TestParseTreeRejectsMalformedAndUnsupportedEntries(t *testing.T) {
	for name, raw := range map[string][]byte{
		"malformed":    []byte("not-a-tree-entry\x00"),
		"symlink":      []byte("120000 blob " + strings.Repeat("a", 40) + "\tlink\x00"),
		"submodule":    []byte("160000 commit " + strings.Repeat("a", 40) + "\tsub\x00"),
		"git-metadata": []byte("100644 blob " + strings.Repeat("a", 40) + "\t.git/config\x00"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseTree(raw, Limits{}.withDefaults()); err == nil {
				t.Fatal("parseTree unexpectedly succeeded")
			}
		})
	}
}

func TestParseTreeRejectsCaseInsensitivePathCollisions(t *testing.T) {
	oid := strings.Repeat("a", 40)
	for name, raw := range map[string][]byte{
		"case-only":      []byte("100644 blob " + oid + "\tReadme\x00" + "100644 blob " + oid + "\tREADME\x00"),
		"file-directory": []byte("100644 blob " + oid + "\tDocs\x00" + "100644 blob " + oid + "\tdocs/readme.txt\x00"),
		"directory-file": []byte("100644 blob " + oid + "\tdocs/readme.txt\x00" + "100644 blob " + oid + "\tDocs\x00"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseTree(raw, Limits{}.withDefaults()); err == nil || !strings.Contains(err.Error(), "collision") {
				t.Fatalf("parseTree error = %v, want portable path collision", err)
			}
		})
	}
}

func TestParseTreeRejectsDirectorySpellingAliases(t *testing.T) {
	oid := strings.Repeat("a", 40)
	for name, raw := range map[string][]byte{
		"directory-case-alias":    []byte("100644 blob " + oid + "\tDocs/a.txt\x00" + "100644 blob " + oid + "\tdocs/b.txt\x00"),
		"unicode-canonical-alias": []byte("100644 blob " + oid + "\tcafé/a.txt\x00" + "100644 blob " + oid + "\tcafe\u0301/b.txt\x00"),
		"unicode-case-fold-alias": []byte("100644 blob " + oid + "\tStraße/a.txt\x00" + "100644 blob " + oid + "\tSTRASSE/b.txt\x00"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseTree(raw, Limits{}.withDefaults()); err == nil || !strings.Contains(err.Error(), "collision") {
				t.Fatalf("parseTree error = %v, want normalized path collision", err)
			}
		})
	}
}

func TestValidateTreePathAllowsUnicodeNames(t *testing.T) {
	for _, name := range []string{"中文/文件.txt", "café/notes.txt", "cafe\u0301/notes.txt"} {
		if err := validateTreePath(name); err != nil {
			t.Errorf("validateTreePath(%q) = %v, want valid Unicode path", name, err)
		}
	}
}

func TestGitOutputCapsStdout(t *testing.T) {
	root := initRepo(t)
	if _, err := runGitOutput(context.Background(), root, 8, "config", "--list"); err == nil || !strings.Contains(err.Error(), "output exceeds 8-byte limit") {
		t.Fatalf("runGitOutput error = %v, want bounded-output error", err)
	}
}

func TestCappedBufferRetainsOnlyLimit(t *testing.T) {
	var dst bytes.Buffer
	writer := &cappedBuffer{dst: &dst, limit: 4}
	if _, err := writer.Write([]byte("123456")); err == nil {
		t.Fatal("Write unexpectedly accepted output beyond its limit")
	}
	if got := dst.String(); got != "1234" {
		t.Fatalf("retained output = %q, want %q", got, "1234")
	}
}

func TestValidateManifestSharesSnapshotPathAndDigestRules(t *testing.T) {
	commit := strings.Repeat("a", 40)
	blob := strings.Repeat("b", 40)
	entries := []Entry{{Path: "src/main.go", Mode: "100644", Blob: blob, Size: 12}}
	digest := manifestDigest(commit, entries)
	if err := ValidateManifest(commit, entries, digest); err != nil {
		t.Fatalf("ValidateManifest rejected a valid manifest: %v", err)
	}
	if err := ValidateManifest(commit, nil, manifestDigest(commit, nil)); err != nil {
		t.Fatalf("ValidateManifest rejected an empty committed tree: %v", err)
	}

	tests := map[string][]Entry{
		"case-fold alias": {
			{Path: "Docs/a.txt", Mode: "100644", Blob: blob, Size: 1},
			{Path: "docs/b.txt", Mode: "100644", Blob: blob, Size: 1},
		},
		"unsafe path":      {{Path: "../escape", Mode: "100644", Blob: blob, Size: 1}},
		"unsupported mode": {{Path: "file", Mode: "120000", Blob: blob, Size: 1}},
		"invalid blob":     {{Path: "file", Mode: "100644", Blob: "not-an-object", Size: 1}},
		"negative size":    {{Path: "file", Mode: "100644", Blob: blob, Size: -1}},
		"oversized file":   {{Path: "file", Mode: "100644", Blob: blob, Size: 32<<20 + 1}},
	}
	for name, invalidEntries := range tests {
		t.Run(name, func(t *testing.T) {
			if err := ValidateManifest(commit, invalidEntries, manifestDigest(commit, invalidEntries)); err == nil {
				t.Fatal("ValidateManifest accepted invalid manifest entries")
			}
		})
	}
	if err := ValidateManifest(commit, entries, strings.Repeat("0", 64)); err == nil {
		t.Fatal("ValidateManifest accepted a mismatched digest")
	}
}

func TestValidateManifestEnforcesAggregateSizeLimit(t *testing.T) {
	entries := make([]Entry, 9)
	for i := range entries {
		entries[i] = Entry{
			Path: fmt.Sprintf("file-%02d.bin", i),
			Mode: "100644",
			Blob: strings.Repeat(string("0123456789abcdef"[i%16]), 40),
			Size: maxSnapshotFileBytes,
		}
	}
	digest := ManifestDigest(strings.Repeat("f", 40), entries)
	if err := ValidateManifest(strings.Repeat("f", 40), entries, digest); err == nil || !strings.Contains(err.Error(), "total bytes") {
		t.Fatalf("ValidateManifest error = %v, want aggregate-size rejection", err)
	}
}

func TestValidateTreePathEnforcesPortableLengthLimits(t *testing.T) {
	for name, path := range map[string]string{
		"component":  strings.Repeat("a", maxSnapshotComponentSize+1),
		"whole path": strings.Repeat("a", maxSnapshotPathBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateTreePath(path); err == nil {
				t.Fatalf("validateTreePath accepted overlong %s", name)
			}
		})
	}
}

func TestLimitsCannotRaiseHardSnapshotCeilings(t *testing.T) {
	limits := (Limits{
		MaxFiles:         maxSnapshotFiles + 1,
		MaxFileBytes:     maxSnapshotFileBytes + 1,
		MaxTotalBytes:    maxSnapshotTotalBytes + 1,
		MaxTreeListBytes: maxSnapshotTreeListBytes + 1,
	}).withDefaults()
	if limits.MaxFiles != maxSnapshotFiles ||
		limits.MaxFileBytes != maxSnapshotFileBytes ||
		limits.MaxTotalBytes != maxSnapshotTotalBytes ||
		limits.MaxTreeListBytes != maxSnapshotTreeListBytes {
		t.Fatalf("limits exceeded hard ceilings: %#v", limits)
	}
}

func TestValidateOverlayPathsRejectsCrossArtifactAliases(t *testing.T) {
	entries := []Entry{{Path: "src/main.go"}, {Path: "README.md"}}

	if err := ValidateOverlayPaths(entries, []string{"src/main.go", "README.md"}); err != nil {
		t.Fatalf("exact source paths should be replaceable: %v", err)
	}
	if err := ValidateOverlayPaths(entries, []string{"src/main.go", "src/MAIN.go"}); err == nil {
		t.Fatal("case-folding alias between artifacts was accepted")
	}
	if err := ValidateOverlayPaths(entries, []string{"src/main.go", "src/main.go"}); err == nil {
		t.Fatal("duplicate artifact path was accepted")
	}
	if err := ValidateOverlayPaths(entries, []string{"new/file.txt", "NEW/FILE.txt"}); err == nil {
		t.Fatal("portable alias between new artifact paths was accepted")
	}
}
