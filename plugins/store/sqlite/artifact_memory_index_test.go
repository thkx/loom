package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"
)

func TestRebuildArtifactMemoryIndexRequiresExplicitOptInAndRedactsSecrets(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-index-ws",
		RefID:       "artifact-index-ref",
		SourcePath:  "docs/design.md",
		FileName:    "design.md",
		Reader:      strings.NewReader("# Design\nAPI_KEY=supersecretvalue123\nUse typed evidence for workspace retrieval."),
		MaxBytes:    4096,
	})
	if err != nil {
		t.Fatal(err)
	}

	count, err := s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID)
	if err != nil || count != 0 {
		t.Fatalf("default-off artifact must not be indexed: count=%d err=%v", count, err)
	}
	var projectionCount int
	if err := s.DB.QueryRow("SELECT count(*) FROM artifact_memory_search_projection WHERE workspace_id=?", ref.WorkspaceID).Scan(&projectionCount); err != nil || projectionCount != 0 {
		t.Fatalf("unexpected default projection count=%d err=%v", projectionCount, err)
	}

	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 7); err != nil {
		t.Fatal(err)
	}
	count, err = s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID)
	if err != nil || count != 1 {
		t.Fatalf("explicitly opted-in artifact should be indexed: count=%d err=%v", count, err)
	}
	var content string
	var version int
	if err := s.DB.QueryRow(`SELECT content,policy_version FROM artifact_memory_search_projection
		WHERE workspace_id=? AND ref_id=?`, ref.WorkspaceID, ref.ID).Scan(&content, &version); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(content, "supersecretvalue123") || !strings.Contains(content, "[REDACTED]") ||
		!strings.Contains(content, "typed evidence") || version != 7 {
		t.Fatalf("projection did not preserve redaction/content/version: content=%q version=%d", content, version)
	}
	var ftsHits int
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_fts
		WHERE artifact_memory_search_fts MATCH ?`, "supersecretvalue123").Scan(&ftsHits); err != nil {
		t.Fatal(err)
	}
	if ftsHits != 0 {
		t.Fatalf("secret value must not be searchable, got %d FTS hits", ftsHits)
	}
}

func TestArtifactMemoryTextEligibilityRejectsWindowsSensitivePaths(t *testing.T) {
	cases := []struct {
		name, sourcePath, fileName string
	}{
		{name: "secret source directory", sourcePath: `secrets\notes.md`, fileName: "notes.md"},
		{name: "ssh source directory", sourcePath: `.ssh\notes.md`, fileName: "notes.md"},
		{name: "secret display directory", sourcePath: "docs/notes.md", fileName: `secrets\notes.md`},
		{name: "credentials display directory", sourcePath: "docs/notes.md", fileName: `credentials\notes.md`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if artifactMemoryTextEligible(tc.sourcePath, tc.fileName) {
				t.Fatalf("sensitive Windows-style path was considered indexable: source=%q file=%q", tc.sourcePath, tc.fileName)
			}
		})
	}
}

func TestArtifactMemoryIndexRejectsSensitiveBinaryAndOversizeFiles(t *testing.T) {
	s := openArtifactTestStore(t)
	fixtures := []struct {
		ref, source, name string
		payload           []byte
	}{
		{"env", ".env", ".env", []byte("TOKEN=secret")},
		{"secret-dir", "secrets/notes.md", "notes.md", []byte("private note")},
		{"key", "certs/client.pem", "client.pem", []byte("-----BEGIN PRIVATE KEY-----")},
		{"binary", "assets/data.txt", "data.txt", []byte{0, 1, 2, 0xff}},
		{"archive", "archives/source.zip", "source.zip", []byte("not really zip")},
		{"large", "docs/large.md", "large.md", []byte(strings.Repeat("x", maxArtifactMemoryIndexBytes+1))},
	}
	for _, fixture := range fixtures {
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: "artifact-ineligible-ws",
			RefID:       fixture.ref,
			SourcePath:  fixture.source,
			FileName:    fixture.name,
			Reader:      strings.NewReader(string(fixture.payload)),
			MaxBytes:    int64(len(fixture.payload) + 1),
		})
		if err != nil {
			t.Fatalf("capture %s: %v", fixture.ref, err)
		}
		if err := s.SetArtifactMemoryIndexing(context.Background(), "artifact-ineligible-ws", fixture.ref, true, 1); err != nil {
			t.Fatal(err)
		}
	}
	count, err := s.RebuildArtifactMemoryIndex(context.Background(), "artifact-ineligible-ws")
	if err != nil || count != 0 {
		t.Fatalf("ineligible files must not be indexed: count=%d err=%v", count, err)
	}
}

func TestArtifactMemoryProjectionPolicyMutationAndRefDeletionRemoveFTSContent(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-index-delete-ws",
		RefID:       "artifact-index-delete-ref",
		SourcePath:  "docs/retention.md",
		FileName:    "retention.md",
		Reader:      strings.NewReader("uniqueartifactretentionmarker"),
		MaxBytes:    1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	if count, err := s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID); err != nil || count != 1 {
		t.Fatalf("rebuild: count=%d err=%v", count, err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, false, 2); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM artifact_memory_search_projection WHERE workspace_id=?", ref.WorkspaceID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("policy revocation must remove projection: count=%d err=%v", count, err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_fts
		WHERE artifact_memory_search_fts MATCH ?`, "uniqueartifactretentionmarker").Scan(&count); err != nil || count != 0 {
		t.Fatalf("policy revocation must remove FTS postings: count=%d err=%v", count, err)
	}

	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 3); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID); err != nil || n != 1 {
		t.Fatalf("second rebuild: count=%d err=%v", n, err)
	}
	deleted, err := s.DeleteArtifactRef(context.Background(), ref.WorkspaceID, ref.ID)
	if err != nil || !deleted {
		t.Fatalf("delete ref: deleted=%v err=%v", deleted, err)
	}
	if err := s.DB.QueryRow("SELECT count(*) FROM artifact_memory_search_projection WHERE workspace_id=?", ref.WorkspaceID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("ref deletion must cascade projection: count=%d err=%v", count, err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_fts
		WHERE artifact_memory_search_fts MATCH ?`, "uniqueartifactretentionmarker").Scan(&count); err != nil || count != 0 {
		t.Fatalf("ref deletion must clear FTS postings: count=%d err=%v", count, err)
	}
}

func TestArtifactMemoryIndexRebuildIsWorkspaceScopedAndDeterministic(t *testing.T) {
	s := openArtifactTestStore(t)
	for _, workspace := range []string{"artifact-index-a", "artifact-index-b"} {
		_, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspace,
			RefID:       "shared-ref-id",
			SourcePath:  "docs/plan.md",
			FileName:    "plan.md",
			Reader:      strings.NewReader("workspace scoped artifact evidence"),
			MaxBytes:    1024,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetArtifactMemoryIndexing(context.Background(), workspace, "shared-ref-id", true, 4); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		count, err := s.RebuildArtifactMemoryIndex(context.Background(), "artifact-index-a")
		if err != nil || count != 1 {
			t.Fatalf("workspace A rebuild %d: count=%d err=%v", i, count, err)
		}
	}
	var countA, countB int
	if err := s.DB.QueryRow("SELECT count(*) FROM artifact_memory_search_projection WHERE workspace_id='artifact-index-a'").Scan(&countA); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT count(*) FROM artifact_memory_search_projection WHERE workspace_id='artifact-index-b'").Scan(&countB); err != nil {
		t.Fatal(err)
	}
	if countA != 1 || countB != 0 {
		t.Fatalf("workspace isolation violated: A=%d B=%d", countA, countB)
	}
	var policyVersion int
	if err := s.DB.QueryRow("SELECT policy_version FROM artifact_memory_search_projection WHERE workspace_id='artifact-index-a'").Scan(&policyVersion); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if policyVersion != 4 {
		t.Fatalf("unexpected policy version %d", policyVersion)
	}
}

func TestDeleteWorkspaceArtifactsClearsOnlyWorkspaceMemoryProjectionAndFTS(t *testing.T) {
	s := openArtifactTestStore(t)
	for _, workspace := range []string{"artifact-memory-purge-target", "artifact-memory-purge-keep"} {
		ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
			WorkspaceID: workspace,
			RefID:       "shared-ref",
			SourcePath:  "docs/retention.md",
			FileName:    "retention.md",
			Reader:      strings.NewReader("workspacepurgeartifactmemorymarker"),
			MaxBytes:    1024,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetArtifactMemoryIndexing(context.Background(), workspace, ref.ID, true, 1); err != nil {
			t.Fatal(err)
		}
		if n, err := s.RebuildArtifactMemoryIndex(context.Background(), workspace); err != nil || n != 1 {
			t.Fatalf("rebuild %s: count=%d err=%v", workspace, n, err)
		}
	}

	refs, blobs, err := s.DeleteWorkspaceArtifacts(context.Background(), "artifact-memory-purge-target")
	if err != nil || refs != 1 || blobs != 1 {
		t.Fatalf("delete workspace artifacts: refs=%d blobs=%d err=%v", refs, blobs, err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM artifact_memory_search_projection WHERE workspace_id='artifact-memory-purge-target'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("workspace purge must cascade its projection: count=%d err=%v", count, err)
	}
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_fts
		WHERE artifact_memory_search_fts MATCH ?`, "workspacepurgeartifactmemorymarker").Scan(&count); err != nil || count != 1 {
		t.Fatalf("workspace purge must remove only target FTS postings: remaining=%d err=%v", count, err)
	}
	hits, err := s.SearchArtifactMemory(context.Background(), "artifact-memory-purge-keep", "workspacepurgeartifactmemorymarker", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("other workspace artifact must remain searchable: hits=%d err=%v", len(hits), err)
	}
}

