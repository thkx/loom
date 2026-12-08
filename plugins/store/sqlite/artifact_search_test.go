package sqlite

import (
	"context"
	"strings"
	"testing"
)

func TestSearchArtifactsReturnsWorkspaceScopedMetadataOnly(t *testing.T) {
	s := openArtifactTestStore(t)
	capture := func(workspaceID, refID, sourcePath, fileName, payload string) {
		t.Helper()
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspaceID, RefID: refID, SourcePath: sourcePath,
			FileName: fileName, Reader: strings.NewReader(payload), MaxBytes: 1024,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	capture("artifact-search-a", "ref-a", "reports/deploy.log", "deploy.log", "secret payload should not be searchable")
	capture("artifact-search-b", "ref-b", "reports/deploy.log", "deploy.log", "another private payload")

	hits, err := s.SearchArtifacts(context.Background(), "artifact-search-a", "DEPLOY.LOG", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected one matching artifact, got %+v", hits)
	}
	got := hits[0].Ref
	if got.ID != "ref-a" || got.WorkspaceID != "artifact-search-a" ||
		got.SourcePath != "reports/deploy.log" || got.FileName != "deploy.log" ||
		got.Size != int64(len("secret payload should not be searchable")) {
		t.Fatalf("unexpected artifact provenance: %+v", got)
	}

	other, err := s.SearchArtifacts(context.Background(), "artifact-search-b", "deploy.log", 10)
	if err != nil || len(other) != 1 || other[0].Ref.ID != "ref-b" ||
		other[0].Ref.Size != int64(len("another private payload")) {
		t.Fatalf("workspace B should only see its own artifact metadata: hits=%+v err=%v", other, err)
	}
	secret, err := s.SearchArtifacts(context.Background(), "artifact-search-a", "secret payload", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 0 {
		t.Fatalf("artifact search must not inspect blob payloads: %+v", secret)
	}
}

func TestSearchArtifactsRequiresWorkspaceAndBoundsResults(t *testing.T) {
	s := openArtifactTestStore(t)
	if _, err := s.SearchArtifacts(context.Background(), " ", "report", 10); err == nil {
		t.Fatal("expected missing workspace to be rejected")
	}
	if hits, err := s.SearchArtifacts(context.Background(), "ws-empty", " ", 10); err != nil || len(hits) != 0 {
		t.Fatalf("empty query should return no hits: hits=%+v err=%v", hits, err)
	}
}
