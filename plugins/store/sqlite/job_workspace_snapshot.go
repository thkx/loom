package sqlite

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// JobWorkspaceSnapshotEntry is one immutable entry in a Child Job's origin manifest.
type JobWorkspaceSnapshotEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Blob string `json:"blob"`
	Size int64  `json:"size"`
}

// JobWorkspaceSnapshot records the immutable origin of a Child execution directory.
// The directory itself remains mutable after allocation; this record does not
// describe the Child's current working-tree contents.
type JobWorkspaceSnapshot struct {
	JobID           string
	ExecutionPath   string
	SourceRoot      string
	SourceCommit    string
	ManifestVersion int
	ManifestDigest  string
	Entries         []JobWorkspaceSnapshotEntry
	CreatedAt       time.Time
}

// AssignJobWorkspaceSnapshot atomically binds a Job to one execution path and
// immutable source manifest. Repeating the exact assignment is idempotent;
// attempting to replace any part of it fails closed.
func (s *Store) AssignJobWorkspaceSnapshot(snapshot JobWorkspaceSnapshot) error {
	if strings.TrimSpace(snapshot.JobID) == "" ||
		strings.TrimSpace(snapshot.ExecutionPath) == "" ||
		strings.TrimSpace(snapshot.SourceRoot) == "" ||
		snapshot.ManifestVersion != 1 {
		return errors.New("Job ID, execution path, source root, and supported manifest version are required")
	}
	if !filepath.IsAbs(snapshot.ExecutionPath) || filepath.Clean(snapshot.ExecutionPath) != snapshot.ExecutionPath {
		return fmt.Errorf("Job execution path must be absolute and clean: %q", snapshot.ExecutionPath)
	}
	if !filepath.IsAbs(snapshot.SourceRoot) || filepath.Clean(snapshot.SourceRoot) != snapshot.SourceRoot {
		return fmt.Errorf("snapshot source root must be absolute and clean: %q", snapshot.SourceRoot)
	}
	if !validHexIdentity(snapshot.SourceCommit, 40, 64) {
		return errors.New("snapshot source commit must be a 40- or 64-character hexadecimal Git object ID")
	}
	if !validHexIdentity(snapshot.ManifestDigest, 64) {
		return errors.New("snapshot manifest digest must be a 64-character SHA-256 digest")
	}
	if len(snapshot.Entries) == 0 {
		return errors.New("snapshot manifest entries are required")
	}
	seenPaths := make(map[string]struct{}, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		if entry.Path == "" || path.IsAbs(entry.Path) || path.Clean(entry.Path) != entry.Path ||
			entry.Path == "." || strings.HasPrefix(entry.Path, "../") ||
			strings.Contains(entry.Path, "\\") || strings.ContainsRune(entry.Path, 0) ||
			containsGitMetadataComponent(entry.Path) ||
			(entry.Mode != "100644" && entry.Mode != "100755") ||
			!validHexIdentity(entry.Blob, 40, 64) || entry.Size < 0 {
			return fmt.Errorf("invalid snapshot manifest entry %q", entry.Path)
		}
		if _, exists := seenPaths[entry.Path]; exists {
			return fmt.Errorf("duplicate snapshot manifest entry %q", entry.Path)
		}
		seenPaths[entry.Path] = struct{}{}
	}
	if got := snapshotEntriesDigest(snapshot.SourceCommit, snapshot.Entries); got != snapshot.ManifestDigest {
		return errors.New("snapshot manifest digest does not match its entries and source commit")
	}
	entriesJSON, err := json.Marshal(snapshot.Entries)
	if err != nil {
		return fmt.Errorf("encode snapshot manifest entries: %w", err)
	}
	createdAt := snapshot.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin Job workspace snapshot assignment: %w", err)
	}
	defer tx.Rollback()

	// Acquire SQLite's writer reservation before reading the current assignment.
	// This serializes concurrent first-time allocators instead of allowing both
	// deferred transactions to observe an empty snapshot row.
	lockResult, err := tx.Exec("UPDATE jobs SET execution_path=execution_path WHERE id=?", snapshot.JobID)
	if err != nil {
		return fmt.Errorf("lock Job workspace snapshot assignment: %w", err)
	}
	locked, err := lockResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect Job workspace snapshot lock: %w", err)
	}
	if locked == 0 {
		return fmt.Errorf("Job %s does not exist", snapshot.JobID)
	}

	var existing JobWorkspaceSnapshot
	var existingEntries string
	err = tx.QueryRow(`SELECT execution_path,source_root,source_commit,manifest_version,
		manifest_digest,entries_json
		FROM job_workspace_snapshots WHERE job_id=?`, snapshot.JobID).Scan(
		&existing.ExecutionPath, &existing.SourceRoot, &existing.SourceCommit,
		&existing.ManifestVersion, &existing.ManifestDigest, &existingEntries)
	if err == nil {
		var jobExecutionPath string
		if err := tx.QueryRow("SELECT execution_path FROM jobs WHERE id=?", snapshot.JobID).Scan(&jobExecutionPath); err != nil {
			return fmt.Errorf("load Job execution path for existing snapshot: %w", err)
		}
		if jobExecutionPath != existing.ExecutionPath ||
			existing.ExecutionPath != snapshot.ExecutionPath ||
			existing.SourceRoot != snapshot.SourceRoot ||
			existing.SourceCommit != snapshot.SourceCommit ||
			existing.ManifestVersion != snapshot.ManifestVersion ||
			existing.ManifestDigest != snapshot.ManifestDigest ||
			existingEntries != string(entriesJSON) {
			return fmt.Errorf("Job %s already has a different or inconsistent workspace snapshot assignment", snapshot.JobID)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit idempotent Job workspace snapshot lookup: %w", err)
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load Job workspace snapshot assignment: %w", err)
	}

	result, err := tx.Exec(`UPDATE jobs SET execution_path=?
		WHERE id=? AND (execution_path='' OR execution_path=?)`,
		snapshot.ExecutionPath, snapshot.JobID, snapshot.ExecutionPath)
	if err != nil {
		return fmt.Errorf("bind Job execution path: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect Job execution path binding: %w", err)
	}
	if updated == 0 {
		var existingPath string
		if err := tx.QueryRow("SELECT execution_path FROM jobs WHERE id=?", snapshot.JobID).Scan(&existingPath); err != nil {
			return fmt.Errorf("load Job execution path: %w", err)
		}
		if existingPath != snapshot.ExecutionPath {
			return fmt.Errorf("Job %s already has a different execution path assigned", snapshot.JobID)
		}
	}

	if _, err := tx.Exec(`INSERT INTO job_workspace_snapshots
		(job_id,execution_path,source_root,source_commit,manifest_version,manifest_digest,entries_json,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, snapshot.JobID, snapshot.ExecutionPath, snapshot.SourceRoot,
		snapshot.SourceCommit, snapshot.ManifestVersion, snapshot.ManifestDigest,
		string(entriesJSON), createdAt.Unix()); err != nil {
		return fmt.Errorf("persist Job workspace snapshot identity: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Job workspace snapshot assignment: %w", err)
	}
	return nil
}

// JobWorkspaceSnapshot returns the immutable origin manifest for a Child Job.
// It does not assert that the mutable execution directory still matches it.
func (s *Store) JobWorkspaceSnapshot(jobID string) (JobWorkspaceSnapshot, error) {
	if strings.TrimSpace(jobID) == "" {
		return JobWorkspaceSnapshot{}, errors.New("Job ID is required")
	}
	var snapshot JobWorkspaceSnapshot
	var jobExecutionPath, entriesJSON string
	var createdAt int64
	err := s.DB.QueryRow(`SELECT snapshot.execution_path,jobs.execution_path,snapshot.source_root,
		snapshot.source_commit,snapshot.manifest_version,snapshot.manifest_digest,
		snapshot.entries_json,snapshot.created_at
		FROM job_workspace_snapshots AS snapshot
		JOIN jobs ON jobs.id=snapshot.job_id
		WHERE snapshot.job_id=?`, jobID).Scan(
		&snapshot.ExecutionPath, &jobExecutionPath, &snapshot.SourceRoot, &snapshot.SourceCommit,
		&snapshot.ManifestVersion, &snapshot.ManifestDigest, &entriesJSON, &createdAt)
	if err != nil {
		return JobWorkspaceSnapshot{}, err
	}
	if snapshot.ExecutionPath != jobExecutionPath {
		return JobWorkspaceSnapshot{}, errors.New("Job execution path does not match its immutable snapshot assignment")
	}
	if err := json.Unmarshal([]byte(entriesJSON), &snapshot.Entries); err != nil {
		return JobWorkspaceSnapshot{}, fmt.Errorf("decode Job workspace snapshot manifest: %w", err)
	}
	if snapshotEntriesDigest(snapshot.SourceCommit, snapshot.Entries) != snapshot.ManifestDigest {
		return JobWorkspaceSnapshot{}, errors.New("persisted Job workspace snapshot manifest digest mismatch")
	}
	snapshot.JobID = jobID
	snapshot.CreatedAt = time.Unix(createdAt, 0)
	return snapshot, nil
}

func containsGitMetadataComponent(name string) bool {
	for _, component := range strings.Split(name, "/") {
		if component == ".git" {
			return true
		}
	}
	return false
}

func snapshotEntriesDigest(commit string, entries []JobWorkspaceSnapshotEntry) string {
	h := sha256.New()
	io.WriteString(h, commit)
	for _, entry := range entries {
		fmt.Fprintf(h, "\x00%s\x00%s\x00%s\x00%d", entry.Path, entry.Mode, entry.Blob, entry.Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func validHexIdentity(value string, lengths ...int) bool {
	validLength := false
	for _, length := range lengths {
		if len(value) == length {
			validLength = true
			break
		}
	}
	if !validLength {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
