package sqlite

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func openArtifactTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestCaptureArtifactStoresWorkspaceScopedBlobAndIndependentRefs(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-1", "task", "ws-1", "/workspace"); err != nil {
		t.Fatal(err)
	}
	payload := []byte("artifact bytes")
	capture := func(refID string) ArtifactRef {
		t.Helper()
		ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: "ws-1", RefID: refID, JobID: "job-1",
			SourcePath: "src/main.go", FileName: "main.go",
			Reader: bytes.NewReader(payload), MaxBytes: 1024,
		})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	first := capture("ref-1")
	second := capture("ref-2")
	if first.SHA256 != second.SHA256 || first.Size != int64(len(payload)) {
		t.Fatalf("unexpected refs: first=%+v second=%+v", first, second)
	}
	var blobs, refs int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-1'").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='ws-1'").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if blobs != 1 || refs != 2 {
		t.Fatalf("want one deduplicated blob and two refs; got blobs=%d refs=%d", blobs, refs)
	}
	if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-2", RefID: "ref-1", SourcePath: "src/main.go",
		Reader: bytes.NewReader(payload), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE sha256=?", first.SHA256).Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if blobs != 2 {
		t.Fatalf("same digest must be isolated by workspace; got %d rows", blobs)
	}
}

func TestCaptureArtifactValidatesProvenanceAndRollsBack(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-1", "task", "ws-1", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStep("job-1", "step-1", "agent", "", "pending", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(eventlog.Row{
		ID: "event-1", SessionID: "another-job:step", Seq: 1,
		Kind: "tool", Time: time.Now(), Payload: []byte("{}"),
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-1", RefID: "ref-bad", JobID: "job-1",
		EventID: "event-1", SourcePath: "src/main.go",
		Reader: strings.NewReader("bytes"), MaxBytes: 100,
	})
	if err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("expected event ownership error, got %v", err)
	}
	var blobs, refs int
	_ = s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs").Scan(&blobs)
	_ = s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs").Scan(&refs)
	if blobs != 0 || refs != 0 {
		t.Fatalf("failed capture must roll back both rows; blobs=%d refs=%d", blobs, refs)
	}
	if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-1", RefID: "ref-step", JobID: "job-1",
		StepID: "missing", SourcePath: "src/main.go",
		Reader: strings.NewReader("bytes"), MaxBytes: 100,
	}); err == nil {
		t.Fatal("expected missing step to be rejected")
	}
}

func TestCaptureArtifactRejectsUnsafePathsAndOversize(t *testing.T) {
	s := openArtifactTestStore(t)
	for _, sourcePath := range []string{"", "../secret", "src/../secret", "/etc/passwd", "src\\main.go", "src//main.go"} {
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: "ws-1", RefID: "ref-" + strings.ReplaceAll(sourcePath, "/", "_"),
			SourcePath: sourcePath, Reader: strings.NewReader("x"), MaxBytes: 10,
		})
		if err == nil {
			t.Errorf("expected path %q to be rejected", sourcePath)
		}
	}
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-1", RefID: "too-large", SourcePath: "src/file",
		Reader: strings.NewReader("0123456789"), MaxBytes: 9,
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected size limit error, got %v", err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected captures must not persist blobs, got %d", count)
	}
}

func TestArtifactSchemaMigrationIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loom.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatalf("second open should be idempotent: %v", err)
	}
	defer s.Close()
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('artifact_blobs','artifact_refs')").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected artifact tables after migration, got %d", count)
	}
}
