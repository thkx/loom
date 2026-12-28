package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

var artifactV4Magic = []byte("LOOMAR4\n")

const artifactV4TrailerMarker uint32 = 0xffffffff

type ArtifactExportSummary struct {
	Jobs   int
	Steps  int
	Events int
	Blobs  int
	Refs   int
}

type artifactV4Envelope struct {
	Type       string                     `json:"type"`
	Header     *artifactV4Header          `json:"header,omitempty"`
	Job        *artifactV4Job             `json:"job,omitempty"`
	Step       *artifactV4Step            `json:"step,omitempty"`
	Event      *artifactV4Event           `json:"event,omitempty"`
	Provenance *artifactV4EventProvenance `json:"event_provenance,omitempty"`
	Blob       *artifactV4Blob            `json:"blob,omitempty"`
	Ref        *artifactV4Ref             `json:"ref,omitempty"`
}

type artifactV4EventProvenance struct {
	EventID string `json:"event_id"`
	JobID   string `json:"job_id"`
}

type artifactV4Header struct {
	WorkspaceID   string `json:"workspace_id"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	ExportedAtMS  int64  `json:"exported_at_ms"`
}

type artifactV4Job struct {
	ID             string  `json:"id"`
	Task           string  `json:"task"`
	Status         string  `json:"status"`
	ExecutionMode  string  `json:"execution_mode"`
	WorkspaceID    string  `json:"workspace_id"`
	WorkspacePath  string  `json:"workspace_path,omitempty"`
	Spent          float64 `json:"spent"`
	Error          string  `json:"error,omitempty"`
	Result         string  `json:"result,omitempty"`
	CreatedAtUnixS int64   `json:"created_at_unix_s"`
	EndedAtUnixS   *int64  `json:"ended_at_unix_s,omitempty"`
}

type artifactV4Step struct {
	JobID          string   `json:"job_id"`
	StepID         string   `json:"step_id"`
	Agent          string   `json:"agent,omitempty"`
	Input          string   `json:"input"`
	Status         string   `json:"status"`
	Output         string   `json:"output,omitempty"`
	Error          string   `json:"error,omitempty"`
	DependsOn      []string `json:"depends_on"`
	UpdatedAtUnixS int64    `json:"updated_at_unix_s"`
}

type artifactV4Event struct {
	EventID          string `json:"event_id"`
	SessionID        string `json:"session_id"`
	Seq              int    `json:"seq"`
	Kind             string `json:"kind"`
	TimeMS           int64  `json:"time_ms"`
	TraceID          string `json:"trace_id,omitempty"`
	SpanID           string `json:"span_id,omitempty"`
	PayloadSizeBytes int64  `json:"payload_size_bytes"`
}

type artifactV4Blob struct {
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MediaType string `json:"media_type"`
}

type artifactV4Ref struct {
	ID           string `json:"id"`
	JobID        string `json:"job_id,omitempty"`
	StepID       string `json:"step_id,omitempty"`
	EventID      string `json:"event_id,omitempty"`
	SourcePath   string `json:"source_path"`
	FileName     string `json:"file_name"`
	SHA256       string `json:"sha256"`
	CapturedAtMS int64  `json:"captured_at_ms"`
}

// ExportArtifactArchive writes one V4 snapshot with deterministic record ordering.
// All database reads use one read transaction. Payloads are written as raw frames
// without Base64 or JSON copies; SQLite materializes one BLOB at a time, so peak
// payload memory is bounded by the largest exported blob, not constant-memory.
func (s *Store) ExportArtifactArchive(ctx context.Context, workspaceID, workspacePath string, w io.Writer) (ArtifactExportSummary, error) {
	var summary ArtifactExportSummary
	if ctx == nil {
		return summary, errors.New("artifact export context is required")
	}
	if err := ctx.Err(); err != nil {
		return summary, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return summary, errors.New("artifact export workspace ID is required")
	}
	if w == nil {
		return summary, errors.New("artifact export writer is required")
	}

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return summary, err
	}
	defer tx.Rollback()

	var totalBlobs, referencedBlobs int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", workspaceID).Scan(&totalBlobs); err != nil {
		return summary, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM artifact_blobs b WHERE b.workspace_id=? AND EXISTS (SELECT 1 FROM artifact_refs r WHERE r.workspace_id=b.workspace_id AND r.sha256=b.sha256)", workspaceID).Scan(&referencedBlobs); err != nil {
		return summary, err
	}
	if totalBlobs != referencedBlobs {
		return summary, fmt.Errorf("workspace %q contains %d orphan artifact blobs", workspaceID, totalBlobs-referencedBlobs)
	}
	var danglingRefs int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_refs r
		WHERE r.workspace_id=? AND NOT EXISTS (
			SELECT 1 FROM artifact_blobs b
			WHERE b.workspace_id=r.workspace_id AND b.sha256=r.sha256
		)`, workspaceID).Scan(&danglingRefs); err != nil {
		return summary, err
	}
	if danglingRefs != 0 {
		return summary, fmt.Errorf("workspace %q contains %d artifact refs without blobs", workspaceID, danglingRefs)
	}

	// A pruned EventID is exported as opaque provenance. If refs assign that
	// same historical ID to multiple Jobs, there is no authoritative event left
	// to resolve the conflict; reject the snapshot instead of emitting an
	// archive whose provenance records cannot validate every ref on import.
	var conflictingEventID string
	err = tx.QueryRowContext(ctx, `SELECT r.event_id
		FROM artifact_refs r
		JOIN jobs j ON j.id=r.job_id AND j.workspace_id=r.workspace_id
		WHERE r.workspace_id=? AND r.event_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM session_events e WHERE e.id=r.event_id)
		GROUP BY r.event_id
		HAVING COUNT(DISTINCT r.job_id)>1
		ORDER BY r.event_id
		LIMIT 1`, workspaceID).Scan(&conflictingEventID)
	if err == nil {
		return summary, fmt.Errorf("historical event provenance %q is assigned to multiple jobs", conflictingEventID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return summary, fmt.Errorf("check historical event provenance ownership: %w", err)
	}

	hasher := sha256.New()
	checked := io.MultiWriter(w, hasher)
	if err := writeArtifactV4Bytes(checked, artifactV4Magic); err != nil {
		return summary, fmt.Errorf("write artifact archive magic: %w", err)
	}
	writeFrame := func(record artifactV4Envelope, payload []byte) error {
		metadata, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if len(metadata) == 0 || uint64(len(metadata)) > uint64(^uint32(0)) {
			return errors.New("artifact metadata frame exceeds uint32 length")
		}
		var metadataLength [4]byte
		binary.BigEndian.PutUint32(metadataLength[:], uint32(len(metadata)))
		if err := writeArtifactV4Bytes(checked, metadataLength[:]); err != nil {
			return err
		}
		if err := writeArtifactV4Bytes(checked, metadata); err != nil {
			return err
		}
		var payloadLength [8]byte
		binary.BigEndian.PutUint64(payloadLength[:], uint64(len(payload)))
		if err := writeArtifactV4Bytes(checked, payloadLength[:]); err != nil {
			return err
		}
		return writeArtifactV4Bytes(checked, payload)
	}

	if err := writeFrame(artifactV4Envelope{Type: "header", Header: &artifactV4Header{
		WorkspaceID: workspaceID, WorkspacePath: workspacePath, ExportedAtMS: time.Now().UTC().UnixMilli(),
	}}, nil); err != nil {
		return summary, fmt.Errorf("write artifact archive header: %w", err)
	}

	jobs, err := tx.QueryContext(ctx, `SELECT id, task, status, execution_mode, workspace_id, workspace_path,
		spent, error, result, created_at, ended_at
		FROM jobs WHERE workspace_id=? ORDER BY created_at, id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for jobs.Next() {
		if err := ctx.Err(); err != nil {
			jobs.Close()
			return summary, err
		}
		var job artifactV4Job
		var errMsg, result sql.NullString
		var endedAt sql.NullInt64
		if err := jobs.Scan(&job.ID, &job.Task, &job.Status, &job.ExecutionMode, &job.WorkspaceID, &job.WorkspacePath,
			&job.Spent, &errMsg, &result, &job.CreatedAtUnixS, &endedAt); err != nil {
			jobs.Close()
			return summary, err
		}
		if !validArtifactV4JobStatus(job.Status) {
			jobs.Close()
			return summary, fmt.Errorf("job %q has invalid lifecycle status %q", job.ID, job.Status)
		}
		if job.ExecutionMode != "live" && job.ExecutionMode != "archive" {
			jobs.Close()
			return summary, fmt.Errorf("job %q has invalid execution mode %q", job.ID, job.ExecutionMode)
		}
		if math.IsNaN(job.Spent) || math.IsInf(job.Spent, 0) {
			jobs.Close()
			return summary, fmt.Errorf("job %q has non-finite spent value", job.ID)
		}
		if errMsg.Valid {
			job.Error = errMsg.String
		}
		if result.Valid {
			job.Result = result.String
		}
		if endedAt.Valid {
			ended := endedAt.Int64
			job.EndedAtUnixS = &ended
		}
		if err := writeFrame(artifactV4Envelope{Type: "job", Job: &job}, nil); err != nil {
			jobs.Close()
			return summary, fmt.Errorf("write job %q: %w", job.ID, err)
		}
		summary.Jobs++
	}
	if err := jobs.Err(); err != nil {
		jobs.Close()
		return summary, err
	}
	if err := jobs.Close(); err != nil {
		return summary, err
	}

	steps, err := tx.QueryContext(ctx, `SELECT s.job, s.id, s.agent, s.input, s.status,
		s.output, s.error, s.depends_on, s.depends_on_format, s.updated_at
		FROM steps s JOIN jobs j ON j.id=s.job
		WHERE j.workspace_id=? ORDER BY s.job, s.id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for steps.Next() {
		if err := ctx.Err(); err != nil {
			steps.Close()
			return summary, err
		}
		var step artifactV4Step
		var agent, output, errMsg, dependsOn, dependsOnFormat sql.NullString
		if err := steps.Scan(&step.JobID, &step.StepID, &agent, &step.Input, &step.Status,
			&output, &errMsg, &dependsOn, &dependsOnFormat, &step.UpdatedAtUnixS); err != nil {
			steps.Close()
			return summary, err
		}
		if !validArtifactV4StepStatus(step.Status) {
			steps.Close()
			return summary, fmt.Errorf("step %s/%s has invalid lifecycle status %q", step.JobID, step.StepID, step.Status)
		}
		if agent.Valid {
			step.Agent = agent.String
		}
		if output.Valid {
			step.Output = output.String
		}
		if errMsg.Valid {
			step.Error = errMsg.String
		}
		format := "legacy_csv"
		if dependsOnFormat.Valid {
			format = dependsOnFormat.String
		}
		switch format {
		case "legacy_csv":
			if dependsOn.Valid && dependsOn.String != "" {
				step.DependsOn = strings.Split(dependsOn.String, ",")
			} else {
				step.DependsOn = []string{}
			}
		case "json_array":
			if err := json.Unmarshal([]byte(dependsOn.String), &step.DependsOn); err != nil || step.DependsOn == nil {
				steps.Close()
				if err == nil {
					err = errors.New("expected JSON array, got null")
				}
				return summary, fmt.Errorf("decode dependencies for step %q: %w", step.StepID, err)
			}
		default:
			steps.Close()
			return summary, fmt.Errorf("step %q has unknown dependency format %q", step.StepID, format)
		}
		if err := writeFrame(artifactV4Envelope{Type: "step", Step: &step}, nil); err != nil {
			steps.Close()
			return summary, fmt.Errorf("write step %s/%s: %w", step.JobID, step.StepID, err)
		}
		summary.Steps++
	}
	if err := steps.Err(); err != nil {
		steps.Close()
		return summary, err
	}
	if err := steps.Close(); err != nil {
		return summary, err
	}

	jobExpr := `NULLIF(CASE WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1) ELSE e.session_id END, '')`
	events, err := tx.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, e.trace_id, e.span_id, e.payload
		FROM session_events e JOIN jobs j ON j.id=`+jobExpr+`
		WHERE j.workspace_id=? ORDER BY e.session_id, e.seq`, workspaceID)
	if err != nil {
		return summary, err
	}
	for events.Next() {
		if err := ctx.Err(); err != nil {
			events.Close()
			return summary, err
		}
		var event artifactV4Event
		var payload []byte
		if err := events.Scan(&event.EventID, &event.SessionID, &event.Seq, &event.Kind, &event.TimeMS, &event.TraceID, &event.SpanID, &payload); err != nil {
			events.Close()
			return summary, err
		}
		event.PayloadSizeBytes = int64(len(payload))
		if err := writeFrame(artifactV4Envelope{Type: "session_event", Event: &event}, payload); err != nil {
			events.Close()
			return summary, fmt.Errorf("write session event %q: %w", event.EventID, err)
		}
		summary.Events++
	}
	if err := events.Err(); err != nil {
		events.Close()
		return summary, err
	}
	if err := events.Close(); err != nil {
		return summary, err
	}

	// Preserve explicit historical EventID provenance when retention has
	// pruned the raw SessionEvent. This is metadata only: importing it does
	// not recreate a raw event or a searchable projection.
	provenance, err := tx.QueryContext(ctx, `SELECT r.event_id, r.job_id
		FROM artifact_refs r
		JOIN jobs j ON j.id=r.job_id AND j.workspace_id=r.workspace_id
		WHERE r.workspace_id=? AND r.event_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM session_events e WHERE e.id=r.event_id)
		ORDER BY r.event_id, r.job_id`, workspaceID)
	if err != nil {
		return summary, err
	}
	lastProvenanceID := ""
	for provenance.Next() {
		if err := ctx.Err(); err != nil {
			provenance.Close()
			return summary, err
		}
		var eventID, jobID string
		if err := provenance.Scan(&eventID, &jobID); err != nil {
			provenance.Close()
			return summary, err
		}
		if eventID == lastProvenanceID {
			continue
		}
		if err := writeFrame(artifactV4Envelope{Type: "event_provenance", Provenance: &artifactV4EventProvenance{
			EventID: eventID, JobID: jobID,
		}}, nil); err != nil {
			provenance.Close()
			return summary, fmt.Errorf("write historical event provenance %q: %w", eventID, err)
		}
		lastProvenanceID = eventID
	}
	if err := provenance.Err(); err != nil {
		provenance.Close()
		return summary, err
	}
	if err := provenance.Close(); err != nil {
		return summary, err
	}

	blobs, err := tx.QueryContext(ctx, `SELECT b.sha256, b.size, b.media_type, b.payload
		FROM artifact_blobs b
		WHERE b.workspace_id=? AND EXISTS (
			SELECT 1 FROM artifact_refs r WHERE r.workspace_id=b.workspace_id AND r.sha256=b.sha256
		) ORDER BY b.sha256`, workspaceID)
	if err != nil {
		return summary, err
	}
	for blobs.Next() {
		if err := ctx.Err(); err != nil {
			blobs.Close()
			return summary, err
		}
		var blob artifactV4Blob
		var payload []byte
		if err := blobs.Scan(&blob.SHA256, &blob.SizeBytes, &blob.MediaType, &payload); err != nil {
			blobs.Close()
			return summary, err
		}
		if blob.SizeBytes != int64(len(payload)) {
			blobs.Close()
			return summary, fmt.Errorf("artifact blob %s has inconsistent stored size", blob.SHA256)
		}
		sum := sha256.Sum256(payload)
		if hex.EncodeToString(sum[:]) != blob.SHA256 {
			blobs.Close()
			return summary, fmt.Errorf("artifact blob %s failed SHA-256 verification", blob.SHA256)
		}
		if err := writeFrame(artifactV4Envelope{Type: "artifact_blob", Blob: &blob}, payload); err != nil {
			blobs.Close()
			return summary, fmt.Errorf("write artifact blob %s: %w", blob.SHA256, err)
		}
		summary.Blobs++
	}
	if err := blobs.Err(); err != nil {
		blobs.Close()
		return summary, err
	}
	if err := blobs.Close(); err != nil {
		return summary, err
	}

	refs, err := tx.QueryContext(ctx, `SELECT r.id, r.job_id, r.step_id, r.event_id, r.source_path,
		r.file_name, r.sha256, r.captured_at,
		CASE WHEN r.job_id IS NOT NULL THEN j.id ELSE NULL END,
		CASE WHEN r.step_id IS NOT NULL THEN s.id ELSE NULL END,
		e.session_id
		FROM artifact_refs r
		LEFT JOIN jobs j ON j.id=r.job_id AND j.workspace_id=r.workspace_id
		LEFT JOIN steps s ON s.job=r.job_id AND s.id=r.step_id
		LEFT JOIN session_events e ON e.id=r.event_id
		WHERE r.workspace_id=? ORDER BY r.id`, workspaceID)
	if err != nil {
		return summary, err
	}
	for refs.Next() {
		if err := ctx.Err(); err != nil {
			refs.Close()
			return summary, err
		}
		var ref artifactV4Ref
		var jobID, stepID, eventSession sql.NullString
		var job, step, event sql.NullString
		if err := refs.Scan(&ref.ID, &job, &step, &event, &ref.SourcePath,
			&ref.FileName, &ref.SHA256, &ref.CapturedAtMS, &jobID, &stepID, &eventSession); err != nil {
			refs.Close()
			return summary, err
		}
		if _, err := normalizeArtifactSourcePath(ref.SourcePath); err != nil {
			refs.Close()
			return summary, fmt.Errorf("artifact ref %q has invalid source path: %w", ref.ID, err)
		}
		if ref.FileName == "" {
			refs.Close()
			return summary, fmt.Errorf("artifact ref %q has an empty file name", ref.ID)
		}
		if job.Valid {
			if !jobID.Valid {
				refs.Close()
				return summary, fmt.Errorf("artifact ref %q has missing job provenance", ref.ID)
			}
			ref.JobID = job.String
		}
		if step.Valid {
			if !stepID.Valid {
				refs.Close()
				return summary, fmt.Errorf("artifact ref %q has missing step provenance", ref.ID)
			}
			ref.StepID = step.String
		}
		if event.Valid {
			if !job.Valid {
				refs.Close()
				return summary, fmt.Errorf("artifact ref %q has event provenance without job provenance", ref.ID)
			}
			if eventSession.Valid && eventlog.JobIDFromSessionID(eventSession.String) != job.String {
				refs.Close()
				return summary, fmt.Errorf("artifact ref %q event provenance belongs to another job", ref.ID)
			}
			ref.EventID = event.String
		}
		if err := writeFrame(artifactV4Envelope{Type: "artifact_ref", Ref: &ref}, nil); err != nil {
			refs.Close()
			return summary, fmt.Errorf("write artifact ref %q: %w", ref.ID, err)
		}
		summary.Refs++
	}
	if err := refs.Err(); err != nil {
		refs.Close()
		return summary, err
	}
	if err := refs.Close(); err != nil {
		return summary, err
	}

	if err := ctx.Err(); err != nil {
		return summary, err
	}
	if err := tx.Commit(); err != nil {
		return summary, err
	}
	var trailer [4 + sha256.Size]byte
	binary.BigEndian.PutUint32(trailer[:4], artifactV4TrailerMarker)
	copy(trailer[4:], hasher.Sum(nil))
	if err := writeArtifactV4Bytes(w, trailer[:]); err != nil {
		return summary, fmt.Errorf("write artifact archive trailer: %w", err)
	}
	return summary, nil
}

func writeArtifactV4Bytes(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
