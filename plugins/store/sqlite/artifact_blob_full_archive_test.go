package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fullArtifactRecord struct {
	kind    string
	object  map[string]any
	payload []byte
}

type fullArtifactArchive struct {
	workspaceID string
	records     []fullArtifactRecord
}

func writeFullArtifactArchive(w io.Writer, archive fullArtifactArchive) error {
	if archive.workspaceID == "" {
		return fmt.Errorf("missing source workspace")
	}
	records := append([]fullArtifactRecord{{
		kind: "header", object: map[string]any{
			"workspace_id": archive.workspaceID, "exported_at_ms": int64(0),
		},
	}}, archive.records...)
	digest := sha256.New()
	checked := io.MultiWriter(w, digest)
	if _, err := checked.Write(artifactArchiveMagic); err != nil {
		return err
	}
	for _, record := range records {
		if _, ok := fullArtifactNestedKey(record.kind); !ok {
			return fmt.Errorf("unknown record kind %q", record.kind)
		}
		metadata, err := json.Marshal(map[string]any{"type": record.kind, fullArtifactNestedKeyMust(record.kind): record.object})
		if err != nil {
			return err
		}
		var prefix [4]byte
		binary.BigEndian.PutUint32(prefix[:], uint32(len(metadata)))
		if _, err := checked.Write(prefix[:]); err != nil {
			return err
		}
		if _, err := checked.Write(metadata); err != nil {
			return err
		}
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(record.payload)))
		if _, err := checked.Write(size[:]); err != nil {
			return err
		}
		if _, err := checked.Write(record.payload); err != nil {
			return err
		}
	}
	var marker [4]byte
	binary.BigEndian.PutUint32(marker[:], artifactArchiveTrailerMarker)
	if _, err := w.Write(marker[:]); err != nil {
		return err
	}
	_, err := w.Write(digest.Sum(nil))
	return err
}

func fullArtifactNestedKey(kind string) (string, bool) {
	switch kind {
	case "header":
		return "header", true
	case "job":
		return "job", true
	case "step":
		return "step", true
	case "session_event":
		return "event", true
	case "artifact_blob":
		return "blob", true
	case "artifact_ref":
		return "ref", true
	default:
		return "", false
	}
}
func fullArtifactNestedKeyMust(kind string) string { key, _ := fullArtifactNestedKey(kind); return key }

