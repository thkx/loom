package sqlite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestReadArtifactFramedRejectsZeroProgressDuringPayload(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactFramed(&encoded, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	metadataLen := int(binary.BigEndian.Uint32(data[:4]))
	reader := &artifactArchiveStallReader{
		reader:  bytes.NewReader(data),
		stallAt: 4 + metadataLen + 8,
	}
	if _, err := readArtifactFramed(reader, &bytes.Buffer{}, 1<<20, 1<<20); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("readArtifactFramed error = %v, want io.ErrNoProgress", err)
	}
}

func TestReadArtifactArchiveRejectsZeroProgressDuringPayload(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactArchive(&encoded, []artifactArchiveRecordInput{
		{ID: "one", Payload: []byte("payload")},
	}); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	metadataStart := len(artifactArchiveMagic) + 4
	metadataLen := int(binary.BigEndian.Uint32(data[len(artifactArchiveMagic):metadataStart]))
	reader := &artifactArchiveStallReader{
		reader:  bytes.NewReader(data),
		stallAt: metadataStart + metadataLen + 8,
	}
	if _, err := readArtifactArchive(reader, &bytes.Buffer{}, testArtifactArchiveLimits()); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("readArtifactArchive error = %v, want io.ErrNoProgress", err)
	}
}

type artifactArchiveStallReader struct {
	reader   *bytes.Reader
	stallAt  int
	consumed int
}

func (r *artifactArchiveStallReader) Read(p []byte) (int, error) {
	if r.consumed >= r.stallAt {
		return 0, nil
	}
	if remaining := r.stallAt - r.consumed; len(p) > remaining {
		p = p[:remaining]
	}
	n, err := r.reader.Read(p)
	r.consumed += n
	return n, err
}

func TestReadArtifactArchiveBoundsMetadataAndLengthReads(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactArchive(&encoded, []artifactArchiveRecordInput{
		{ID: "one", Payload: []byte("payload")},
	}); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	metadataStart := len(artifactArchiveMagic) + 4
	metadataLen := int(binary.BigEndian.Uint32(data[len(artifactArchiveMagic):metadataStart]))
	tests := []struct {
		name    string
		stallAt int
	}{
		{name: "metadata", stallAt: metadataStart},
		{name: "payload length", stallAt: metadataStart + metadataLen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &artifactArchiveStallReader{
				reader:  bytes.NewReader(data),
				stallAt: tt.stallAt,
			}
			_, err := readArtifactArchive(reader, &bytes.Buffer{}, testArtifactArchiveLimits())
			if !errors.Is(err, io.ErrNoProgress) {
				t.Fatalf("readArtifactArchive error = %v, want io.ErrNoProgress", err)
			}
		})
	}
}
