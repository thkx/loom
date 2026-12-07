package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// fullArtifactStreamLimits are fixture safety bounds only. They are not V4
// product limits or capacity claims.
type fullArtifactStreamLimits struct {
	maxArchiveBytes  int64
	maxMetadataBytes uint32
	maxPayloadBytes  uint64
	maxRecords       int
}

func testFullArtifactStreamLimits() fullArtifactStreamLimits {
	return fullArtifactStreamLimits{
		maxArchiveBytes:  64 << 20,
		maxMetadataBytes: 1 << 20,
		maxPayloadBytes:  64 << 20,
		maxRecords:       1_000_000,
	}
}

type fullArtifactStreamRecord struct {
	kind       string
	object     map[string]any
	payloadLen uint64
	payloadSHA [sha256.Size]byte
}

// walkFullArtifactArchive reads the full-record fixture incrementally. When
// retainPayload is true, only the current frame's payload is materialized and
// passed to visit. With retainPayload false, payload bytes are hashed through a
// fixed-size buffer and discarded. The callback must not retain payload slices.
func walkFullArtifactArchive(
	r io.Reader,
	limits fullArtifactStreamLimits,
	retainPayload bool,
	visit func(fullArtifactStreamRecord, []byte) error,
) (string, [sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	if r == nil {
		return "", zero, fmt.Errorf("nil archive reader")
	}
	if limits.maxArchiveBytes <= 0 || limits.maxMetadataBytes == 0 || limits.maxPayloadBytes == 0 || limits.maxRecords <= 0 {
		return "", zero, fmt.Errorf("invalid full archive stream limits")
	}

	limited := &io.LimitedReader{R: r, N: limits.maxArchiveBytes + 1}
	archiveHash := sha256.New()
	body := io.TeeReader(limited, archiveHash)
	magic := make([]byte, len(artifactArchiveMagic))
	if _, err := readArtifactFull(body, magic); err != nil || !bytes.Equal(magic, artifactArchiveMagic) {
		if err == nil {
			err = fmt.Errorf("invalid archive magic")
		}
		return "", zero, fmt.Errorf("read archive magic: %w", err)
	}

	state := newFullArtifactStreamState()
	for {
		var prefix [4]byte
		if _, err := readArtifactFull(limited, prefix[:]); err != nil {
			return "", zero, fmt.Errorf("read frame prefix or trailer: %w", err)
		}
		frameLen := binary.BigEndian.Uint32(prefix[:])
		if frameLen == artifactArchiveTrailerMarker {
			break
		}
		_, _ = archiveHash.Write(prefix[:])
		if frameLen == 0 || frameLen > limits.maxMetadataBytes {
			return "", zero, fmt.Errorf("invalid metadata length %d", frameLen)
		}

		metadata := make([]byte, int(frameLen))
		if _, err := readArtifactFull(body, metadata); err != nil {
			return "", zero, fmt.Errorf("read frame metadata: %w", err)
		}
		if err := validateArtifactMetadataJSON(metadata); err != nil {
			return "", zero, fmt.Errorf("validate frame metadata: %w", err)
		}
		record, err := decodeFullArtifactStreamRecord(metadata)
		if err != nil {
			return "", zero, err
		}

		var sizeBytes [8]byte
		if _, err := readArtifactFull(body, sizeBytes[:]); err != nil {
			return "", zero, fmt.Errorf("read payload length: %w", err)
		}
		payloadLen := binary.BigEndian.Uint64(sizeBytes[:])
		if payloadLen > limits.maxPayloadBytes || payloadLen > uint64(limits.maxArchiveBytes) {
			return "", zero, fmt.Errorf("payload length %d exceeds fixture safety bound", payloadLen)
		}

		var payload []byte
		payloadHash := sha256.New()
		var dst io.Writer = payloadHash
		if retainPayload && payloadLen > 0 {
			payload = make([]byte, int(payloadLen))
			dst = io.MultiWriter(payloadHash, bytes.NewBuffer(payload[:0]))
		}
		if _, err := copyArtifactN(dst, body, int64(payloadLen)); err != nil {
			return "", zero, fmt.Errorf("read %s payload: %w", record.kind, err)
		}
		record.payloadLen = payloadLen
		copy(record.payloadSHA[:], payloadHash.Sum(nil))

		if err := state.accept(record, limits.maxRecords); err != nil {
			return "", zero, err
		}
		if visit != nil {
			if err := visit(record, payload); err != nil {
				return "", zero, fmt.Errorf("visit %s record: %w", record.kind, err)
			}
		}
	}

	// The trailer marker is excluded from the archive digest, as is the digest
	// itself. Read both directly from the bounded source, not the tee reader.
	var expected [sha256.Size]byte
	if _, err := readArtifactFull(limited, expected[:]); err != nil {
		return "", zero, fmt.Errorf("read archive checksum: %w", err)
	}
	var extra [1]byte
	n, err := readArtifactFull(limited, extra[:])
	if n != 0 || err == nil {
		return "", zero, fmt.Errorf("trailing archive bytes")
	}
	if err != io.EOF {
		return "", zero, fmt.Errorf("check archive EOF: %w", err)
	}
	consumed := limits.maxArchiveBytes + 1 - limited.N
	if consumed > limits.maxArchiveBytes {
		return "", zero, fmt.Errorf("archive exceeds %d-byte fixture safety bound", limits.maxArchiveBytes)
	}
	var actual [sha256.Size]byte
	copy(actual[:], archiveHash.Sum(nil))
	if !bytes.Equal(actual[:], expected[:]) {
		return "", zero, fmt.Errorf("archive checksum mismatch")
	}
	if err := state.finish(); err != nil {
		return "", zero, err
	}
	return state.workspaceID, actual, nil
}

func decodeFullArtifactStreamRecord(metadata []byte) (fullArtifactStreamRecord, error) {
	var record fullArtifactStreamRecord
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &envelope); err != nil {
		return record, fmt.Errorf("decode record envelope: %w", err)
	}
	if err := json.Unmarshal(envelope["type"], &record.kind); err != nil {
		return record, fmt.Errorf("missing record type")
	}
	nested, ok := fullArtifactNestedKey(record.kind)
	if !ok || len(envelope) != 2 {
		return record, fmt.Errorf("invalid record envelope")
	}
	decoder := json.NewDecoder(bytes.NewReader(envelope[nested]))
	decoder.UseNumber()
	if err := decoder.Decode(&record.object); err != nil || record.object == nil {
		return record, fmt.Errorf("invalid %s object", record.kind)
	}
	if err := validateFullArtifactRecordFields(record.kind, record.object); err != nil {
		return record, err
	}
	return record, nil
}

