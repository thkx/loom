package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// childArtifactIO keeps the host-owned artifact authorization and publication
// boundary independently testable from CLI startup and model configuration.
type childArtifactIO struct {
	Collect            func(context.Context, string) ([]delegation.Artifact, error)
	Read               func(context.Context, string) (string, error)
	Accept             func(context.Context, string, string) (string, error)
	Review             func(context.Context, string, string, string, string, string) (string, error)
	ReviewVerification func(context.Context, string, string, string, string, string, string) (string, error)
}

func newChildArtifactIO(st *sqlite.Store, workspaceID string) childArtifactIO {
	return newChildArtifactIOWithHooks(st, workspaceID, artifactPublishHooks{})
}

func newChildArtifactIOWithHooks(st *sqlite.Store, workspaceID string, hooks artifactPublishHooks) childArtifactIO {
	return childArtifactIO{
		Collect: func(ctx context.Context, childJobID string) ([]delegation.Artifact, error) {
			hits, err := st.SearchArtifacts(ctx, workspaceID, childJobID, 100)
			if err != nil {
				return nil, err
			}
			if len(hits) == 100 {
				return nil, fmt.Errorf("child Job %s reached the artifact report limit; refusing to return a potentially truncated list", childJobID)
			}
			artifacts := make([]delegation.Artifact, 0, len(hits))
			for _, hit := range hits {
				if hit.Ref.JobID != childJobID {
					continue
				}
				artifacts = append(artifacts, delegation.Artifact{Kind: "file", Ref: hit.Ref.ID})
			}
			return artifacts, nil
		},
		Read: func(ctx context.Context, refID string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			if strings.TrimSpace(parentJobID) == "" {
				return "", fmt.Errorf("parent Job identity is unavailable; refusing artifact read")
			}
			ref, payload, err := st.ReadArtifact(ctx, workspaceID, refID, 128<<10)
			if err != nil {
				return "", err
			}
			if ref.JobID == "" {
				return "", fmt.Errorf("artifact %s is not associated with a Job", refID)
			}
			owned, err := st.IsDelegatedChildOf(parentJobID, ref.JobID)
			if err != nil {
				return "", fmt.Errorf("verify artifact %s child ownership: %w", refID, err)
			}
			if !owned {
				return "", fmt.Errorf("artifact %s does not belong to a direct Child Job of parent %s", refID, parentJobID)
			}
			if !utf8.Valid(payload) {
				return "", fmt.Errorf("artifact %s is not UTF-8 text and cannot be inspected with the text reader", refID)
			}
			result, err := json.Marshal(struct {
				RefID      string `json:"ref_id"`
				JobID      string `json:"job_id"`
				FileName   string `json:"file_name"`
				SourcePath string `json:"source_path"`
				SHA256     string `json:"sha256"`
				Content    string `json:"content"`
			}{ref.ID, ref.JobID, ref.FileName, ref.SourcePath, ref.SHA256, string(payload)})
			if err != nil {
				return "", err
			}
			return string(result), nil
		},
		Accept: func(ctx context.Context, refID, targetName string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			if strings.TrimSpace(parentJobID) == "" {
				return "", fmt.Errorf("parent Job identity is unavailable; refusing artifact acceptance")
			}
			if targetName != strings.TrimSpace(targetName) || targetName == "" ||
				strings.ContainsAny(targetName, "/\\\\") || targetName == "." || targetName == ".." ||
				strings.ContainsRune(targetName, 0) || strings.Contains(targetName, ":") ||
				filepath.Base(targetName) != targetName {
				return "", fmt.Errorf("target_name must be a plain filename without path components")
			}
			ref, payload, err := st.ReadArtifact(ctx, workspaceID, refID, 8<<20)
			if err != nil {
				return "", err
			}
			if ref.JobID == "" {
				return "", fmt.Errorf("artifact %s is not associated with a Job", refID)
			}
			owned, err := st.IsDelegatedChildOf(parentJobID, ref.JobID)
			if err != nil {
				return "", fmt.Errorf("verify artifact %s child ownership: %w", refID, err)
			}
			if !owned {
				return "", fmt.Errorf("artifact %s does not belong to a direct Child Job of parent %s", refID, parentJobID)
			}
			parentWorkspaceID, parentRoot, err := st.JobWorkspace(parentJobID)
			if err != nil {
				return "", fmt.Errorf("load Parent workspace for artifact acceptance: %w", err)
			}
			if parentWorkspaceID != workspaceID {
				return "", fmt.Errorf("Parent Job %s does not belong to the active workspace", parentJobID)
			}
			parentExecutionPath, err := st.JobExecutionPath(parentJobID)
			if err != nil {
				return "", fmt.Errorf("load Parent execution path for artifact acceptance: %w", err)
			}
			if parentExecutionPath != "" {
				parentRoot = parentExecutionPath
			}
			root, err := openVerifiedDirectoryRoot(parentRoot)
			if err != nil {
				return "", fmt.Errorf("open Parent workspace: %w", err)
			}
			defer root.Close()
			if err := ctx.Err(); err != nil {
				return "", err
			}
			acceptance, created, err := st.BeginChildArtifactAcceptance(ctx, workspaceID, parentJobID,
				ref.JobID, ref.ID, ref.SHA256, targetName, int64(len(payload)))
			if err != nil {
				return "", err
			}
			receipt := func() (string, error) {
				result, err := json.Marshal(struct {
					RefID      string `json:"ref_id"`
					JobID      string `json:"job_id"`
					TargetName string `json:"target_name"`
					SHA256     string `json:"sha256"`
					Size       int    `json:"size"`
				}{ref.ID, ref.JobID, targetName, ref.SHA256, len(payload)})
				return string(result), err
			}
			if acceptance.Status == "accepted" {
				return receipt()
			}
			if acceptance.Status == "conflict" {
				return "", fmt.Errorf("artifact acceptance is in conflict for target %q", targetName)
			}
			existingInfo, lstatErr := root.Lstat(targetName)
			if lstatErr == nil {
				// Recovery may recognize only the regular file that was published
				// by the earlier attempt. Never follow a pre-existing symlink.
				if !existingInfo.Mode().IsRegular() {
					if err := st.SetChildArtifactAcceptanceStatus(ctx, acceptance, "conflict"); err != nil {
						return "", fmt.Errorf("non-regular target exists and acceptance conflict could not be recorded: %w", err)
					}
					return "", fmt.Errorf("Parent target %q exists and is not a regular file", targetName)
				}
				existing, openErr := root.Open(targetName)
				if openErr != nil {
					return "", fmt.Errorf("open existing Parent target %q: %w", targetName, openErr)
				}
				openedInfo, statErr := existing.Stat()
				var existingBytes []byte
				if statErr == nil && openedInfo.Mode().IsRegular() && openedInfo.Size() <= 8<<20 &&
					os.SameFile(existingInfo, openedInfo) {
					existingBytes, statErr = io.ReadAll(existing)
				} else if statErr == nil {
					statErr = fmt.Errorf("Parent target changed while it was being inspected")
				}
				closeErr := existing.Close()
				if statErr != nil {
					return "", fmt.Errorf("inspect existing Parent target: %w", statErr)
				}
				if closeErr != nil {
					return "", fmt.Errorf("close existing Parent target: %w", closeErr)
				}
				digest := sha256.Sum256(existingBytes)
				if created || hex.EncodeToString(digest[:]) != ref.SHA256 {
					if err := st.SetChildArtifactAcceptanceStatus(ctx, acceptance, "conflict"); err != nil {
						return "", fmt.Errorf("target exists and acceptance conflict could not be recorded: %w", err)
					}
					return "", fmt.Errorf("Parent target %q already exists and cannot be overwritten", targetName)
				}
				if err := st.SetChildArtifactAcceptanceStatus(ctx, acceptance, "accepted"); err != nil {
					return "", fmt.Errorf("artifact was already published but acceptance recovery is pending: %w", err)
				}
				return receipt()
			}
			if !errors.Is(lstatErr, os.ErrNotExist) {
				return "", fmt.Errorf("inspect Parent target %q: %w", targetName, lstatErr)
			}
			if err := publishAcceptedArtifactWithHooks(ctx, root, targetName, payload, hooks); err != nil {
				// A competing acceptance may have atomically claimed the target
				// after our initial Lstat. If it contains different bytes, make
				// this durable intent terminal instead of blocking Workspace purge.
				if conflict, inspectErr := acceptedArtifactTargetConflicts(root, targetName, ref.SHA256); inspectErr != nil {
					return "", fmt.Errorf("%v; inspect competing target: %w", err, inspectErr)
				} else if conflict {
					if statusErr := st.SetChildArtifactAcceptanceStatus(ctx, acceptance, "conflict"); statusErr != nil {
						return "", fmt.Errorf("%v; record competing target conflict: %w", err, statusErr)
					}
				}
				return "", err
			}
			if err := st.SetChildArtifactAcceptanceStatus(ctx, acceptance, "accepted"); err != nil {
				return "", fmt.Errorf("artifact was published but acceptance confirmation is pending; retry safely: %w", err)
			}
			return receipt()
		},
		Review: func(ctx context.Context, taskID, refID, criterion, outcome, evidence string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			if strings.TrimSpace(parentJobID) == "" {
				return "", fmt.Errorf("trusted Parent Job identity is required to record a review")
			}
			review, err := st.RecordDelegationReview(ctx, session.NewID(), parentJobID,
				taskID, refID, criterion, outcome, evidence)
			if err != nil {
				return "", err
			}
			encoded, err := json.Marshal(review)
			if err != nil {
				return "", err
			}
			return string(encoded), nil
		},
		ReviewVerification: func(ctx context.Context, taskID, refID, verificationID, criterion, outcome, evidence string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			if strings.TrimSpace(parentJobID) == "" {
				return "", fmt.Errorf("trusted Parent Job identity is required to record a verification-linked review")
			}
			review, err := st.RecordDelegationVerificationReview(ctx, session.NewID(), parentJobID,
				taskID, refID, verificationID, criterion, outcome, evidence)
			if err != nil {
				return "", err
			}
			encoded, err := json.Marshal(review)
			if err != nil {
				return "", err
			}
			return string(encoded), nil
		},
	}
}

