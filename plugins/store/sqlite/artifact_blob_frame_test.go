package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"
)

func TestReadArtifactFramedStreamsAndVerifiesPayload(t *testing.T) {
	payload := []byte("streamed artifact payload")
	var encoded bytes.Buffer
	if err := writeArtifactFramed(&encoded, payload); err != nil {
		t.Fatal(err)
	}
	var decoded bytes.Buffer
	header, err := readArtifactFramed(bytes.NewReader(encoded.Bytes()), &decoded, 1<<20, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if header.ID != "artifact" || !bytes.Equal(decoded.Bytes(), payload) {
		t.Fatalf("decoded header/payload mismatch: header=%+v payload=%q", header, decoded.Bytes())
	}
}

func TestReadArtifactFramedRejectsMalformedFrames(t *testing.T) {
	payload := []byte("payload")
	var valid bytes.Buffer
	if err := writeArtifactFramed(&valid, payload); err != nil {
		t.Fatal(err)
	}
	original := valid.Bytes()

	tests := []struct {
		name        string
		data        []byte
		maxMetadata uint64
		maxPayload  uint64
	}{
		{name: "truncated prefix", data: original[:2], maxMetadata: 1 << 20, maxPayload: 1 << 20},
		{name: "truncated metadata", data: original[:5], maxMetadata: 1 << 20, maxPayload: 1 << 20},
		{name: "metadata limit", data: original, maxMetadata: 1, maxPayload: 1 << 20},
		{name: "oversized metadata prefix", data: []byte{0xff, 0xff, 0xff, 0xff}, maxMetadata: 1 << 20, maxPayload: 1 << 20},
		{name: "truncated payload", data: original[:len(original)-1], maxMetadata: 1 << 20, maxPayload: 1 << 20},
		{name: "trailing bytes", data: append(append([]byte(nil), original...), 0), maxMetadata: 1 << 20, maxPayload: 1 << 20},
		{name: "payload limit", data: original, maxMetadata: 1 << 20, maxPayload: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dst bytes.Buffer
			if _, err := readArtifactFramed(bytes.NewReader(tt.data), &dst, tt.maxMetadata, tt.maxPayload); err == nil {
				t.Fatal("expected malformed frame to be rejected")
			}
		})
	}

	t.Run("hash mismatch", func(t *testing.T) {
		corrupt := append([]byte(nil), original...)
		headerLen := int(binary.BigEndian.Uint32(corrupt[:4]))
		digestMarker := []byte(`"sha256":"`)
		digestStart := bytes.Index(corrupt[4:4+headerLen], digestMarker)
		if digestStart < 0 {
			t.Fatal("SHA-256 field not found in encoded metadata")
		}
		digestIndex := 4 + digestStart + len(digestMarker)
		if corrupt[digestIndex] == '0' {
			corrupt[digestIndex] = '1'
		} else {
			corrupt[digestIndex] = '0'
		}
		var dst bytes.Buffer
		if _, err := readArtifactFramed(bytes.NewReader(corrupt), &dst, 1<<20, 1<<20); err == nil {
			t.Fatal("expected hash mismatch to be rejected")
		}
	})

	t.Run("oversized declared payload", func(t *testing.T) {
		var encoded bytes.Buffer
		header := []byte(fmt.Sprintf(`{"type":"artifact_blob","id":"x","sha256":"%064x","size":999999}`, 0))
		var prefix [4]byte
		binary.BigEndian.PutUint32(prefix[:], uint32(len(header)))
		encoded.Write(prefix[:])
		encoded.Write(header)
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], 999999)
		encoded.Write(size[:])
		var dst bytes.Buffer
		if _, err := readArtifactFramed(bytes.NewReader(encoded.Bytes()), &dst, 1<<20, 1024); err == nil {
			t.Fatal("expected oversized payload declaration to be rejected")
		}
	})

	t.Run("duplicate case-alias metadata key", func(t *testing.T) {
		metadata := []byte(fmt.Sprintf(`{"type":"artifact_blob","id":"x","sha256":"%064x","size":7,"SIZE":7}`, 0))
		var encoded bytes.Buffer
		var prefix [4]byte
		binary.BigEndian.PutUint32(prefix[:], uint32(len(metadata)))
		encoded.Write(prefix[:])
		encoded.Write(metadata)
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], 7)
		encoded.Write(size[:])
		encoded.WriteString("payload")
		var dst bytes.Buffer
		if _, err := readArtifactFramed(bytes.NewReader(encoded.Bytes()), &dst, 1<<20, 1<<20); err == nil {
			t.Fatal("expected ambiguous metadata keys to be rejected")
		}
	})

	t.Run("invalid UTF-8 metadata", func(t *testing.T) {
		metadata := append([]byte(`{"type":"artifact_blob","id":"x","sha256":"`+fmt.Sprintf("%064x", 0)+`","size":0,`), 0xff)
		metadata = append(metadata, '}')
		var encoded bytes.Buffer
		var prefix [4]byte
		binary.BigEndian.PutUint32(prefix[:], uint32(len(metadata)))
		encoded.Write(prefix[:])
		encoded.Write(metadata)
		var size [8]byte
		encoded.Write(size[:])
		var dst bytes.Buffer
		if _, err := readArtifactFramed(bytes.NewReader(encoded.Bytes()), &dst, 1<<20, 1<<20); err == nil {
			t.Fatal("expected invalid UTF-8 metadata to be rejected")
		}
	})
}