type fullArtifactStreamState struct {
	workspaceID    string
	stage          int
	count          int
	jobs           map[string]bool
	steps          map[string]bool
	refs           map[string]bool
	blobs          map[string]bool
	referencedBlob map[string]bool
	eventSeq       map[string]bool
	eventJobs      map[string]string
}

func newFullArtifactStreamState() *fullArtifactStreamState {
	return &fullArtifactStreamState{
		jobs: make(map[string]bool), steps: make(map[string]bool),
		refs: make(map[string]bool), blobs: make(map[string]bool),
		referencedBlob: make(map[string]bool), eventSeq: make(map[string]bool),
		eventJobs: make(map[string]string),
	}
}

func (s *fullArtifactStreamState) accept(record fullArtifactStreamRecord, maxRecords int) error {
	s.count++
	if s.count > maxRecords {
		return fmt.Errorf("record limit exceeded")
	}
	if s.count == 1 && record.kind != "header" {
		return fmt.Errorf("header must be first")
	}
	object := record.object
	switch record.kind {
	case "header":
		if s.count != 1 || s.stage != 0 || strings.TrimSpace(stringField(object, "workspace_id")) == "" || record.payloadLen != 0 {
			return fmt.Errorf("invalid or duplicate header")
		}
		s.workspaceID = stringField(object, "workspace_id")
		s.stage = 1
	case "job":
		if s.stage > 1 || record.payloadLen != 0 {
			return fmt.Errorf("job out of order or has payload")
		}
		s.stage = 1
		id := stringField(object, "id")
		if strings.TrimSpace(id) == "" || strings.ContainsAny(id, ":\x00") || s.jobs[id] || stringField(object, "workspace_id") != s.workspaceID {
			return fmt.Errorf("invalid or duplicate job")
		}
		for _, key := range []string{"task", "status", "execution_mode"} {
			if _, ok := object[key].(string); !ok {
				return fmt.Errorf("job missing %s", key)
			}
		}
		if stringField(object, "execution_mode") != "live" && stringField(object, "execution_mode") != "archive" {
			return fmt.Errorf("invalid job execution_mode")
		}
		s.jobs[id] = true
	case "step":
		if s.stage > 2 || record.payloadLen != 0 {
			return fmt.Errorf("step out of order or has payload")
		}
		s.stage = 2
		jobID, stepID := stringField(object, "job_id"), stringField(object, "step_id")
		key := jobID + "\x00" + stepID
		if strings.TrimSpace(jobID) == "" || strings.TrimSpace(stepID) == "" || !s.jobs[jobID] || s.steps[key] {
			return fmt.Errorf("invalid step identity or missing job")
		}
		for _, field := range []string{"input", "status"} {
			if _, ok := object[field].(string); !ok {
				return fmt.Errorf("step missing %s", field)
			}
		}
		s.steps[key] = true
	case "session_event":
		if s.stage > 3 {
			return fmt.Errorf("event out of order")
		}
		s.stage = 3
		session, eventID := stringField(object, "session_id"), stringField(object, "event_id")
		jobID := session
		if prefix, _, found := strings.Cut(session, ":"); found {
			jobID = prefix
		}
		seq, timeMS := intField(object, "seq"), intField(object, "time_ms")
		if _, exists := s.eventJobs[eventID]; strings.TrimSpace(session) == "" || strings.TrimSpace(eventID) == "" || !s.jobs[jobID] || exists || seq < 0 || time.UnixMilli(timeMS).IsZero() || intField(object, "payload_size_bytes") != int64(record.payloadLen) {
			return fmt.Errorf("invalid session event")
		}
		if _, ok := object["kind"].(string); !ok {
			return fmt.Errorf("event missing kind")
		}
		seqKey := fmt.Sprintf("%s\x00%d", session, seq)
		if s.eventSeq[seqKey] {
			return fmt.Errorf("duplicate event sequence")
		}
		s.eventSeq[seqKey] = true
		s.eventJobs[eventID] = jobID
	case "artifact_blob":
		if s.stage > 4 {
			return fmt.Errorf("blob out of order")
		}
		s.stage = 4
		digest := stringField(object, "sha256")
		size := intField(object, "size_bytes")
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != sha256.Size || len(digest) != 64 || strings.ToLower(digest) != digest || size < 0 || uint64(size) != record.payloadLen || !bytes.Equal(record.payloadSHA[:], decoded) {
			return fmt.Errorf("blob digest mismatch or invalid metadata")
		}
		if s.blobs[digest] {
			return fmt.Errorf("duplicate blob")
		}
		if _, ok := object["media_type"].(string); !ok {
			return fmt.Errorf("blob missing media_type")
		}
		s.blobs[digest] = true
	case "artifact_ref":
		if s.stage > 5 || record.payloadLen != 0 {
			return fmt.Errorf("ref out of order or has payload")
		}
		s.stage = 5
		id, digest, source := stringField(object, "id"), stringField(object, "sha256"), stringField(object, "source_path")
		if !validFullArtifactSourcePath(source) || id == "" || s.refs[id] || !s.blobs[digest] {
			return fmt.Errorf("invalid or dangling artifact ref")
		}
		s.referencedBlob[digest] = true
		if jobID := stringField(object, "job_id"); jobID != "" && !s.jobs[jobID] {
			return fmt.Errorf("ref job missing")
		}
		if stepID := stringField(object, "step_id"); stepID != "" && !s.steps[stringField(object, "job_id")+"\x00"+stepID] {
			return fmt.Errorf("ref step missing")
		}
		if eventID := stringField(object, "event_id"); eventID != "" {
			if eventJobID, exists := s.eventJobs[eventID]; exists {
				if jobID := stringField(object, "job_id"); jobID != "" && eventJobID != jobID {
					return fmt.Errorf("ref event belongs to another job")
				}
			}
		}
		if stringField(object, "file_name") == "" {
			return fmt.Errorf("incomplete artifact ref")
		}
		s.refs[id] = true
	default:
		return fmt.Errorf("unknown record kind %q", record.kind)
	}
	return nil
}

