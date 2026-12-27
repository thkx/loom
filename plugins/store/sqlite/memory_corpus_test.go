package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func seedCorpusJob(t *testing.T, store *Store, id, task, workspace, payload string) {
	t.Helper()
	if err := store.JobStart(id, task, workspace, "/private/"+workspace); err != nil {
		t.Fatalf("start Job %s: %v", id, err)
	}
	if payload != "" {
		if err := store.AppendEvent(eventlog.Row{
			ID: "event-" + id, SessionID: id + ":main", Seq: 1,
			Kind: "assistant_message", Time: time.Unix(100, 0), Payload: payload,
		}); err != nil {
			t.Fatalf("append event for Job %s: %v", id, err)
		}
	}
	if err := store.JobEnd(id, "done", 0, map[string]any{"ok": true}, ""); err != nil {
		t.Fatalf("finish Job %s: %v", id, err)
	}
}

func TestBuildMemoryCorpusWorksheetIsWorkspaceScopedAndUsesAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corpus.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open Store: %v", err)
	}
	defer store.Close()

	seedCorpusJob(t, store, "job-origin", "Investigate api_key=supersecret and retrieval quality", "workspace-private-a",
		`{"text":"retrieval evaluation and BM25","api_key":"event-secret-value"}`)
	seedCorpusJob(t, store, "job-negative", "Review SQLite backup consistency", "workspace-private-a",
		`{"text":"SQLite online backup snapshot validation"}`)
	seedCorpusJob(t, store, "job-foreign", "Foreign workspace retrieval task", "workspace-private-b",
		`{"text":"retrieval evaluation foreign evidence"}`)
	seedCorpusJob(t, store, "job-no-events", "No captured evidence", "workspace-private-a", "")

	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='archive' WHERE id='job-negative'"); err != nil {
		t.Fatalf("mark archive Job: %v", err)
	}
	// Add a second eligible same-workspace Job after the archive exclusion.
	seedCorpusJob(t, store, "job-negative-live", "Review FTS indexing behavior", "workspace-private-a",
		`{"text":"FTS5 trigram index and search projection"}`)
	artifact, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace-private-a", RefID: "artifact-design",
		SourcePath: "docs/design.md", FileName: "design.md",
		Reader:   strings.NewReader("explicitly indexed artifact candidate with a redacted excerpt"),
		MaxBytes: 2048,
	})
	if err != nil {
		t.Fatalf("capture opted-in Artifact: %v", err)
	}
	if err := store.SetArtifactMemoryIndexing(context.Background(), artifact.WorkspaceID, artifact.ID, true, 1); err != nil {
		t.Fatalf("opt in Artifact: %v", err)
	}
	if _, err := store.CaptureArtifact(context.Background(), ArtifactCapture{
		WorkspaceID: "workspace-private-a", RefID: "artifact-default-off",
		SourcePath: "docs/private.md", FileName: "private.md",
		Reader:   strings.NewReader("default off artifact must not enter corpus"),
		MaxBytes: 2048,
	}); err != nil {
		t.Fatalf("capture default-off Artifact: %v", err)
	}
	if count, err := store.RebuildArtifactMemoryIndex(context.Background(), "workspace-private-a"); err != nil || count != 1 {
		t.Fatalf("rebuild opted-in Artifact projection: count=%d err=%v", count, err)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("close writable fixture: %v", err)
	}
	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("open immutable corpus fixture: %v", err)
	}
	defer readOnly.Close()

	worksheet, manifest, err := readOnly.BuildMemoryCorpusWorksheet(
		context.Background(), "workspace-private-a", 20, 6,
	)
	if err != nil {
		t.Fatalf("build worksheet: %v", err)
	}
	if len(worksheet.Queries) != 2 {
		t.Fatalf("expected two eligible Jobs with events, got %d", len(worksheet.Queries))
	}
	if worksheet.WorkspaceAlias == "" || strings.Contains(worksheet.WorkspaceAlias, "workspace-private") {
		t.Fatalf("workspace must be represented by a synthetic alias: %q", worksheet.WorkspaceAlias)
	}
	if len(manifest.QuerySources) != len(worksheet.Queries) {
		t.Fatalf("query source manifest mismatch: worksheet=%d manifest=%d", len(worksheet.Queries), len(manifest.QuerySources))
	}
	if len(manifest.EvidenceSources) == 0 {
		t.Fatal("expected candidate evidence mappings")
	}

	encoded, err := json.Marshal(worksheet)
	if err != nil {
		t.Fatalf("marshal worksheet: %v", err)
	}
	for _, forbidden := range []string{
		"workspace-private-a", "workspace-private-b", "job-origin",
		"event-job-origin", "supersecret", "event-secret-value",
		"job-negative", "job-foreign",
	} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("worksheet leaked private source value %q: %s", forbidden, encoded)
		}
	}
	if !strings.Contains(string(encoded), "[REDACTED]") {
		t.Fatalf("expected task and evidence secrets to be redacted: %s", encoded)
	}
	if !strings.Contains(string(encoded), "same_workspace_artifact") {
		t.Fatalf("expected explicitly indexed Artifact candidates: %s", encoded)
	}
	for _, source := range manifest.EvidenceSources {
		if source.Kind == "artifact" && source.ArtifactID != "artifact-design" {
			t.Fatalf("unexpected Artifact source mapping: %+v", source)
		}
		if source.ArtifactID == "artifact-default-off" {
			t.Fatalf("default-off Artifact entered the private source manifest")
		}
	}

	seenQueryAliases := map[string]bool{worksheet.WorkspaceAlias: true}
	manifestAliases := make(map[string]bool, len(manifest.EvidenceSources))
	for _, source := range manifest.EvidenceSources {
		if source.EvidenceAlias == "" || manifestAliases[source.EvidenceAlias] {
			t.Fatalf("manifest evidence alias is empty or duplicated: %q", source.EvidenceAlias)
		}
		manifestAliases[source.EvidenceAlias] = true
	}
	for _, query := range worksheet.Queries {
		if query.QueryAlias == "" || seenQueryAliases[query.QueryAlias] {
			t.Fatalf("query alias is empty or duplicated: %q", query.QueryAlias)
		}
		if query.Category != "literal" || query.Split != "development" {
			t.Fatalf("bootstrap must provide conservative review defaults: category=%q split=%q", query.Category, query.Split)
		}
		seenQueryAliases[query.QueryAlias] = true
		seenCandidates := make(map[string]bool)
		for _, candidate := range query.Candidates {
			if candidate.EvidenceAlias == "" || seenCandidates[candidate.EvidenceAlias] || !manifestAliases[candidate.EvidenceAlias] {
				t.Fatalf("candidate alias is empty, duplicated within query, or absent from manifest: %q", candidate.EvidenceAlias)
			}
			seenCandidates[candidate.EvidenceAlias] = true
			switch candidate.Kind {
			case "session_event":
				if candidate.CandidateRelation != "originating_job" && candidate.CandidateRelation != "same_workspace_other_job" {
					t.Fatalf("unexpected SessionEvent candidate provenance: %q", candidate.CandidateRelation)
				}
			case "artifact":
				if candidate.CandidateRelation != "same_workspace_artifact" {
					t.Fatalf("unexpected Artifact candidate provenance: %q", candidate.CandidateRelation)
				}
			default:
				t.Fatalf("unexpected evidence kind: %q", candidate.Kind)
			}
			if len(candidate.Excerpt) > memoryCorpusMaxExcerpt {
				t.Fatalf("candidate excerpt exceeded bound: %d", len(candidate.Excerpt))
			}
		}
	}
	if manifest.WorkspaceID != "workspace-private-a" {
		t.Fatalf("private manifest lost source workspace identity: %q", manifest.WorkspaceID)
	}
}

