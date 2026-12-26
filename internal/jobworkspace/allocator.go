// Package jobworkspace allocates durable, Job-scoped execution directories.
package jobworkspace

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/thkx/loom/internal/workspacesnapshot"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// SnapshotStore is the durable boundary required by the allocator.
type SnapshotStore interface {
	AssignJobWorkspaceSnapshot(sqlite.JobWorkspaceSnapshot) error
	JobWorkspaceSnapshot(string) (sqlite.JobWorkspaceSnapshot, error)
	MarkJobWorkspaceSnapshotReady(string) error
}

// Allocator materializes one immutable committed-tree snapshot into a private
// directory per Child Job. The caller must hold the Child Job execution lock.
type Allocator struct {
	Store  SnapshotStore
	Root   string
	Limits workspacesnapshot.Limits
}

// Allocate creates or recovers the Child execution directory and returns its
// final path. It never replaces a ready workspace: child changes are durable work.
func (a *Allocator) Allocate(ctx context.Context, jobID, sourceRoot string) (string, error) {
	if a == nil || a.Store == nil {
		return "", errors.New("Job workspace allocator requires a snapshot store")
	}
	if strings.TrimSpace(jobID) == "" {
		return "", errors.New("Child Job ID is required")
	}
	if strings.TrimSpace(sourceRoot) == "" {
		return "", errors.New("Child source workspace root is required")
	}
	if strings.TrimSpace(a.Root) == "" || !filepath.IsAbs(a.Root) || filepath.Clean(a.Root) != a.Root {
		return "", errors.New("Job workspace allocation root must be absolute and clean")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	sourceRoot, err := canonicalSourceRoot(sourceRoot)
	if err != nil {
		return "", fmt.Errorf("resolve Child source workspace root: %w", err)
	}

	base, err := ensurePrivateRoot(a.Root)
	if err != nil {
		return "", err
	}
	jobDir := filepath.Join(base, jobDirectoryName(jobID))
	final := filepath.Join(jobDir, "workspace")
	staging := filepath.Join(jobDir, "workspace.staging")

	persisted, err := a.Store.JobWorkspaceSnapshot(jobID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("load Child Job workspace allocation: %w", err)
	}
	if err == nil {
		if persisted.SourceRoot != sourceRoot {
			return "", errors.New("persisted Child workspace source root does not match the requested parent workspace")
		}
		if persisted.ExecutionPath != final {
			return "", errors.New("persisted Child execution path does not match deterministic allocation path")
		}
		snapshot := snapshotFromRecord(persisted)
		if persisted.AllocationState == "ready" {
			if err := requireExistingDirectory(final); err != nil {
				return "", fmt.Errorf("ready Child workspace is unavailable: %w", err)
			}
			return final, nil
		}
		if persisted.AllocationState != "pending" {
			return "", fmt.Errorf("unsupported Child workspace allocation state %q", persisted.AllocationState)
		}
		return a.recoverPending(ctx, jobID, snapshot, jobDir, staging, final)
	}

	// No allocation intent exists. Inspect is read-only; persist the complete
	// immutable intent before creating any per-Job directory.
	snapshot, err := workspacesnapshot.Inspect(ctx, sourceRoot, a.Limits)
	if err != nil {
		return "", fmt.Errorf("inspect parent workspace for Child snapshot: %w", err)
	}
	record := snapshotRecord(jobID, final, snapshot)
	if err := a.Store.AssignJobWorkspaceSnapshot(record); err != nil {
		return "", fmt.Errorf("persist Child workspace allocation intent: %w", err)
	}
	// A concurrent/retried allocator may have won the assignment. Reload it
	// and only proceed when its immutable identity is exactly the one inspected.
	persisted, err = a.Store.JobWorkspaceSnapshot(jobID)
	if err != nil {
		return "", fmt.Errorf("reload persisted Child workspace allocation: %w", err)
	}
	if persisted.ExecutionPath != final ||
		persisted.SourceRoot != snapshot.Manifest.SourceRoot ||
		persisted.SourceCommit != snapshot.Manifest.SourceCommit ||
		persisted.ManifestDigest != snapshot.Manifest.Digest {
		return "", errors.New("Child workspace allocation was concurrently assigned a different snapshot")
	}
	return a.recoverPending(ctx, jobID, snapshotFromRecord(persisted), jobDir, staging, final)
}

func (a *Allocator) recoverPending(ctx context.Context, jobID string, snapshot workspacesnapshot.Snapshot, jobDir, staging, final string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := ensurePrivateChildDir(jobDir); err != nil {
		return "", err
	}

	// A crash may happen after the atomic rename but before the durable ready
	// transition. Verify the final directory before completing that transition.
	if _, err := os.Lstat(final); err == nil {
		if err := workspacesnapshot.VerifyMaterialized(snapshot, final); err != nil {
			return "", fmt.Errorf("pending Child final directory failed integrity verification: %w", err)
		}
		if err := removeOwnedStaging(staging); err != nil {
			return "", err
		}
		if err := syncJobWorkspaceDirectory(jobDir); err != nil {
			return "", fmt.Errorf("sync recovered Child workspace directory: %w", err)
		}
		if err := a.Store.MarkJobWorkspaceSnapshotReady(jobID); err != nil {
			return "", fmt.Errorf("mark recovered Child workspace ready: %w", err)
		}
		return final, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect pending Child final directory: %w", err)
	}

	// Staging is never exposed to the Child executor. An interrupted partial
	// materialization is discarded and rebuilt from the persisted source commit.
	if err := removeOwnedStaging(staging); err != nil {
		return "", err
	}
	if err := workspacesnapshot.Materialize(ctx, snapshot, staging, a.Limits); err != nil {
		return "", fmt.Errorf("materialize Child workspace staging directory: %w", err)
	}
	if err := workspacesnapshot.VerifyMaterialized(snapshot, staging); err != nil {
		_ = os.RemoveAll(staging)
		return "", fmt.Errorf("verify Child workspace staging directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(staging)
		return "", err
	}
	if err := os.Rename(staging, final); err != nil {
		return "", fmt.Errorf("publish Child workspace atomically: %w", err)
	}
	if err := workspacesnapshot.VerifyMaterialized(snapshot, final); err != nil {
		return "", fmt.Errorf("verify published Child workspace: %w", err)
	}
	// The final directory entry must be durable before SQLite records ready.
	// A crash before this sync leaves the record pending and safely recoverable.
	if err := syncJobWorkspaceDirectory(jobDir); err != nil {
		return "", fmt.Errorf("sync published Child workspace directory: %w", err)
	}
	if err := a.Store.MarkJobWorkspaceSnapshotReady(jobID); err != nil {
		return "", fmt.Errorf("mark Child workspace ready: %w", err)
	}
	return final, nil
}

func canonicalSourceRoot(root string) (string, error) {
	abs, err := filepath.Abs(root)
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

func ensurePrivateRoot(root string) (string, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", fmt.Errorf("create Job workspace allocation root: %w", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", fmt.Errorf("inspect Job workspace allocation root: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("Job workspace allocation root must be a real directory")
	}
	if info.Mode().Perm()&0077 != 0 {
		return "", errors.New("Job workspace allocation root permissions must exclude group and other access")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve Job workspace allocation root: %w", err)
	}
	abs = filepath.Clean(abs)
	// Persist creation of the allocation root itself before relying on it.
	if err := syncJobWorkspaceDirectory(filepath.Dir(abs)); err != nil {
		return "", fmt.Errorf("sync Job workspace allocation root parent: %w", err)
	}
	return abs, nil
}

func ensurePrivateChildDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create Child workspace allocation directory: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect Child workspace allocation directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Child workspace allocation directory must be a real directory")
	}
	if info.Mode().Perm()&0077 != 0 {
		return errors.New("Child workspace allocation directory permissions must exclude group and other access")
	}
	// Persist the per-Job directory entry before any later ready-state commit.
	if err := syncJobWorkspaceDirectory(filepath.Dir(path)); err != nil {
		return fmt.Errorf("sync Job workspace allocation parent directory: %w", err)
	}
	return nil
}

func requireExistingDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("execution path is not a real directory")
	}
	if info.Mode().Perm()&0077 != 0 {
		return errors.New("execution path permissions must exclude group and other access")
	}
	return nil
}

