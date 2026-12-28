package sqlite

import (
	"context"
	"fmt"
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

func TestSearchArtifactsMatchesNonASCIICaseExactly(t *testing.T) {
	s := openArtifactTestStore(t)
	_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-unicode-ws", RefID: "unicode-ref",
		SourcePath: "reports/ÄReport.log", FileName: "ÄReport.log",
		Reader: strings.NewReader("payload"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := s.SearchArtifacts(context.Background(), "artifact-unicode-ws", "ÄReport", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("exact non-ASCII query should match: hits=%+v err=%v", hits, err)
	}
	folded, err := s.SearchArtifacts(context.Background(), "artifact-unicode-ws", "ärEPORT", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(folded) != 0 {
		t.Fatalf("non-ASCII case folding is not provided by SQLite's built-in lower(): %+v", folded)
	}
}

func TestSearchArtifactsCapsResultCountAndAppliesDefault(t *testing.T) {
	s := openArtifactTestStore(t)
	for i := 0; i < 105; i++ {
		name := fmt.Sprintf("report-%03d.log", i)
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: "artifact-limit-ws", RefID: fmt.Sprintf("ref-%03d", i),
			SourcePath: "reports/" + name, FileName: name,
			Reader: strings.NewReader("payload"), MaxBytes: 1024,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	defaultHits, err := s.SearchArtifacts(context.Background(), "artifact-limit-ws", "report", 0)
	if err != nil || len(defaultHits) != 10 {
		t.Fatalf("non-positive limit should default to 10: got %d hits, err=%v", len(defaultHits), err)
	}
	cappedHits, err := s.SearchArtifacts(context.Background(), "artifact-limit-ws", "report", 500)
	if err != nil || len(cappedHits) != 100 {
		t.Fatalf("limit should be capped at 100: got %d hits, err=%v", len(cappedHits), err)
	}
}