func readFullArtifactArchive(r io.Reader) (*fullArtifactArchive, error) {
	data, err := io.ReadAll(io.LimitReader(r, 64<<20+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 64<<20 {
		return nil, fmt.Errorf("test archive exceeds 64 MiB safety bound")
	}
	if len(data) < len(artifactArchiveMagic)+4+sha256.Size || !bytes.Equal(data[:len(artifactArchiveMagic)], artifactArchiveMagic) {
		return nil, fmt.Errorf("invalid or truncated archive")
	}
	trailer := len(data) - 4 - sha256.Size
	if trailer < len(artifactArchiveMagic) || binary.BigEndian.Uint32(data[trailer:trailer+4]) != artifactArchiveTrailerMarker {
		return nil, fmt.Errorf("missing archive trailer")
	}
	sum := sha256.Sum256(data[:trailer])
	if !bytes.Equal(sum[:], data[trailer+4:]) {
		return nil, fmt.Errorf("archive checksum mismatch")
	}

	out := &fullArtifactArchive{}
	jobs, steps, refs, referencedBlobs := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	blobs := map[string][]byte{}
	eventSeq := map[string]bool{}
	eventJobs := map[string]string{}
	stage, offset, count := 0, len(artifactArchiveMagic), 0
	for offset < trailer {
		if trailer-offset < 4 {
			return nil, fmt.Errorf("truncated frame prefix")
		}
		mlen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		offset += 4
		if mlen <= 0 || mlen > 1<<20 || trailer-offset < mlen+8 {
			return nil, fmt.Errorf("invalid metadata length")
		}
		raw := data[offset : offset+mlen]
		offset += mlen
		if err := validateArtifactMetadataJSON(raw); err != nil {
			return nil, err
		}
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, err
		}
		var kind string
		if err := json.Unmarshal(envelope["type"], &kind); err != nil {
			return nil, fmt.Errorf("missing record type")
		}
		nested, ok := fullArtifactNestedKey(kind)
		if !ok || len(envelope) != 2 {
			return nil, fmt.Errorf("invalid record envelope")
		}
		var object map[string]any
		decoder := json.NewDecoder(bytes.NewReader(envelope[nested]))
		decoder.UseNumber()
		if err := decoder.Decode(&object); err != nil || object == nil {
			return nil, fmt.Errorf("invalid %s object", kind)
		}
		if err := validateFullArtifactRecordFields(kind, object); err != nil {
			return nil, err
		}
		payloadLen := binary.BigEndian.Uint64(data[offset : offset+8])
		offset += 8
		if payloadLen > uint64(trailer-offset) {
			return nil, fmt.Errorf("truncated payload")
		}
		payload := append([]byte(nil), data[offset:offset+int(payloadLen)]...)
		offset += int(payloadLen)
		count++
		if count > 1000000 {
			return nil, fmt.Errorf("record limit exceeded")
		}
		if count == 1 && kind != "header" {
			return nil, fmt.Errorf("header must be first")
		}
		switch kind {
		case "header":
			if count != 1 || stage != 0 || strings.TrimSpace(stringField(object, "workspace_id")) == "" || len(payload) != 0 {
				return nil, fmt.Errorf("invalid or duplicate header")
			}
			out.workspaceID = stringField(object, "workspace_id")
			stage = 1
		case "job":
			if stage > 1 || len(payload) != 0 {
				return nil, fmt.Errorf("job out of order or has payload")
			}
			stage = 1
			id := stringField(object, "id")
			if strings.TrimSpace(id) == "" || strings.ContainsAny(id, ":\x00") || jobs[id] || stringField(object, "workspace_id") != out.workspaceID {
				return nil, fmt.Errorf("invalid or duplicate job")
			}
			for _, key := range []string{"task", "status", "execution_mode"} {
				if _, ok := object[key].(string); !ok {
					return nil, fmt.Errorf("job missing %s", key)
				}
			}
			if stringField(object, "execution_mode") != "live" && stringField(object, "execution_mode") != "archive" {
				return nil, fmt.Errorf("invalid job execution_mode")
			}
			jobs[id] = true
		case "step":
			if stage > 2 || len(payload) != 0 {
				return nil, fmt.Errorf("step out of order or has payload")
			}
			stage = 2
			jobID, stepID := stringField(object, "job_id"), stringField(object, "step_id")
			key := jobID + "\x00" + stepID
			if strings.TrimSpace(jobID) == "" || strings.TrimSpace(stepID) == "" || !jobs[jobID] || steps[key] {
				return nil, fmt.Errorf("invalid step identity or missing job")
			}
			for _, field := range []string{"input", "status"} {
				if _, ok := object[field].(string); !ok {
					return nil, fmt.Errorf("step missing %s", field)
				}
			}
			steps[key] = true
		case "session_event":
			if stage > 3 {
				return nil, fmt.Errorf("event out of order")
			}
			stage = 3
			session, eventID := stringField(object, "session_id"), stringField(object, "event_id")
			jobID := session
			if prefix, _, found := strings.Cut(session, ":"); found {
				jobID = prefix
			}
			seq := intField(object, "seq")
			timeMS := intField(object, "time_ms")
			if _, exists := eventJobs[eventID]; strings.TrimSpace(session) == "" || strings.TrimSpace(eventID) == "" || !jobs[jobID] || exists || seq < 0 || time.UnixMilli(timeMS).IsZero() || intField(object, "payload_size_bytes") != int64(len(payload)) {
				return nil, fmt.Errorf("invalid session event")
			}
			if _, ok := object["kind"].(string); !ok {
				return nil, fmt.Errorf("event missing kind")
			}
			seqKey := fmt.Sprintf("%s\x00%d", session, seq)
			if eventSeq[seqKey] {
				return nil, fmt.Errorf("duplicate event sequence")
			}
			eventSeq[seqKey] = true
			eventJobs[eventID] = jobID
		case "artifact_blob":
			if stage > 4 {
				return nil, fmt.Errorf("blob out of order")
			}
			stage = 4
			digest := stringField(object, "sha256")
			size := intField(object, "size_bytes")
			decoded, err := hex.DecodeString(digest)
			if err != nil || len(decoded) != sha256.Size || len(digest) != 64 || strings.ToLower(digest) != digest || size != int64(len(payload)) {
				return nil, fmt.Errorf("invalid blob metadata")
			}
			sum := sha256.Sum256(payload)
			if _, exists := blobs[digest]; exists || !bytes.Equal(sum[:], decoded) {
				return nil, fmt.Errorf("blob digest mismatch or duplicate")
			}
			if _, ok := object["media_type"].(string); !ok {
				return nil, fmt.Errorf("blob missing media_type")
			}
			blobs[digest] = payload
		case "artifact_ref":
			if stage > 5 || len(payload) != 0 {
				return nil, fmt.Errorf("ref out of order or has payload")
			}
			stage = 5
			id, digest, source := stringField(object, "id"), stringField(object, "sha256"), stringField(object, "source_path")
			if !validFullArtifactSourcePath(source) || id == "" || refs[id] {
				return nil, fmt.Errorf("invalid or dangling artifact ref")
			}
			if _, exists := blobs[digest]; !exists {
				return nil, fmt.Errorf("invalid or dangling artifact ref")
			}
			referencedBlobs[digest] = true
			if jobID := stringField(object, "job_id"); jobID != "" && !jobs[jobID] {
				return nil, fmt.Errorf("ref job missing")
			}
			if stepID := stringField(object, "step_id"); stepID != "" && !steps[stringField(object, "job_id")+"\x00"+stepID] {
				return nil, fmt.Errorf("ref step missing")
			}
			if eventID := stringField(object, "event_id"); eventID != "" {
				if eventJobID, exists := eventJobs[eventID]; exists {
					if jobID := stringField(object, "job_id"); jobID != "" && eventJobID != jobID {
						return nil, fmt.Errorf("ref event belongs to another job")
					}
				}
			}
			if stringField(object, "file_name") == "" {
				return nil, fmt.Errorf("incomplete artifact ref")
			}
			refs[id] = true
		}
		out.records = append(out.records, fullArtifactRecord{kind: kind, object: object, payload: payload})
	}
	if count == 0 || out.workspaceID == "" {
		return nil, fmt.Errorf("missing header")
	}
	for digest := range blobs {
		if !referencedBlobs[digest] {
			return nil, fmt.Errorf("orphan blob")
		}
	}
	return out, nil
}

func validateFullArtifactRecordFields(kind string, object map[string]any) error {
	type fieldRule struct {
		kind     string
		required bool
	}
	rules := map[string]fieldRule{}
	add := func(names, fieldKind string, required bool) {
		for _, name := range strings.Fields(names) {
			rules[name] = fieldRule{kind: fieldKind, required: required}
		}
	}
	switch kind {
	case "header":
		add("workspace_id workspace_path", "nonempty_string", false)
		rules["workspace_id"] = fieldRule{kind: "nonempty_string", required: true}
		add("exported_at_ms", "integer", true)
	case "job":
		add("id execution_mode workspace_id", "nonempty_string", true)
		add("task status", "string", true)
		add("workspace_path error result", "nonempty_string", false)
		add("spent", "number", true)
		add("created_at_ms", "integer", true)
		add("ended_at_ms", "integer", false)
	case "step":
		add("job_id step_id", "nonempty_string", true)
		add("input status", "string", true)
		add("agent output error depends_on", "nonempty_string", false)
		add("updated_at_ms", "integer", true)
	case "session_event":
		add("event_id session_id", "nonempty_string", true)
		add("kind", "string", true)
		add("seq time_ms payload_size_bytes", "integer", true)
	case "artifact_blob":
		add("sha256 media_type", "nonempty_string", true)
		add("size_bytes", "integer", true)
	case "artifact_ref":
		add("id source_path file_name sha256", "nonempty_string", true)
		add("job_id step_id event_id", "nonempty_string", false)
		add("captured_at_ms", "integer", true)
	default:
		return fmt.Errorf("unknown record kind %q", kind)
	}
	for key := range object {
		if _, ok := rules[key]; !ok {
			return fmt.Errorf("%s has unknown field %q", kind, key)
		}
	}
	for key, rule := range rules {
		value, exists := object[key]
		if !exists {
			if rule.required {
				return fmt.Errorf("%s missing required field %q", kind, key)
			}
			continue
		}
		switch rule.kind {
		case "string", "nonempty_string":
			s, ok := value.(string)
			if !ok || (rule.kind == "nonempty_string" && s == "") {
				return fmt.Errorf("%s field %q has invalid string value", kind, key)
			}
		case "integer":
			n, ok := value.(json.Number)
			if !ok {
				return fmt.Errorf("%s field %q must be an integer", kind, key)
			}
			if _, err := n.Int64(); err != nil {
				return fmt.Errorf("%s field %q must be an int64", kind, key)
			}
		case "number":
			n, ok := value.(json.Number)
			if !ok {
				return fmt.Errorf("%s field %q must be a JSON number", kind, key)
			}
			parsed, err := strconv.ParseFloat(string(n), 64)
			if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
				return fmt.Errorf("%s field %q must be a finite JSON number", kind, key)
			}
		}
	}
	return nil
}

