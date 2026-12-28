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
	const maxK = 5
	var precisionAt3Sum, precisionAt5Sum float64
	var recallAt1Sum, recallAt3Sum, recallAt5Sum, reciprocalRankSum float64
	emptyResults := 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits, err := store.SearchEvents(context.Background(), "workspace-a", tc.query, maxK)
			if err != nil {
				t.Fatalf("search %q: %v", tc.query, err)
			}
			if len(hits) == 0 {
				emptyResults++
			}
			rank := 0
			for i, hit := range hits {
				if hit.JobID == "job-other" || hit.Event.ID == "event-other-workspace" {
					t.Errorf("cross-workspace evidence leaked into results: %+v", hit)
				}
				if hit.Event.ID == tc.relevant && rank == 0 {
					rank = i + 1
				}
			}
			for _, k := range []int{1, 3, 5} {
				found := rank > 0 && rank <= k
				if found {
					switch k {
					case 1:
						recallAt1Sum++
					case 3:
						recallAt3Sum++
					case 5:
						recallAt5Sum++
					}
				}
			}
			if rank > 0 && rank <= 3 {
				precisionAt3Sum += 1.0 / 3.0
			}
			if rank > 0 && rank <= 5 {
				precisionAt5Sum += 1.0 / 5.0
				reciprocalRankSum += 1.0 / float64(rank)
			}
			if rank == 0 || rank > 3 {
				t.Errorf("expected evidence %q in top 3; rank=%d hits=%+v", tc.relevant, rank, hits)
			}
		})
	}
	n := float64(len(cases))
	emptyRate := float64(emptyResults) / n
	t.Logf("task-derived lexical smoke metrics: P@3=%.3f P@5=%.3f Recall@1=%.3f Recall@3=%.3f Recall@5=%.3f MRR@5=%.3f empty-result-rate=%.3f",
		precisionAt3Sum/n, precisionAt5Sum/n, recallAt1Sum/n, recallAt3Sum/n,
		recallAt5Sum/n, reciprocalRankSum/n, emptyRate)
	if recallAt3Sum/n < 1 {
		t.Fatalf("task-derived Recall@3 fell below 1.0")
	}
}