func TestReadArtifactFramedAcceptsEmptyPayload(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactFramed(&encoded, nil); err != nil {
		t.Fatal(err)
	}
	var decoded bytes.Buffer
	if _, err := readArtifactFramed(bytes.NewReader(encoded.Bytes()), &decoded, 1<<20, 0); err != nil {
		t.Fatal(err)
	}
	if decoded.Len() != 0 {
		t.Fatalf("decoded %d bytes, want empty payload", decoded.Len())
	}
}


func testArtifactArchiveLimits() artifactArchiveLimits {
	return artifactArchiveLimits{
		MaxArchiveBytes:       4 << 20,
		MaxMetadataBytes:      1 << 20,
		MaxBlobBytes:          2 << 20,
		MaxAggregateBlobBytes: 3 << 20,
		MaxRecords:            16,
	}
}

func TestArtifactArchiveRoundTripMultipleFrames(t *testing.T) {
	records := []artifactArchiveRecordInput{
		{ID: "empty", Payload: nil},
		{ID: "source", Payload: []byte("source artifact")},
		{ID: "binary", Payload: []byte{0, 1, 2, 3, 0xff}},
	}
	var encoded bytes.Buffer
	if err := writeArtifactArchive(&encoded, records); err != nil {
		t.Fatal(err)
	}
	var decoded bytes.Buffer
	headers, err := readArtifactArchive(bytes.NewReader(encoded.Bytes()), &decoded, testArtifactArchiveLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(headers) != len(records) {
		t.Fatalf("decoded %d records, want %d", len(headers), len(records))
	}
	var want bytes.Buffer
	for i, record := range records {
		if headers[i].ID != record.ID || headers[i].Size != len(record.Payload) {
			t.Fatalf("header %d mismatch: %+v", i, headers[i])
		}
		want.Write(record.Payload)
	}
	if !bytes.Equal(decoded.Bytes(), want.Bytes()) {
		t.Fatalf("decoded payload stream %x, want %x", decoded.Bytes(), want.Bytes())
	}
}

func TestArtifactArchiveAcceptsEmptyArchive(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactArchive(&encoded, nil); err != nil {
		t.Fatal(err)
	}
	headers, err := readArtifactArchive(bytes.NewReader(encoded.Bytes()), &bytes.Buffer{}, testArtifactArchiveLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(headers) != 0 {
		t.Fatalf("decoded %d records from empty archive", len(headers))
	}
}

func TestArtifactArchiveRejectsCorruptionAndTruncation(t *testing.T) {
	var valid bytes.Buffer
	if err := writeArtifactArchive(&valid, []artifactArchiveRecordInput{{ID: "one", Payload: []byte("payload")}}); err != nil {
		t.Fatal(err)
	}
	original := valid.Bytes()

	t.Run("bad magic", func(t *testing.T) {
		data := append([]byte(nil), original...)
		data[0] ^= 0xff
		if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
			t.Fatal("expected invalid magic to be rejected")
		}
	})
	t.Run("payload digest mismatch", func(t *testing.T) {
		data := append([]byte(nil), original...)
		metadataLen := binary.BigEndian.Uint32(data[len("LOOMAR4\n") : len("LOOMAR4\n")+4])
		payloadOffset := len("LOOMAR4\n") + 4 + int(metadataLen) + 8
		data[payloadOffset] ^= 0xff
		if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
			t.Fatal("expected payload digest mismatch to be rejected")
		}
	})
	t.Run("archive checksum mismatch", func(t *testing.T) {
		data := append([]byte(nil), original...)
		data[len(data)-1] ^= 0xff
		if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
			t.Fatal("expected archive checksum mismatch to be rejected")
		}
	})
	t.Run("missing trailer", func(t *testing.T) {
		data := original[:len(original)-sha256.Size-4]
		if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
			t.Fatal("expected missing trailer to be rejected")
		}
	})
	t.Run("truncated checksum", func(t *testing.T) {
		data := original[:len(original)-1]
		if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
			t.Fatal("expected truncated checksum to be rejected")
		}
	})
	t.Run("trailing bytes", func(t *testing.T) {
		data := append(append([]byte(nil), original...), 0)
		if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
			t.Fatal("expected trailing bytes to be rejected")
		}
	})
}

