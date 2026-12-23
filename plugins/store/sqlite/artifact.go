package sqlite

import (
	"bytes"
	"context"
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

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/pack/memory"
)

// ArtifactCapture describes one explicit capture. MaxBytes is mandatory so a
// caller must choose a bound appropriate to its capture workflow.
type ArtifactCapture struct {
	WorkspaceID string
	RefID       string
	JobID       string
	StepID      string
	EventID     string
	SourcePath  string
	FileName    string
	CapturedAt  time.Time
	MaxBytes    int64
	Reader      io.Reader
}

// CaptureArtifactFromWorkspace opens sourcePath relative to workspaceRoot using
// os.Root, so symlinks and path traversal cannot escape the workspace. The
// opened file handle is passed directly to the bounded capture path; the path
// is never checked and then reopened by name. Job-root identity is checked
// against the stored workspace path inside the capture transaction.
func (s *Store) CaptureArtifactFromWorkspace(ctx context.Context, workspaceRoot string, in ArtifactCapture) (ArtifactRef, error) {
	var zero ArtifactRef
	if strings.TrimSpace(workspaceRoot) == "" {
		return zero, errors.New("artifact workspace root is required")
	}
	sourcePath, err := normalizeArtifactSourcePath(in.SourcePath)
	if err != nil {
		return zero, err
	}
	workspaceRoot = filepath.Clean(workspaceRoot)
	rootPathInfo, err := os.Lstat(workspaceRoot)
	if err != nil {
		return zero, fmt.Errorf("inspect artifact workspace root: %w", err)
	}
	if !rootPathInfo.IsDir() || rootPathInfo.Mode()&os.ModeSymlink != 0 {
		return zero, errors.New("artifact workspace root must be a real directory, not a symlink")
	}
	root, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return zero, fmt.Errorf("open artifact workspace root: %w", err)
	}
	defer root.Close()

	openedRootInfo, err := root.Stat(".")
	if err != nil {
		return zero, fmt.Errorf("stat opened artifact workspace root: %w", err)
	}
	if !os.SameFile(rootPathInfo, openedRootInfo) {
		return zero, errors.New("artifact workspace root changed while it was being opened")
	}

	file, err := root.Open(sourcePath)
	if err != nil {
		return zero, fmt.Errorf("open artifact source %q: %w", sourcePath, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return zero, fmt.Errorf("stat artifact source %q: %w", sourcePath, err)
	}
	if !info.Mode().IsRegular() {
		return zero, fmt.Errorf("artifact source %q is not a regular file", sourcePath)
	}

	in.SourcePath = sourcePath
	in.Reader = file
	return s.captureArtifact(ctx, in, openedRootInfo)
}

// ArtifactRef is immutable provenance for bytes stored in a workspace.
type ArtifactRef struct {
	WorkspaceID string
	ID          string
	SHA256      string
	Size        int64
	JobID       string
	StepID      string
	EventID     string
	SourcePath  string
	FileName    string
	CapturedAt  time.Time
}

