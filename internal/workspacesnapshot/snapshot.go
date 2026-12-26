// Package workspacesnapshot builds a bounded, metadata-free snapshot of a clean
// committed Git tree for an isolated coding child.
package workspacesnapshot

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	lfsPointerPrefix     = "version https://git-lfs.github.com/spec/v1"
	maxGitMetadataOutput = 1 << 20
	maxGitStderrOutput   = 64 << 10

	maxSnapshotFiles         = 10000
	maxSnapshotFileBytes     = int64(32 << 20)
	maxSnapshotTotalBytes    = int64(256 << 20)
	maxSnapshotTreeListBytes = int64(8 << 20)
	maxSnapshotPathBytes     = 4096
	maxSnapshotComponentSize = 255
)

type Limits struct {
	MaxFiles         int
	MaxFileBytes     int64
	MaxTotalBytes    int64
	MaxTreeListBytes int64
}

func (l Limits) withDefaults() Limits {
	if l.MaxFiles <= 0 || l.MaxFiles > maxSnapshotFiles {
		l.MaxFiles = maxSnapshotFiles
	}
	if l.MaxFileBytes <= 0 || l.MaxFileBytes > maxSnapshotFileBytes {
		l.MaxFileBytes = maxSnapshotFileBytes
	}
	if l.MaxTotalBytes <= 0 || l.MaxTotalBytes > maxSnapshotTotalBytes {
		l.MaxTotalBytes = maxSnapshotTotalBytes
	}
	if l.MaxTreeListBytes <= 0 || l.MaxTreeListBytes > maxSnapshotTreeListBytes {
		l.MaxTreeListBytes = maxSnapshotTreeListBytes
	}
	return l
}

type Entry struct {
	Path string
	Mode string
	Blob string
	Size int64
}

type Manifest struct {
	SourceRoot   string
	SourceCommit string
	Digest       string
	FileCount    int
	TotalBytes   int64
}

type Snapshot struct {
	Manifest Manifest
	Entries  []Entry
}

