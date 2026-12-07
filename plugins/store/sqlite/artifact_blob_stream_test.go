package sqlite

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestReadArtifactFramedRejectsZeroProgressDuringPayload(t *testing.T) {
	var encoded bytes.Buffer
	if err := writeArtifactFramed(&encoded, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	reader := artifactArchiveZeroProgressReader{reader: bytes.NewReader(encoded.Bytes())}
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
	reader := artifactArchiveZeroProgressReader{reader: bytes.NewReader(encoded.Bytes())}
	if _, err := readArtifactArchive(reader, &bytes.Buffer{}, testArtifactArchiveLimits()); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("readArtifactArchive error = %v, want io.ErrNoProgress", err)
	}
}
