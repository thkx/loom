package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ReadArtifact returns the bytes and provenance for one workspace-scoped
// reference. maxBytes is mandatory so callers cannot accidentally read an
// arbitrarily large BLOB into memory.
func (s *Store) ReadArtifact(ctx context.Context, workspaceID, refID string, maxBytes int64) (ArtifactRef, []byte, error) {
	var zero ArtifactRef
	if ctx == nil {
		return zero, nil, errors.New("artifact read context is required")
	}
	if err := ctx.Err(); err != nil {
		return zero, nil, err
	}
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(refID) == "" {
		return zero, nil, errors.New("artifact workspace ID and ref ID are required")
	}
	if maxBytes <= 0 {
		return zero, nil, errors.New("artifact read limit must be positive")
	}

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return zero, nil, err
	}
	defer tx.Rollback()

	var ref ArtifactRef
	var jobID, stepID, eventID sql.NullString
	var capturedAtMS, storedSize, actualSize int64
	err = tx.QueryRowContext(ctx, `SELECT r.workspace_id,r.id,r.sha256,r.job_id,r.step_id,r.event_id,
		r.source_path,r.file_name,r.captured_at,b.size,length(b.payload)
		FROM artifact_refs r
		JOIN artifact_blobs b ON b.workspace_id=r.workspace_id AND b.sha256=r.sha256
		WHERE r.workspace_id=? AND r.id=?`, workspaceID, refID).Scan(
		&ref.WorkspaceID, &ref.ID, &ref.SHA256, &jobID, &stepID, &eventID,
		&ref.SourcePath, &ref.FileName, &capturedAtMS, &storedSize, &actualSize)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return zero, nil, fmt.Errorf("artifact reference %q not found in workspace %q", refID, workspaceID)
		}
		return zero, nil, fmt.Errorf("read artifact metadata: %w", err)
	}
	if storedSize < 0 || actualSize < 0 || actualSize != storedSize {
		return zero, nil, errors.New("artifact payload size does not match stored metadata")
	}
	if actualSize > maxBytes {
		return zero, nil, fmt.Errorf("artifact size %d exceeds read limit %d", actualSize, maxBytes)
	}
	if jobID.Valid {
		ref.JobID = jobID.String
	}
	if stepID.Valid {
		ref.StepID = stepID.String
	}
	if eventID.Valid {
		ref.EventID = eventID.String
	}
	ref.Size = storedSize
	ref.CapturedAt = time.UnixMilli(capturedAtMS).UTC()

	var payload []byte
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM artifact_blobs
		WHERE workspace_id=? AND sha256=?`, workspaceID, ref.SHA256).Scan(&payload); err != nil {
		return zero, nil, fmt.Errorf("read artifact payload: %w", err)
	}
	if int64(len(payload)) != storedSize {
		return zero, nil, errors.New("artifact payload size does not match stored metadata")
	}
	digest := sha256.Sum256(payload)
	if hex.EncodeToString(digest[:]) != ref.SHA256 {
		return zero, nil, errors.New("artifact payload failed SHA-256 verification")
	}
	if err := ctx.Err(); err != nil {
		return zero, nil, err
	}
	if err := tx.Commit(); err != nil {
		return zero, nil, err
	}
	return ref, payload, nil
}