func validFullArtifactSourcePath(source string) bool {
	if source == "" || strings.ContainsAny(source, "\\\x00") || path.IsAbs(source) || path.Clean(source) != source || source == "." || source == ".." || strings.HasPrefix(source, "../") {
		return false
	}
	first, _, _ := strings.Cut(source, "/")
	return !strings.Contains(first, ":")
}

func stringField(m map[string]any, key string) string { v, _ := m[key].(string); return v }
func intField(m map[string]any, key string) int64 {
	n, _ := m[key].(json.Number)
	value, _ := n.Int64()
	return value
}

func TestFullArtifactArchiveRoundTripAndClosure(t *testing.T) {
	payload := []byte{0, 1, 2, 0xff}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	archive := fullArtifactArchive{workspaceID: "workspace-a", records: []fullArtifactRecord{
		{kind: "job", object: map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1}},
		{kind: "step", object: map[string]any{"job_id": "job-a", "step_id": "step-a", "input": "input", "status": "done", "updated_at_ms": 1}},
		{kind: "session_event", object: map[string]any{"event_id": "event-a", "session_id": "job-a:session", "seq": 0, "kind": "tool", "time_ms": 1, "payload_size_bytes": 0}, payload: nil},
		{kind: "artifact_blob", object: map[string]any{"sha256": digest, "size_bytes": len(payload), "media_type": "application/octet-stream"}, payload: payload},
		{kind: "artifact_ref", object: map[string]any{"id": "ref-a", "job_id": "job-a", "step_id": "step-a", "event_id": "retained-event", "source_path": "out/result.bin", "file_name": "result.bin", "sha256": digest, "captured_at_ms": 1}},
		{kind: "artifact_ref", object: map[string]any{"id": "ref-b", "source_path": "out/copy.bin", "file_name": "copy.bin", "sha256": digest, "captured_at_ms": 0}},
	}}
	var encoded bytes.Buffer
	if err := writeFullArtifactArchive(&encoded, archive); err != nil {
		t.Fatal(err)
	}
	got, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got.workspaceID != archive.workspaceID || len(got.records) != len(archive.records)+1 {
		t.Fatalf("unexpected decoded archive: %+v", got)
	}
}