func ensureArtifactSchema(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS artifact_blobs (
			workspace_id TEXT NOT NULL,
			sha256 TEXT NOT NULL CHECK(length(sha256)=64),
			size INTEGER NOT NULL CHECK(size>=0),
			payload BLOB NOT NULL,
			media_type TEXT NOT NULL DEFAULT 'application/octet-stream',
			created_at INTEGER NOT NULL,
			PRIMARY KEY(workspace_id, sha256)
		);
		CREATE TABLE IF NOT EXISTS artifact_refs (
			workspace_id TEXT NOT NULL,
			id TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			job_id TEXT,
			step_id TEXT,
			event_id TEXT,
			source_path TEXT NOT NULL,
			file_name TEXT NOT NULL,
			captured_at INTEGER NOT NULL,
			CHECK(step_id IS NULL OR job_id IS NOT NULL),
			CHECK(event_id IS NULL OR job_id IS NOT NULL),
			PRIMARY KEY(workspace_id, id),
			FOREIGN KEY(workspace_id, sha256)
				REFERENCES artifact_blobs(workspace_id, sha256) ON DELETE RESTRICT
		);
		CREATE INDEX IF NOT EXISTS idx_artifact_refs_blob
			ON artifact_refs(workspace_id, sha256);
		CREATE INDEX IF NOT EXISTS idx_artifact_refs_job
			ON artifact_refs(workspace_id, job_id, step_id);
		CREATE TRIGGER IF NOT EXISTS trg_artifact_refs_restrict_step_delete
		BEFORE DELETE ON steps
		WHEN EXISTS (
			SELECT 1 FROM artifact_refs
			WHERE job_id=OLD.job AND step_id=OLD.id
		)
		BEGIN
			SELECT RAISE(ABORT, 'step has artifact references');
		END;
		CREATE TRIGGER IF NOT EXISTS trg_artifact_refs_restrict_job_delete
		BEFORE DELETE ON jobs
		WHEN EXISTS (
			SELECT 1 FROM artifact_refs WHERE job_id=OLD.id
		)
		BEGIN
			SELECT RAISE(ABORT, 'job has artifact references');
		END;
	`)
	if err != nil {
		return fmt.Errorf("create artifact schema: %w", err)
	}
	if err := ensureColumn(db, "artifact_blobs", "media_type", "TEXT NOT NULL DEFAULT 'application/octet-stream'"); err != nil {
		return fmt.Errorf("upgrade artifact blob media type: %w", err)
	}
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS artifact_memory_index_policy (
			workspace_id TEXT NOT NULL,
			ref_id TEXT NOT NULL,
			enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
			policy_version INTEGER NOT NULL CHECK(policy_version > 0),
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(workspace_id, ref_id),
			FOREIGN KEY(workspace_id, ref_id)
				REFERENCES artifact_refs(workspace_id, id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_artifact_memory_policy_enabled
			ON artifact_memory_index_policy(workspace_id, enabled, updated_at);
		CREATE TABLE IF NOT EXISTS artifact_memory_search_projection (
			rowid INTEGER PRIMARY KEY,
			workspace_id TEXT NOT NULL,
			ref_id TEXT NOT NULL,
			sha256 TEXT NOT NULL,
			source_path TEXT NOT NULL,
			file_name TEXT NOT NULL,
			policy_version INTEGER NOT NULL CHECK(policy_version > 0),
			content TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(workspace_id, ref_id),
			FOREIGN KEY(workspace_id, ref_id)
				REFERENCES artifact_refs(workspace_id, id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_artifact_memory_projection_workspace
			ON artifact_memory_search_projection(workspace_id, ref_id);
		CREATE VIRTUAL TABLE IF NOT EXISTS artifact_memory_search_fts USING fts5(
			source_path,
			file_name,
			content,
			content='artifact_memory_search_projection',
			content_rowid='rowid',
			tokenize='trigram'
		);
		CREATE TRIGGER IF NOT EXISTS artifact_memory_projection_ai
		AFTER INSERT ON artifact_memory_search_projection BEGIN
			INSERT INTO artifact_memory_search_fts(rowid,source_path,file_name,content)
			VALUES(new.rowid,new.source_path,new.file_name,new.content);
		END;
		CREATE TRIGGER IF NOT EXISTS artifact_memory_projection_ad
		AFTER DELETE ON artifact_memory_search_projection BEGIN
			INSERT INTO artifact_memory_search_fts(artifact_memory_search_fts,rowid,source_path,file_name,content)
			VALUES('delete',old.rowid,old.source_path,old.file_name,old.content);
		END;
		CREATE TRIGGER IF NOT EXISTS artifact_memory_projection_au
		AFTER UPDATE ON artifact_memory_search_projection BEGIN
			INSERT INTO artifact_memory_search_fts(artifact_memory_search_fts,rowid,source_path,file_name,content)
			VALUES('delete',old.rowid,old.source_path,old.file_name,old.content);
			INSERT INTO artifact_memory_search_fts(rowid,source_path,file_name,content)
			VALUES(new.rowid,new.source_path,new.file_name,new.content);
		END;
	`); err != nil {
		return fmt.Errorf("create artifact memory search projection: %w", err)
	}
	return nil
}

// CaptureArtifact stores bounded bytes and their provenance atomically.
// The caller supplies an already-open Reader; path opening/confinement belongs
// to the workspace capture boundary and must happen before this method.
func (s *Store) CaptureArtifact(ctx context.Context, in ArtifactCapture) (ArtifactRef, error) {
	return s.captureArtifact(ctx, in, nil)
}

