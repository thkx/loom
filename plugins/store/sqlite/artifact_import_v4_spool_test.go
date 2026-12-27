package sqlite

import (
	"bytes"
	"context"
	"errors"
	"io"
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

type artifactV4ErrorReader struct {
	err error
}

func (r artifactV4ErrorReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestSpoolArtifactV4ArchiveRemovesPartialFileOnSourceReadFailure(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	if os.TempDir() != tempDir {
		t.Skipf("platform temp directory does not honor TMPDIR: %q", os.TempDir())
	}

	readErr := errors.New("injected source read failure")
	source := io.MultiReader(bytes.NewReader([]byte("partial archive")), artifactV4ErrorReader{err: readErr})
	if _, err := spoolArtifactV4Archive(context.Background(), source, 1024); !errors.Is(err, readErr) {
		t.Fatalf("spool error = %v, want source read failure", err)
	}

	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed spool left temporary files behind: %v", entries)
	}
}
