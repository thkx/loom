package sqlite

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestReadArtifactReturnsWorkspaceScopedPayloadAndProvenance(t *testing.T) {
	s := openArtifactTestStore(t)
	if err := s.JobStart("read-job", "task", "read-ws", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStep("read-job", "read-step", "agent", "", "done", "", "", nil); err != nil {
		t.Fatal(err)
	}
	capturedAt := time.UnixMilli(1730000000123).UTC()
	wantPayload := []byte{0, 1, 2, 0xff}
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "read-ws", RefID: "read-ref", JobID: "read-job", StepID: "read-step",
		EventID: "pruned-event", SourcePath: "out/result.bin", FileName: "result.bin",
		CapturedAt: capturedAt, Reader: bytes.NewReader(wantPayload), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}

	ref, payload, err := s.ReadArtifact(context.Background(), "read-ws", "read-ref", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(payload, wantPayload) {
		t.Fatalf("payload mismatch: got %v want %v", payload, wantPayload)
	}
	if ref.WorkspaceID != "read-ws" || ref.ID != "read-ref" ||
		ref.JobID != "read-job" || ref.StepID != "read-step" || ref.EventID != "pruned-event" ||
		ref.SourcePath != "out/result.bin" || ref.FileName != "result.bin" ||
		ref.Size != int64(len(wantPayload)) || !ref.CapturedAt.Equal(capturedAt) {
		t.Fatalf("unexpected artifact provenance: %+v", ref)
	}
	if _, _, err := s.ReadArtifact(context.Background(), "other-ws", "read-ref", 1024); err == nil {
		t.Fatal("artifact reference must not be readable from another workspace")
	}
}

func TestReadArtifactRequiresPositiveLimitAndRejectsOversize(t *testing.T) {
	s := openArtifactTestStore(t)
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "read-limit-ws", RefID: "read-limit-ref", SourcePath: "out/file",
		FileName: "file.bin", Reader: strings.NewReader("payload"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int64{0, -1} {
		if _, _, err := s.ReadArtifact(context.Background(), "read-limit-ws", "read-limit-ref", limit); err == nil {
			t.Errorf("expected non-positive limit %d to be rejected", limit)
		}
	}
	if _, _, err := s.ReadArtifact(context.Background(), "read-limit-ws", "read-limit-ref", 3); err == nil {
		t.Fatal("expected artifact larger than caller limit to be rejected")
	}
}

func TestReadArtifactRejectsCorruptBlob(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "read-corrupt-ws", RefID: "read-corrupt-ref", SourcePath: "out/file",
		FileName: "file.bin", Reader: strings.NewReader("original"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE artifact_blobs SET payload=? WHERE workspace_id=? AND sha256=?",
		[]byte("tampered"), ref.WorkspaceID, ref.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadArtifact(context.Background(), ref.WorkspaceID, ref.ID, 1024); err == nil {
		t.Fatal("expected corrupted payload to fail integrity verification")
	}
}

func TestReadArtifactHonorsCanceledContext(t *testing.T) {
	s := openArtifactTestStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.ReadArtifact(ctx, "read-ws", "read-ref", 1024); err == nil {
		t.Fatal("expected canceled context to be rejected")
	}
}

func TestReadArtifactSupportsEmptyPayload(t *testing.T) {
	s := openArtifactTestStore(t)
	if _, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "empty-read-ws", RefID: "empty-read-ref", SourcePath: "out/empty",
		FileName: "empty.bin", Reader: bytes.NewReader(nil), MaxBytes: 1,
	}); err != nil {
		t.Fatal(err)
	}
	ref, payload, err := s.ReadArtifact(context.Background(), "empty-read-ws", "empty-read-ref", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ref.Size != 0 || len(payload) != 0 {
		t.Fatalf("expected empty artifact, got size=%d payload=%v", ref.Size, payload)
	}
}

func TestReadArtifactRejectsPayloadLargerThanStoredSizeBeforeLoading(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "read-size-tamper-ws", RefID: "read-size-tamper-ref",
		SourcePath: "out/file", FileName: "file.bin",
		Reader: strings.NewReader(strings.Repeat("x", 1024)), MaxBytes: 2048,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE artifact_blobs SET size=1 WHERE workspace_id=? AND sha256=?",
		ref.WorkspaceID, ref.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadArtifact(context.Background(), ref.WorkspaceID, ref.ID, 1); err == nil ||
		!strings.Contains(err.Error(), "size does not match") {
		t.Fatalf("expected actual payload size mismatch before BLOB read, got %v", err)
	}
}
