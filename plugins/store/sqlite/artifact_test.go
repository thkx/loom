package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
		WorkspaceID: "ws-2", RefID: "ref-1", SourcePath: "src/main.go", FileName: "artifact.bin",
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
		Kind: "tool", Time: time.Now(), Payload: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-1", RefID: "ref-bad", JobID: "job-1",
		EventID: "event-1", SourcePath: "src/main.go", FileName: "artifact.bin",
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
		StepID: "missing", SourcePath: "src/main.go", FileName: "artifact.bin",
		Reader: strings.NewReader("bytes"), MaxBytes: 100,
	}); err == nil {
		t.Fatal("expected missing step to be rejected")
	}
}

func TestCaptureArtifactRejectsUnsafePathsAndOversize(t *testing.T) {
	s := openArtifactTestStore(t)
	for _, sourcePath := range []string{"", "../secret", "src/../secret", "/etc/passwd", "src\\main.go", "src//main.go", "C:/secret", "volume:relative/file"} {
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: "ws-1", RefID: "ref-" + strings.ReplaceAll(sourcePath, "/", "_"),
			SourcePath: sourcePath, FileName: "artifact.bin", Reader: strings.NewReader("x"), MaxBytes: 10,
		})
		if err == nil {
			t.Errorf("expected path %q to be rejected", sourcePath)
		}
	}
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-1", RefID: "too-large", SourcePath: "src/file", FileName: "artifact.bin",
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

func TestCaptureArtifactRequiresFileName(t *testing.T) {
	s := openArtifactTestStore(t)
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-file-name", RefID: "ref-empty-name", SourcePath: "src/file",
		FileName: "  ", Reader: strings.NewReader("payload"), MaxBytes: 1024,
	})
	if err == nil || !strings.Contains(err.Error(), "file name is required") {
		t.Fatalf("expected empty file name to be rejected, got %v", err)
	}
	var blobs, refs int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", "ws-file-name").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", "ws-file-name").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if blobs != 0 || refs != 0 {
		t.Fatalf("rejected capture persisted data: blobs=%d refs=%d", blobs, refs)
	}
}

