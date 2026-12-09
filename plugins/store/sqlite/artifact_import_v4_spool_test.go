package sqlite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
)

func TestSpoolArtifactV4ArchiveCreatesPrivateRewoundSnapshot(t *testing.T) {
	input := []byte("LOOMAR4\narchive-payload")
	spool, err := spoolArtifactV4Archive(context.Background(), bytes.NewReader(input), int64(len(input)))
	if err != nil {
		t.Fatal(err)
	}
	path := spool.path
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("spool permissions = %o, want 600", info.Mode().Perm())
	}
	got := make([]byte, len(input))
	if _, err := spool.file.Read(got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, input) {
		t.Fatalf("spooled bytes = %q, want %q", got, input)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool file still exists after close: %v", err)
	}
}

func TestSpoolArtifactV4ArchiveRejectsOversizedInput(t *testing.T) {
	_, err := spoolArtifactV4Archive(context.Background(), bytes.NewReader([]byte("12345")), 4)
	if err == nil {
		t.Fatal("expected archive size limit error")
	}
}

func TestSpoolArtifactV4ArchiveRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := spoolArtifactV4Archive(ctx, bytes.NewReader([]byte("archive")), 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
