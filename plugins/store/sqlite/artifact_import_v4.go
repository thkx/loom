package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

// ArtifactImportLimits bounds the complete archive and each retained category.
// Every field is required and must be positive; callers choose budgets for
// their workload rather than inheriting fixture-sized test limits.
type ArtifactImportLimits struct {
	MaxArchiveBytes        int64
	MaxMetadataBytes       uint32
	MaxRecords             int
	MaxEventBytes          int64
	MaxAggregateEventBytes int64
	MaxBlobBytes           int64
	MaxAggregateBlobBytes  int64
}

func (l ArtifactImportLimits) readerLimits() artifactV4ReaderLimits {
	return artifactV4ReaderLimits{
		MaxMetadataBytes:       l.MaxMetadataBytes,
		MaxRecords:             l.MaxRecords,
		MaxEventBytes:          l.MaxEventBytes,
		MaxAggregateEventBytes: l.MaxAggregateEventBytes,
		MaxBlobBytes:           l.MaxBlobBytes,
		MaxAggregateBlobBytes:  l.MaxAggregateBlobBytes,
	}
}

// ImportArtifactArchive imports one validated V4 snapshot into an empty
// destination workspace. Jobs are forced into archive mode so imported history
// cannot be resumed as executable work. Raw event bytes and artifact blob bytes
// are preserved; search projections are rebuilt through the normal append path.
func (s *Store) ImportArtifactArchive(
	ctx context.Context,
	source io.Reader,
	destinationWorkspaceID string,
	destinationWorkspacePath string,
	limits ArtifactImportLimits,
) (summary ArtifactExportSummary, retErr error) {
	var empty ArtifactExportSummary
	if ctx == nil {
		return empty, errors.New("artifact import context is required")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if source == nil {
		return empty, errors.New("artifact import reader is required")
	}
	if strings.TrimSpace(destinationWorkspaceID) == "" {
		return empty, errors.New("destination workspace ID is required")
	}
	if strings.TrimSpace(destinationWorkspacePath) == "" {
		return empty, errors.New("destination workspace path is required")
	}
	if limits.MaxArchiveBytes <= 0 || limits.MaxArchiveBytes == int64(^uint64(0)>>1) {
		return empty, errors.New("artifact import archive limit must be positive and below MaxInt64")
	}
	readerLimits := limits.readerLimits()
	if readerLimits.MaxMetadataBytes == 0 || readerLimits.MaxRecords <= 0 ||
		readerLimits.MaxEventBytes <= 0 || readerLimits.MaxAggregateEventBytes <= 0 ||
		readerLimits.MaxBlobBytes <= 0 || readerLimits.MaxAggregateBlobBytes <= 0 {
		return empty, errors.New("all artifact import record and payload limits must be positive")
	}

	spool, err := spoolArtifactV4Archive(ctx, source, limits.MaxArchiveBytes)
	if err != nil {
		return empty, err
	}
	defer func() {
		if closeErr := spool.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close artifact V4 spool: %w", closeErr))
		}
	}()

	preflightRead, preflightSummary, err := validateArtifactV4Archive(contextReader{ctx: ctx, reader: spool.file}, readerLimits)
	if err != nil {
		return empty, fmt.Errorf("preflight artifact V4 archive: %w", err)
	}
	if _, err := spool.file.Seek(0, io.SeekStart); err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()

	var existingJobs, existingBlobs, existingRefs int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE workspace_id=?", destinationWorkspaceID).Scan(&existingJobs); err != nil {
		return empty, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", destinationWorkspaceID).Scan(&existingBlobs); err != nil {
		return empty, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", destinationWorkspaceID).Scan(&existingRefs); err != nil {
		return empty, err
	}
	if existingJobs != 0 || existingBlobs != 0 || existingRefs != 0 {
		return empty, errors.New("destination workspace already contains jobs or artifacts")
	}

	// Check global Job IDs against legacy tables and orphaned session records
	// before inserting. The transaction keeps this guard atomic with replay.
	// Preflight state is reconstructed from the same private spool so its
	// identities are available without retaining a second archive in memory.
	identityPreflight := newArtifactV4Preflight()
	if _, err := walkArtifactV4Archive(contextReader{ctx: ctx, reader: spool.file}, readerLimits,
		identityPreflight.accept); err != nil {
		return empty, fmt.Errorf("recheck artifact V4 identities: %w", err)
	}
	if _, err := identityPreflight.finish(); err != nil {
		return empty, err
	}
	ids := make([]string, 0, len(identityPreflight.jobs))
	for id := range identityPreflight.jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if _, err := spool.file.Seek(0, io.SeekStart); err != nil {
		return empty, err
	}
	for start := 0; start < len(ids); start += memoryImportJobCollisionBatchSize {
		end := start + memoryImportJobCollisionBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		if err := ensureImportJobIDsUnclaimed(ctx, tx, ids[start:end]); err != nil {
			return empty, err
		}
	}

	jobInsert, err := tx.PrepareContext(ctx, `INSERT INTO jobs(
		id,task,status,execution_mode,workspace_id,workspace_path,
		spent,error,result,created_at,ended_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return empty, fmt.Errorf("prepare artifact job insert: %w", err)
	}
	defer jobInsert.Close()
	stepInsert, err := tx.PrepareContext(ctx, `INSERT INTO steps(
		job,id,agent,input,status,output,error,depends_on,depends_on_format,updated_at
	) VALUES(?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return empty, fmt.Errorf("prepare artifact step insert: %w", err)
	}
	defer stepInsert.Close()
	rawEventInsert, err := tx.PrepareContext(ctx, `INSERT INTO session_events(id,session_id,seq,kind,ts,payload,trace_id,span_id)
		VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return empty, fmt.Errorf("prepare artifact event insert: %w", err)
	}
	defer rawEventInsert.Close()
	projectionInsert, err := tx.PrepareContext(ctx, `INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload)
		VALUES(?,?,?,?,?)`)
	if err != nil {
		return empty, fmt.Errorf("prepare artifact event projection insert: %w", err)
	}
	defer projectionInsert.Close()
	blobInsert, err := tx.PrepareContext(ctx, `INSERT INTO artifact_blobs(
		workspace_id,sha256,size,payload,media_type,created_at
	) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return empty, fmt.Errorf("prepare artifact blob insert: %w", err)
	}
	defer blobInsert.Close()
	refInsert, err := tx.PrepareContext(ctx, `INSERT INTO artifact_refs(
		workspace_id,id,sha256,job_id,step_id,event_id,source_path,file_name,captured_at
	) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return empty, fmt.Errorf("prepare artifact ref insert: %w", err)
	}
	defer refInsert.Close()

	replayPreflight := newArtifactV4Preflight()
	appliedRead, err := walkArtifactV4Archive(contextReader{ctx: ctx, reader: spool.file}, readerLimits,
		func(record artifactV4Envelope, payload io.Reader, payloadSize int64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var payloadBytes bytes.Buffer
			if err := replayPreflight.accept(record, io.TeeReader(payload, &payloadBytes), payloadSize); err != nil {
				return err
			}

			switch record.Type {
			case "header":
				return nil
			case "job":
				job := record.Job
				var endedAt any
				if job.EndedAtUnixS != nil {
					endedAt = *job.EndedAtUnixS
				}
				_, err := jobInsert.ExecContext(ctx,
					job.ID, job.Task, job.Status, "archive", destinationWorkspaceID,
					destinationWorkspacePath, job.Spent, nullableImportString(job.Error),
					nullableImportString(job.Result), job.CreatedAtUnixS, endedAt)
				return err
			case "step":
				step := record.Step
				dependencies, err := json.Marshal(step.DependsOn)
				if err != nil {
					return err
				}
				_, err = stepInsert.ExecContext(ctx,
					step.JobID, step.StepID, nullableImportString(step.Agent), step.Input,
					step.Status, nullableImportString(step.Output), nullableImportString(step.Error),
					string(dependencies), "json_array", step.UpdatedAtUnixS)
				return err
			case "session_event":
				event := record.Event
				return appendEventTxPrepared(ctx, rawEventInsert, projectionInsert, eventlog.Row{
					ID: event.EventID, SessionID: event.SessionID, Seq: event.Seq,
					Kind: event.Kind, Time: time.UnixMilli(event.TimeMS),
					TraceID: event.TraceID, SpanID: event.SpanID,
					Payload: string(payloadBytes.Bytes()),
				})
			case "event_provenance":
				return nil
			case "artifact_blob":
				blob := record.Blob
				_, err := blobInsert.ExecContext(ctx, destinationWorkspaceID, blob.SHA256,
					blob.SizeBytes, payloadBytes.Bytes(), blob.MediaType, time.Now().UTC().UnixMilli())
				return err
			case "artifact_ref":
				ref := record.Ref
				_, err := refInsert.ExecContext(ctx, destinationWorkspaceID, ref.ID, ref.SHA256,
					nullableImportString(ref.JobID), nullableImportString(ref.StepID),
					nullableImportString(ref.EventID), ref.SourcePath, ref.FileName, ref.CapturedAtMS)
				return err
			default:
				return fmt.Errorf("unsupported artifact V4 record type %q", record.Type)
			}
		})
	if err != nil {
		return empty, fmt.Errorf("replay artifact V4 archive: %w", err)
	}
	appliedSummary, err := replayPreflight.finish()
	if err != nil {
		return empty, err
	}
	if appliedRead.ContentHash != preflightRead.ContentHash || appliedSummary != preflightSummary {
		return empty, errors.New("artifact V4 archive changed between preflight and replay")
	}

	var actual ArtifactExportSummary
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE workspace_id=?", destinationWorkspaceID).Scan(&actual.Jobs); err != nil {
		return empty, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM steps s
		JOIN jobs j ON j.id=s.job WHERE j.workspace_id=?`, destinationWorkspaceID).Scan(&actual.Steps); err != nil {
		return empty, err
	}
	const eventJobExpr = `CASE WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1) ELSE e.session_id END`
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_events e
		JOIN jobs j ON j.id=`+eventJobExpr+`
		WHERE j.workspace_id=?`, destinationWorkspaceID).Scan(&actual.Events); err != nil {
		return empty, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", destinationWorkspaceID).Scan(&actual.Blobs); err != nil {
		return empty, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", destinationWorkspaceID).Scan(&actual.Refs); err != nil {
		return empty, err
	}
	var projections int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM session_event_search_projection p
		JOIN session_events e ON e.id=p.event_id
		JOIN jobs j ON j.id=CASE WHEN instr(e.session_id, ':') > 0
			THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1) ELSE e.session_id END
		WHERE j.workspace_id=?`, destinationWorkspaceID).Scan(&projections); err != nil {
		return empty, err
	}
	if actual != appliedSummary || projections != actual.Events {
		return empty, fmt.Errorf("artifact import verification mismatch: records=%+v actual=%+v projections=%d", appliedSummary, actual, projections)
	}
	// Remove the private archive before committing destination mutations. If
	// cleanup fails, the deferred transaction rollback keeps the import atomic.
	if err := spool.Close(); err != nil {
		return empty, fmt.Errorf("remove private artifact V4 spool before commit: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, err
	}
	return actual, nil
}