// Build materializes HEAD into a new destination directory. The source repository
// must be clean; the destination must not exist. No Git metadata is copied.
// Build is the compatibility convenience API: inspect the committed tree, then
// materialize it. Callers that need crash-safe allocation should persist the
// Inspect result before invoking Materialize.
func Build(ctx context.Context, workspaceRoot, destination string, limits Limits) (Snapshot, error) {
	snapshot, err := Inspect(ctx, workspaceRoot, limits)
	if err != nil {
		return Snapshot{}, err
	}
	if err := Materialize(ctx, snapshot, destination, limits); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

// Inspect validates a clean Git workspace and returns an immutable manifest for
// its exact HEAD commit. It creates no filesystem output, so the returned
// identity can be durably recorded before allocating a Child execution directory.
func Inspect(ctx context.Context, workspaceRoot string, limits Limits) (Snapshot, error) {
	var result Snapshot
	limits = limits.withDefaults()

	root, err := canonicalDirectory(workspaceRoot)
	if err != nil {
		return result, fmt.Errorf("resolve workspace root: %w", err)
	}
	top, err := gitOutput(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return result, fmt.Errorf("resolve Git root: %w", err)
	}
	topPath, err := filepath.EvalSymlinks(strings.TrimSpace(string(top)))
	if err != nil {
		return result, fmt.Errorf("resolve Git root symlinks: %w", err)
	}
	topPath, err = filepath.Abs(topPath)
	if err != nil {
		return result, err
	}
	if filepath.Clean(topPath) != root {
		return result, fmt.Errorf("Git top-level %q does not exactly match workspace root %q", topPath, root)
	}

	status, err := gitOutput(ctx, root, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return result, fmt.Errorf("inspect Git worktree: %w", err)
	}
	if len(status) != 0 {
		return result, errors.New("workspace is dirty; checkpoint tracked and untracked changes before snapshotting")
	}
	commitBytes, err := gitOutput(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return result, fmt.Errorf("resolve source commit: %w", err)
	}
	commit := strings.TrimSpace(string(commitBytes))
	if !validObjectID(commit) {
		return result, errors.New("source repository has no valid HEAD commit")
	}

	entries, total, err := inspectCommitTree(ctx, root, commit, limits)
	if err != nil {
		return result, err
	}
	finalStatus, err := gitOutput(ctx, root, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return result, fmt.Errorf("recheck source worktree: %w", err)
	}
	if len(finalStatus) != 0 {
		return result, errors.New("workspace changed while snapshot was being inspected")
	}
	finalHead, err := gitOutput(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return result, fmt.Errorf("recheck source commit: %w", err)
	}
	if strings.TrimSpace(string(finalHead)) != commit {
		return result, errors.New("source HEAD changed while snapshot was being inspected")
	}

	digest := manifestDigest(commit, entries)
	if err := ValidateManifest(commit, entries, digest); err != nil {
		return result, fmt.Errorf("validate inspected snapshot manifest: %w", err)
	}
	return Snapshot{
		Manifest: Manifest{
			SourceRoot: root, SourceCommit: commit, Digest: digest,
			FileCount: len(entries), TotalBytes: total,
		},
		Entries: entries,
	}, nil
}

// Materialize reconstructs the exact committed tree described by snapshot in a
// new destination directory. It re-derives the tree from Git before writing, so
// a persisted manifest cannot redirect materialization to arbitrary Git blobs.
// The destination must not exist and must remain separate from the source repo.
func Materialize(ctx context.Context, snapshot Snapshot, destination string, limits Limits) error {
	limits = limits.withDefaults()
	root, err := canonicalDirectory(snapshot.Manifest.SourceRoot)
	if err != nil {
		return fmt.Errorf("resolve snapshot source root: %w", err)
	}
	if root != snapshot.Manifest.SourceRoot {
		return errors.New("snapshot source root identity changed")
	}
	top, err := gitOutput(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("resolve snapshot Git root: %w", err)
	}
	topPath, err := filepath.EvalSymlinks(strings.TrimSpace(string(top)))
	if err != nil {
		return fmt.Errorf("resolve snapshot Git root symlinks: %w", err)
	}
	topPath, err = filepath.Abs(topPath)
	if err != nil {
		return err
	}
	if filepath.Clean(topPath) != root {
		return errors.New("snapshot source root is not the exact Git repository root")
	}
	if err := ValidateManifest(snapshot.Manifest.SourceCommit, snapshot.Entries, snapshot.Manifest.Digest); err != nil {
		return fmt.Errorf("validate snapshot manifest before materialization: %w", err)
	}
	if snapshot.Manifest.FileCount != len(snapshot.Entries) {
		return errors.New("snapshot manifest file count does not match entries")
	}
	var manifestTotal int64
	for _, entry := range snapshot.Entries {
		manifestTotal += entry.Size
	}
	if manifestTotal != snapshot.Manifest.TotalBytes {
		return errors.New("snapshot manifest total size does not match entries")
	}
	if len(snapshot.Entries) > limits.MaxFiles || manifestTotal > limits.MaxTotalBytes {
		return errors.New("snapshot manifest exceeds configured materialization limits")
	}

	// Re-read the immutable Git tree and compare every path, mode, blob, and size.
	// This also verifies that every referenced object is a blob in SourceCommit.
	verifiedEntries, verifiedTotal, err := inspectCommitTree(ctx, root, snapshot.Manifest.SourceCommit, limits)
	if err != nil {
		return fmt.Errorf("verify source commit before materialization: %w", err)
	}
	if len(verifiedEntries) != len(snapshot.Entries) || verifiedTotal != manifestTotal {
		return errors.New("persisted snapshot manifest does not match source commit tree")
	}
	for i := range verifiedEntries {
		if verifiedEntries[i] != snapshot.Entries[i] {
			return fmt.Errorf("persisted snapshot manifest differs from source commit at entry %d", i)
		}
	}

	dest, err := canonicalDestination(destination)
	if err != nil {
		return err
	}
	if dest == root || within(root, dest) || within(dest, root) {
		return errors.New("snapshot destination must be outside and separate from the source workspace")
	}
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("snapshot destination already exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect snapshot destination: %w", err)
	}
	if err := os.Mkdir(dest, 0700); err != nil {
		return fmt.Errorf("create snapshot root: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(dest)
		}
	}()
	directories := map[string]struct{}{dest: {}}

	for _, entry := range snapshot.Entries {
		blob, err := gitOutputLimited(ctx, root, entry.Size, "cat-file", "blob", entry.Blob)
		if err != nil {
			return fmt.Errorf("read Git blob %s: %w", entry.Blob, err)
		}
		if int64(len(blob)) != entry.Size {
			return fmt.Errorf("Git blob size changed for %q", entry.Path)
		}
		if bytes.HasPrefix(blob, []byte(lfsPointerPrefix)) {
			return fmt.Errorf("Git LFS pointer detected at %q; LFS materialization is not supported", entry.Path)
		}
		target := filepath.Join(dest, filepath.FromSlash(entry.Path))
		parentDir := filepath.Dir(target)
		if err := os.MkdirAll(parentDir, 0700); err != nil {
			return fmt.Errorf("create directory for %q: %w", entry.Path, err)
		}
		for current := parentDir; ; current = filepath.Dir(current) {
			if current != dest && !within(dest, current) {
				return fmt.Errorf("materialized directory for %q escaped destination root", entry.Path)
			}
			directories[current] = struct{}{}
			if current == dest {
				break
			}
		}
		mode := os.FileMode(0600)
		if entry.Mode == "100755" {
			mode = 0700
		}
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return fmt.Errorf("create snapshot file %q: %w", entry.Path, err)
		}
		n, writeErr := file.Write(blob)
		if writeErr == nil && n != len(blob) {
			writeErr = io.ErrShortWrite
		}
		if writeErr == nil {
			writeErr = file.Sync()
		}
		closeErr := file.Close()
		if writeErr != nil {
			return fmt.Errorf("write and sync snapshot file %q: %w", entry.Path, writeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close snapshot file %q: %w", entry.Path, closeErr)
		}
	}

	// Persist file data before directory entries, then sync directories from
	// deepest to shallowest so a durable ready-state never references unwritten
	// snapshot contents. Windows has no portable directory fsync via os.
	directoryPaths := make([]string, 0, len(directories))
	for directory := range directories {
		directoryPaths = append(directoryPaths, directory)
	}
	sort.Slice(directoryPaths, func(i, j int) bool {
		return len(directoryPaths[i]) > len(directoryPaths[j])
	})
	for _, directory := range directoryPaths {
		if err := syncSnapshotDirectory(directory); err != nil {
			return err
		}
	}
	cleanup = false
	return nil
}

func syncSnapshotDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open snapshot directory %q for sync: %w", path, err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync snapshot directory %q: %w", path, err)
	}
	return nil
}

// VerifyMaterialized checks that a materialized execution directory exactly matches
// the immutable manifest: no missing or extra files, no symlinks or special files,
// matching content hashes, and matching executable bits where the OS exposes them.
// It intentionally does not require the source Git repository to remain available.
func VerifyMaterialized(snapshot Snapshot, directory string) error {
	if err := ValidateManifest(snapshot.Manifest.SourceCommit, snapshot.Entries, snapshot.Manifest.Digest); err != nil {
		return fmt.Errorf("validate snapshot manifest before directory verification: %w", err)
	}
	if snapshot.Manifest.FileCount != len(snapshot.Entries) {
		return errors.New("snapshot manifest file count does not match entries")
	}
	var total int64
	expectedFiles := make(map[string]Entry, len(snapshot.Entries))
	expectedDirs := make(map[string]struct{}, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		total += entry.Size
		expectedFiles[filepath.FromSlash(entry.Path)] = entry
		parent := filepath.Dir(filepath.FromSlash(entry.Path))
		for parent != "." && parent != string(filepath.Separator) {
			expectedDirs[parent] = struct{}{}
			parent = filepath.Dir(parent)
		}
	}
	if total != snapshot.Manifest.TotalBytes {
		return errors.New("snapshot manifest total size does not match entries")
	}
	root, err := filepath.Abs(directory)
	if err != nil {
		return fmt.Errorf("resolve materialized directory: %w", err)
	}
	root = filepath.Clean(root)
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("inspect materialized directory: %w", err)
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("materialized execution root must be a real directory")
	}
	seenFiles := make(map[string]struct{}, len(expectedFiles))
	err = filepath.WalkDir(root, func(name string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == root {
			return nil
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		rel = filepath.Clean(rel)
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("materialized directory contains symlink %q", rel)
		}
		if info.IsDir() {
			if _, ok := expectedDirs[rel]; !ok {
				return fmt.Errorf("materialized directory contains unexpected directory %q", rel)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("materialized directory contains non-regular file %q", rel)
		}
		expected, ok := expectedFiles[rel]
		if !ok {
			return fmt.Errorf("materialized directory contains unexpected file %q", rel)
		}
		if info.Size() != expected.Size {
			return fmt.Errorf("materialized file %q has size %d, want %d", rel, info.Size(), expected.Size)
		}
		if runtime.GOOS != "windows" {
			executable := info.Mode().Perm()&0111 != 0
			wantExecutable := expected.Mode == "100755"
			if executable != wantExecutable {
				return fmt.Errorf("materialized file %q executable mode does not match manifest", rel)
			}
		}
		file, err := os.Open(name)
		if err != nil {
			return fmt.Errorf("open materialized file %q: %w", rel, err)
		}
		openedInfo, statErr := file.Stat()
		if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
			_ = file.Close()
			if statErr != nil {
				return fmt.Errorf("stat opened materialized file %q: %w", rel, statErr)
			}
			return fmt.Errorf("materialized file %q changed during verification", rel)
		}
		var hasher io.Writer
		var digest interface{ Sum([]byte) []byte }
		if len(expected.Blob) == 40 {
			h := sha1.New()
			hasher, digest = h, h
		} else {
			h := sha256.New()
			hasher, digest = h, h
		}
		if _, err := fmt.Fprintf(hasher, "blob %d\x00", expected.Size); err != nil {
			_ = file.Close()
			return err
		}
		n, copyErr := io.Copy(hasher, io.LimitReader(file, expected.Size+1))
		closeErr := file.Close()
		if copyErr != nil {
			return fmt.Errorf("hash materialized file %q: %w", rel, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close materialized file %q: %w", rel, closeErr)
		}
		if n != expected.Size || hex.EncodeToString(digest.Sum(nil)) != expected.Blob {
			return fmt.Errorf("materialized file %q content does not match manifest blob", rel)
		}
		seenFiles[rel] = struct{}{}
		return nil
	})
	if err != nil {
		return fmt.Errorf("verify materialized execution directory: %w", err)
	}
	if len(seenFiles) != len(expectedFiles) {
		return fmt.Errorf("materialized directory has %d files, manifest requires %d", len(seenFiles), len(expectedFiles))
	}
	return nil
}