func TestBuildMemoryCorpusWorksheetRequiresExactWorkspaceAndBounds(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "bounds.db"))
	if err != nil {
		t.Fatalf("open Store: %v", err)
	}
	defer store.Close()

	for _, tc := range []struct {
		name, workspace        string
		maxJobs, maxCandidates int
	}{
		{"empty workspace", "", 1, 1},
		{"too many Jobs", "workspace-a", memoryCorpusMaxJobs + 1, 1},
		{"too many candidates", "workspace-a", 1, memoryCorpusMaxCandidates + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := store.BuildMemoryCorpusWorksheet(context.Background(), tc.workspace, tc.maxJobs, tc.maxCandidates); err == nil {
				t.Fatal("expected invalid corpus scope or limit to fail")
			}
		})
	}
}

func TestBuildMemoryCorpusWorksheetContinuesPastNewestJobWithoutProjection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "candidate-scan.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open Store: %v", err)
	}
	seedCorpusJob(t, store, "job-older-valid", "Investigate retrieval ranking quality", "workspace-scan", `{"text":"retrieval ranking evidence"}`)
	seedCorpusJob(t, store, "job-newest-no-projection", "Investigate latest deployment status", "workspace-scan", `{"text":"deployment event without projection"}`)
	if _, err := store.DB.Exec(`UPDATE jobs SET ended_at=CASE id
		WHEN 'job-older-valid' THEN 100
		WHEN 'job-newest-no-projection' THEN 200 END
		WHERE id IN ('job-older-valid','job-newest-no-projection')`); err != nil {
		t.Fatalf("order fixture Jobs: %v", err)
	}
	if _, err := store.DB.Exec(`DELETE FROM session_event_search_projection WHERE event_id='event-job-newest-no-projection'`); err != nil {
		t.Fatalf("remove newest Job search projection: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close writable fixture: %v", err)
	}

	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("open read-only fixture: %v", err)
	}
	defer readOnly.Close()
	worksheet, _, err := readOnly.BuildMemoryCorpusWorksheet(context.Background(), "workspace-scan", 1, 6)
	if err != nil {
		t.Fatalf("build worksheet: %v", err)
	}
	if len(worksheet.Queries) != 1 {
		t.Fatalf("expected one valid query after scanning past newest invalid Job, got %d", len(worksheet.Queries))
	}
	if !strings.Contains(worksheet.Queries[0].QuerySeed, "retrieval ranking quality") {
		t.Fatalf("expected older valid Job to supply the query, got %q", worksheet.Queries[0].QuerySeed)
	}
}

