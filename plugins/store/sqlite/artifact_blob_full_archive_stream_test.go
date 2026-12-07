package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fullArtifactStreamLimits are fixture safety bounds only. They are not V4
// product limits or capacity claims.
type fullArtifactStreamLimits struct {
	maxArchiveBytes          int64
	maxMetadataBytes         uint32
	maxPayloadBytes          uint64
	maxAggregatePayloadBytes uint64
	maxIdentityBytes         uint64
	maxRecords               int
}

func testFullArtifactStreamLimits() fullArtifactStreamLimits {
	return fullArtifactStreamLimits{
		maxArchiveBytes:          64 << 20,
		maxMetadataBytes:         1 << 20,
		maxPayloadBytes:          64 << 20,
		maxAggregatePayloadBytes: 64 << 20,
		maxIdentityBytes:         64 << 20,
		maxRecords:               1_000_000,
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
	if limits.maxArchiveBytes <= 0 || limits.maxMetadataBytes == 0 || limits.maxPayloadBytes == 0 || limits.maxAggregatePayloadBytes == 0 || limits.maxIdentityBytes == 0 || limits.maxRecords <= 0 {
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

		if err := state.accept(record, limits.maxRecords, limits.maxAggregatePayloadBytes, limits.maxIdentityBytes); err != nil {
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
	payloadBytes   uint64
	identityBytes  uint64
}

func newFullArtifactStreamState() *fullArtifactStreamState {
	return &fullArtifactStreamState{
		jobs: make(map[string]bool), steps: make(map[string]bool),
		refs: make(map[string]bool), blobs: make(map[string]bool),
		referencedBlob: make(map[string]bool), eventSeq: make(map[string]bool),
		eventJobs: make(map[string]string),
	}
}

func (s *fullArtifactStreamState) retainIdentity(maxIdentityBytes uint64, parts ...string) error {
	for _, part := range parts {
		n := uint64(len(part))
		if n > maxIdentityBytes-s.identityBytes {
			return fmt.Errorf("identity byte limit exceeded")
		}
		s.identityBytes += n
	}
	return nil
}

func (s *fullArtifactStreamState) accept(record fullArtifactStreamRecord, maxRecords int, maxAggregatePayloadBytes, maxIdentityBytes uint64) error {
	if record.payloadLen > maxAggregatePayloadBytes-s.payloadBytes {
		return fmt.Errorf("aggregate payload limit exceeded")
	}
	s.payloadBytes += record.payloadLen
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
		if err := s.retainIdentity(maxIdentityBytes, s.workspaceID); err != nil {
			return err
		}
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
		if err := s.retainIdentity(maxIdentityBytes, id); err != nil {
			return err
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
		if err := s.retainIdentity(maxIdentityBytes, key); err != nil {
			return err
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
		if err := s.retainIdentity(maxIdentityBytes, seqKey, eventID, jobID); err != nil {
			return err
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
		if err := s.retainIdentity(maxIdentityBytes, digest); err != nil {
			return err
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
		if err := s.retainIdentity(maxIdentityBytes, digest); err != nil {
			return err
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
		if err := s.retainIdentity(maxIdentityBytes, id); err != nil {
			return err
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

func fullArtifactStreamTestFixture(t testing.TB, payload []byte) []byte {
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
		{name: "aggregate payload limit", data: encoded, limits: func() fullArtifactStreamLimits {
			v := testFullArtifactStreamLimits()
			v.maxAggregatePayloadBytes = 2 // The archive contains a 3-byte event payload plus the Blob.
			return v
		}()},
		{name: "identity byte limit", data: encoded, limits: func() fullArtifactStreamLimits {
			v := testFullArtifactStreamLimits()
			v.maxIdentityBytes = uint64(len("workspace-stream") + len("job-stream"))
			return v
		}()},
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

// createFullArtifactStreamSpool creates a private test spool, writes the input,
// syncs it, and rewinds it. Any failure closes and removes the partial spool.
func createFullArtifactStreamSpool(t testing.TB, src io.Reader) (*os.File, string, int64, error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "loom-full-archive-*.spool")
	if err != nil {
		return nil, "", 0, err
	}
	path := file.Name()
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()
	if _, err := io.Copy(file, src); err != nil {
		return nil, path, 0, err
	}
	if err := file.Sync(); err != nil {
		return nil, path, 0, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, path, 0, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, path, 0, err
	}
	ok = true
	return file, path, info.Size(), nil
}

func writeFullArtifactStreamSpool(t testing.TB, data []byte) (*os.File, string, int64) {
	t.Helper()
	file, path, size, err := createFullArtifactStreamSpool(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return file, path, size
}

type failingFullArtifactStreamReader struct {
	remaining int
}

func (r *failingFullArtifactStreamReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, fmt.Errorf("injected spool source failure")
	}
	if len(p) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = 'x'
	}
	r.remaining -= len(p)
	return len(p), nil
}

func TestCreateFullArtifactStreamSpoolRemovesPartialFileOnCopyFailure(t *testing.T) {
	file, path, _, err := createFullArtifactStreamSpool(t, &failingFullArtifactStreamReader{remaining: 32})
	if err == nil {
		_ = file.Close()
		t.Fatal("expected injected source failure")
	}
	if file != nil {
		_ = file.Close()
	}
	if path == "" {
		t.Fatal("expected partial spool path for cleanup assertion")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("partial spool still exists after copy failure: %v", statErr)
	}
}

func openFullArtifactStreamApplyStore(t testing.TB) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "full-archive-stream.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TABLE archive_stream_apply_test (
		ordinal INTEGER PRIMARY KEY,
		kind TEXT NOT NULL,
		metadata TEXT NOT NULL,
		payload BLOB NOT NULL
	)`); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	return store
}

func replayFullArtifactStreamSpool(
	ctx context.Context,
	spool *os.File,
	tx *sql.Tx,
	limits fullArtifactStreamLimits,
	expectedWorkspace string,
	expectedDigest [sha256.Size]byte,
) (int, error) {
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	ordinal := 0
	workspaceID, digest, err := walkFullArtifactArchive(spool, limits, true,
		func(record fullArtifactStreamRecord, payload []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			metadata, err := json.Marshal(record.object)
			if err != nil {
				return err
			}
			// database/sql treats a nil []byte as SQL NULL. Empty event/header
			// payloads are represented as zero-length BLOBs instead.
			if payload == nil {
				payload = []byte{}
			}
			ordinal++
			_, err = tx.ExecContext(ctx,
				"INSERT INTO archive_stream_apply_test(ordinal, kind, metadata, payload) VALUES(?,?,?,?)",
				ordinal, record.kind, string(metadata), payload,
			)
			return err
		})
	if err != nil {
		return ordinal, err
	}
	if workspaceID != expectedWorkspace || digest != expectedDigest {
		return ordinal, fmt.Errorf("replay summary differs from preflight")
	}
	return ordinal, nil
}

func TestFullArtifactArchiveSpoolPreflightReplayCommits(t *testing.T) {
	payload := bytes.Repeat([]byte("bounded-current-payload-"), 80<<10)
	encoded := fullArtifactStreamTestFixture(t, payload)
	spool, spoolPath, spoolBytes := writeFullArtifactStreamSpool(t, encoded)
	defer func() {
		_ = spool.Close()
		_ = os.Remove(spoolPath)
	}()
	if spoolBytes != int64(len(encoded)) {
		t.Fatalf("spool size = %d, want %d", spoolBytes, len(encoded))
	}

	limits := testFullArtifactStreamLimits()
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	workspaceID, preflightDigest, err := walkFullArtifactArchive(spool, limits, false, nil)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}

	store := openFullArtifactStreamApplyStore(t)
	defer store.Close()
	tx, err := store.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	count, err := replayFullArtifactStreamSpool(context.Background(), spool, tx, limits, workspaceID, preflightDigest)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("replay: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var rows int
	var blobBytes int64
	if err := store.DB.QueryRow("SELECT COUNT(*), COALESCE(SUM(length(payload)), 0) FROM archive_stream_apply_test").Scan(&rows, &blobBytes); err != nil {
		t.Fatal(err)
	}
	if rows != count || rows != 6 || blobBytes != int64(len(payload)+3) {
		t.Fatalf("applied rows/payload bytes = %d/%d, want 6/%d", rows, blobBytes, len(payload)+3)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(spoolPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
		t.Fatalf("private spool still exists after cleanup: %v", err)
	}
}

func TestFullArtifactArchiveSpoolLateTrailerFailureRollsBack(t *testing.T) {
	encoded := fullArtifactStreamTestFixture(t, bytes.Repeat([]byte("rollback-check-"), 32<<10))
	spool, spoolPath, _ := writeFullArtifactStreamSpool(t, encoded)
	defer func() {
		_ = spool.Close()
		_ = os.Remove(spoolPath)
	}()

	limits := testFullArtifactStreamLimits()
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	workspaceID, preflightDigest, err := walkFullArtifactArchive(spool, limits, false, nil)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}

	// Simulate a damaged spool between preflight and replay. All record frames
	// remain valid, so replay writes rows before the final archive checksum fails.
	if _, err := spool.WriteAt([]byte{encoded[len(encoded)-1] ^ 0xff}, int64(len(encoded)-1)); err != nil {
		t.Fatal(err)
	}
	store := openFullArtifactStreamApplyStore(t)
	defer store.Close()
	tx, err := store.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	count, replayErr := replayFullArtifactStreamSpool(context.Background(), spool, tx, limits, workspaceID, preflightDigest)
	if replayErr == nil || !strings.Contains(replayErr.Error(), "archive checksum mismatch") {
		_ = tx.Rollback()
		t.Fatalf("replay error = %v, want late archive checksum mismatch (after %d callbacks)", replayErr, count)
	}
	if count != 6 {
		_ = tx.Rollback()
		t.Fatalf("callbacks before late failure = %d, want 6", count)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM archive_stream_apply_test").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("late trailer failure left %d partially applied rows", rows)
	}
}

func TestFullArtifactArchiveSpoolCancellationRollsBack(t *testing.T) {
	encoded := fullArtifactStreamTestFixture(t, []byte("cancel"))
	spool, spoolPath, _ := writeFullArtifactStreamSpool(t, encoded)
	defer func() {
		_ = spool.Close()
		_ = os.Remove(spoolPath)
	}()
	limits := testFullArtifactStreamLimits()
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	workspaceID, digest, err := walkFullArtifactArchive(spool, limits, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	store := openFullArtifactStreamApplyStore(t)
	defer store.Close()
	ctx, cancel := context.WithCancel(context.Background())
	// Keep the transaction lifetime independent from the replay context. database/sql
	// otherwise auto-rolls it back as soon as cancellation is observed, before
	// the test can assert the explicit rollback path.
	tx, err := store.DB.BeginTx(context.Background(), nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	_, _, replayErr := walkFullArtifactArchive(spool, limits, true, func(record fullArtifactStreamRecord, payload []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if payload == nil {
			payload = []byte{}
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO archive_stream_apply_test(ordinal, kind, metadata, payload) VALUES(?,?,?,?)",
			1, record.kind, "{}", payload,
		); err != nil {
			return err
		}
		cancel()
		return nil
	})
	if replayErr == nil || !strings.Contains(replayErr.Error(), context.Canceled.Error()) {
		_ = tx.Rollback()
		t.Fatalf("replay error = %v, want context cancellation (workspace %q, digest %x)", replayErr, workspaceID, digest)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM archive_stream_apply_test").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("canceled replay left %d partially applied rows", rows)
	}
}

func BenchmarkFullArtifactArchiveSpoolPreflightReplay(b *testing.B) {
	payload := bytes.Repeat([]byte("synthetic-streaming-archive-payload-"), 220<<10)
	encoded := fullArtifactStreamTestFixture(b, payload)
	limits := testFullArtifactStreamLimits()
	spool, err := os.CreateTemp(b.TempDir(), "loom-full-archive-bench-*.spool")
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		_ = spool.Close()
		_ = os.Remove(spool.Name())
	}()
	store, err := Open(filepath.Join(b.TempDir(), "full-archive-stream-bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB.Exec(`CREATE TABLE archive_stream_apply_test (
		ordinal INTEGER PRIMARY KEY,
		kind TEXT NOT NULL,
		metadata TEXT NOT NULL,
		payload BLOB NOT NULL
	)`); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(encoded)))
	b.ReportAllocs()
	b.ReportMetric(float64(len(encoded)), "spool-B/op")
	b.ReportMetric(float64(len(payload)), "blob-B/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := spool.Truncate(0); err != nil {
			b.Fatal(err)
		}
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			b.Fatal(err)
		}
		if _, err := io.Copy(spool, bytes.NewReader(encoded)); err != nil {
			b.Fatal(err)
		}
		if err := spool.Sync(); err != nil {
			b.Fatal(err)
		}
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			b.Fatal(err)
		}
		workspaceID, digest, err := walkFullArtifactArchive(spool, limits, false, nil)
		if err != nil {
			b.Fatal(err)
		}
		tx, err := store.DB.Begin()
		if err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec("DELETE FROM archive_stream_apply_test"); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		count, err := replayFullArtifactStreamSpool(context.Background(), spool, tx, limits, workspaceID, digest)
		if err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if count != 6 {
			_ = tx.Rollback()
			b.Fatalf("replayed %d records, want 6", count)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if info, err := spool.Stat(); err == nil {
		b.ReportMetric(float64(info.Size()), "spool-size-B")
	}
}

func FuzzWalkFullArtifactArchive(f *testing.F) {
	payload := []byte{0, 1, 2, 3, 0xff}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	var valid bytes.Buffer
	if err := writeFullArtifactArchive(&valid, fullArtifactArchive{
		workspaceID: "workspace-fuzz",
		records: []fullArtifactRecord{
			{kind: "job", object: map[string]any{
				"id": "job-fuzz", "task": "task", "status": "done",
				"execution_mode": "archive", "workspace_id": "workspace-fuzz",
				"spent": 1, "created_at_ms": 1,
			}},
			{kind: "step", object: map[string]any{
				"job_id": "job-fuzz", "step_id": "step-fuzz",
				"input": "input", "status": "done", "updated_at_ms": 1,
			}},
			{kind: "session_event", object: map[string]any{
				"event_id": "event-fuzz", "session_id": "job-fuzz:session",
				"seq": 0, "kind": "tool", "time_ms": 1, "payload_size_bytes": 0,
			}},
			{kind: "artifact_blob", object: map[string]any{
				"sha256": digest, "size_bytes": len(payload),
				"media_type": "application/octet-stream",
			}, payload: payload},
			{kind: "artifact_ref", object: map[string]any{
				"id": "ref-fuzz", "job_id": "job-fuzz", "step_id": "step-fuzz",
				"event_id": "event-fuzz", "source_path": "out/result.bin",
				"file_name": "result.bin", "sha256": digest, "captured_at_ms": 1,
			}},
		},
	}); err != nil {
		f.Fatal(err)
	}
	f.Add(valid.Bytes())
	f.Add([]byte(artifactArchiveMagic))
	f.Add([]byte("not an archive"))

	f.Fuzz(func(t *testing.T, data []byte) {
		limits := testFullArtifactStreamLimits()
		limits.maxArchiveBytes = 1 << 20
		limits.maxMetadataBytes = 64 << 10
		limits.maxPayloadBytes = 512 << 10
		limits.maxAggregatePayloadBytes = 768 << 10
		limits.maxIdentityBytes = 128 << 10
		limits.maxRecords = 32
		_, _, _ = walkFullArtifactArchive(bytes.NewReader(data), limits, false, nil)
	})
}
