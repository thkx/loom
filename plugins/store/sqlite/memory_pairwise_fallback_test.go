package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

// The strict query requires every term. When that is too restrictive, the
// pairwise fallback must recover evidence containing at least two distinct
// terms without admitting a document that matches only one generic term.
func TestSearchEventsPairwiseFallbackRequiresTwoTerms(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-pairwise-fallback.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "pairwise-fallback-workspace"
	fixtures := []struct {
		jobID, eventID, payload string
	}{
		{"pairwise-target-job", "pairwise-target-event", `{"text":"orphanalpha orphanbeta supporting evidence"}`},
		{"pairwise-decoy-job", "pairwise-decoy-event", `{"text":"orphanalpha unrelated generic material"}`},
	}
	for i, fixture := range fixtures {
		if err := store.JobStart(fixture.jobID, "pairwise fallback fixture", workspace, "/work/pairwise"); err != nil {
			t.Fatalf("create job %s: %v", fixture.jobID, err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: fixture.eventID, SessionID: fixture.jobID + ":step", Seq: 0,
			Kind: "tool_call", Time: time.Unix(int64(100+i), 0), Payload: fixture.payload,
		}); err != nil {
			t.Fatalf("append event %s: %v", fixture.eventID, err)
		}
	}

	hits, err := store.SearchEvents(context.Background(), workspace, "orphanalpha orphanbeta orphancharlie", 10)
	if err != nil {
		t.Fatalf("search with pairwise fallback: %v", err)
	}
	foundTarget, foundSingleTermDecoy := false, false
	for _, hit := range hits {
		switch hit.Event.ID {
		case "pairwise-target-event":
			foundTarget = true
		case "pairwise-decoy-event":
			foundSingleTermDecoy = true
		}
	}
	if !foundTarget {
		t.Fatalf("pairwise fallback failed to recover evidence matching two terms: %+v", hits)
	}
	if foundSingleTermDecoy {
		t.Fatalf("pairwise fallback admitted evidence matching only one term: %+v", hits)
	}
}
