package sqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type ArtifactRef struct {
	ID, WorkspaceID, SHA256 string
	Size                    int64
	JobID, StepID, EventID  string
	SourcePath, FileName    string
	CapturedAt              time.Time
}

func ensureArtifactSchema(db *sql.DB) error {
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_workspace_id_unique ON jobs(workspace_id, id)"); err != nil {
		return fmt.Errorf("index workspace jobs: %w", err)
	}
	statements := []string{
		"CREATE TABLE IF NOT EXISTS artifact_blobs (workspace_id TEXT NOT NULL, sha256 TEXT NOT NULL CHECK(length(sha256)=64), size INTEGER NOT NULL CHECK(size>=0), data BLOB NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(workspace_id,sha256))",
		"CREATE TABLE IF NOT EXISTS artifact_refs (id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL, sha256 TEXT NOT NULL, job_id TEXT, step_id TEXT, event_id TEXT, source_path TEXT NOT NULL, file_name TEXT NOT NULL, captured_at INTEGER NOT NULL, CHECK(step_id IS NULL OR job_id IS NOT NULL), FOREIGN KEY(workspace_id,sha256) REFERENCES artifact_blobs(workspace_id,sha256) ON DELETE RESTRICT, FOREIGN KEY(workspace_id,job_id) REFERENCES jobs(workspace_id,id) ON DELETE RESTRICT, FOREIGN KEY(job_id,step_id) REFERENCES steps(job,id) ON DELETE RESTRICT)",
		"CREATE INDEX IF NOT EXISTS idx_artifact_refs_blob ON artifact_refs(workspace_id,sha256)",
		"CREATE INDEX IF NOT EXISTS idx_artifact_refs_job ON artifact_refs(workspace_id,job_id)",
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("create artifact schema: %w", err)
		}
	}
	return nil
}