// inspectCommitTree reads bounded metadata for one immutable commit and returns
// entries in Git's stable tree order.
func inspectCommitTree(ctx context.Context, root, commit string, limits Limits) ([]Entry, int64, error) {
	treeBytes, err := gitOutputLimited(ctx, root, limits.MaxTreeListBytes, "ls-tree", "-rz", "--full-tree", commit)
	if err != nil {
		return nil, 0, fmt.Errorf("list committed tree: %w", err)
	}
	if int64(len(treeBytes)) > limits.MaxTreeListBytes {
		return nil, 0, fmt.Errorf("Git tree listing exceeds %d bytes", limits.MaxTreeListBytes)
	}
	entries, err := parseTree(treeBytes, limits)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	for i := range entries {
		sizeBytes, err := gitOutput(ctx, root, "cat-file", "-s", entries[i].Blob)
		if err != nil {
			return nil, 0, fmt.Errorf("inspect Git blob %s: %w", entries[i].Blob, err)
		}
		size, err := ParseBlobSize(strings.TrimSpace(string(sizeBytes)))
		if err != nil {
			return nil, 0, fmt.Errorf("inspect Git blob size for %q: %w", entries[i].Path, err)
		}
		if size > limits.MaxFileBytes {
			return nil, 0, fmt.Errorf("file %q exceeds per-file limit", entries[i].Path)
		}
		if size > limits.MaxTotalBytes-total {
			return nil, 0, errors.New("snapshot exceeds total expanded-byte limit")
		}
		entries[i].Size = size
		// Git LFS pointer files are small text blobs. Detect them during
		// inspection so unsupported content is rejected before an allocator
		// persists an intent that can never be materialized.
		if size <= 1024 {
			blob, err := gitOutputLimited(ctx, root, size, "cat-file", "blob", entries[i].Blob)
			if err != nil {
				return nil, 0, fmt.Errorf("inspect Git blob %s: %w", entries[i].Blob, err)
			}
			if bytes.HasPrefix(blob, []byte(lfsPointerPrefix)) {
				return nil, 0, fmt.Errorf("Git LFS pointer detected at %q; LFS materialization is not supported", entries[i].Path)
			}
		}
		total += size
	}
	return entries, total, nil
}