func (s *Store) captureArtifact(ctx context.Context, in ArtifactCapture, workspaceRootInfo os.FileInfo) (ArtifactRef, error) {
	var out ArtifactRef
	if ctx == nil {
		return out, errors.New("artifact capture context is required")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if strings.TrimSpace(in.WorkspaceID) == "" || strings.TrimSpace(in.RefID) == "" {
		return out, errors.New("artifact workspace ID and ref ID are required")
	}
	if in.Reader == nil {
		return out, errors.New("artifact reader is required")
	}
	if in.MaxBytes <= 0 || in.MaxBytes == (1<<63)-1 {
		return out, errors.New("artifact max bytes must be positive")
	}
	sourcePath, err := normalizeArtifactSourcePath(in.SourcePath)
	if err != nil {
		return out, err
	}
	if strings.TrimSpace(in.FileName) == "" {
		return out, errors.New("artifact file name is required")
	}
	if (in.StepID != "" || in.EventID != "") && in.JobID == "" {
		return out, errors.New("artifact step or event provenance requires a job ID")
	}
	payload, err := io.ReadAll(io.LimitReader(in.Reader, in.MaxBytes+1))
	if err != nil {
		return out, fmt.Errorf("read artifact payload: %w", err)
	}
	if int64(len(payload)) > in.MaxBytes {
		return out, fmt.Errorf("artifact exceeds %d-byte capture limit", in.MaxBytes)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	digest := sha256.Sum256(payload)
	digestHex := hex.EncodeToString(digest[:])
	capturedAt := in.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = time.Now().UTC()
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()

	if in.JobID != "" {
		var jobWorkspace, workspacePath, executionPath string
		if err := tx.QueryRowContext(ctx,
			"SELECT workspace_id, workspace_path, execution_path FROM jobs WHERE id=?", in.JobID,
		).Scan(&jobWorkspace, &workspacePath, &executionPath); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return out, fmt.Errorf("artifact job %q does not belong to workspace %q", in.JobID, in.WorkspaceID)
			}
			return out, err
		}
		if jobWorkspace != in.WorkspaceID {
			return out, fmt.Errorf("artifact job %q does not belong to workspace %q", in.JobID, in.WorkspaceID)
		}
		if workspaceRootInfo != nil {
			jobRoot := workspacePath
			rootDescription := "workspace path"
			if executionPath != "" {
				jobRoot = executionPath
				rootDescription = "execution path"
			}
			storedRootInfo, err := os.Lstat(jobRoot)
			if err != nil {
				return out, fmt.Errorf("inspect job artifact root: %w", err)
			}
			if !storedRootInfo.IsDir() || storedRootInfo.Mode()&os.ModeSymlink != 0 {
				return out, fmt.Errorf("job artifact %s must be a real directory, not a symlink", rootDescription)
			}
			if !os.SameFile(workspaceRootInfo, storedRootInfo) {
				return out, fmt.Errorf("artifact root does not match the job %s", rootDescription)
			}
		}
		var exists int
		if in.StepID != "" {
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM steps WHERE job=? AND id=?", in.JobID, in.StepID).Scan(&exists); err != nil {
				return out, err
			}
			if exists != 1 {
				return out, fmt.Errorf("artifact step %q does not belong to job %q", in.StepID, in.JobID)
			}
		}
	}
	if in.EventID != "" {
		var sessionID string
		err := tx.QueryRowContext(ctx, "SELECT session_id FROM session_events WHERE id=?", in.EventID).Scan(&sessionID)
		if err == nil && eventlog.JobIDFromSessionID(sessionID) != in.JobID {
			return out, fmt.Errorf("artifact event %q does not belong to job %q", in.EventID, in.JobID)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		// A pruned event is retained as opaque historical provenance.
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_blobs(workspace_id,sha256,size,payload,media_type,created_at)
		VALUES(?,?,?,?,?,?) ON CONFLICT(workspace_id,sha256) DO NOTHING`,
		in.WorkspaceID, digestHex, len(payload), payload, "application/octet-stream", time.Now().UnixMilli()); err != nil {
		return out, fmt.Errorf("insert artifact blob: %w", err)
	}
	var storedSize int64
	var storedPayload []byte
	if err := tx.QueryRowContext(ctx, "SELECT size,payload FROM artifact_blobs WHERE workspace_id=? AND sha256=?",
		in.WorkspaceID, digestHex).Scan(&storedSize, &storedPayload); err != nil {
		return out, err
	}
	if storedSize != int64(len(payload)) || !bytes.Equal(storedPayload, payload) {
		return out, errors.New("artifact digest collision or corrupt stored blob")
	}
	var jobValue, stepValue, eventValue any
	if in.JobID != "" {
		jobValue = in.JobID
	}
	if in.StepID != "" {
		stepValue = in.StepID
	}
	if in.EventID != "" {
		eventValue = in.EventID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_refs(
		workspace_id,id,sha256,job_id,step_id,event_id,source_path,file_name,captured_at
	) VALUES(?,?,?,?,?,?,?,?,?)`, in.WorkspaceID, in.RefID, digestHex, jobValue, stepValue,
		eventValue, sourcePath, in.FileName, capturedAt.UnixMilli()); err != nil {
		return out, fmt.Errorf("insert artifact ref: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	out = ArtifactRef{
		WorkspaceID: in.WorkspaceID, ID: in.RefID, SHA256: digestHex,
		Size: int64(len(payload)), JobID: in.JobID, StepID: in.StepID,
		EventID: in.EventID, SourcePath: sourcePath, FileName: in.FileName,
		CapturedAt: capturedAt,
	}
	return out, nil
}

func normalizeArtifactSourcePath(value string) (string, error) {
	if value == "" || strings.ContainsRune(value, 0) || strings.Contains(value, "\\") {
		return "", errors.New("artifact source path must be a normalized relative POSIX path")
	}
	if strings.HasPrefix(value, "/") || path.IsAbs(value) || path.Clean(value) != value ||
		value == "." || value == ".." || strings.HasPrefix(value, "../") {
		return "", errors.New("artifact source path must be a normalized relative POSIX path")
	}
	first, _, _ := strings.Cut(value, "/")
	if strings.Contains(first, ":") {
		return "", errors.New("artifact source path must not use a volume-qualified first component")
	}
	return value, nil
}

// DeleteArtifactRef removes one workspace-scoped reference and collects its
// blob only when no references in that same workspace still point to it.
func (s *Store) DeleteArtifactRef(ctx context.Context, workspaceID, refID string) (bool, error) {
	if ctx == nil {
		return false, errors.New("artifact deletion context is required")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(refID) == "" {
		return false, errors.New("artifact workspace ID and ref ID are required")
	}
	deleted := false
	err := withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		var digest string
		err := conn.QueryRowContext(ctx, "SELECT sha256 FROM artifact_refs WHERE workspace_id=? AND id=?", workspaceID, refID).Scan(&digest)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		source := memory.MemorySourceRef{WorkspaceID: workspaceID, Kind: memory.MemorySourceArtifact, ID: refID}
		if _, err := applyDerivedMemorySourceInvalidationConn(ctx, conn, workspaceID, []memory.MemorySourceRef{source}, memory.SourceInvalidationErase, time.Time{}); err != nil {
			return fmt.Errorf("erase derived memories before artifact deletion: %w", err)
		}
		result, err := conn.ExecContext(ctx, "DELETE FROM artifact_refs WHERE workspace_id=? AND id=?", workspaceID, refID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM artifact_blobs
			WHERE workspace_id=? AND sha256=?
			AND NOT EXISTS (SELECT 1 FROM artifact_refs WHERE workspace_id=? AND sha256=?)
			`, workspaceID, digest, workspaceID, digest); err != nil {
			return fmt.Errorf("collect unreferenced artifact blob: %w", err)
		}
		deleted = true
		return ctx.Err()
	})
	if err != nil {
		return false, err
	}
	return deleted, nil
}

// DeleteWorkspaceArtifacts explicitly erases all artifact refs and blobs for
// one workspace. It does not delete jobs, steps, or session history.
func (s *Store) DeleteWorkspaceArtifacts(ctx context.Context, workspaceID string) (int64, int64, error) {
	if ctx == nil {
		return 0, 0, errors.New("artifact workspace deletion context is required")
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return 0, 0, errors.New("artifact workspace ID is required")
	}
	var refCount, blobCount int64
	err := withImmediateConnTx(ctx, s.DB, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx, "SELECT id FROM artifact_refs WHERE workspace_id=? ORDER BY id", workspaceID)
		if err != nil {
			return err
		}
		var sources []memory.MemorySourceRef
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			sources = append(sources, memory.MemorySourceRef{WorkspaceID: workspaceID, Kind: memory.MemorySourceArtifact, ID: id})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(sources) > 0 {
			if _, err := applyDerivedMemorySourceInvalidationConn(ctx, conn, workspaceID, sources, memory.SourceInvalidationErase, time.Time{}); err != nil {
				return fmt.Errorf("erase derived memories before workspace artifact deletion: %w", err)
			}
		}
		refResult, err := conn.ExecContext(ctx, "DELETE FROM artifact_refs WHERE workspace_id=?", workspaceID)
		if err != nil {
			return err
		}
		refCount, err = refResult.RowsAffected()
		if err != nil {
			return err
		}
		blobResult, err := conn.ExecContext(ctx, "DELETE FROM artifact_blobs WHERE workspace_id=?", workspaceID)
		if err != nil {
			return fmt.Errorf("delete workspace artifact blobs: %w", err)
		}
		blobCount, err = blobResult.RowsAffected()
		if err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
			return 0, 0, err
		}
	return refCount, blobCount, nil
}
