package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func testArtifactV4ReaderLimits() artifactV4ReaderLimits {
	return artifactV4ReaderLimits{
		MaxMetadataBytes:       1 << 20,
		MaxRecords:             100,
		MaxEventBytes:          1 << 20,
		MaxAggregateEventBytes: 2 << 20,
		MaxBlobBytes:           1 << 20,
		MaxAggregateBlobBytes:  2 << 20,
	}
}

func makeArtifactV4ReaderArchive(t *testing.T) []byte {
	t.Helper()
	store := openArtifactTestStore(t)
	if err := store.JobStart("reader-job", "task", "reader-ws", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{ID: "reader-event", SessionID: "reader-job", Seq: 0, Kind: "raw", Time: time.UnixMilli(10), Payload: "event-payload"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "reader-ws", RefID: "reader-ref", JobID: "reader-job", EventID: "reader-event",
		SourcePath: "out/file.bin", FileName: "file.bin",
		Reader: strings.NewReader("blob-payload"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, err := store.ExportArtifactArchive(context.Background(), "reader-ws", "/workspace", &archive); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func TestWalkArtifactV4ArchiveStreamsFramesAndPayloads(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	var types []string
	var blobPayload string
	summary, err := walkArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits(),
		func(record artifactV4Envelope, payload io.Reader, size int64) error {
			types = append(types, record.Type)
			data, err := io.ReadAll(payload)
			if err != nil {
				return err
			}
			if int64(len(data)) != size {
				t.Fatalf("visitor received %d payload bytes, expected %d", len(data), size)
			}
			if record.Type == "artifact_blob" {
				blobPayload = string(data)
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(types, ",") != "header,job,session_event,artifact_blob,artifact_ref" {
		t.Fatalf("unexpected record order: %v", types)
	}
	if blobPayload != "blob-payload" {
		t.Fatalf("unexpected blob payload %q", blobPayload)
	}
	if summary.Records != 5 || summary.Events != 1 || summary.EventBytes != int64(len("event-payload")) || summary.Blobs != 1 || summary.BlobBytes != int64(len(blobPayload)) {
		t.Fatalf("unexpected reader summary: %+v", summary)
	}
}

func TestWalkArtifactV4ArchiveRejectsCorruptionAndTrailingBytes(t *testing.T) {
	valid := makeArtifactV4ReaderArchive(t)
	trailerOffset := len(valid) - 4 - 32
	cases := []struct {
		name string
		data []byte
	}{
		{name: "truncated trailer", data: append([]byte(nil), valid[:len(valid)-1]...)},
		{name: "checksum mismatch", data: func() []byte {
			data := append([]byte(nil), valid...)
			data[trailerOffset+4] ^= 0xff
			return data
		}()},
		{name: "trailing byte", data: append(append([]byte(nil), valid...), 0)},
		{name: "truncated frame", data: append([]byte(nil), valid[:trailerOffset-1]...)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := walkArtifactV4Archive(bytes.NewReader(tc.data), testArtifactV4ReaderLimits(), nil); err == nil {
				t.Fatal("expected malformed archive to be rejected")
			}
		})
	}
}

func TestWalkArtifactV4ArchiveEnforcesIndependentPayloadBudgets(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	limits := testArtifactV4ReaderLimits()
	limits.MaxBlobBytes = 2
	if _, err := walkArtifactV4Archive(bytes.NewReader(archive), limits, nil); err == nil ||
		!strings.Contains(err.Error(), "blob payload budget") {
		t.Fatalf("expected blob-specific budget error, got %v", err)
	}

	limits = testArtifactV4ReaderLimits()
	limits.MaxEventBytes = 2
	if _, err := walkArtifactV4Archive(bytes.NewReader(archive), limits, nil); err == nil ||
		!strings.Contains(err.Error(), "event payload budget") {
		t.Fatalf("expected event-specific budget error, got %v", err)
	}

	limits = testArtifactV4ReaderLimits()
	limits.MaxAggregateBlobBytes = 2
	if _, err := walkArtifactV4Archive(bytes.NewReader(archive), limits, nil); err == nil ||
		!strings.Contains(err.Error(), "blob payload budget") {
		t.Fatalf("expected aggregate blob budget error, got %v", err)
	}
}

func TestWalkArtifactV4ArchiveRejectsMalformedFrameMetadata(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	// The first frame is the header. Replace its metadata with a valid JSON
	// envelope whose type and typed payload disagree, then recompute the
	// archive checksum so this exercises schema validation rather than hashing.
	offset := len(artifactV4Magic)
	metadataLength := int(binary.BigEndian.Uint32(archive[offset : offset+4]))
	start := offset + 4
	end := start + metadataLength
	badMetadata := []byte(`{"type":"job","header":{"workspace_id":"reader-ws","exported_at_ms":1}}`)
	var rebuilt bytes.Buffer
	rebuilt.Write(archive[:offset])
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(badMetadata)))
	rebuilt.Write(length[:])
	rebuilt.Write(badMetadata)
	rebuilt.Write(archive[end:])
	data := rebuilt.Bytes()
	trailerAt := len(data) - 36
	// Recompute the checksum over magic and all frames, excluding trailer.
	digest := sha256.Sum256(data[:trailerAt])
	copy(data[trailerAt+4:], digest[:])
	if _, err := walkArtifactV4Archive(bytes.NewReader(data), testArtifactV4ReaderLimits(), nil); err == nil {
		t.Fatal("expected mismatched typed metadata to be rejected")
	}
}

func TestWalkArtifactV4ArchiveRejectsUnknownMetadataFields(t *testing.T) {
	valid := makeArtifactV4ReaderArchive(t)
	offset := len(artifactV4Magic)
	metadataLength := int(binary.BigEndian.Uint32(valid[offset : offset+4]))
	metadataStart := offset + 4
	metadataEnd := metadataStart + metadataLength
	cases := []struct {
		name     string
		metadata []byte
	}{
		{name: "unknown envelope member", metadata: []byte(`{"type":"header","header":{"workspace_id":"reader-ws","exported_at_ms":1},"unexpected":true}`)},
		{name: "unknown nested member", metadata: []byte(`{"type":"header","header":{"workspace_id":"reader-ws","exported_at_ms":1,"unexpected":true}}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rebuilt bytes.Buffer
			rebuilt.Write(valid[:offset])
			var length [4]byte
			binary.BigEndian.PutUint32(length[:], uint32(len(tc.metadata)))
			rebuilt.Write(length[:])
			rebuilt.Write(tc.metadata)
			rebuilt.Write(valid[metadataEnd:])
			data := rebuilt.Bytes()
			trailerAt := len(data) - 4 - sha256.Size
			digest := sha256.Sum256(data[:trailerAt])
			copy(data[trailerAt+4:], digest[:])
			if _, err := walkArtifactV4Archive(bytes.NewReader(data), testArtifactV4ReaderLimits(), nil); err == nil ||
				!strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("expected unknown metadata field rejection, got %v", err)
			}
		})
	}
}

func TestWalkArtifactV4ArchivePropagatesVisitorError(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	want := errors.New("visitor failed")
	_, err := walkArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits(),
		func(artifactV4Envelope, io.Reader, int64) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("expected visitor error to propagate, got %v", err)
	}
}