func parseTree(raw []byte, limits Limits) ([]Entry, error) {
	if len(raw) == 0 {
		return []Entry{}, nil
	}
	records := bytes.Split(raw, []byte{0})
	entries := make([]Entry, 0, len(records)-1)
	seen := make(map[string]struct{}, len(records)-1)
	portablePaths := make(map[string]portablePath, len(records)-1)
	for _, record := range records {
		if len(record) == 0 {
			continue
		}
		tab := bytes.IndexByte(record, '\t')
		if tab < 0 {
			return nil, errors.New("malformed Git tree entry")
		}
		fields := strings.Fields(string(record[:tab]))
		if len(fields) != 3 {
			return nil, errors.New("malformed Git tree metadata")
		}
		mode, typ, oid := fields[0], fields[1], fields[2]
		if !validObjectID(oid) {
			return nil, fmt.Errorf("invalid Git object ID %q", oid)
		}
		name := string(record[tab+1:])
		if err := validateTreePath(name); err != nil {
			return nil, err
		}
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("duplicate Git tree path %q", name)
		}
		seen[name] = struct{}{}
		if err := validatePortablePathAliases(name, portablePaths); err != nil {
			return nil, err
		}
		switch {
		case mode == "160000" || typ == "commit":
			return nil, fmt.Errorf("Git submodule at %q is not supported", name)
		case mode == "120000":
			return nil, fmt.Errorf("symbolic link at %q is not supported", name)
		case mode != "100644" && mode != "100755":
			return nil, fmt.Errorf("unsupported Git tree mode %q at %q", mode, name)
		case typ != "blob":
			return nil, fmt.Errorf("unsupported Git object type %q at %q", typ, name)
		}
		if len(entries) >= limits.MaxFiles {
			return nil, fmt.Errorf("snapshot exceeds %d files", limits.MaxFiles)
		}
		entries = append(entries, Entry{Path: name, Mode: mode, Blob: oid})
	}
	return entries, nil
}

func validObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