func TestArtifactArchiveRejectsDuplicateIdentityAndLimits(t *testing.T) {
	tests := []struct {
		name    string
		records []artifactArchiveRecordInput
		limits  func() artifactArchiveLimits
	}{
		{
			name: "duplicate ID",
			records: []artifactArchiveRecordInput{
				{ID: "same", Payload: []byte("one")},
				{ID: "same", Payload: []byte("two")},
			},
			limits: testArtifactArchiveLimits,
		},
		{
			name: "duplicate blob digest",
			records: []artifactArchiveRecordInput{
				{ID: "one", Payload: []byte("same")},
				{ID: "two", Payload: []byte("same")},
			},
			limits: testArtifactArchiveLimits,
		},
		{
			name: "record count limit",
			records: []artifactArchiveRecordInput{
				{ID: "one", Payload: []byte("one")},
				{ID: "two", Payload: []byte("two")},
			},
			limits: func() artifactArchiveLimits {
				limits := testArtifactArchiveLimits()
				limits.MaxRecords = 1
				return limits
			},
		},
		{
			name: "aggregate payload limit",
			records: []artifactArchiveRecordInput{
				{ID: "one", Payload: []byte("one")},
				{ID: "two", Payload: []byte("two")},
			},
			limits: func() artifactArchiveLimits {
				limits := testArtifactArchiveLimits()
				limits.MaxAggregateBlobBytes = 5
				return limits
			},
		},
		{
			name: "archive byte limit",
			records: []artifactArchiveRecordInput{
				{ID: "one", Payload: []byte("payload")},
			},
			limits: func() artifactArchiveLimits {
				limits := testArtifactArchiveLimits()
				limits.MaxArchiveBytes = 16
				return limits
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var encoded bytes.Buffer
			if err := writeArtifactArchive(&encoded, tt.records); err != nil {
				t.Fatal(err)
			}
			if _, err := readArtifactArchive(bytes.NewReader(encoded.Bytes()), &bytes.Buffer{}, tt.limits()); err == nil {
				t.Fatal("expected archive validation failure")
			}
		})
	}
}
