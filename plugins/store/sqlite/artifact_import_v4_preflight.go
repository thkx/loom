package sqlite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/thkx/loom/kernel/eventlog"
)

const (
	artifactV4MaxIdentityFieldBytes = 1 << 10
	artifactV4MaxIdentityBytes      = 64 << 20
)

type artifactV4StepKey struct {
	jobID  string
	stepID string
}

type artifactV4EventKey struct {
	sessionID string
	seq       int
}

type artifactV4Preflight struct {
	header          *artifactV4Header
	jobs            map[string]struct{}
	steps           map[artifactV4StepKey][]string
	events          map[string]string
	eventSequences  map[artifactV4EventKey]struct{}
	blobs           map[string]struct{}
	referencedBlobs map[string]struct{}
	refs            map[string]struct{}
	identityBytes   int64
	phase           int
	summary         ArtifactExportSummary
}

func newArtifactV4Preflight() *artifactV4Preflight {
	return &artifactV4Preflight{
		jobs:            make(map[string]struct{}),
		steps:           make(map[artifactV4StepKey][]string),
		events:          make(map[string]string),
		eventSequences:  make(map[artifactV4EventKey]struct{}),
		blobs:           make(map[string]struct{}),
		referencedBlobs: make(map[string]struct{}),
		refs:            make(map[string]struct{}),
	}
}

func (p *artifactV4Preflight) addIdentity(values ...string) error {
	for _, value := range values {
		size := int64(len(value))
		if size > artifactV4MaxIdentityFieldBytes {
			return fmt.Errorf("identity field exceeds %d-byte limit", artifactV4MaxIdentityFieldBytes)
		}
		if p.identityBytes > artifactV4MaxIdentityBytes-size {
			return fmt.Errorf("aggregate identities exceed %d-byte limit", artifactV4MaxIdentityBytes)
		}
		p.identityBytes += size
	}
	return nil
}

