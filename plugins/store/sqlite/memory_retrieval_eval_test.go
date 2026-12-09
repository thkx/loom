package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

// This deterministic task-derived set is a retrieval smoke test, not a
// substitute for evaluation against a user's private, real session history.
func TestMemoryRetrievalTaskDerivedEvaluation(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-eval.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	type document struct {
		id, job, workspace, payload string
	}
	docs := []document{
		{"event-tool-recovery", "job-tool-recovery", "workspace-a", `{"text":"tool_attempt_started executed completed unknown tool outcome must block automatic retry to avoid duplicate side effects"}`},
		{"event-dag-plan", "job-dag-plan", "workspace-a", `{"text":"DAG atomic plan persistence completeness marker validates Resume reconstruction"}`},
		{"event-projection", "job-projection", "workspace-a", `{"text":"session event search projection redaction FTS5 indexes a derived payload while raw source stays unchanged"}`},
		{"event-wal", "job-wal", "workspace-a", `{"text":"SQLite WAL checkpoint and database backup recovery procedure"}`},
		{"event-job-end", "job-job-end", "workspace-a", `{"text":"JobEnd terminal status persistence failure must be reported and retried safely"}`},
		{"event-index", "job-index", "workspace-a", `{"text":"FTS rebuild removes stale index entries after raw event deletion"}`},
		{"event-workspace", "job-workspace", "workspace-a", `{"text":"workspace scoped memory search enforces project isolation and source provenance"}`},
		{"event-rawrag", "job-rawrag", "workspace-a", `{"text":"RAW-RAG raw event provenance retrieves original engineering evidence on demand"}`},
		{"event-decoy", "job-decoy", "workspace-a", `{"text":"general Go code formatting and cross platform build validation"}`},
		{"event-other-workspace", "job-other", "workspace-b", `{"text":"tool_attempt_started executed completed unknown tool outcome duplicate side effects"}`},
	}
	for i, doc := range docs {
		if err := store.JobStart(doc.job, "retrieval evaluation fixture", doc.workspace, "/work/"+doc.workspace); err != nil {
			t.Fatalf("create job %s: %v", doc.job, err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: doc.id, SessionID: doc.job + ":step", Seq: 0, Kind: "tool_call",
			Time: time.Unix(int64(100+i), 0), Payload: doc.payload,
		}); err != nil {
			t.Fatalf("append document %s: %v", doc.id, err)
		}
	}

	cases := []struct {
		name, query, relevant string
	}{
		{"unknown side effect recovery", "tool outcome unknown retry", "event-tool-recovery"},
		{"atomic DAG resume plan", "DAG atomic plan Resume", "event-dag-plan"},
		{"redacted search projection", "session event search projection redaction", "event-projection"},
		{"SQLite WAL backup", "SQLite WAL checkpoint backup", "event-wal"},
		{"terminal job persistence", "JobEnd terminal status persistence", "event-job-end"},
		{"stale FTS index rebuild", "FTS rebuild stale index deletion", "event-index"},
		{"workspace isolation", "workspace scoped memory search", "event-workspace"},
		{"raw RAG provenance", "RAW-RAG raw event provenance", "event-rawrag"},
	}
	const k = 3
	var precisionSum, recallSum, reciprocalRankSum float64
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits, err := store.SearchEvents(context.Background(), "workspace-a", tc.query, k)
			if err != nil {
				t.Fatalf("search %q: %v", tc.query, err)
			}
			found := false
			reciprocalRank := 0.0
			for i, hit := range hits {
				if hit.Event.ID == tc.relevant {
					found = true
					reciprocalRank = 1.0 / float64(i+1)
					break
				}
			}
			// Precision@k uses k as the denominator even when fewer than k
			// results are returned; this keeps scores comparable across queries.
			precision := 0.0
			if found {
				precision = 1.0 / float64(k)
			}
			recall := 0.0
			if found {
				recall = 1
			}
			precisionSum += precision
			recallSum += recall
			reciprocalRankSum += reciprocalRank
			if !found {
				t.Errorf("expected evidence %q in top %d; got %+v", tc.relevant, k, hits)
			}
			for _, hit := range hits {
				if hit.JobID == "job-other" || hit.Event.ID == "event-other-workspace" {
					t.Errorf("cross-workspace evidence leaked into results: %+v", hit)
				}
			}
		})
	}
	n := float64(len(cases))
	t.Logf("task-derived lexical smoke metrics: P@%d=%.3f Recall@%d=%.3f MRR@%d=%.3f",
		k, precisionSum/n, k, recallSum/n, k, reciprocalRankSum/n)
	if recallSum/n < 1 {
		t.Fatalf("task-derived Recall@%d fell below 1.0", k)
	}
}