func TestArtifactRefEventProvenanceRequiresJob(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-event-check", RefID: "valid-ref", SourcePath: "src/file", FileName: "artifact.bin",
		Reader: strings.NewReader("payload"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB.Exec(`INSERT INTO artifact_refs(
		workspace_id,id,sha256,event_id,source_path,file_name,captured_at
	) VALUES(?,?,?,?,?,?,?)`, ref.WorkspaceID, "invalid-event-ref", ref.SHA256,
		"historical-event", "src/file", "file", time.Now().UnixMilli())
	if err == nil {
		t.Fatal("expected event provenance without job ID to be rejected")
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", ref.WorkspaceID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("invalid ref must not be stored; got %d refs", count)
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

func TestCaptureArtifactFromWorkspaceUsesOpenedRootedFile(t *testing.T) {
	s := openArtifactTestStore(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := s.CaptureArtifactFromWorkspace(context.Background(), root, ArtifactCapture{
		WorkspaceID: "ws-rooted", RefID: "rooted-ref",
		SourcePath: "src/main.go", FileName: "main.go", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ref.Size != int64(len("package main")) || ref.SourcePath != "src/main.go" {
		t.Fatalf("unexpected captured file metadata: %+v", ref)
	}
	var payload []byte
	if err := s.DB.QueryRow("SELECT payload FROM artifact_blobs WHERE workspace_id=? AND sha256=?",
		ref.WorkspaceID, ref.SHA256).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if string(payload) != "package main" {
		t.Fatalf("unexpected payload %q", payload)
	}
}

func TestCaptureArtifactFromWorkspaceRejectsSymlinkEscape(t *testing.T) {
	s := openArtifactTestStore(t)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.txt")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	_, err := s.CaptureArtifactFromWorkspace(context.Background(), root, ArtifactCapture{
		WorkspaceID: "ws-rooted", RefID: "escape-ref",
		SourcePath: "escape.txt", FileName: "artifact.bin", MaxBytes: 1024,
	})
	if err == nil {
		t.Fatal("expected workspace-rooted open to reject symlink escape")
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected symlink capture must not create refs, got %d", count)
	}
}

func TestCaptureArtifactFromWorkspaceRejectsNonRegularFile(t *testing.T) {
	s := openArtifactTestStore(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "directory"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := s.CaptureArtifactFromWorkspace(context.Background(), root, ArtifactCapture{
		WorkspaceID: "ws-rooted", RefID: "directory-ref",
		SourcePath: "directory", FileName: "artifact.bin", MaxBytes: 1024,
	})
	if err == nil {
		t.Fatal("expected directory capture to be rejected")
	}
}

func TestDeleteArtifactRefCollectsOnlyLastWorkspaceReference(t *testing.T) {
	s := openArtifactTestStore(t)
	payload := []byte("shared artifact")
	capture := func(workspaceID, refID string) ArtifactRef {
		t.Helper()
		ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspaceID, RefID: refID, SourcePath: "src/file", FileName: "artifact.bin",
			Reader: bytes.NewReader(payload), MaxBytes: 1024,
		})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	first := capture("ws-a", "ref-a1")
	capture("ws-a", "ref-a2")
	capture("ws-b", "ref-b1")

	deleted, err := s.DeleteArtifactRef(context.Background(), "ws-a", "ref-a1")
	if err != nil || !deleted {
		t.Fatalf("delete first ref: deleted=%v err=%v", deleted, err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-a' AND sha256=?", first.SHA256).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("blob must remain while another ref exists")
	}

	deleted, err = s.DeleteArtifactRef(context.Background(), "ws-a", "ref-a2")
	if err != nil || !deleted {
		t.Fatalf("delete final ref: deleted=%v err=%v", deleted, err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-a' AND sha256=?", first.SHA256).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("last reference deletion must collect the workspace blob")
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-b' AND sha256=?", first.SHA256).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("collection in one workspace must not affect another workspace")
	}
	deleted, err = s.DeleteArtifactRef(context.Background(), "ws-a", "missing")
	if err != nil || deleted {
		t.Fatalf("missing ref should be a no-op: deleted=%v err=%v", deleted, err)
	}
}

func TestDeleteWorkspaceArtifactsErasesOnlySelectedWorkspace(t *testing.T) {
	s := openArtifactTestStore(t)
	capture := func(workspaceID, refID, payload string) {
		t.Helper()
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspaceID, RefID: refID, SourcePath: "src/file", FileName: "artifact.bin",
			Reader: strings.NewReader(payload), MaxBytes: 1024,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	capture("ws-delete", "ref-1", "one")
	capture("ws-delete", "ref-2", "two")
	capture("ws-keep", "ref-3", "one")

	refs, blobs, err := s.DeleteWorkspaceArtifacts(context.Background(), "ws-delete")
	if err != nil {
		t.Fatal(err)
	}
	if refs != 2 || blobs != 2 {
		t.Fatalf("expected 2 refs and 2 blobs erased, got refs=%d blobs=%d", refs, blobs)
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='ws-delete'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("workspace refs remain after erase: %d", count)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-delete'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("workspace blobs remain after erase: %d", count)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='ws-keep'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("unrelated workspace ref was affected: %d", count)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='ws-keep'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("unrelated workspace blob was affected: %d", count)
	}
}

func TestArtifactCaptureAndGCConcurrentConnectionsPreserveBlobClosure(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	firstStore, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer firstStore.Close()
	secondStore, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer secondStore.Close()
	const workers = 8
	const iterations = 20
	var successes atomic.Int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		store := firstStore
		if worker%2 == 1 {
			store = secondStore
		}
		wg.Add(1)
		go func(worker int, store *Store) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				refID := fmt.Sprintf("ref-%d-%d", worker, i)
				ref, err := store.CaptureArtifact(context.Background(), ArtifactCapture{WorkspaceID: "ws-concurrent", RefID: refID, SourcePath: "src/shared.bin", FileName: "artifact.bin", Reader: strings.NewReader("shared bytes"), MaxBytes: 1024})
				if err != nil {
					continue
				}
				successes.Add(1)
				_, _ = store.DeleteArtifactRef(context.Background(), ref.WorkspaceID, ref.ID)
			}
		}(worker, store)
	}
	wg.Wait()
	if successes.Load() == 0 {
		t.Fatal("expected at least one concurrent capture to succeed")
	}
	var orphanBlobs int
	if err := firstStore.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs b WHERE b.workspace_id='ws-concurrent' AND NOT EXISTS (SELECT 1 FROM artifact_refs r WHERE r.workspace_id=b.workspace_id AND r.sha256=b.sha256)").Scan(&orphanBlobs); err != nil {
		t.Fatal(err)
	}
	if orphanBlobs != 0 {
		t.Fatalf("concurrent capture/GC left %d unreferenced blobs", orphanBlobs)
	}
	var danglingRefs int
	if err := firstStore.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs r LEFT JOIN artifact_blobs b ON b.workspace_id=r.workspace_id AND b.sha256=r.sha256 WHERE r.workspace_id='ws-concurrent' AND b.sha256 IS NULL").Scan(&danglingRefs); err != nil {
		t.Fatal(err)
	}
	if danglingRefs != 0 {
		t.Fatalf("concurrent capture/GC left %d refs without blobs", danglingRefs)
	}
}

type artifactExportErrorWriter struct {
	err error
}

func (w artifactExportErrorWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type artifactExportCancelWriter struct {
	cancel context.CancelFunc
	buf    bytes.Buffer
}

func (w *artifactExportCancelWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	w.cancel()
	return n, err
}

type artifactExportCancelOnProvenanceWriter struct {
	cancel context.CancelFunc
	buf    bytes.Buffer
	count  int
}

func (w *artifactExportCancelOnProvenanceWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if bytes.Contains(p, []byte("\"event_provenance\"")) {
		w.count++
		w.cancel()
	}
	return n, err
}

func TestExportArtifactArchiveStopsBetweenPrunedProvenanceRecordsWhenCanceled(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-export-pruned-cancel", "task", "ws-export-pruned-cancel", "/workspace"); err != nil {
		t.Fatal(err)
	}
	for i, eventID := range []string{"event-pruned-a", "event-pruned-b"} {
		if err := s.AppendEvent(eventlog.Row{
			ID: eventID, SessionID: "job-export-pruned-cancel:session",
			Seq: i, Kind: "tool", Time: time.UnixMilli(int64(i + 1)), Payload: "{}",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: "ws-export-pruned-cancel", RefID: "ref-" + eventID,
			JobID: "job-export-pruned-cancel", EventID: eventID,
			SourcePath: "out/" + eventID + ".bin", FileName: eventID + ".bin",
			Reader: strings.NewReader("payload-" + eventID), MaxBytes: 1024,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec("DELETE FROM session_events WHERE id=?", eventID); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &artifactExportCancelOnProvenanceWriter{cancel: cancel}
	if _, err := s.ExportArtifactArchive(ctx, "ws-export-pruned-cancel", "/workspace", writer); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation after first provenance record, got %v", err)
	}
	if writer.count != 1 {
		t.Fatalf("export continued after cancellation: wrote %d historical provenance records", writer.count)
	}
}

func TestExportArtifactArchiveStopsWhenContextIsCancelledBetweenRecords(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-export-cancel", "task", "ws-export-cancel", "/workspace"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &artifactExportCancelWriter{cancel: cancel}
	if _, err := s.ExportArtifactArchive(ctx, "ws-export-cancel", "/workspace", writer); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if writer.buf.Len() == 0 {
		t.Fatal("expected the archive header to be written before cancellation")
	}
}

func TestExportArtifactArchivePropagatesWriterFailure(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-writer-error", "task", "ws-writer-error", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-writer-error", RefID: "ref-writer-error", JobID: "job-writer-error",
		SourcePath: "out/file", FileName: "file", Reader: strings.NewReader("payload"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("simulated destination failure")
	if _, err := s.ExportArtifactArchive(context.Background(), "ws-writer-error", "/workspace", artifactExportErrorWriter{err: writeErr}); !errors.Is(err, writeErr) {
		t.Fatalf("expected writer error to propagate, got %v", err)
	}
}

func TestExportArtifactArchiveWritesSnapshotFramesAndOpaquePayloads(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-export", "task", "ws-export", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStep("job-export", "step-export", "agent", "input", "done", "output", "", []string{"dep-a", "dep,b"}); err != nil {
		t.Fatal(err)
	}
	eventPayload := []byte{0xff, 0x00, 0x7b}
	if err := s.AppendEvent(eventlog.Row{
		ID: "event-export", SessionID: "job-export:step-export", Seq: 0,
		Kind: "tool", Time: time.UnixMilli(1234), TraceID: "trace-export", SpanID: "span-export", Payload: string(eventPayload),
	}); err != nil {
		t.Fatal(err)
	}
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-export", RefID: "ref-export", JobID: "job-export",
		StepID: "step-export", EventID: "event-export", SourcePath: "out/result.bin",
		FileName: "result.bin", Reader: bytes.NewReader([]byte{0, 1, 2, 0xff}), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	summary, err := s.ExportArtifactArchive(context.Background(), "ws-export", "/workspace", &out)
	if err != nil {
		t.Fatal(err)
	}
	if summary != (ArtifactExportSummary{Jobs: 1, Steps: 1, Events: 1, Blobs: 1, Refs: 1}) {
		t.Fatalf("unexpected export summary: %+v", summary)
	}
	data := out.Bytes()
	if !bytes.HasPrefix(data, artifactV4Magic) || len(data) < len(artifactV4Magic)+4+sha256.Size {
		t.Fatal("missing V4 magic or trailer")
	}
	trailerAt := len(data) - 4 - sha256.Size
	if binary.BigEndian.Uint32(data[trailerAt:trailerAt+4]) != artifactV4TrailerMarker {
		t.Fatal("missing V4 trailer marker")
	}
	digest := sha256.Sum256(data[:trailerAt])
	if !bytes.Equal(digest[:], data[trailerAt+4:]) {
		t.Fatal("V4 archive checksum mismatch")
	}
	offset := len(artifactV4Magic)
	var kinds []string
	var gotEventPayload, gotBlobPayload []byte
	var gotEventTraceID, gotEventSpanID string
	var gotBlobDigest string
	var gotDependencies []string
	for offset < trailerAt {
		if trailerAt-offset < 4 {
			t.Fatal("truncated metadata length")
		}
		metadataLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		offset += 4
		if metadataLen <= 0 || trailerAt-offset < metadataLen+8 {
			t.Fatal("invalid metadata frame")
		}
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(data[offset:offset+metadataLen], &envelope); err != nil {
			t.Fatal(err)
		}
		var kind string
		if err := json.Unmarshal(envelope["type"], &kind); err != nil {
			t.Fatal(err)
		}
		offset += metadataLen
		payloadLen := binary.BigEndian.Uint64(data[offset : offset+8])
		offset += 8
		if payloadLen > uint64(trailerAt-offset) {
			t.Fatal("truncated payload frame")
		}
		payload := append([]byte(nil), data[offset:offset+int(payloadLen)]...)
		offset += int(payloadLen)
		kinds = append(kinds, kind)
		switch kind {
		case "step":
			var step map[string]json.RawMessage
			if err := json.Unmarshal(envelope["step"], &step); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(step["depends_on"], &gotDependencies); err != nil {
				t.Fatal(err)
			}
		case "session_event":
			var event map[string]json.RawMessage
			if err := json.Unmarshal(envelope["event"], &event); err != nil {
				t.Fatal(err)
			}
			var declared int64
			if err := json.Unmarshal(event["payload_size_bytes"], &declared); err != nil {
				t.Fatal(err)
			}
			if declared != int64(len(payload)) {
				t.Fatalf("event payload size mismatch: %d != %d", declared, len(payload))
			}
			if err := json.Unmarshal(event["trace_id"], &gotEventTraceID); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(event["span_id"], &gotEventSpanID); err != nil {
				t.Fatal(err)
			}
			gotEventPayload = payload
		case "artifact_blob":
			var blob map[string]json.RawMessage
			if err := json.Unmarshal(envelope["blob"], &blob); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(blob["sha256"], &gotBlobDigest); err != nil {
				t.Fatal(err)
			}
			gotBlobPayload = payload
		}
	}
	wantKinds := []string{"header", "job", "step", "session_event", "artifact_blob", "artifact_ref"}
	if strings.Join(kinds, ",") != strings.Join(wantKinds, ",") {
		t.Fatalf("unexpected V4 record order: %v", kinds)
	}
	if !bytes.Equal(gotEventPayload, eventPayload) {
		t.Fatalf("event payload bytes changed: %v", gotEventPayload)
	}
	if gotEventTraceID != "trace-export" || gotEventSpanID != "span-export" {
		t.Fatalf("event trace metadata changed: trace=%q span=%q", gotEventTraceID, gotEventSpanID)
	}
	if len(gotDependencies) != 2 || gotDependencies[0] != "dep-a" || gotDependencies[1] != "dep,b" {
		t.Fatalf("V4 dependency array lost structured values: %v", gotDependencies)
	}
	wantBlob := []byte{0, 1, 2, 0xff}
	if !bytes.Equal(gotBlobPayload, wantBlob) {
		t.Fatalf("blob payload changed: %v", gotBlobPayload)
	}
	sum := sha256.Sum256(wantBlob)
	if gotBlobDigest != hex.EncodeToString(sum[:]) || gotBlobDigest != ref.SHA256 {
		t.Fatalf("blob digest mismatch: %s", gotBlobDigest)
	}
}

type artifactExportHookWriter struct {
	buf  bytes.Buffer
	once sync.Once
	hook func()
}

func (w *artifactExportHookWriter) Write(p []byte) (int, error) {
	w.once.Do(w.hook)
	return w.buf.Write(p)
}

func TestExportArtifactArchiveRejectsInvalidStoredRefMetadata(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("job-invalid-ref", "task", "ws-invalid-ref", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-invalid-ref", RefID: "ref-invalid", JobID: "job-invalid-ref",
		SourcePath: "src/file", FileName: "file", Reader: strings.NewReader("payload"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE artifact_refs SET source_path=? WHERE workspace_id=? AND id=?",
		"C:/outside", "ws-invalid-ref", "ref-invalid"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := s.ExportArtifactArchive(context.Background(), "ws-invalid-ref", "/workspace", &out); err == nil ||
		!strings.Contains(err.Error(), "invalid source path") {
		t.Fatalf("expected invalid stored source path to fail export, got %v", err)
	}
	if _, err := s.DB.Exec("UPDATE artifact_refs SET source_path=?, file_name=? WHERE workspace_id=? AND id=?",
		"src/file", "", "ws-invalid-ref", "ref-invalid"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if _, err := s.ExportArtifactArchive(context.Background(), "ws-invalid-ref", "/workspace", &out); err == nil ||
		!strings.Contains(err.Error(), "empty file name") {
		t.Fatalf("expected empty stored file name to fail export, got %v", err)
	}
}

func TestExportArtifactArchiveUsesOneReadSnapshot(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "artifact-export-snapshot.db")
	exportStore, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer exportStore.Close()
	writerStore, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writerStore.Close()

	if err := exportStore.JobStart("job-before-export", "initial", "ws-snapshot", "/workspace"); err != nil {
		t.Fatal(err)
	}

	writer := &artifactExportHookWriter{
		hook: func() {
			if err := writerStore.JobStart("job-during-export", "concurrent", "ws-snapshot", "/workspace"); err != nil {
				t.Errorf("concurrent writer could not commit during export: %v", err)
			}
		},
	}
	summary, err := exportStore.ExportArtifactArchive(context.Background(), "ws-snapshot", "/workspace", writer)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Jobs != 1 {
		t.Fatalf("export should contain the initial snapshot only, got %+v", summary)
	}
	if !bytes.Contains(writer.buf.Bytes(), []byte("job-before-export")) {
		t.Fatal("archive omitted the job present when the read snapshot began")
	}
	if bytes.Contains(writer.buf.Bytes(), []byte("job-during-export")) {
		t.Fatal("archive included a job committed after the read snapshot began")
	}
	var jobs int
	if err := exportStore.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE workspace_id='ws-snapshot'").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 2 {
		t.Fatalf("concurrent write should remain committed in the database, got %d jobs", jobs)
	}
}

func TestCaptureArtifactFromWorkspaceRejectsDifferentJobRoot(t *testing.T) {
	s := openArtifactTestStore(t)
	jobRoot := t.TempDir()
	callerRoot := t.TempDir()
	for _, root := range []string{jobRoot, callerRoot} {
		if err := os.WriteFile(filepath.Join(root, "result.txt"), []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.JobStart("job-root-identity", "task", "ws-root-identity", jobRoot); err != nil {
		t.Fatal(err)
	}

	_, err := s.CaptureArtifactFromWorkspace(context.Background(), callerRoot, ArtifactCapture{
		WorkspaceID: "ws-root-identity", RefID: "wrong-root-ref", JobID: "job-root-identity",
		SourcePath: "result.txt", FileName: "result.txt", MaxBytes: 1024,
	})
	if err == nil || !strings.Contains(err.Error(), "does not match the job workspace path") {
		t.Fatalf("expected job workspace root mismatch, got %v", err)
	}

	var refs, blobs int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if refs != 0 || blobs != 0 {
		t.Fatalf("rejected root mismatch persisted artifacts: refs=%d blobs=%d", refs, blobs)
	}

	ref, err := s.CaptureArtifactFromWorkspace(context.Background(), jobRoot, ArtifactCapture{
		WorkspaceID: "ws-root-identity", RefID: "correct-root-ref", JobID: "job-root-identity",
		SourcePath: "result.txt", FileName: "result.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("matching job workspace root should capture: %v", err)
	}
	if ref.ID != "correct-root-ref" {
		t.Fatalf("unexpected captured ref: %+v", ref)
	}
}

func TestArtifactArchivePreservesOpaqueEventProvenanceAfterRawEventPruning(t *testing.T) {
	source := openArtifactTestStore(t)
	if err := source.JobStart("job-pruned-event", "task", "ws-pruned-event", "/workspace/source"); err != nil {
		t.Fatal(err)
	}
	if err := source.AppendEvent(eventlog.Row{
		ID: "event-pruned-provenance", SessionID: "job-pruned-event:session",
		Seq: 0, Kind: "tool", Time: time.UnixMilli(1234), Payload: `{"text":"historical evidence"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "ws-pruned-event", RefID: "ref-pruned-event", JobID: "job-pruned-event",
		EventID: "event-pruned-provenance", SourcePath: "out/result.bin", FileName: "result.bin",
		Reader: strings.NewReader("artifact payload"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}

	// Retention may delete the raw event while keeping artifact provenance as
	// an opaque historical reference. The archive must preserve that reference.
	if _, err := source.DB.Exec("DELETE FROM session_events WHERE id=?", "event-pruned-provenance"); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := source.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", "event-pruned-provenance").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("raw event was not removed, count=%d", remaining)
	}

	var archive bytes.Buffer
	summary, err := source.ExportArtifactArchive(context.Background(), "ws-pruned-event", "/workspace/source", &archive)
	if err != nil {
		t.Fatalf("export archive after event pruning: %v", err)
	}
	if summary.Events != 0 || summary.Refs != 1 || summary.Blobs != 1 {
		t.Fatalf("unexpected archive summary after event pruning: %+v", summary)
	}

	destination := openArtifactTestStore(t)
	imported, err := destination.ImportArtifactArchive(context.Background(), bytes.NewReader(archive.Bytes()),
		"ws-pruned-event-destination", "/workspace/destination", ArtifactImportLimits{
			MaxArchiveBytes: 1 << 20, MaxMetadataBytes: 1 << 16, MaxRecords: 100,
			MaxEventBytes: 1 << 16, MaxAggregateEventBytes: 1 << 18,
			MaxBlobBytes: 1 << 16, MaxAggregateBlobBytes: 1 << 18,
		})
	if err != nil {
		t.Fatalf("import archive with opaque event provenance: %v", err)
	}
	if imported.Events != 0 || imported.Refs != 1 || imported.Blobs != 1 {
		t.Fatalf("unexpected imported archive summary: %+v", imported)
	}

	var eventID string
	if err := destination.DB.QueryRow("SELECT event_id FROM artifact_refs WHERE workspace_id=? AND id=?",
		"ws-pruned-event-destination", "ref-pruned-event").Scan(&eventID); err != nil {
		t.Fatalf("load imported artifact event provenance: %v", err)
	}
	if eventID != "event-pruned-provenance" {
		t.Fatalf("opaque event provenance changed during round trip: got %q", eventID)
	}
}

func TestArtifactRefsRestrictJobAndStepDeletion(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	if err := s.JobStart("protected-job", "task", "protected-ws", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStep("protected-job", "protected-step", "agent", "", "pending", "", "", nil); err != nil {
		t.Fatal(err)
	}
	ref, err := s.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "protected-ws", RefID: "protected-ref",
		JobID: "protected-job", StepID: "protected-step",
		SourcePath: "out/result.bin", FileName: "result.bin",
		Reader: strings.NewReader("protected bytes"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.DB.Exec("DELETE FROM steps WHERE job=? AND id=?", ref.JobID, ref.StepID); err == nil {
		t.Fatal("deleting a Step with artifact provenance must be rejected")
	}
	if _, err := s.DB.Exec("DELETE FROM jobs WHERE id=?", ref.JobID); err == nil {
		t.Fatal("deleting a Job with artifact provenance must be rejected")
	}
	var refs int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=? AND id=?", ref.WorkspaceID, ref.ID).Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if refs != 1 {
		t.Fatalf("rejected owner deletes must preserve artifact provenance, refs=%d", refs)
	}

	deleted, err := s.DeleteArtifactRef(ctx, ref.WorkspaceID, ref.ID)
	if err != nil || !deleted {
		t.Fatalf("delete artifact ref: deleted=%v err=%v", deleted, err)
	}
	if _, err := s.DB.Exec("DELETE FROM steps WHERE job=? AND id=?", ref.JobID, ref.StepID); err != nil {
		t.Fatalf("Step deletion should succeed after its artifact ref is removed: %v", err)
	}
	if _, err := s.DB.Exec("DELETE FROM jobs WHERE id=?", ref.JobID); err != nil {
		t.Fatalf("Job deletion should succeed after its artifact ref is removed: %v", err)
	}
}

func TestArtifactArchiveImportRestoresEventTraceMetadata(t *testing.T) {
	source := openArtifactTestStore(t)
	if err := source.JobStart("job-trace-archive", "trace archive", "ws-trace-archive", "/workspace/source"); err != nil {
		t.Fatal(err)
	}
	if err := source.AppendEvent(eventlog.Row{
		ID: "event-trace-archive", SessionID: "job-trace-archive", Seq: 0,
		Kind: "tool", Time: time.UnixMilli(4567), TraceID: "trace-archive", SpanID: "span-archive",
		Payload: `{"text":"trace metadata round trip"}`,
	}); err != nil {
		t.Fatalf("append source event: %v", err)
	}
	var archive bytes.Buffer
	if _, err := source.ExportArtifactArchive(context.Background(), "ws-trace-archive", "/workspace/source", &archive); err != nil {
		t.Fatalf("export artifact archive: %v", err)
	}

	destination := openArtifactTestStore(t)
	if _, err := destination.ImportArtifactArchive(context.Background(), bytes.NewReader(archive.Bytes()),
		"ws-trace-archive-destination", "/workspace/destination", ArtifactImportLimits{
			MaxArchiveBytes: 1 << 20, MaxMetadataBytes: 1 << 16, MaxRecords: 100,
			MaxEventBytes: 1 << 16, MaxAggregateEventBytes: 1 << 18,
			MaxBlobBytes: 1 << 16, MaxAggregateBlobBytes: 1 << 18,
		}); err != nil {
		t.Fatalf("import artifact archive: %v", err)
	}
	var traceID, spanID string
	if err := destination.DB.QueryRow("SELECT trace_id,span_id FROM session_events WHERE id=?",
		"event-trace-archive").Scan(&traceID, &spanID); err != nil {
		t.Fatalf("load imported event trace metadata: %v", err)
	}
	if traceID != "trace-archive" || spanID != "span-archive" {
		t.Fatalf("imported trace metadata changed: trace=%q span=%q", traceID, spanID)
	}
}

func TestExportArtifactArchiveRejectsConflictingPrunedEventProvenance(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx := context.Background()
	for _, job := range []struct {
		id string
	}{
		{id: "job-pruned-owner-a"},
		{id: "job-pruned-owner-b"},
	} {
		if err := s.JobStart(job.id, "task", "ws-pruned-conflict", "/workspace"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendEvent(eventlog.Row{
		ID: "event-pruned-conflict", SessionID: "job-pruned-owner-a:session",
		Seq: 0, Kind: "tool", Time: time.Now(), Payload: `{"text":"historical"}`,
	}); err != nil {
		t.Fatal(err)
	}
	for _, refID := range []string{"ref-pruned-owner-a", "ref-pruned-owner-b"} {
		if _, err := s.CaptureArtifact(ctx, ArtifactCapture{
			WorkspaceID: "ws-pruned-conflict", RefID: refID, JobID: "job-pruned-owner-a",
			EventID: "event-pruned-conflict", SourcePath: "out/result.bin", FileName: "result.bin",
			Reader: strings.NewReader("artifact payload"), MaxBytes: 1024,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec("DELETE FROM session_events WHERE id=?", "event-pruned-conflict"); err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy/corrupt ownership mutation after the authoritative
	// event has been pruned. The public capture API correctly rejects this.
	if _, err := s.DB.Exec("UPDATE artifact_refs SET job_id=? WHERE id=?", "job-pruned-owner-b", "ref-pruned-owner-b"); err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	if _, err := s.ExportArtifactArchive(ctx, "ws-pruned-conflict", "/workspace", &archive); err == nil ||
		!strings.Contains(err.Error(), "assigned to multiple jobs") {
		t.Fatalf("expected ambiguous historical event ownership to fail export, got %v", err)
	}
}

func TestArtifactArchiveImportPreservesSharedBlobReferenceLifecycle(t *testing.T) {
	ctx := context.Background()
	source := openArtifactTestStore(t)
	if err := source.JobStart("job-shared-archive", "shared artifact", "ws-shared-source", "/workspace/source"); err != nil {
		t.Fatal(err)
	}
	capture := func(refID, sourcePath, fileName string) {
		t.Helper()
		if _, err := source.CaptureArtifact(ctx, ArtifactCapture{
			WorkspaceID: "ws-shared-source", RefID: refID, JobID: "job-shared-archive",
			SourcePath: sourcePath, FileName: fileName,
			Reader: strings.NewReader("same shared payload"), MaxBytes: 1024,
		}); err != nil {
			t.Fatalf("capture %s: %v", refID, err)
		}
	}
	capture("ref-shared-a", "out/a.bin", "a.bin")
	capture("ref-shared-b", "out/b.bin", "b.bin")

	var archive bytes.Buffer
	if _, err := source.ExportArtifactArchive(ctx, "ws-shared-source", "/workspace/source", &archive); err != nil {
		t.Fatalf("export archive: %v", err)
	}
	destination := openArtifactTestStore(t)
	if _, err := destination.ImportArtifactArchive(ctx, bytes.NewReader(archive.Bytes()),
		"ws-shared-destination", "/workspace/destination", ArtifactImportLimits{
			MaxArchiveBytes: 1 << 20, MaxMetadataBytes: 1 << 16, MaxRecords: 100,
			MaxEventBytes: 1 << 16, MaxAggregateEventBytes: 1 << 18,
			MaxBlobBytes: 1 << 16, MaxAggregateBlobBytes: 1 << 18,
		}); err != nil {
		t.Fatalf("import archive: %v", err)
	}

	var blobs, refs int
	if err := destination.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?",
		"ws-shared-destination").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if err := destination.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?",
		"ws-shared-destination").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if blobs != 1 || refs != 2 {
		t.Fatalf("import must preserve one shared blob and two refs; got blobs=%d refs=%d", blobs, refs)
	}

	if deleted, err := destination.DeleteArtifactRef(ctx, "ws-shared-destination", "ref-shared-a"); err != nil || !deleted {
		t.Fatalf("delete first imported ref: deleted=%v err=%v", deleted, err)
	}
	if err := destination.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?",
		"ws-shared-destination").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if blobs != 1 {
		t.Fatalf("deleting one ref must retain shared blob; got %d blobs", blobs)
	}
	if deleted, err := destination.DeleteArtifactRef(ctx, "ws-shared-destination", "ref-shared-b"); err != nil || !deleted {
		t.Fatalf("delete final imported ref: deleted=%v err=%v", deleted, err)
	}
	if err := destination.DB.QueryRow("SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?",
		"ws-shared-destination").Scan(&blobs); err != nil {
		t.Fatal(err)
	}
	if blobs != 0 {
		t.Fatalf("deleting final ref must collect blob; got %d blobs", blobs)
	}
}

func TestImportArtifactArchiveRollsBackAllRowsWhenReferenceInsertFails(t *testing.T) {
	ctx := context.Background()
	source := openArtifactTestStore(t)
	if err := source.JobStart("job-import-rollback", "rollback archive", "ws-import-rollback-source", "/workspace/source"); err != nil {
		t.Fatal(err)
	}
	if err := source.AppendEvent(eventlog.Row{
		ID: "event-import-rollback", SessionID: "job-import-rollback", Seq: 0,
		Kind: "tool", Time: time.UnixMilli(1234), Payload: `{"text":"rollback"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "ws-import-rollback-source", RefID: "ref-import-rollback",
		JobID: "job-import-rollback", EventID: "event-import-rollback",
		SourcePath: "out/result.bin", FileName: "result.bin",
		Reader: strings.NewReader("artifact payload"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, err := source.ExportArtifactArchive(ctx, "ws-import-rollback-source", "/workspace/source", &archive); err != nil {
		t.Fatal(err)
	}

	destination := openArtifactTestStore(t)
	if _, err := destination.DB.Exec(`CREATE TRIGGER reject_artifact_import_ref
		BEFORE INSERT ON artifact_refs
		BEGIN SELECT RAISE(ABORT, 'injected artifact ref insert failure'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := destination.ImportArtifactArchive(ctx, bytes.NewReader(archive.Bytes()),
		"ws-import-rollback-destination", "/workspace/destination", ArtifactImportLimits{
			MaxArchiveBytes: 1 << 20, MaxMetadataBytes: 1 << 16, MaxRecords: 100,
			MaxEventBytes: 1 << 16, MaxAggregateEventBytes: 1 << 18,
			MaxBlobBytes: 1 << 16, MaxAggregateBlobBytes: 1 << 18,
		})
	if err == nil || !strings.Contains(err.Error(), "injected artifact ref insert failure") {
		t.Fatalf("expected injected reference insert failure, got %v", err)
	}

	checks := []struct {
		table string
		query string
	}{
		{table: "jobs", query: "SELECT COUNT(*) FROM jobs WHERE workspace_id=?"},
		{table: "session_events", query: "SELECT COUNT(*) FROM session_events WHERE id=?"},
		{table: "session_event_search_projection", query: "SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?"},
		{table: "artifact_blobs", query: "SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?"},
		{table: "artifact_refs", query: "SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?"},
	}
	args := []any{
		"ws-import-rollback-destination",
		"event-import-rollback",
		"event-import-rollback",
		"ws-import-rollback-destination",
		"ws-import-rollback-destination",
	}
	for i, check := range checks {
		var count int
		if err := destination.DB.QueryRow(check.query, args[i]).Scan(&count); err != nil {
			t.Fatalf("count %s after failed import: %v", check.table, err)
		}
		if count != 0 {
			t.Fatalf("failed import left %d rows in %s", count, check.table)
		}
	}
}

func TestEmptyArtifactArchiveImportExportRoundTrip(t *testing.T) {
	ctx := context.Background()
	source := openArtifactTestStore(t)

	var first bytes.Buffer
	exported, err := source.ExportArtifactArchive(ctx, "artifact-empty-source", "/workspace/source", &first)
	if err != nil {
		t.Fatalf("export empty artifact workspace: %v", err)
	}
	if exported != (ArtifactExportSummary{}) {
		t.Fatalf("empty artifact export summary = %+v, want zero records", exported)
	}

	destination := openArtifactTestStore(t)
	limits := ArtifactImportLimits{
		MaxArchiveBytes: 1 << 20, MaxMetadataBytes: 1 << 16, MaxRecords: 100,
		MaxEventBytes: 1 << 16, MaxAggregateEventBytes: 1 << 18,
		MaxBlobBytes: 1 << 16, MaxAggregateBlobBytes: 1 << 18,
	}
	imported, err := destination.ImportArtifactArchive(ctx, bytes.NewReader(first.Bytes()),
		"artifact-empty-destination", "/workspace/destination", limits)
	if err != nil {
		t.Fatalf("import empty artifact workspace: %v", err)
	}
	if imported != (ArtifactExportSummary{}) {
		t.Fatalf("empty artifact import summary = %+v, want zero records", imported)
	}

	var second bytes.Buffer
	reexported, err := destination.ExportArtifactArchive(ctx,
		"artifact-empty-destination", "/workspace/destination", &second)
	if err != nil {
		t.Fatalf("re-export empty artifact workspace: %v", err)
	}
	if reexported != (ArtifactExportSummary{}) {
		t.Fatalf("empty artifact re-export summary = %+v, want zero records", reexported)
	}

	third := openArtifactTestStore(t)
	reimported, err := third.ImportArtifactArchive(ctx, bytes.NewReader(second.Bytes()),
		"artifact-empty-third", "/workspace/third", limits)
	if err != nil {
		t.Fatalf("re-import empty artifact workspace: %v", err)
	}
	if reimported != (ArtifactExportSummary{}) {
		t.Fatalf("empty artifact second import summary = %+v, want zero records", reimported)
	}
}

func TestCaptureArtifactFromWorkspaceRejectsSymlinkRoot(t *testing.T) {
	s := openArtifactTestStore(t)
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "workspace-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	_, err := s.CaptureArtifactFromWorkspace(context.Background(), link+string(os.PathSeparator), ArtifactCapture{
		WorkspaceID: "ws-rooted", RefID: "symlink-root-ref",
		SourcePath: "secret.txt", FileName: "secret.txt", MaxBytes: 1024,
	})
	if err == nil || !strings.Contains(err.Error(), "must be a real directory") {
		t.Fatalf("expected symlinked workspace root rejection, got %v", err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected symlink root must not create refs, got %d", count)
	}
}

func TestCaptureArtifactFromChildExecutionRootRetainsWorkspaceOwnership(t *testing.T) {
	s := openArtifactTestStore(t)
	workspaceRoot := t.TempDir()
	executionRoot := t.TempDir()
	for _, root := range []string{workspaceRoot, executionRoot} {
		if err := os.WriteFile(filepath.Join(root, "result.txt"), []byte("child result"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.JobStart("child-artifact-job", "child task", "ws-child-artifact", workspaceRoot); err != nil {
		t.Fatal(err)
	}
	if err := s.SetJobExecutionPath("child-artifact-job", executionRoot); err != nil {
		t.Fatalf("assign child execution root: %v", err)
	}
	_, err := s.CaptureArtifactFromWorkspace(context.Background(), workspaceRoot, ArtifactCapture{
		WorkspaceID: "ws-child-artifact", RefID: "wrong-child-root-ref", JobID: "child-artifact-job",
		SourcePath: "result.txt", FileName: "result.txt", MaxBytes: 1024,
	})
	if err == nil {
		t.Fatal("expected capture from the Parent workspace root to be rejected")
	}
	ref, err := s.CaptureArtifactFromWorkspace(context.Background(), executionRoot, ArtifactCapture{
		WorkspaceID: "ws-child-artifact", RefID: "child-result-ref", JobID: "child-artifact-job",
		SourcePath: "result.txt", FileName: "result.txt", MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture from persisted Child execution root: %v", err)
	}
	if ref.WorkspaceID != "ws-child-artifact" || ref.JobID != "child-artifact-job" {
		t.Fatalf("captured artifact ownership = %+v", ref)
	}
}

func TestExportArtifactArchiveRejectsInvalidExecutionMode(t *testing.T) {
	store := openArtifactTestStore(t)
	// SQLite enforces this CHECK constraint in normal operation. Disable it
	// on the single pooled connection to simulate a damaged/legacy database row.
	store.DB.SetMaxOpenConns(1)
	if _, err := store.DB.Exec("PRAGMA ignore_check_constraints=ON"); err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-execution-mode", "task", "ws-execution-mode", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='unknown' WHERE id='job-execution-mode'"); err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	if _, err := store.ExportArtifactArchive(context.Background(), "ws-execution-mode", "/workspace", &archive); err == nil ||
		!strings.Contains(err.Error(), "invalid execution mode") {
		t.Fatalf("expected invalid execution mode to reject export, got %v", err)
	}
}

func TestExportArtifactArchiveRejectsInvalidLifecycleStatus(t *testing.T) {
	for _, test := range []struct {
		name  string
		query string
	}{
		{name: "job", query: "UPDATE jobs SET status='unknown' WHERE id='job-status'"},
		{name: "step", query: "UPDATE steps SET status='unknown' WHERE job='job-status' AND id='step-status'"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := openArtifactTestStore(t)
			if err := store.JobStart("job-status", "task", "ws-status", "/workspace"); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveStep("job-status", "step-status", "agent", "", "done", "", "", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(test.query); err != nil {
				t.Fatal(err)
			}

			var archive bytes.Buffer
			if _, err := store.ExportArtifactArchive(context.Background(), "ws-status", "/workspace", &archive); err == nil ||
				!strings.Contains(err.Error(), "invalid lifecycle status") {
				t.Fatalf("expected invalid lifecycle status to reject export, got %v", err)
			}
		})
	}
}
