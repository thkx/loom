package jobworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/thkx/loom/internal/workspacesnapshot"
)

// MaterializeArtifactVerification creates a fresh, private verification tree
// from the Child Job's immutable origin snapshot, then overlays only the exact
// captured artifact bytes at their recorded workspace-relative path.
//
// The returned cleanup function should be called only after the verification
// result is durably recorded. If the process crashes or result persistence
// fails, the directory is intentionally retained for reconciliation.
// VerificationArtifact is one immutable Child artifact overlaid at its captured
// workspace-relative path when constructing a snapshot verification workspace.
type VerificationArtifact struct {
	Path   string
	Bytes  []byte
	SHA256 string
}

// MaterializeArtifactVerification preserves the single-artifact API while
// routing through the bounded multi-artifact materializer.
func (a *Allocator) MaterializeArtifactVerification(
	ctx context.Context,
	jobID, expectedExecutionPath, attemptID, artifactPath string,
	artifact []byte,
	expectedArtifactSHA256 string,
) (string, string, func(), error) {
	return a.MaterializeArtifactsVerification(ctx, jobID, expectedExecutionPath, attemptID, []VerificationArtifact{{
		Path: artifactPath, Bytes: artifact, SHA256: expectedArtifactSHA256,
	}})
}

// MaterializeArtifactsVerification reconstructs the immutable Child source
// snapshot and overlays an exact, bounded set of captured artifacts. It never
// reads the mutable Child workspace to discover additional output files.
func (a *Allocator) MaterializeArtifactsVerification(
	ctx context.Context,
	jobID, expectedExecutionPath, attemptID string,
	artifacts []VerificationArtifact,
) (string, string, func(), error) {
	if a == nil || a.Store == nil {
		return "", "", nil, errors.New("verification workspace requires a snapshot store")
	}
	if ctx == nil {
		return "", "", nil, errors.New("verification workspace context is required")
	}
	if strings.TrimSpace(jobID) == "" || strings.TrimSpace(attemptID) == "" {
		return "", "", nil, errors.New("Child Job ID and verification attempt ID are required")
	}
	if strings.TrimSpace(expectedExecutionPath) == "" {
		return "", "", nil, errors.New("expected Child execution path is required")
	}
	if err := ctx.Err(); err != nil {
		return "", "", nil, err
	}
	if len(artifacts) == 0 || len(artifacts) > 64 {
		return "", "", nil, errors.New("verification requires between 1 and 64 captured artifacts")
	}
	paths := make([]string, 0, len(artifacts))
	var totalArtifactBytes int64
	for _, artifact := range artifacts {
		if !validVerificationArtifactPath(artifact.Path) {
			return "", "", nil, fmt.Errorf("verification artifact path %q must be a normalized relative workspace path", artifact.Path)
		}
		if len(artifact.Bytes) > 8<<20 {
			return "", "", nil, fmt.Errorf("verification artifact %q exceeds the 8 MiB capture limit", artifact.Path)
		}
		totalArtifactBytes += int64(len(artifact.Bytes))
		if totalArtifactBytes > 32<<20 {
			return "", "", nil, errors.New("verification artifact set exceeds the 32 MiB aggregate limit")
		}
		digest := sha256.Sum256(artifact.Bytes)
		if hex.EncodeToString(digest[:]) != artifact.SHA256 {
			return "", "", nil, fmt.Errorf("verification artifact %q bytes do not match the persisted digest", artifact.Path)
		}
		paths = append(paths, artifact.Path)
	}

	persisted, err := a.Store.JobWorkspaceSnapshot(jobID)
	if err != nil {
		return "", "", nil, fmt.Errorf("load immutable Child workspace snapshot: %w", err)
	}
	if persisted.ExecutionPath != expectedExecutionPath {
		return "", "", nil, errors.New("Child execution path does not match its immutable workspace snapshot")
	}
	if persisted.AllocationState != "ready" {
		return "", "", nil, fmt.Errorf("Child workspace snapshot is not ready: %s", persisted.AllocationState)
	}
	if persisted.ManifestVersion != 1 {
		return "", "", nil, fmt.Errorf("unsupported Child workspace snapshot manifest version %d", persisted.ManifestVersion)
	}

	entries := make([]workspacesnapshot.Entry, len(persisted.Entries))
	var total int64
	for i, entry := range persisted.Entries {
		entries[i] = workspacesnapshot.Entry{Path: entry.Path, Mode: entry.Mode, Blob: entry.Blob, Size: entry.Size}
		total += entry.Size
	}
	snapshot := workspacesnapshot.Snapshot{
		Manifest: workspacesnapshot.Manifest{
			SourceRoot: persisted.SourceRoot, SourceCommit: persisted.SourceCommit,
			Digest: persisted.ManifestDigest, FileCount: len(entries), TotalBytes: total,
		},
		Entries: entries,
	}
	if err := workspacesnapshot.ValidateManifest(snapshot.Manifest.SourceCommit, snapshot.Entries, snapshot.Manifest.Digest); err != nil {
		return "", "", nil, fmt.Errorf("validate immutable Child workspace snapshot: %w", err)
	}
	if err := workspacesnapshot.ValidateOverlayPaths(snapshot.Entries, paths); err != nil {
		return "", "", nil, err
	}

	base, err := ensurePrivateRoot(a.Root)
	if err != nil {
		return "", "", nil, err
	}
	verificationRoot, err := ensurePrivateRoot(filepath.Join(base, "verification"))
	if err != nil {
		return "", "", nil, err
	}
	jobDir, err := ensurePrivateRoot(filepath.Join(verificationRoot, jobDirectoryName(jobID)))
	if err != nil {
		return "", "", nil, err
	}
	attemptDir := filepath.Join(jobDir, jobDirectoryName(attemptID))
	if err := os.Mkdir(attemptDir, 0700); err != nil {
		return "", "", nil, fmt.Errorf("create unique verification attempt directory: %w", err)
	}
	attemptInfo, err := os.Lstat(attemptDir)
	if err != nil {
		_ = os.Remove(attemptDir)
		return "", "", nil, fmt.Errorf("inspect verification attempt directory: %w", err)
	}
	if !attemptInfo.IsDir() || attemptInfo.Mode()&os.ModeSymlink != 0 || attemptInfo.Mode().Perm()&0077 != 0 {
		_ = os.Remove(attemptDir)
		return "", "", nil, errors.New("verification attempt directory must be a private real directory")
	}
	if err := syncJobWorkspaceDirectory(jobDir); err != nil {
		_ = os.RemoveAll(attemptDir)
		return "", "", nil, fmt.Errorf("persist verification attempt directory: %w", err)
	}

	workspace := filepath.Join(attemptDir, "workspace")
	if err := workspacesnapshot.Materialize(ctx, snapshot, workspace, workspacesnapshot.Limits{}); err != nil {
		_ = os.RemoveAll(attemptDir)
		return "", "", nil, fmt.Errorf("materialize immutable Child source snapshot: %w", err)
	}
	if err := workspacesnapshot.VerifyMaterialized(snapshot, workspace); err != nil {
		_ = os.RemoveAll(attemptDir)
		return "", "", nil, fmt.Errorf("verify materialized Child source snapshot: %w", err)
	}
	if err := overlayVerificationArtifacts(workspace, artifacts); err != nil {
		_ = os.RemoveAll(attemptDir)
		return "", "", nil, fmt.Errorf("overlay captured Child artifact: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(attemptDir)
		return "", "", nil, err
	}

	cleanup := func() {
		info, err := os.Lstat(attemptDir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return
		}
		_ = os.RemoveAll(attemptDir)
		_ = syncJobWorkspaceDirectory(jobDir)
	}
	return workspace, snapshot.Manifest.Digest, cleanup, nil
}

func validVerificationArtifactPath(value string) bool {
	if value == "" || strings.ContainsRune(value, 0) || strings.Contains(value, "\\") ||
		strings.HasPrefix(value, "/") || path.IsAbs(value) || path.Clean(value) != value ||
		value == "." || value == ".." || strings.HasPrefix(value, "../") {
		return false
	}
	first, _, _ := strings.Cut(value, "/")
	return !strings.Contains(first, ":")
}

func overlayVerificationArtifacts(workspace string, artifacts []VerificationArtifact) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return fmt.Errorf("open verification workspace root: %w", err)
	}
	defer root.Close()

	for _, artifact := range artifacts {
		parent := path.Dir(artifact.Path)
		if parent != "." {
			if err := root.MkdirAll(filepath.FromSlash(parent), 0700); err != nil {
				return fmt.Errorf("create artifact parent directory for %q: %w", artifact.Path, err)
			}
		}
		file, err := root.OpenFile(filepath.FromSlash(artifact.Path), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err != nil {
			return fmt.Errorf("open artifact destination %q: %w", artifact.Path, err)
		}
		n, writeErr := file.Write(artifact.Bytes)
		if writeErr == nil && n != len(artifact.Bytes) {
			writeErr = io.ErrShortWrite
		}
		if writeErr == nil {
			writeErr = file.Sync()
		}
		closeErr := file.Close()
		if writeErr != nil {
			return fmt.Errorf("write artifact %q: %w", artifact.Path, writeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close artifact %q: %w", artifact.Path, closeErr)
		}
	}
	return nil
}