func TestFullArtifactArchiveRejectsIndependentByteCorruption(t *testing.T) {
	payload := []byte{0, 1, 0xff}
	sum := sha256.Sum256(payload)
	archive := fullArtifactArchive{workspaceID: "workspace-a", records: []fullArtifactRecord{
		{kind: "job", object: map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1}},
		{kind: "artifact_blob", object: map[string]any{"sha256": hex.EncodeToString(sum[:]), "size_bytes": len(payload), "media_type": "application/octet-stream"}, payload: payload},
		{kind: "artifact_ref", object: map[string]any{"id": "ref-a", "source_path": "out/a.bin", "file_name": "a.bin", "sha256": hex.EncodeToString(sum[:]), "captured_at_ms": 1}},
	}}
	var encoded bytes.Buffer
	if err := writeFullArtifactArchive(&encoded, archive); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"trailing byte", func(data []byte) []byte { return append(data, 0) }},
		{"truncated trailer", func(data []byte) []byte { return data[:len(data)-1] }},
		{"archive checksum", func(data []byte) []byte { data[len(data)-1] ^= 1; return data }},
		{"payload with recomputed archive checksum", func(data []byte) []byte {
			offset := len(artifactArchiveMagic)
			for i := 0; i < 3; i++ {
				mlen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
				offset += 4 + mlen
				n := int(binary.BigEndian.Uint64(data[offset : offset+8]))
				offset += 8
				if i == 2 && n > 0 {
					data[offset] ^= 1
				}
				offset += n
			}
			rewriteFullArtifactArchiveChecksum(data)
			return data
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.mutate(append([]byte(nil), encoded.Bytes()...))
			if _, err := readFullArtifactArchive(bytes.NewReader(data)); err == nil {
				t.Fatal("expected corrupted archive rejection")
			}
		})
	}
}

