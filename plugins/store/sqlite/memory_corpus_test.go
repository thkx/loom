package sqlite

import (
	"context"
	"encoding/json"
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
		seenQueryAliases[query.QueryAlias] = true
		seenCandidates := make(map[string]bool)
		for _, candidate := range query.Candidates {
			if candidate.EvidenceAlias == "" || seenCandidates[candidate.EvidenceAlias] || !manifestAliases[candidate.EvidenceAlias] {
				t.Fatalf("candidate alias is empty, duplicated within query, or absent from manifest: %q", candidate.EvidenceAlias)
			}
			seenCandidates[candidate.EvidenceAlias] = true
			if candidate.Kind != "session_event" {
				t.Fatalf("unexpected evidence kind: %q", candidate.Kind)
			}
			if candidate.CandidateRelation != "originating_job" && candidate.CandidateRelation != "same_workspace_other_job" {
				t.Fatalf("unexpected candidate provenance: %q", candidate.CandidateRelation)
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