func validArtifactV4JobStatus(status string) bool {
	switch status {
	case "queued", "claimed", "running", "done", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func validArtifactV4StepStatus(status string) bool {
	switch status {
	case "pending", "running", "done", "failed":
		return true
	default:
		return false
	}
}

func (p *artifactV4Preflight) accept(record artifactV4Envelope, payload io.Reader, payloadSize int64) error {
	switch record.Type {
	case "header":
		if p.header != nil || p.phase != 0 || payloadSize != 0 {
			return errors.New("header must be the first and only header record")
		}
		header := *record.Header
		if strings.TrimSpace(header.WorkspaceID) == "" || strings.ContainsRune(header.WorkspaceID, '\x00') {
			return errors.New("header has invalid workspace identity")
		}
		if err := p.addIdentity(header.WorkspaceID); err != nil {
			return err
		}
		p.header = &header

	case "job":
		if p.header == nil || p.phase > 1 || payloadSize != 0 {
			return errors.New("job record is outside the job section")
		}
		p.phase = 1
		job := record.Job
		if strings.TrimSpace(job.ID) == "" || strings.ContainsAny(job.ID, ":\x00") ||
			job.WorkspaceID != p.header.WorkspaceID ||
			!validArtifactV4JobStatus(job.Status) ||
			(job.ExecutionMode != "live" && job.ExecutionMode != "archive") ||
			math.IsNaN(job.Spent) || math.IsInf(job.Spent, 0) {
			return fmt.Errorf("job %q has invalid identity, workspace, status, mode, or spent value", job.ID)
		}
		if _, exists := p.jobs[job.ID]; exists {
			return fmt.Errorf("duplicate job ID %q", job.ID)
		}
		if err := p.addIdentity(job.ID); err != nil {
			return fmt.Errorf("job %q: %w", job.ID, err)
		}
		p.jobs[job.ID] = struct{}{}
		p.summary.Jobs++

	case "step":
		if p.header == nil || p.phase > 2 || payloadSize != 0 {
			return errors.New("step record is outside the step section")
		}
		p.phase = 2
		step := record.Step
		if strings.TrimSpace(step.JobID) == "" || strings.TrimSpace(step.StepID) == "" ||
			strings.ContainsRune(step.JobID, '\x00') || strings.ContainsRune(step.StepID, '\x00') ||
			!validArtifactV4StepStatus(step.Status) {
			return errors.New("step has invalid identity or status")
		}
		if _, exists := p.jobs[step.JobID]; !exists {
			return fmt.Errorf("step %q references unknown job %q", step.StepID, step.JobID)
		}
		key := artifactV4StepKey{jobID: step.JobID, stepID: step.StepID}
		if _, exists := p.steps[key]; exists {
			return fmt.Errorf("duplicate step %q for job %q", step.StepID, step.JobID)
		}
		if step.DependsOn == nil {
			return fmt.Errorf("step %q dependencies must be a JSON array", step.StepID)
		}
		dependencies := append([]string(nil), step.DependsOn...)
		seen := make(map[string]struct{}, len(dependencies))
		for _, dependency := range dependencies {
			if strings.TrimSpace(dependency) == "" || strings.ContainsRune(dependency, '\x00') {
				return fmt.Errorf("step %q has invalid dependency identity", step.StepID)
			}
			if _, exists := seen[dependency]; exists {
				return fmt.Errorf("step %q repeats dependency %q", step.StepID, dependency)
			}
			seen[dependency] = struct{}{}
		}
		identities := make([]string, 0, 2+len(dependencies))
		identities = append(identities, step.JobID, step.StepID)
		identities = append(identities, dependencies...)
		if err := p.addIdentity(identities...); err != nil {
			return fmt.Errorf("step %q: %w", step.StepID, err)
		}
		p.steps[key] = dependencies
		p.summary.Steps++

	case "session_event":
		if p.header == nil || p.phase > 3 {
			return errors.New("session event record is outside the event section")
		}
		p.phase = 3
		event := record.Event
		if strings.TrimSpace(event.EventID) == "" || strings.TrimSpace(event.SessionID) == "" ||
			strings.ContainsRune(event.EventID, '\x00') || strings.ContainsRune(event.SessionID, '\x00') ||
			event.Seq < 0 || event.PayloadSizeBytes != payloadSize {
			return fmt.Errorf("session event %q has invalid identity, timestamp, or payload size", event.EventID)
		}
		jobID := eventlog.JobIDFromSessionID(event.SessionID)
		if _, exists := p.jobs[jobID]; !exists {
			return fmt.Errorf("session event %q references unknown job %q", event.EventID, jobID)
		}
		if _, exists := p.events[event.EventID]; exists {
			return fmt.Errorf("duplicate session event ID %q", event.EventID)
		}
		sequence := artifactV4EventKey{sessionID: event.SessionID, seq: event.Seq}
		if _, exists := p.eventSequences[sequence]; exists {
			return fmt.Errorf("duplicate sequence %d for session %q", event.Seq, event.SessionID)
		}
		if err := p.addIdentity(event.EventID, event.SessionID); err != nil {
			return err
		}
		p.events[event.EventID] = jobID
		p.eventSequences[sequence] = struct{}{}
		p.summary.Events++
		_, err := io.Copy(io.Discard, payload)
		return err

	case "event_provenance":
		if p.header == nil || p.phase > 3 {
			return errors.New("event provenance record is outside the event section")
		}
		p.phase = 3
		provenance := record.Provenance
		if strings.TrimSpace(provenance.EventID) == "" || strings.TrimSpace(provenance.JobID) == "" ||
			strings.ContainsRune(provenance.EventID, '\x00') || strings.ContainsRune(provenance.JobID, '\x00') {
			return errors.New("event provenance has invalid identity")
		}
		if _, exists := p.jobs[provenance.JobID]; !exists {
			return fmt.Errorf("event provenance %q references unknown job %q", provenance.EventID, provenance.JobID)
		}
		if _, exists := p.events[provenance.EventID]; exists {
			return fmt.Errorf("duplicate session event provenance %q", provenance.EventID)
		}
		if err := p.addIdentity(provenance.EventID, provenance.JobID); err != nil {
			return err
		}
		p.events[provenance.EventID] = provenance.JobID

	case "artifact_blob":
		if p.header == nil || p.phase > 4 {
			return errors.New("artifact blob record is outside the blob section")
		}
		p.phase = 4
		blob := record.Blob
		digest, err := hex.DecodeString(blob.SHA256)
		if err != nil || len(digest) != sha256.Size || strings.ToLower(blob.SHA256) != blob.SHA256 {
			return fmt.Errorf("artifact blob has invalid SHA-256 identity %q", blob.SHA256)
		}
		if blob.SizeBytes < 0 || blob.SizeBytes != payloadSize {
			return fmt.Errorf("artifact blob %s has inconsistent payload size", blob.SHA256)
		}
		if err := p.addIdentity(blob.SHA256); err != nil {
			return err
		}
		if _, exists := p.blobs[blob.SHA256]; exists {
			return fmt.Errorf("duplicate artifact blob %s", blob.SHA256)
		}
		hash := sha256.New()
		n, err := io.Copy(hash, payload)
		if err != nil {
			return err
		}
		if n != payloadSize || hex.EncodeToString(hash.Sum(nil)) != blob.SHA256 {
			return fmt.Errorf("artifact blob %s failed payload SHA-256 verification", blob.SHA256)
		}
		p.blobs[blob.SHA256] = struct{}{}
		p.summary.Blobs++
		return nil

	case "artifact_ref":
		if p.header == nil || p.phase > 5 {
			return errors.New("artifact ref record is outside the ref section")
		}
		p.phase = 5
		ref := record.Ref
		if strings.TrimSpace(ref.ID) == "" || strings.TrimSpace(ref.FileName) == "" ||
			strings.ContainsRune(ref.ID, '\x00') || strings.ContainsRune(ref.FileName, '\x00') || payloadSize != 0 {
			return fmt.Errorf("artifact ref %q has invalid identity, filename, or timestamp", ref.ID)
		}
		if _, exists := p.refs[ref.ID]; exists {
			return fmt.Errorf("duplicate artifact ref ID %q", ref.ID)
		}
		if _, err := normalizeArtifactSourcePath(ref.SourcePath); err != nil {
			return fmt.Errorf("artifact ref %q has invalid source path: %w", ref.ID, err)
		}
		if _, exists := p.blobs[ref.SHA256]; !exists {
			return fmt.Errorf("artifact ref %q references missing blob %q", ref.ID, ref.SHA256)
		}
		if ref.StepID != "" && ref.JobID == "" || ref.EventID != "" && ref.JobID == "" {
			return fmt.Errorf("artifact ref %q has step/event provenance without job", ref.ID)
		}
		if ref.JobID != "" {
			if _, exists := p.jobs[ref.JobID]; !exists {
				return fmt.Errorf("artifact ref %q references unknown job %q", ref.ID, ref.JobID)
			}
		}
		if ref.StepID != "" {
			if _, exists := p.steps[artifactV4StepKey{jobID: ref.JobID, stepID: ref.StepID}]; !exists {
				return fmt.Errorf("artifact ref %q references unknown step %s/%s", ref.ID, ref.JobID, ref.StepID)
			}
		}
		if ref.EventID != "" {
			owner, exists := p.events[ref.EventID]
			if !exists {
				return fmt.Errorf("artifact ref %q references unknown event %q", ref.ID, ref.EventID)
			}
			if owner != ref.JobID {
				return fmt.Errorf("artifact ref %q event %q belongs to job %q, not %q", ref.ID, ref.EventID, owner, ref.JobID)
			}
		}
		if err := p.addIdentity(ref.ID, ref.JobID, ref.StepID, ref.EventID, ref.SourcePath, ref.FileName, ref.SHA256); err != nil {
			return err
		}
		p.refs[ref.ID] = struct{}{}
		p.referencedBlobs[ref.SHA256] = struct{}{}
		p.summary.Refs++
	}
	return nil
}

func (p *artifactV4Preflight) finish() (ArtifactExportSummary, error) {
	if p.header == nil {
		return ArtifactExportSummary{}, errors.New("artifact V4 archive is missing header")
	}
	keys := make([]artifactV4StepKey, 0, len(p.steps))
	for key, dependencies := range p.steps {
		keys = append(keys, key)
		for _, dependency := range dependencies {
			if _, exists := p.steps[artifactV4StepKey{jobID: key.jobID, stepID: dependency}]; !exists {
				return ArtifactExportSummary{}, fmt.Errorf("step %q references unknown dependency %q", key.stepID, dependency)
			}
		}
	}
	// Match runtime DAG validation: archive integrity includes rejecting
	// self-dependencies and longer cycles, even though imported Jobs stay archived.
	// Use an explicit DFS stack: archive records are untrusted and a valid
	// dependency chain may be much deeper than the goroutine call stack should be.
	type frame struct {
		key      artifactV4StepKey
		nextEdge int
	}
	state := make(map[artifactV4StepKey]uint8, len(keys)) // 0=unvisited, 1=visiting, 2=done
	stack := make([]frame, 0, len(keys))
	for _, root := range keys {
		if state[root] != 0 {
			continue
		}
		state[root] = 1
		stack = append(stack, frame{key: root})
		for len(stack) > 0 {
			current := &stack[len(stack)-1]
			dependencies := p.steps[current.key]
			if current.nextEdge >= len(dependencies) {
				state[current.key] = 2
				stack = stack[:len(stack)-1]
				continue
			}
			dependency := artifactV4StepKey{jobID: current.key.jobID, stepID: dependencies[current.nextEdge]}
			current.nextEdge++
			switch state[dependency] {
			case 1:
				return ArtifactExportSummary{}, fmt.Errorf(
					"step dependency cycle detected at %q in job %q", dependency.stepID, dependency.jobID,
				)
			case 2:
				continue
			default:
				state[dependency] = 1
				stack = append(stack, frame{key: dependency})
			}
		}
	}
	if len(p.blobs) != len(p.referencedBlobs) {
		return ArtifactExportSummary{}, fmt.Errorf("artifact V4 archive has %d unreferenced blobs", len(p.blobs)-len(p.referencedBlobs))
	}
	return p.summary, nil
}

func validateArtifactV4Archive(source io.Reader, limits artifactV4ReaderLimits) (artifactV4ReadSummary, ArtifactExportSummary, error) {
	preflight := newArtifactV4Preflight()
	readSummary, err := walkArtifactV4Archive(source, limits, preflight.accept)
	if err != nil {
		return readSummary, ArtifactExportSummary{}, err
	}
	summary, err := preflight.finish()
	if err != nil {
		return readSummary, ArtifactExportSummary{}, err
	}
	return readSummary, summary, nil
}