func validateTreePath(name string) error {
	if len(name) > maxSnapshotPathBytes {
		return fmt.Errorf("non-portable Git tree path %q: path exceeds %d bytes", name, maxSnapshotPathBytes)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("non-portable Git tree path %q: invalid UTF-8", name)
	}
	if name == "" || strings.ContainsRune(name, '\\') || strings.HasPrefix(name, "/") || path.IsAbs(name) || path.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return fmt.Errorf("unsafe Git tree path %q", name)
	}
	for _, part := range strings.Split(name, "/") {
		if len(part) > maxSnapshotComponentSize {
			return fmt.Errorf("non-portable Git tree path %q: component exceeds %d bytes", name, maxSnapshotComponentSize)
		}
		if part == "" || part == "." || part == ".." || part == ".git" {
			return fmt.Errorf("unsafe Git tree path %q", name)
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("non-portable Git tree path %q: trailing dot or space", name)
		}
		for _, r := range part {
			if unicode.IsControl(r) || strings.ContainsRune("<>:\"|?*", r) {
				return fmt.Errorf("non-portable Git tree path %q: unsupported character", name)
			}
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$",
			"COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
			return fmt.Errorf("non-portable Git tree path %q: reserved device name", name)
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
			return fmt.Errorf("non-portable Git tree path %q: reserved device name", name)
		}
	}
	return nil
}

type portablePath struct {
	original string
	isDir    bool
}

// validatePortablePathAliases rejects component aliases that can resolve to the
// same path on common case-insensitive or normalization-insensitive filesystems.
// It deliberately preserves the original spelling in the materialized snapshot.
func validatePortablePathAliases(name string, paths map[string]portablePath) error {
	parts := strings.Split(name, "/")
	var folded, original strings.Builder
	for i, part := range parts {
		if i > 0 {
			folded.WriteByte('/')
			original.WriteByte('/')
		}
		original.WriteString(part)
		// NFD catches canonically equivalent spellings; full Unicode case folding
		// catches more than ASCII-only strings.ToLower.
		folded.WriteString(norm.NFD.String(cases.Fold().String(norm.NFD.String(part))))
		key := folded.String()
		isDir := i < len(parts)-1
		if existing, exists := paths[key]; exists {
			if existing.original != original.String() || existing.isDir != isDir {
				return fmt.Errorf("case-insensitive or normalization-equivalent Git tree path collision at %q", name)
			}
		} else {
			paths[key] = portablePath{original: original.String(), isDir: isDir}
		}
	}
	return nil
}