type artifactPublishHooks struct {
	// Hooks are nil in production. Tests panic from these points to model a
	// process crash without relying on timing-sensitive process termination.
	afterStaged    func(tempName string)
	afterLinked    func(tempName string)
	afterPublished func()
}

func publishAcceptedArtifact(ctx context.Context, root *os.Root, targetName string, payload []byte) error {
	return publishAcceptedArtifactWithHooks(ctx, root, targetName, payload, artifactPublishHooks{})
}

func publishAcceptedArtifactWithHooks(ctx context.Context, root *os.Root, targetName string, payload []byte, hooks artifactPublishHooks) error {
	tempName := ".loom-artifact-accept-" + session.NewID() + ".tmp"
	file, err := root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create temporary artifact publication file: %w", err)
	}
	written, writeErr := file.Write(payload)
	if writeErr == nil && written != len(payload) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(tempName)
		if writeErr != nil {
			return fmt.Errorf("write temporary accepted artifact: %w", writeErr)
		}
		return fmt.Errorf("close temporary accepted artifact: %w", closeErr)
	}
	if hooks.afterStaged != nil {
		hooks.afterStaged(tempName)
	}
	if err := ctx.Err(); err != nil {
		_ = root.Remove(tempName)
		return err
	}
	// Link publishes only the fully-written inode and fails if targetName
	// already exists. A crash during the payload write cannot leave a partial
	// target file.
	if err := root.Link(tempName, targetName); err != nil {
		_ = root.Remove(tempName)
		return fmt.Errorf("publish accepted artifact %q without overwriting: %w", targetName, err)
	}
	if hooks.afterLinked != nil {
		hooks.afterLinked(tempName)
	}
	if err := root.Remove(tempName); err != nil {
		_ = root.Remove(targetName)
		_ = syncArtifactDirectory(root)
		return fmt.Errorf("remove temporary artifact publication file: %w", err)
	}
	if err := syncArtifactDirectory(root); err != nil {
		_ = root.Remove(targetName)
		_ = syncArtifactDirectory(root)
		return fmt.Errorf("sync Parent workspace directory after artifact publication: %w", err)
	}
	if hooks.afterPublished != nil {
		hooks.afterPublished()
	}
	return nil
}


