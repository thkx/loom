package sqlite

import (
	"bytes"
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
