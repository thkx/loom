package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/thkx/loom/internal/workspacesnapshot"
)

const maxSnapshotEntriesJSONBytes = 16 << 20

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
	AllocationState string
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
	manifestEntries := make([]workspacesnapshot.Entry, len(snapshot.Entries))
	for i, entry := range snapshot.Entries {
		manifestEntries[i] = workspacesnapshot.Entry{
			Path: entry.Path, Mode: entry.Mode, Blob: entry.Blob, Size: entry.Size,
		}
	}
	if err := workspacesnapshot.ValidateManifest(snapshot.SourceCommit, manifestEntries, snapshot.ManifestDigest); err != nil {
		return fmt.Errorf("validate Job workspace snapshot manifest: %w", err)
	}
	entriesJSON, err := json.Marshal(snapshot.Entries)
	if err != nil {
		return fmt.Errorf("encode snapshot manifest entries: %w", err)
	}
	if len(entriesJSON) > maxSnapshotEntriesJSONBytes {
		return fmt.Errorf("snapshot manifest encoding exceeds %d bytes", maxSnapshotEntriesJSONBytes)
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
		snapshot.allocation_state,snapshot.entries_json,snapshot.created_at
		FROM job_workspace_snapshots AS snapshot
		JOIN jobs ON jobs.id=snapshot.job_id
		WHERE snapshot.job_id=?`, jobID).Scan(
		&snapshot.ExecutionPath, &jobExecutionPath, &snapshot.SourceRoot, &snapshot.SourceCommit,
		&snapshot.ManifestVersion, &snapshot.ManifestDigest, &snapshot.AllocationState, &entriesJSON, &createdAt)
	if err != nil {
		return JobWorkspaceSnapshot{}, err
	}
	if snapshot.ExecutionPath != jobExecutionPath {
		return JobWorkspaceSnapshot{}, errors.New("Job execution path does not match its immutable snapshot assignment")
	}
	if snapshot.AllocationState != "pending" && snapshot.AllocationState != "ready" {
		return JobWorkspaceSnapshot{}, fmt.Errorf("Job workspace snapshot has unknown allocation state %q", snapshot.AllocationState)
	}
	if len(entriesJSON) > maxSnapshotEntriesJSONBytes {
		return JobWorkspaceSnapshot{}, fmt.Errorf("persisted snapshot manifest exceeds %d bytes", maxSnapshotEntriesJSONBytes)
	}
	if err := json.Unmarshal([]byte(entriesJSON), &snapshot.Entries); err != nil {
		return JobWorkspaceSnapshot{}, fmt.Errorf("decode Job workspace snapshot manifest: %w", err)
	}
	manifestEntries := make([]workspacesnapshot.Entry, len(snapshot.Entries))
	for i, entry := range snapshot.Entries {
		manifestEntries[i] = workspacesnapshot.Entry{
			Path: entry.Path, Mode: entry.Mode, Blob: entry.Blob, Size: entry.Size,
		}
	}
	if err := workspacesnapshot.ValidateManifest(snapshot.SourceCommit, manifestEntries, snapshot.ManifestDigest); err != nil {
		return JobWorkspaceSnapshot{}, fmt.Errorf("validate persisted Job workspace snapshot manifest: %w", err)
	}
	snapshot.JobID = jobID
	snapshot.CreatedAt = time.Unix(createdAt, 0)
	return snapshot, nil
}


// MarkJobWorkspaceSnapshotReady advances a persisted allocation intent only
// after the allocator has materialized and verified the final execution directory.
// Repeating the ready transition is idempotent; missing or drifted assignments fail closed.
func (s *Store) MarkJobWorkspaceSnapshotReady(jobID string) error {
	if strings.TrimSpace(jobID) == "" {
		return errors.New("Job ID is required")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin Job workspace ready transition: %w", err)
	}
	defer tx.Rollback()
	lockResult, err := tx.Exec("UPDATE jobs SET execution_path=execution_path WHERE id=?", jobID)
	if err != nil {
		return fmt.Errorf("lock Job workspace ready transition: %w", err)
	}
	locked, err := lockResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect Job workspace ready lock: %w", err)
	}
	if locked == 0 {
		return fmt.Errorf("Job %s does not exist", jobID)
	}
	var snapshotPath, jobPath, state string
	if err := tx.QueryRow(`SELECT snapshot.execution_path,jobs.execution_path,snapshot.allocation_state
		FROM job_workspace_snapshots AS snapshot
		JOIN jobs ON jobs.id=snapshot.job_id
		WHERE snapshot.job_id=?`, jobID).Scan(&snapshotPath, &jobPath, &state); err != nil {
		return fmt.Errorf("load Job workspace allocation intent: %w", err)
	}
	if snapshotPath != jobPath {
		return errors.New("Job execution path does not match its immutable snapshot assignment")
	}
	switch state {
	case "ready":
	case "pending":
		result, err := tx.Exec(`UPDATE job_workspace_snapshots SET allocation_state='ready'
			WHERE job_id=? AND allocation_state='pending'`, jobID)
		if err != nil {
			return fmt.Errorf("mark Job workspace snapshot ready: %w", err)
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect Job workspace ready transition: %w", err)
		}
		if updated != 1 {
			return errors.New("Job workspace allocation state changed during ready transition")
		}
	default:
		return fmt.Errorf("Job workspace snapshot has unknown allocation state %q", state)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Job workspace ready transition: %w", err)
	}
	return nil
}