func removeOwnedStaging(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Child workspace staging path: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("refusing to remove symlink at Child workspace staging path")
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("remove interrupted Child workspace staging directory: %w", err)
	}
	return nil
}

func jobDirectoryName(jobID string) string {
	sum := sha256.Sum256([]byte(jobID))
	return hex.EncodeToString(sum[:])
}

func snapshotRecord(jobID, executionPath string, snapshot workspacesnapshot.Snapshot) sqlite.JobWorkspaceSnapshot {
	entries := make([]sqlite.JobWorkspaceSnapshotEntry, len(snapshot.Entries))
	for i, entry := range snapshot.Entries {
		entries[i] = sqlite.JobWorkspaceSnapshotEntry{Path: entry.Path, Mode: entry.Mode, Blob: entry.Blob, Size: entry.Size}
	}
	return sqlite.JobWorkspaceSnapshot{
		JobID: jobID, ExecutionPath: executionPath,
		SourceRoot: snapshot.Manifest.SourceRoot, SourceCommit: snapshot.Manifest.SourceCommit,
		ManifestVersion: 1, ManifestDigest: snapshot.Manifest.Digest, Entries: entries,
	}
}

func snapshotFromRecord(record sqlite.JobWorkspaceSnapshot) workspacesnapshot.Snapshot {
	entries := make([]workspacesnapshot.Entry, len(record.Entries))
	var total int64
	for i, entry := range record.Entries {
		entries[i] = workspacesnapshot.Entry{Path: entry.Path, Mode: entry.Mode, Blob: entry.Blob, Size: entry.Size}
		total += entry.Size
	}
	return workspacesnapshot.Snapshot{
		Manifest: workspacesnapshot.Manifest{
			SourceRoot: record.SourceRoot, SourceCommit: record.SourceCommit,
			Digest: record.ManifestDigest, FileCount: len(entries), TotalBytes: total,
		},
		Entries: entries,
	}
}

// syncJobWorkspaceDirectory persists directory-entry changes before the
// allocator commits the corresponding durable ready state. Windows does not
// expose a portable directory fsync through os; there, file writes are still
// verified but equivalent directory-entry crash durability is not claimed.
func syncJobWorkspaceDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open directory %q for sync: %w", path, err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync directory %q: %w", path, err)
	}
	return nil
}