func TestArtifactV4ImportDoesNotTransferMemoryIndexOptIn(t *testing.T) {
	ctx := context.Background()
	source := openArtifactTestStore(t)
	ref, err := source.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "archive-memory-source",
		RefID:       "archive-memory-ref",
		SourcePath:  "docs/archive-memory.md",
		FileName:    "archive-memory.md",
		Reader:      strings.NewReader("crossworkspacearchiveevidencephrase"),
		MaxBytes:    1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := source.SetArtifactMemoryIndexing(ctx, ref.WorkspaceID, ref.ID, true, 9); err != nil {
		t.Fatal(err)
	}
	if n, err := source.RebuildArtifactMemoryIndex(ctx, ref.WorkspaceID); err != nil || n != 1 {
		t.Fatalf("source rebuild: count=%d err=%v", n, err)
	}

	var archive bytes.Buffer
	if _, err := source.ExportArtifactArchive(ctx, ref.WorkspaceID, "/source", &archive); err != nil {
		t.Fatal(err)
	}
	destination := openArtifactTestStore(t)
	if _, err := destination.ImportArtifactArchive(
		ctx, bytes.NewReader(archive.Bytes()), "archive-memory-destination", "/destination",
		testArtifactV4ImportLimits(),
	); err != nil {
		t.Fatal(err)
	}

	var policies, projections int
	if err := destination.DB.QueryRow(`SELECT count(*) FROM artifact_memory_index_policy
		WHERE workspace_id='archive-memory-destination'`).Scan(&policies); err != nil {
		t.Fatal(err)
	}
	if err := destination.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_projection
		WHERE workspace_id='archive-memory-destination'`).Scan(&projections); err != nil {
		t.Fatal(err)
	}
	if policies != 0 || projections != 0 {
		t.Fatalf("archive import transferred derived memory state: policies=%d projections=%d", policies, projections)
	}
	hits, err := destination.SearchArtifactMemory(ctx, "archive-memory-destination", "crossworkspacearchiveevidencephrase", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("imported artifact must remain default-off: hits=%d err=%v", len(hits), err)
	}

	if err := destination.SetArtifactMemoryIndexing(ctx, "archive-memory-destination", ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	if n, err := destination.RebuildArtifactMemoryIndex(ctx, "archive-memory-destination"); err != nil || n != 1 {
		t.Fatalf("destination opt-in rebuild: count=%d err=%v", n, err)
	}
	hits, err = destination.SearchArtifactMemory(ctx, "archive-memory-destination", "crossworkspacearchiveevidencephrase", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("explicit destination opt-in should enable search: hits=%d err=%v", len(hits), err)
	}
	if hits[0].Artifact == nil || hits[0].Artifact.WorkspaceID != "archive-memory-destination" ||
		hits[0].Artifact.RefID != ref.ID {
		t.Fatalf("search result has incorrect destination provenance: %+v", hits[0].Artifact)
	}
}


func TestArtifactMemoryIndexRebuildFailurePreservesPreviousProjection(t *testing.T) {
	s := openArtifactTestStore(t)
	ref, err := s.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "artifact-index-rollback-ws",
		RefID:       "artifact-index-rollback-ref",
		SourcePath:  "docs/rollback.md",
		FileName:    "rollback.md",
		Reader:      strings.NewReader("artifactprojectionrollbackmarker"),
		MaxBytes:    1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetArtifactMemoryIndexing(context.Background(), ref.WorkspaceID, ref.ID, true, 1); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID); err != nil || n != 1 {
		t.Fatalf("initial rebuild: count=%d err=%v", n, err)
	}

	if _, err := s.DB.Exec(`
		CREATE TRIGGER reject_artifact_memory_projection_insert
		BEFORE INSERT ON artifact_memory_search_projection
		WHEN NEW.ref_id='artifact-index-rollback-ref'
		BEGIN
			SELECT RAISE(ABORT, 'injected projection write failure');
		END
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RebuildArtifactMemoryIndex(context.Background(), ref.WorkspaceID); err == nil {
		t.Fatal("expected injected projection write failure")
	}

	var projections int
	if err := s.DB.QueryRow(`SELECT count(*) FROM artifact_memory_search_projection
		WHERE workspace_id=? AND ref_id=?`, ref.WorkspaceID, ref.ID).Scan(&projections); err != nil {
		t.Fatal(err)
	}
	if projections != 1 {
		t.Fatalf("failed rebuild must roll back projection deletion: count=%d", projections)
	}
	hits, err := s.SearchArtifactMemory(context.Background(), ref.WorkspaceID, "artifactprojectionrollbackmarker", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("failed rebuild must preserve FTS searchability: hits=%d err=%v", len(hits), err)
	}
}
