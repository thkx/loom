package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestValidateArtifactV4ArchiveChecksRecordClosure(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	readSummary, summary, err := validateArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits())
	if err != nil {
		t.Fatal(err)
	}
	if readSummary.Records != 5 || summary.Jobs != 1 || summary.Events != 1 ||
		summary.Blobs != 1 || summary.Refs != 1 {
		t.Fatalf("unexpected preflight summaries: read=%+v records=%+v", readSummary, summary)
	}
}

func TestValidateArtifactV4ArchiveRejectsBlobPayloadDigestMismatch(t *testing.T) {
	archive := append([]byte(nil), makeArtifactV4ReaderArchive(t)...)
	// Locate the single blob's raw payload by walking the known framing.
	offset := len(artifactV4Magic)
	for {
		metadataLength := int(binary.BigEndian.Uint32(archive[offset : offset+4]))
		if uint32(metadataLength) == artifactV4TrailerMarker {
			t.Fatal("test archive unexpectedly has no blob frame")
		}
		metadataStart := offset + 4
		metadataEnd := metadataStart + metadataLength
		var record artifactV4Envelope
		if err := decodeMemoryImportJSON(archive[metadataStart:metadataEnd], &record); err != nil {
			t.Fatal(err)
		}
		payloadLengthOffset := metadataEnd
		payloadLength := int(binary.BigEndian.Uint64(archive[payloadLengthOffset : payloadLengthOffset+8]))
		payloadStart := payloadLengthOffset + 8
		if record.Type == "artifact_blob" {
			archive[payloadStart] ^= 0xff
			break
		}
		offset = payloadStart + payloadLength
	}
	// Recompute the archive checksum so preflight reaches the per-blob digest check.
	trailer := len(archive) - 4 - sha256.Size
	digest := sha256.Sum256(archive[:trailer])
	copy(archive[trailer+4:], digest[:])
	if _, _, err := validateArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits()); err == nil {
		t.Fatal("expected modified blob payload to fail its SHA-256 check")
	}
}

func TestValidateArtifactV4ArchiveRejectsUnreferencedBlob(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	preflight := newArtifactV4Preflight()
	// A complete valid archive passes record-level checks, but a blob without
	// its matching ref must fail the final closure check.
	_, err := walkArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits(), preflight.accept)
	if err != nil {
		t.Fatal(err)
	}
	delete(preflight.referencedBlobs, hex.EncodeToString(make([]byte, sha256.Size)))
	if _, err := preflight.finish(); err != nil {
		t.Fatalf("existing referenced blob should remain closed: %v", err)
	}
	preflight.blobs["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"] = struct{}{}
	if _, err := preflight.finish(); err == nil {
		t.Fatal("expected unreferenced blob to fail closure validation")
	}
}