func TestBuildMemoryCorpusWorksheetFindsOlderJobBeyondThirtyUnprojectedJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "candidate-scan-boundary.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open Store: %v", err)
	}
	seedCorpusJob(t, store, "job-old-valid", "Investigate retrieval ranking quality", "workspace-scan-boundary", `{"text":"retrieval ranking evidence"}`)
	for i := 0; i < memoryCorpusMaxJobs+5; i++ {
		id := fmt.Sprintf("job-newest-unprojected-%02d", i)
		seedCorpusJob(t, store, id, "Recent task without searchable projection", "workspace-scan-boundary", `{"text":"unsearchable event"}`)
		if _, err := store.DB.Exec("DELETE FROM session_event_search_projection WHERE event_id=?", "event-"+id); err != nil {
			t.Fatalf("remove projection for %s: %v", id, err)
		}
	}
	if _, err := store.DB.Exec("UPDATE jobs SET ended_at=CASE WHEN id='job-old-valid' THEN 1 ELSE 100 END WHERE workspace_id='workspace-scan-boundary'"); err != nil {
		t.Fatalf("order fixture Jobs: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close writable fixture: %v", err)
	}
	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("open read-only fixture: %v", err)
	}
	defer readOnly.Close()
	worksheet, _, err := readOnly.BuildMemoryCorpusWorksheet(context.Background(), "workspace-scan-boundary", 1, 6)
	if err != nil {
		t.Fatalf("build worksheet: %v", err)
	}
	if len(worksheet.Queries) != 1 || !strings.Contains(worksheet.Queries[0].QuerySeed, "retrieval ranking quality") {
		t.Fatalf("expected older projected Job beyond the first 30 raw-event Jobs, got %+v", worksheet.Queries)
	}
}

func TestBuildMemoryCorpusWorksheetExplainsWhyWorkspaceHasNoEligibleQueries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty-corpus.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open Store: %v", err)
	}
	if err := store.JobStart("job-in-another-workspace", "A real task in another workspace", "workspace-other", "/private/workspace-other"); err != nil {
		t.Fatalf("start other-workspace Job: %v", err)
	}
	if err := store.JobEnd("job-in-another-workspace", "done", 0, map[string]any{"ok": true}, ""); err != nil {
		t.Fatalf("finish other-workspace Job: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close writable fixture: %v", err)
	}
	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("open read-only fixture: %v", err)
	}
	defer readOnly.Close()
	_, _, err = readOnly.BuildMemoryCorpusWorksheet(context.Background(), "workspace-with-no-jobs", 1, 6)
	if err == nil || !strings.Contains(err.Error(), "database_jobs=1") ||
		!strings.Contains(err.Error(), "selected_workspace_jobs=0") ||
		!strings.Contains(err.Error(), "jobs_with_search_projection=0") {
		t.Fatalf("expected actionable empty-corpus diagnostics, got %v", err)
	}
}