func (s *fullArtifactStreamState) finish() error {
	if s.count == 0 || s.workspaceID == "" {
		return fmt.Errorf("missing header")
	}
	for digest := range s.blobs {
		if !s.referencedBlob[digest] {
			return fmt.Errorf("orphan blob")
		}
	}
	return nil
}

func fullArtifactStreamTestFixture(t *testing.T, payload []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	archive := fullArtifactArchive{workspaceID: "workspace-stream", records: []fullArtifactRecord{
		{kind: "job", object: map[string]any{"id": "job-stream", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-stream", "spent": 1, "created_at_ms": 1}},
		{kind: "step", object: map[string]any{"job_id": "job-stream", "step_id": "step-stream", "input": "input", "status": "done", "updated_at_ms": 1}},
		{kind: "session_event", object: map[string]any{"event_id": "event-stream", "session_id": "job-stream:session", "seq": 0, "kind": "tool", "time_ms": 1, "payload_size_bytes": 3}, payload: []byte("evt")},
		{kind: "artifact_blob", object: map[string]any{"sha256": digest, "size_bytes": len(payload), "media_type": "application/octet-stream"}, payload: payload},
		{kind: "artifact_ref", object: map[string]any{"id": "ref-stream", "job_id": "job-stream", "step_id": "step-stream", "event_id": "event-stream", "source_path": "out/result.bin", "file_name": "result.bin", "sha256": digest, "captured_at_ms": 1}},
	}}
	var encoded bytes.Buffer
	if err := writeFullArtifactArchive(&encoded, archive); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestWalkFullArtifactArchiveStreamsAndReplaysCurrentPayload(t *testing.T) {
	payload := bytes.Repeat([]byte("artifact-data-"), 128<<10)
	encoded := fullArtifactStreamTestFixture(t, payload)
	limits := testFullArtifactStreamLimits()

	var preflightRecords int
	workspaceID, preflightDigest, err := walkFullArtifactArchive(bytes.NewReader(encoded), limits, false,
		func(record fullArtifactStreamRecord, current []byte) error {
			preflightRecords++
			if current != nil {
				t.Fatalf("preflight retained %s payload", record.kind)
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if workspaceID != "workspace-stream" || preflightRecords != 6 {
		t.Fatalf("preflight workspace/count = %q/%d, want workspace-stream/6", workspaceID, preflightRecords)
	}

	var replayRecords int
	var sawBlob bool
	replayWorkspace, replayDigest, err := walkFullArtifactArchive(bytes.NewReader(encoded), limits, true,
		func(record fullArtifactStreamRecord, current []byte) error {
			replayRecords++
			if record.kind == "artifact_blob" {
				sawBlob = true
				if !bytes.Equal(current, payload) {
					t.Fatalf("replayed blob payload differs: got %d bytes, want %d", len(current), len(payload))
				}
			} else if record.payloadLen > 0 && len(current) != 3 {
				t.Fatalf("event payload length = %d, want 3", len(current))
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if replayWorkspace != workspaceID || replayDigest != preflightDigest || replayRecords != preflightRecords || !sawBlob {
		t.Fatalf("replay summary mismatch: workspace=%q records=%d sawBlob=%v", replayWorkspace, replayRecords, sawBlob)
	}
}

func TestWalkFullArtifactArchiveRejectsLateCorruptionAndBounds(t *testing.T) {
	encoded := fullArtifactStreamTestFixture(t, []byte("payload"))
	tests := []struct {
		name   string
		data   []byte
		limits fullArtifactStreamLimits
	}{
		{name: "archive checksum", data: func() []byte { v := append([]byte(nil), encoded...); v[len(v)-1] ^= 1; return v }(), limits: testFullArtifactStreamLimits()},
		{name: "truncated trailer", data: encoded[:len(encoded)-1], limits: testFullArtifactStreamLimits()},
		{name: "trailing byte", data: append(append([]byte(nil), encoded...), 0), limits: testFullArtifactStreamLimits()},
		{name: "archive byte limit", data: encoded, limits: func() fullArtifactStreamLimits {
			v := testFullArtifactStreamLimits()
			v.maxArchiveBytes = int64(len(encoded) - 1)
			return v
		}()},
		{name: "record limit", data: encoded, limits: func() fullArtifactStreamLimits { v := testFullArtifactStreamLimits(); v.maxRecords = 1; return v }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := walkFullArtifactArchive(bytes.NewReader(tt.data), tt.limits, false, nil); err == nil {
				t.Fatal("expected stream walker rejection")
			}
		})
	}
}

func TestWalkFullArtifactArchiveRejectsBlobHashEvenWithValidArchiveChecksum(t *testing.T) {
	encoded := fullArtifactStreamTestFixture(t, []byte("payload"))
	data := append([]byte(nil), encoded...)
	offset := len(artifactArchiveMagic)
	for i := 0; i < 5; i++ {
		metadataLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		offset += 4 + metadataLen
		payloadLen := int(binary.BigEndian.Uint64(data[offset : offset+8]))
		offset += 8
		if i == 4 && payloadLen > 0 {
			data[offset] ^= 1
		}
		offset += payloadLen
	}
	rewriteFullArtifactArchiveChecksum(data)
	if _, _, err := walkFullArtifactArchive(bytes.NewReader(data), testFullArtifactStreamLimits(), false, nil); err == nil {
		t.Fatal("expected per-blob hash mismatch")
	}
}