func rewriteFullArtifactArchiveChecksum(data []byte) {
	bodyEnd := len(data) - 4 - sha256.Size
	sum := sha256.Sum256(data[:bodyEnd])
	copy(data[bodyEnd+4:], sum[:])
}

func TestFullArtifactArchiveRejectsInvalidRecordFields(t *testing.T) {
	validJob := map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": json.Number("1"), "created_at_ms": json.Number("1")}
	tests := []struct {
		name string
		job  map[string]any
	}{
		{"missing required", map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1}},
		{"unknown field", map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1, "future_field": "x"}},
		{"wrong integer type", map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": "1", "created_at_ms": 1}},
		{"explicit null optional", map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1, "ended_at_ms": nil}},
		{"empty optional", map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1, "error": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var encoded bytes.Buffer
			if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{workspaceID: "workspace-a", records: []fullArtifactRecord{{kind: "job", object: tt.job}}}); err != nil {
				t.Fatal(err)
			}
			if _, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes())); err == nil {
				t.Fatal("expected strict field validation failure")
			}
		})
	}
	if err := validateFullArtifactRecordFields("job", validJob); err != nil {
		t.Fatalf("valid job rejected: %v", err)
	}
	historicalJob := map[string]any{
		"id": "job-a", "task": "", "status": "", "execution_mode": "archive",
		"workspace_id": "workspace-a", "spent": json.Number("0.5"), "created_at_ms": json.Number("1"),
	}
	if err := validateFullArtifactRecordFields("job", historicalJob); err != nil {
		t.Fatalf("empty historical task/status rejected: %v", err)
	}
	historicalStep := map[string]any{
		"job_id": "job-a", "step_id": "step-a", "input": "", "status": "",
		"updated_at_ms": json.Number("1"),
	}
	if err := validateFullArtifactRecordFields("step", historicalStep); err != nil {
		t.Fatalf("empty historical input/status rejected: %v", err)
	}
	decimalSpent := map[string]any{
		"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive",
		"workspace_id": "workspace-a", "spent": json.Number("1.25"), "created_at_ms": json.Number("1"),
	}
	if err := validateFullArtifactRecordFields("job", decimalSpent); err != nil {
		t.Fatalf("V3-compatible fractional spent rejected: %v", err)
	}
	stepWithDependsOn := map[string]any{
		"job_id": "job-a", "step_id": "step-b", "input": "input", "status": "done",
		"updated_at_ms": json.Number("1"), "depends_on": "step-a",
	}
	if err := validateFullArtifactRecordFields("step", stepWithDependsOn); err != nil {
		t.Fatalf("V3-compatible depends_on string rejected: %v", err)
	}
}

func TestFullArtifactArchiveRejectsInvalidGrammar(t *testing.T) {
	payload := []byte("blob")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	job := fullArtifactRecord{kind: "job", object: map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1}}
	step := fullArtifactRecord{kind: "step", object: map[string]any{"job_id": "job-a", "step_id": "step-a", "input": "input", "status": "done", "updated_at_ms": 1}}
	blob := fullArtifactRecord{kind: "artifact_blob", object: map[string]any{"sha256": digest, "size_bytes": len(payload), "media_type": "application/octet-stream"}, payload: payload}
	ref := fullArtifactRecord{kind: "artifact_ref", object: map[string]any{"id": "ref-a", "source_path": "out/a.bin", "file_name": "a.bin", "sha256": digest, "captured_at_ms": 1}}
	tests := []struct {
		name    string
		records []fullArtifactRecord
	}{
		{"step before job", []fullArtifactRecord{step, job, blob, ref}},
		{"blob before event phase", []fullArtifactRecord{job, blob, {kind: "session_event", object: map[string]any{"event_id": "e", "session_id": "job-a:s", "seq": 0, "kind": "tool", "time_ms": 1, "payload_size_bytes": 0}}, ref}},
		{"event before step phase", []fullArtifactRecord{job, {kind: "session_event", object: map[string]any{"event_id": "e", "session_id": "job-a:s", "seq": 0, "kind": "tool", "time_ms": 1, "payload_size_bytes": 0}}, step, blob, ref}},
		{"ref before blob", []fullArtifactRecord{job, ref, blob}},
		{"orphan blob", []fullArtifactRecord{job, blob}},
		{"dangling ref", []fullArtifactRecord{job, {kind: "artifact_ref", object: map[string]any{"id": "x", "source_path": "a", "file_name": "a", "sha256": strings.Repeat("0", 64), "captured_at_ms": 1}}}},
		{"wrong workspace", []fullArtifactRecord{{kind: "job", object: map[string]any{"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive", "workspace_id": "workspace-b", "spent": 1, "created_at_ms": 1}}}},
		{"event before job", []fullArtifactRecord{{kind: "session_event", object: map[string]any{"event_id": "e", "session_id": "missing:s", "seq": 0, "kind": "tool", "time_ms": 1, "payload_size_bytes": 0}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var encoded bytes.Buffer
			if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{workspaceID: "workspace-a", records: tt.records}); err != nil {
				t.Fatal(err)
			}
			if _, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes())); err == nil {
				t.Fatal("expected invalid archive rejection")
			}
		})
	}
}

