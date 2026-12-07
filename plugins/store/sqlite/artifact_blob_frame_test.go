package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"io"
	"testing"
)

type artifactArchiveFullReadEOFReader struct {
	data []byte
}

func (r artifactArchiveFullReadEOFReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	return n, io.EOF
}

func TestReadArtifactFullHandlesEOFWithCompleteRead(t *testing.T) {
	want := []byte("complete")
	got := make([]byte, len(want))
	n, err := readArtifactFull(artifactArchiveFullReadEOFReader{data: want}, got)
	if err != nil {
		t.Fatalf("readArtifactFull returned error after filling buffer: %v", err)
	}
	if n != len(want) || !bytes.Equal(got, want) {
		t.Fatalf("readArtifactFull = (%d, %q), want (%d, %q)", n, got, len(want), want)
	}
}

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
			name: "individual blob limit",
			records: []artifactArchiveRecordInput{
				{ID: "one", Payload: []byte("payload")},
			},
			limits: func() artifactArchiveLimits {
				limits := testArtifactArchiveLimits()
				limits.MaxBlobBytes = 6
				return limits
			},
		},
		{
			name: "metadata limit",
			records: []artifactArchiveRecordInput{
				{ID: "one", Payload: []byte("payload")},
			},
			limits: func() artifactArchiveLimits {
				limits := testArtifactArchiveLimits()
				limits.MaxMetadataBytes = 8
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

type artifactArchiveZeroProgressReader struct {
	reader *bytes.Reader
}

func (r artifactArchiveZeroProgressReader) Read(p []byte) (int, error) {
	if r.reader.Len() == 0 {
		return 0, nil
	}
	return r.reader.Read(p)
}

func rewriteArtifactArchiveChecksum(data []byte) {
	trailerSize := 4 + sha256.Size
	bodyEnd := len(data) - trailerSize
	if bodyEnd < len(artifactArchiveMagic) {
		panic("invalid test archive")
	}
	checksum := sha256.Sum256(data[:bodyEnd])
	copy(data[bodyEnd+4:], checksum[:])
}

func TestArtifactArchiveRejectsMalformedFrameMetadata(t *testing.T) {
	var valid bytes.Buffer
	if err := writeArtifactArchive(&valid, []artifactArchiveRecordInput{{ID: "one", Payload: []byte("payload")}}); err != nil {
		t.Fatal(err)
	}
	original := valid.Bytes()

	tests := []struct {
		name   string
		mutate func([]byte) error
	}{
		{
			name: "metadata payload size mismatch",
			mutate: func(data []byte) error {
				metadataLen := int(binary.BigEndian.Uint32(data[len(artifactArchiveMagic) : len(artifactArchiveMagic)+4]))
				start := len(artifactArchiveMagic) + 4
				end := start + metadataLen
				metadata := bytes.Replace(data[start:end], []byte(`"size":7`), []byte(`"size":8`), 1)
				if bytes.Equal(metadata, data[start:end]) {
					return fmt.Errorf("size field not found")
				}
				copy(data[start:end], metadata)
				rewriteArtifactArchiveChecksum(data)
				return nil
			},
		},
		{
			name: "frame payload length mismatch",
			mutate: func(data []byte) error {
				metadataLen := int(binary.BigEndian.Uint32(data[len(artifactArchiveMagic) : len(artifactArchiveMagic)+4]))
				sizeOffset := len(artifactArchiveMagic) + 4 + metadataLen
				binary.BigEndian.PutUint64(data[sizeOffset:sizeOffset+8], 8)
				rewriteArtifactArchiveChecksum(data)
				return nil
			},
		},
		{
			name: "invalid digest encoding",
			mutate: func(data []byte) error {
				metadataLen := int(binary.BigEndian.Uint32(data[len(artifactArchiveMagic) : len(artifactArchiveMagic)+4]))
				start := len(artifactArchiveMagic) + 4
				end := start + metadataLen
				index := bytes.Index(data[start:end], []byte(`"sha256":"`))
				if index < 0 {
					return fmt.Errorf("sha256 field not found")
				}
				data[start+index+len(`"sha256":"`)] = 'z'
				rewriteArtifactArchiveChecksum(data)
				return nil
			},
		},
		{
			name: "unknown metadata field",
			mutate: func(data []byte) error {
				metadataLen := int(binary.BigEndian.Uint32(data[len(artifactArchiveMagic) : len(artifactArchiveMagic)+4]))
				start := len(artifactArchiveMagic) + 4
				end := start + metadataLen
				metadata := bytes.Replace(data[start:end], []byte(`"id":"one"`), []byte(`"bad":"one"`), 1)
				if bytes.Equal(metadata, data[start:end]) {
					return fmt.Errorf("id field not found")
				}
				copy(data[start:end], metadata)
				rewriteArtifactArchiveChecksum(data)
				return nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := append([]byte(nil), original...)
			if err := tt.mutate(data); err != nil {
				t.Fatal(err)
			}
			if _, err := readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
				t.Fatal("expected malformed metadata to be rejected")
			}
		})
	}
}

func TestArtifactArchiveDoesNotAcceptZeroProgressAtEOF(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactArchive(&encoded, nil); err != nil {
		t.Fatal(err)
	}
	reader := artifactArchiveZeroProgressReader{reader: bytes.NewReader(encoded.Bytes())}
	if _, err := readArtifactArchive(reader, &bytes.Buffer{}, testArtifactArchiveLimits()); err == nil {
		t.Fatal("expected zero-progress reader to fail EOF validation")
	}
}

func FuzzReadArtifactArchive(f *testing.F) {
	var valid bytes.Buffer
	if err := writeArtifactArchive(&valid, []artifactArchiveRecordInput{
		{ID: "empty", Payload: nil},
		{ID: "binary", Payload: []byte{0, 1, 2, 3, 0xff}},
	}); err != nil {
		f.Fatal(err)
	}
	f.Add(valid.Bytes())
	f.Add([]byte(artifactArchiveMagic))
	f.Add([]byte("not an archive"))
	f.Fuzz(func(t *testing.T, data []byte) {
		limits := testArtifactArchiveLimits()
		limits.MaxArchiveBytes = 1 << 20
		limits.MaxMetadataBytes = 64 << 10
		limits.MaxBlobBytes = 512 << 10
		limits.MaxAggregateBlobBytes = 768 << 10
		limits.MaxRecords = 32
		_, _ = readArtifactArchive(bytes.NewReader(data), &bytes.Buffer{}, limits)
	})
}


func TestValidateArtifactMetadataJSONRejectsUnicodeFoldDuplicateKeys(t *testing.T) {
	for _, metadata := range []string{
		`{"K":1,"K":2}`,
			`{"S":1,"ſ":2}`,
	} {
		if err := validateArtifactMetadataJSON([]byte(metadata)); err == nil {
			t.Fatalf("validateArtifactMetadataJSON(%q) succeeded; want duplicate-key error", metadata)
		}
	}
}

func TestCanonicalArtifactJSONKeyMatchesEqualFold(t *testing.T) {
	pairs := [][2]string{
		{"K", "K"},
		{"S", "ſ"},
		{"Go", "gO"},
		{"Σ", "ς"},
	}
	for _, pair := range pairs {
		if !strings.EqualFold(pair[0], pair[1]) {
			t.Fatalf("test pair %q and %q is not EqualFold-equivalent", pair[0], pair[1])
		}
		if canonicalArtifactJSONKey(pair[0]) != canonicalArtifactJSONKey(pair[1]) {
			t.Fatalf("canonical keys differ for EqualFold pair %q and %q", pair[0], pair[1])
		}
	}
}
