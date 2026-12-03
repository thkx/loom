package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func TestSessionEventRetentionIsWorkspaceScopedAndKeepsDerivedIndexConsistent(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "memory-retention.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for _, job := range []struct {
		id, workspace string
	}{
		{id: "job-a", workspace: "workspace-a"},
		{id: "job-b", workspace: "workspace-b"},
	} {
		if err := store.JobStart(job.id, "retention fixture", job.workspace, "/work/"+job.workspace); err != nil {
			t.Fatalf("create job %s: %v", job.id, err)
		}
	}

	cutoff := time.Unix(200, 0)
	fixtures := []eventlog.Row{
		{ID: "event-old-a", SessionID: "job-a:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"old workspace A retention marker"}`},
		{ID: "event-new-a", SessionID: "job-a:session", Seq: 1, Kind: "tool_call", Time: cutoff.Add(time.Hour), Payload: `{"text":"new workspace A retention marker"}`},
		{ID: "event-old-b", SessionID: "job-b:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"old workspace B retention marker"}`},
		// An orphan event has no reliable workspace owner and must not be pruned.
		{ID: "event-orphan", SessionID: "missing-job:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"orphan retention marker"}`},
	}
	for _, event := range fixtures {
		if err := store.AppendEvent(event); err != nil {
			t.Fatalf("append %s: %v", event.ID, err)
		}
	}

	preview, err := store.PreviewSessionEventRetention(ctx, "workspace-a", cutoff)
	if err != nil {
		t.Fatalf("preview retention: %v", err)
	}
	if preview.Events != 1 || preview.WorkspaceID != "workspace-a" || !preview.Before.Equal(cutoff) {
		t.Fatalf("unexpected retention preview: %+v", preview)
	}

	deleted, err := store.PruneSessionEventsBefore(ctx, "workspace-a", cutoff)
	if err != nil {
		t.Fatalf("prune retention: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted %d events, want 1", deleted)
	}

	for _, id := range []string{"event-new-a", "event-old-b", "event-orphan"} {
		var count int
		if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_events WHERE id=?", id).Scan(&count); err != nil {
			t.Fatalf("count raw event %s: %v", id, err)
		}
		if count != 1 {
			t.Fatalf("event %s must remain, count=%d", id, count)
		}
	}
	var rawCount int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_events WHERE id=?", "event-old-a").Scan(&rawCount); err != nil {
		t.Fatalf("count pruned raw event: %v", err)
	}
	if rawCount != 0 {
		t.Fatalf("pruned raw event remains: count=%d", rawCount)
	}

	var projectionCount int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", "event-old-a").Scan(&projectionCount); err != nil {
		t.Fatalf("count pruned projection: %v", err)
	}
	if projectionCount != 0 {
		t.Fatalf("pruned event projection remains: count=%d", projectionCount)
	}

	hits, err := store.SearchEvents(ctx, "workspace-a", "old workspace A retention marker", 10)
	if err != nil {
		t.Fatalf("search after prune: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("pruned event remains searchable: %+v", hits)
	}

	if err := store.RebuildEventSearchIndex(); err != nil {
		t.Fatalf("rebuild index after prune: %v", err)
	}
	hits, err = store.SearchEvents(ctx, "workspace-a", "old workspace A retention marker", 10)
	if err != nil {
		t.Fatalf("search after index rebuild: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("pruned event reappeared after index rebuild: %+v", hits)
	}

	otherPreview, err := store.PreviewSessionEventRetention(ctx, "workspace-b", cutoff)
	if err != nil {
		t.Fatalf("preview other workspace: %v", err)
	}
	if otherPreview.Events != 1 {
		t.Fatalf("other workspace event must remain eligible and untouched: %+v", otherPreview)
	}
}

func TestSessionEventRetentionRejectsMissingScopeAndCutoff(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-retention-validation.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	if _, err := store.PreviewSessionEventRetention(ctx, "", time.Now()); err == nil {
		t.Fatal("preview must reject empty workspace ID")
	}
	if _, err := store.PruneSessionEventsBefore(ctx, "workspace-a", time.Time{}); err == nil {
		t.Fatal("prune must reject zero cutoff")
	}
}