func TestFullArtifactArchiveV3IdentityCompatibility(t *testing.T) {
	job := fullArtifactRecord{kind: "job", object: map[string]any{
		"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive",
		"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
	}}
	event := fullArtifactRecord{kind: "session_event", object: map[string]any{
		"event_id": "event-a", "session_id": "job-a", "seq": 0, "kind": "tool",
		"time_ms": 1, "payload_size_bytes": 0,
	}}
	var encoded bytes.Buffer
	if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{
		workspaceID: "workspace-a", records: []fullArtifactRecord{job, event},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes())); err != nil {
		t.Fatalf("V3-compatible session_id without separator rejected: %v", err)
	}

	tests := []struct {
		name  string
		job   fullArtifactRecord
		step  *fullArtifactRecord
		event *fullArtifactRecord
	}{
		{name: "job whitespace identity", job: fullArtifactRecord{kind: "job", object: map[string]any{
			"id": "  ", "task": "task", "status": "done", "execution_mode": "archive",
			"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
		}}},
		{name: "job reserved separator", job: fullArtifactRecord{kind: "job", object: map[string]any{
			"id": "job:a", "task": "task", "status": "done", "execution_mode": "archive",
			"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
		}}},
		{name: "job NUL", job: fullArtifactRecord{kind: "job", object: map[string]any{
			"id": "job\x00a", "task": "task", "status": "done", "execution_mode": "archive",
			"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := writeFullArtifactArchive(&b, fullArtifactArchive{
				workspaceID: "workspace-a", records: []fullArtifactRecord{tt.job},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := readFullArtifactArchive(bytes.NewReader(b.Bytes())); err == nil {
				t.Fatal("expected invalid V3 identity to be rejected")
			}
		})
	}
}

func TestFullArtifactArchiveAllowsHeaderOnlyEmptyWorkspace(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{workspaceID: "workspace-empty"}); err != nil {
		t.Fatal(err)
	}
	got, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got.workspaceID != "workspace-empty" || len(got.records) != 1 || got.records[0].kind != "header" {
		t.Fatalf("unexpected header-only archive: %+v", got)
	}
}