func acceptedArtifactTargetConflicts(root *os.Root, targetName, expectedSHA256 string) (bool, error) {
	info, err := root.Lstat(targetName)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return true, nil
	}
	file, err := root.Open(targetName)
	if err != nil {
		return false, err
	}
	openedInfo, statErr := file.Stat()
	var payload []byte
	if statErr == nil && openedInfo.Mode().IsRegular() && openedInfo.Size() <= 8<<20 &&
		os.SameFile(info, openedInfo) {
		payload, statErr = io.ReadAll(file)
	} else if statErr == nil {
		statErr = fmt.Errorf("Parent target changed while it was being inspected")
	}
	closeErr := file.Close()
	if statErr != nil {
		return false, statErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]) != expectedSHA256, nil
}


// syncArtifactDirectory persists directory-entry changes after a publication.
// Windows does not expose a portable directory fsync through os.Root; file data
// is still synced before publication there, while Unix-like systems require the
// directory sync to succeed before acceptance is reported.
func syncArtifactDirectory(root *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("open Parent workspace directory: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync Parent workspace directory: %w", err)
	}
	return nil
}

// openVerifiedDirectoryRoot rejects a symlinked/replaced root path. Lstat
// captures the path's directory identity before opening; os.SameFile then
// ensures OpenRoot actually pinned that same directory rather than following
// a replacement that raced with the check.
func openVerifiedDirectoryRoot(path string) (*os.Root, error) {
	// Clean first: a trailing separator can make Lstat follow a final symlink.
	path = filepath.Clean(path)
	pathInfo, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect directory root: %w", err)
	}
	if !pathInfo.IsDir() || pathInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("directory root must be a real directory, not a symlink")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open directory root: %w", err)
	}
	openedInfo, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("stat opened directory root: %w", err)
	}
	if !os.SameFile(pathInfo, openedInfo) {
		_ = root.Close()
		return nil, fmt.Errorf("directory root changed while it was being opened")
	}
	return root, nil
}