// CaptureArtifact opens a workspace-relative file through os.Root and atomically
// publishes its Blob and Ref. The caller must prevent concurrent in-place writes:
// an open descriptor prevents path replacement, but does not snapshot file mutation.
// maxBytes is mandatory because the SQLite BLOB path materializes the payload.
func (s *Store) CaptureArtifact(
	ctx context.Context,
	workspaceID, workspaceRoot, sourcePath, jobID, stepID, eventID, fileName string,
	maxBytes int64,
) (ArtifactRef, error) {
	var out ArtifactRef
	if workspaceID == "" || jobID == "" || workspaceRoot == "" {
		return out, errors.New("artifact capture requires workspace, root, and job")
	}
	if maxBytes <= 0 || maxBytes == int64(^uint64(0)>>1) {
		return out, errors.New("artifact maxBytes must be positive and below MaxInt64")
	}
	cleanPath, err := cleanArtifactSourcePath(sourcePath)
	if err != nil {
		return out, err
	}

	root, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return out, fmt.Errorf("open workspace root: %w", err)
	}
	defer root.Close()

	file, err := root.Open(filepath.FromSlash(cleanPath))
	if err != nil {
		return out, fmt.Errorf("open artifact source: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return out, fmt.Errorf("stat artifact source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return out, errors.New("artifact source must be a regular file")
	}
	if info.Size() > maxBytes {
		return out, fmt.Errorf("artifact exceeds maxBytes (%d > %d)", info.Size(), maxBytes)
	}
	payload, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return out, fmt.Errorf("read artifact source: %w", err)
	}
	if int64(len(payload)) > maxBytes {
		return out, fmt.Errorf("artifact exceeds maxBytes (%d)", maxBytes)
	}

	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	if fileName == "" {
		fileName = path.Base(cleanPath)
	}
	if strings.IndexByte(fileName, 0) >= 0 {
		return out, errors.New("artifact file name contains NUL")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()

	var jobWorkspace, jobRoot string
	if err := tx.QueryRowContext(ctx, "SELECT workspace_id, workspace_path FROM jobs WHERE id=?", jobID).Scan(&jobWorkspace, &jobRoot); err != nil {
		return out, fmt.Errorf("validate artifact job: %w", err)
	}
	if jobWorkspace != workspaceID {
		return out, errors.New("artifact job belongs to a different workspace")
	}
	if !sameArtifactWorkspaceRoot(root, jobRoot) {
		return out, errors.New("artifact root does not match the job workspace path")
	}
	if stepID != "" {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM steps WHERE job=? AND id=?", jobID, stepID).Scan(&exists); err != nil {
			return out, fmt.Errorf("validate artifact step: %w", err)
		}
	}
	if eventID != "" {
		var sessionID string
		err := tx.QueryRowContext(ctx, "SELECT session_id FROM session_events WHERE id=?", eventID).Scan(&sessionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, fmt.Errorf("validate artifact event: %w", err)
		}
		if err == nil && sessionID != jobID && !strings.HasPrefix(sessionID, jobID+":") {
			return out, errors.New("artifact event belongs to a different job")
		}
		// A pruned event is retained as opaque historical provenance.
	}

	now := time.Now().UTC()
	insertResult, err := tx.ExecContext(ctx,
		"INSERT INTO artifact_blobs(workspace_id,sha256,size,data,created_at) VALUES(?,?,?,?,?) ON CONFLICT(workspace_id,sha256) DO NOTHING",
		workspaceID, digest, len(payload), payload, now.Unix())
	if err != nil {
		return out, fmt.Errorf("insert artifact blob: %w", err)
	}
	inserted, err := insertResult.RowsAffected()
	if err != nil {
		return out, fmt.Errorf("inspect artifact blob insert: %w", err)
	}
	if inserted == 0 {
		var storedSize int64
		var storedData []byte
		if err := tx.QueryRowContext(ctx,
			"SELECT size,data FROM artifact_blobs WHERE workspace_id=? AND sha256=?",
			workspaceID, digest,
		).Scan(&storedSize, &storedData); err != nil {
			return out, fmt.Errorf("verify artifact blob: %w", err)
		}
		storedSum := sha256.Sum256(storedData)
		if storedSize != int64(len(payload)) || !equalArtifactDigest(storedSum[:], sum[:]) {
			return out, errors.New("existing artifact blob failed size/hash verification")
		}
	}

	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return out, fmt.Errorf("generate artifact ref ID: %w", err)
	}
	refID := hex.EncodeToString(idBytes)
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO artifact_refs(id,workspace_id,sha256,job_id,step_id,event_id,source_path,file_name,captured_at) VALUES(?,?,?,?,?,?,?,?,?)",
		refID, workspaceID, digest, jobID, nullableArtifactString(stepID),
		nullableArtifactString(eventID), cleanPath, fileName, now.UnixMilli(),
	); err != nil {
		return out, fmt.Errorf("insert artifact ref: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return out, fmt.Errorf("commit artifact capture: %w", err)
	}
	return ArtifactRef{
		ID: refID, WorkspaceID: workspaceID, SHA256: digest, Size: int64(len(payload)),
		JobID: jobID, StepID: stepID, EventID: eventID, SourcePath: cleanPath,
		FileName: fileName, CapturedAt: now,
	}, nil
}

// DeleteArtifactRef removes one workspace-scoped Ref and collects its Blob only
// when no other Ref remains. Both operations commit atomically.
func (s *Store) DeleteArtifactRef(ctx context.Context, workspaceID, refID string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var digest string
	err = tx.QueryRowContext(ctx,
		"SELECT sha256 FROM artifact_refs WHERE workspace_id=? AND id=?",
		workspaceID, refID,
	).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM artifact_refs WHERE workspace_id=? AND id=?", workspaceID, refID); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM artifact_blobs WHERE workspace_id=? AND sha256=? AND NOT EXISTS (SELECT 1 FROM artifact_refs WHERE workspace_id=? AND sha256=?)",
		workspaceID, digest, workspaceID, digest,
	); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func cleanArtifactSourcePath(value string) (string, error) {
	if value == "" || strings.ContainsRune(value, 92) || strings.IndexByte(value, 0) >= 0 || path.IsAbs(value) {
		return "", errors.New("artifact source path must be a non-empty relative POSIX path")
	}
	clean := path.Clean(value)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("artifact source path escapes workspace")
	}
	return clean, nil
}

func nullableArtifactString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func equalArtifactDigest(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func sameArtifactWorkspaceRoot(root *os.Root, stored string) bool {
	if root == nil || stored == "" {
		return false
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		return false
	}
	storedInfo, err := os.Stat(stored)
	if err != nil {
		return false
	}
	return os.SameFile(rootInfo, storedInfo)
}