func TestFullArtifactArchiveRefStepRequiresMatchingJob(t *testing.T) {
	payload := []byte("blob")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	job := func(id string) fullArtifactRecord {
		return fullArtifactRecord{kind: "job", object: map[string]any{
			"id": id, "task": "task", "status": "done", "execution_mode": "archive",
			"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
		}}
	}
	step := fullArtifactRecord{kind: "step", object: map[string]any{
		"job_id": "job-a", "step_id": "step-a", "input": "", "status": "", "updated_at_ms": 1,
	}}
	blob := fullArtifactRecord{kind: "artifact_blob", object: map[string]any{
		"sha256": digest, "size_bytes": len(payload), "media_type": "application/octet-stream",
	}, payload: payload}
	for _, tc := range []struct {
		name    string
		jobID   string
		wantErr bool
	}{
		{name: "matching job", jobID: "job-a"},
		{name: "different job", jobID: "job-b", wantErr: true},
		{name: "missing job", jobID: "", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := fullArtifactRecord{kind: "artifact_ref", object: map[string]any{
				"id": "ref-a", "job_id": tc.jobID, "step_id": "step-a",
				"source_path": "out/a.bin", "file_name": "a.bin", "sha256": digest, "captured_at_ms": 0,
			}}
			records := []fullArtifactRecord{job("job-a")}
			if tc.jobID == "job-b" {
				records = append(records, job("job-b"))
			}
			records = append(records, step, blob, ref)
			var encoded bytes.Buffer
			if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{workspaceID: "workspace-a", records: records}); err != nil {
				t.Fatal(err)
			}
			_, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes()))
			if (err != nil) != tc.wantErr {
				t.Fatalf("read error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestFullArtifactArchiveRefEventProvenance(t *testing.T) {
	payload := []byte("blob")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	job := func(id string) fullArtifactRecord {
		return fullArtifactRecord{kind: "job", object: map[string]any{
			"id": id, "task": "task", "status": "done", "execution_mode": "archive",
			"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
		}}
	}
	event := fullArtifactRecord{kind: "session_event", object: map[string]any{
		"event_id": "event-b", "session_id": "job-b:session", "seq": 0,
		"kind": "tool", "time_ms": 1, "payload_size_bytes": 0,
	}}
	blob := fullArtifactRecord{kind: "artifact_blob", object: map[string]any{
		"sha256": digest, "size_bytes": len(payload), "media_type": "application/octet-stream",
	}, payload: payload}
	ref := func(eventID string) fullArtifactRecord {
		return fullArtifactRecord{kind: "artifact_ref", object: map[string]any{
			"id": "ref-a", "job_id": "job-a", "event_id": eventID,
			"source_path": "out/a.bin", "file_name": "a.bin", "sha256": digest,
			"captured_at_ms": 0,
		}}
	}
	for _, tc := range []struct {
		name    string
		eventID string
		wantErr bool
	}{
		{name: "event retained for same job", eventID: "event-a"},
		{name: "event removed by retention", eventID: "retained-event"},
		{name: "event belongs to another job", eventID: "event-b", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			records := []fullArtifactRecord{job("job-a")}
			switch tc.eventID {
			case "event-a":
				records = append(records, fullArtifactRecord{kind: "session_event", object: map[string]any{
					"event_id": "event-a", "session_id": "job-a:session", "seq": 0,
					"kind": "tool", "time_ms": 1, "payload_size_bytes": 0,
				}})
			case "event-b":
				records = append(records, job("job-b"), event)
			}
			records = append(records, blob, ref(tc.eventID))
			var encoded bytes.Buffer
			if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{
				workspaceID: "workspace-a", records: records,
			}); err != nil {
				t.Fatal(err)
			}
			_, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes()))
			if (err != nil) != tc.wantErr {
				t.Fatalf("read error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestFullArtifactArchiveSourcePathPortability(t *testing.T) {
	for _, tc := range []struct {
		path  string
		valid bool
	}{
		{path: "artifacts/result.bin", valid: true},
		{path: "nested/file name.txt", valid: true},
		{path: "../outside", valid: false},
		{path: "nested/../../outside", valid: false},
		{path: "nested\\outside", valid: false},
		{path: "C:relative/file", valid: false},
		{path: "C:/absolute/file", valid: false},
		{path: "nested/\x00file", valid: false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			if got := validFullArtifactSourcePath(tc.path); got != tc.valid {
				t.Fatalf("validFullArtifactSourcePath(%q) = %v, want %v", tc.path, got, tc.valid)
			}
		})
	}
}

func TestFullArtifactArchiveV3EventTimestampCompatibility(t *testing.T) {
	job := fullArtifactRecord{kind: "job", object: map[string]any{
		"id": "job-a", "task": "task", "status": "done", "execution_mode": "archive",
		"workspace_id": "workspace-a", "spent": 1, "created_at_ms": 1,
	}}
	makeEvent := func(timeMS int64) fullArtifactRecord {
		return fullArtifactRecord{kind: "session_event", object: map[string]any{
			"event_id": "event-a", "session_id": "job-a", "seq": 0, "kind": "tool",
			"time_ms": timeMS, "payload_size_bytes": 0,
		}}
	}
	for _, tc := range []struct {
		name    string
		timeMS  int64
		wantErr bool
	}{
		{name: "unix epoch is valid", timeMS: 0},
		{name: "Go zero time is invalid", timeMS: time.Time{}.UnixMilli(), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var encoded bytes.Buffer
			if err := writeFullArtifactArchive(&encoded, fullArtifactArchive{
				workspaceID: "workspace-a", records: []fullArtifactRecord{job, makeEvent(tc.timeMS)},
			}); err != nil {
				t.Fatal(err)
			}
			_, err := readFullArtifactArchive(bytes.NewReader(encoded.Bytes()))
			if (err != nil) != tc.wantErr {
				t.Fatalf("read error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