func manifestDigest(commit string, entries []Entry) string {
	h := sha256.New()
	io.WriteString(h, commit)
	for _, e := range entries {
		fmt.Fprintf(h, "\x00%s\x00%s\x00%s\x00%d", e.Path, e.Mode, e.Blob, e.Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ManifestDigest returns the stable SHA-256 identity for a source commit and
// its ordered manifest entries. Call ValidateManifest before trusting it.
func ManifestDigest(commit string, entries []Entry) string {
	return manifestDigest(commit, entries)
}

// ValidateOverlayPath checks that a workspace-relative artifact path is safe
// to overlay onto a materialized snapshot without aliasing another portable path.
// An exact existing file path is allowed because verification replaces that file
// with the captured artifact bytes.
func ValidateOverlayPath(entries []Entry, candidate string) error {
	return ValidateOverlayPaths(entries, []string{candidate})
}

// ValidateOverlayPaths validates a complete set of artifact overlay paths against
// the source snapshot and one another. It rejects duplicate paths and portable
// aliases (for example case-folding or Unicode-normalization collisions) before
// a caller writes any artifact into the verification workspace.
func ValidateOverlayPaths(entries []Entry, candidates []string) error {
	overlays := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if err := validateTreePath(candidate); err != nil {
			return fmt.Errorf("invalid artifact overlay path %q: %w", candidate, err)
		}
		if _, exists := overlays[candidate]; exists {
			return fmt.Errorf("duplicate artifact overlay path %q", candidate)
		}
		overlays[candidate] = struct{}{}
	}

	aliases := make(map[string]portablePath, len(entries)+len(candidates))
	for _, entry := range entries {
		// Exact paths are intentionally replaceable by captured artifact bytes.
		if _, replaced := overlays[entry.Path]; replaced {
			continue
		}
		if err := validatePortablePathAliases(entry.Path, aliases); err != nil {
			return fmt.Errorf("validate source snapshot path %q: %w", entry.Path, err)
		}
	}
	for _, candidate := range candidates {
		if err := validatePortablePathAliases(candidate, aliases); err != nil {
			return fmt.Errorf("artifact overlay path %q aliases another path: %w", candidate, err)
		}
	}
	return nil
}

// ValidateManifest checks the portable file-path, Git object, mode, size, and
// digest invariants for a persisted snapshot manifest. It is shared by snapshot
// construction and durable-store boundaries so those rules cannot drift.
func ValidateManifest(commit string, entries []Entry, digest string) error {
	if !validObjectID(commit) {
		return fmt.Errorf("invalid source Git object ID %q", commit)
	}
	if len(digest) != 64 {
		return errors.New("manifest digest must be a SHA-256 hex digest")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return errors.New("manifest digest must be a SHA-256 hex digest")
	}
	if len(entries) > maxSnapshotFiles {
		return fmt.Errorf("snapshot manifest exceeds %d entries", maxSnapshotFiles)
	}
	seen := make(map[string]struct{}, len(entries))
	aliases := make(map[string]portablePath, len(entries))
	var totalBytes int64
	for _, entry := range entries {
		if err := validateTreePath(entry.Path); err != nil {
			return err
		}
		if _, ok := seen[entry.Path]; ok {
			return fmt.Errorf("duplicate snapshot manifest path %q", entry.Path)
		}
		seen[entry.Path] = struct{}{}
		if err := validatePortablePathAliases(entry.Path, aliases); err != nil {
			return err
		}
		if entry.Mode != "100644" && entry.Mode != "100755" {
			return fmt.Errorf("unsupported snapshot mode %q at %q", entry.Mode, entry.Path)
		}
		if !validObjectID(entry.Blob) {
			return fmt.Errorf("invalid Git blob object ID %q at %q", entry.Blob, entry.Path)
		}
		if entry.Size < 0 || entry.Size > maxSnapshotFileBytes {
			return fmt.Errorf("invalid snapshot file size at %q", entry.Path)
		}
		if entry.Size > maxSnapshotTotalBytes-totalBytes {
			return fmt.Errorf("snapshot manifest exceeds %d total bytes", maxSnapshotTotalBytes)
		}
		totalBytes += entry.Size
	}
	if got := manifestDigest(commit, entries); got != digest {
		return errors.New("snapshot manifest digest mismatch")
	}
	return nil
}

func gitOutput(ctx context.Context, root string, args ...string) ([]byte, error) {
	return runGitOutput(ctx, root, maxGitMetadataOutput, args...)
}

func gitOutputLimited(ctx context.Context, root string, maxBytes int64, args ...string) ([]byte, error) {
	return runGitOutput(ctx, root, maxBytes, args...)
}

type cappedBuffer struct {
	dst   *bytes.Buffer
	limit int64
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - int64(b.dst.Len())
	if remaining <= 0 {
		return 0, fmt.Errorf("command output exceeds %d-byte limit", b.limit)
	}
	if int64(len(p)) > remaining {
		n, _ := b.dst.Write(p[:remaining])
		return n, fmt.Errorf("command output exceeds %d-byte limit", b.limit)
	}
	return b.dst.Write(p)
}

func runGitOutput(ctx context.Context, root string, maxBytes int64, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	stdout := &bytes.Buffer{}
	cmd.Stdout = &cappedBuffer{dst: stdout, limit: maxBytes}
	var stderr bytes.Buffer
	cmd.Stderr = &cappedBuffer{dst: &stderr, limit: maxGitStderrOutput}
	err := cmd.Run()
	if err != nil {
		return nil, fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.Bytes(), nil
}

func canonicalDirectory(value string) (string, error) {
	abs, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", real)
	}
	return filepath.Clean(real), nil
}

func canonicalDestination(value string) (string, error) {
	abs, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Errorf("resolve destination parent: %w", err)
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}

func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ParseBlobSize is kept small and explicit for tests and callers inspecting tree metadata.
func ParseBlobSize(value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid Git blob size %q", value)
	}
	return n, nil
}
