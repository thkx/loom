package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/pack/memory"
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
		{id: "job-running", workspace: "workspace-a"},
		{id: "job-resumable", workspace: "workspace-a"},
		{id: "job-failed-step", workspace: "workspace-a"},
		{id: "job-failed-no-steps", workspace: "workspace-a"},
		{id: "job-running-step", workspace: "workspace-a"},
		{id: "job-archive", workspace: "workspace-a"},
	} {
		if err := store.JobStart(job.id, "retention fixture", job.workspace, "/work/"+job.workspace); err != nil {
			t.Fatalf("create job %s: %v", job.id, err)
		}
	}
	if err := store.JobEnd("job-a", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete job A: %v", err)
	}
	if err := store.JobEnd("job-b", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete job B: %v", err)
	}
	if err := store.JobEnd("job-failed-step", "failed", 0, nil, "step failed"); err != nil {
		t.Fatalf("fail job with failed step: %v", err)
	}
	if err := store.JobEnd("job-failed-no-steps", "failed", 0, nil, "provider failed before plan"); err != nil {
		t.Fatalf("fail job without steps: %v", err)
	}
	if err := store.JobEnd("job-running-step", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete job with stale running step: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE jobs SET execution_mode='archive' WHERE id='job-archive'"); err != nil {
		t.Fatalf("mark archive job: %v", err)
	}
	if err := store.SaveStep("job-archive", "historical-pending", "coder", "input", "pending", "", "", nil); err != nil {
		t.Fatalf("save archived pending step: %v", err)
	}
	if err := store.SaveStep("job-archive", "historical-failed", "coder", "input", "failed", "", "source failure", nil); err != nil {
		t.Fatalf("save archived failed step: %v", err)
	}
	if err := store.JobEnd("job-resumable", "failed", 0, nil, "interrupted"); err != nil {
		t.Fatalf("fail resumable job: %v", err)
	}
	if err := store.SaveStep("job-a", "step-done", "coder", "input", "done", "finished", "", nil); err != nil {
		t.Fatalf("save completed step: %v", err)
	}
	if err := store.SaveStep("job-resumable", "step-pending", "coder", "input", "pending", "", "", nil); err != nil {
		t.Fatalf("save pending resumable step: %v", err)
	}
	if err := store.SaveStep("job-resumable", "step-failed", "coder", "input", "failed", "", "interrupted", nil); err != nil {
		t.Fatalf("save failed resumable step: %v", err)
	}
	if err := store.SaveStep("job-failed-step", "step-1", "coder", "input", "failed", "", "failed", nil); err != nil {
		t.Fatalf("save failed step: %v", err)
	}
	if err := store.SaveStep("job-running-step", "step-1", "coder", "input", "running", "", "", nil); err != nil {
		t.Fatalf("save running step: %v", err)
	}

	cutoff := time.Unix(200, 0)
	fixtures := []eventlog.Row{
		{ID: "event-old-a", SessionID: "job-a:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"old workspace A retention marker pruneonlytoken"}`},
		{ID: "event-new-a", SessionID: "job-a:session", Seq: 1, Kind: "tool_call", Time: cutoff.Add(time.Hour), Payload: `{"text":"new workspace A retention marker"}`},
		{ID: "event-at-cutoff", SessionID: "job-a:session", Seq: 2, Kind: "tool_call", Time: cutoff, Payload: `{"text":"event exactly at retention cutoff"}`},
		{ID: "event-old-b", SessionID: "job-b:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"old workspace B retention marker"}`},
		{ID: "event-running", SessionID: "job-running:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"active job history"}`},
		{ID: "event-resumable", SessionID: "job-resumable:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"pending job resume history"}`},
		{ID: "event-failed-step", SessionID: "job-failed-step:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"failed step resume history"}`},
		{ID: "event-failed-no-steps", SessionID: "job-failed-no-steps:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"failed single-agent replay history"}`},
		{ID: "event-running-step", SessionID: "job-running-step:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"running step resume history"}`},
		// An orphan event has no reliable workspace owner and must not be pruned.
		{ID: "event-orphan", SessionID: "missing-job:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"orphan retention marker"}`},
		{ID: "event-archive", SessionID: "job-archive:session", Seq: 0, Kind: "tool_call", Time: cutoff.Add(-time.Hour), Payload: `{"text":"archived historical event"}`},
	}
	for _, event := range fixtures {
		if err := store.AppendEvent(event); err != nil {
			t.Fatalf("append %s: %v", event.ID, err)
		}
	}

	derivedAt := cutoff.Add(-2 * time.Hour)
	if err := store.SaveDerivedMemory(ctx, memory.DerivedMemory{
		ID: "memory-old-event", WorkspaceID: "workspace-a", Kind: memory.MemoryKindFact,
		Content: "derived from old event", Sources: []memory.MemorySourceRef{{WorkspaceID: "workspace-a", Kind: memory.MemorySourceSessionEvent, ID: "event-old-a"}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: derivedAt, UpdatedAt: derivedAt,
	}); err != nil {
		t.Fatalf("save derived memory before retention: %v", err)
	}

	preview, err := store.PreviewSessionEventRetention(ctx, "workspace-a", cutoff)
	if err != nil {
		t.Fatalf("preview retention: %v", err)
	}
	if preview.Events != 2 || preview.WorkspaceID != "workspace-a" || !preview.Before.Equal(cutoff) {
		t.Fatalf("unexpected retention preview: %+v", preview)
	}

	deleted, err := store.PruneSessionEventsBefore(ctx, "workspace-a", cutoff)
	if err != nil {
		t.Fatalf("prune retention: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted %d events, want 2", deleted)
	}

	derived, err := store.LoadDerivedMemories(ctx, "workspace-a")
	if err != nil {
		t.Fatalf("load derived memories after retention: %v", err)
	}
	if len(derived) != 2 {
		t.Fatalf("retention should append an incomplete successor without destroying history: %+v", derived)
	}
	var incomplete bool
	for _, item := range derived {
		if item.ID == "memory-old-event-provenance-incomplete" && item.Status == memory.DerivedMemoryProvenanceIncomplete {
			incomplete = true
		}
	}
	if !incomplete {
		t.Fatalf("retention did not mark derived lineage incomplete: %+v", derived)
	}

	for _, id := range []string{"event-new-a", "event-at-cutoff", "event-old-b", "event-running", "event-resumable", "event-failed-step", "event-failed-no-steps", "event-running-step", "event-orphan"} {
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
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_events WHERE id=?", "event-archive").Scan(&rawCount); err != nil {
		t.Fatalf("count archived raw event: %v", err)
	}
	if rawCount != 0 {
		t.Fatalf("archived event should be eligible despite historical running/pending/failed states: count=%d", rawCount)
	}

	var projectionCount int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", "event-old-a").Scan(&projectionCount); err != nil {
		t.Fatalf("count pruned projection: %v", err)
	}
	if projectionCount != 0 {
		t.Fatalf("pruned event projection remains: count=%d", projectionCount)
	}

	hits, err := store.SearchEvents(ctx, "workspace-a", "pruneonlytoken", 10)
	if err != nil {
		t.Fatalf("search after prune: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("pruned event remains searchable: %+v", hits)
	}

	if err := store.RebuildEventSearchIndex(); err != nil {
		t.Fatalf("rebuild index after prune: %v", err)
	}
	hits, err = store.SearchEvents(ctx, "workspace-a", "pruneonlytoken", 10)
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

func TestEmptySessionJobPrefixIsNeverAttributed(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "memory-empty-owner.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// JobStart currently accepts an empty ID even though normal orchestration
	// generates non-empty IDs. Historical/malformed ":step" sessions must not
	// become attributable merely because an empty-ID jobs row exists.
	if err := store.JobStart("", "malformed ownership fixture", "workspace-empty", "/work/empty"); err != nil {
		t.Fatalf("create empty-ID legacy fixture: %v", err)
	}
	if err := store.JobEnd("", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete empty-ID legacy fixture: %v", err)
	}
	event := eventlog.Row{
		ID: "event-empty-owner", SessionID: ":step", Seq: 0,
		Kind: "tool_call", Time: time.Unix(100, 0),
		Payload: `{"text":"malformed ownership marker"}`,
	}
	if err := store.AppendEvent(event); err != nil {
		t.Fatalf("append malformed session event: %v", err)
	}

	hits, err := store.SearchEvents(ctx, "workspace-empty", "malformed ownership marker", 10)
	if err != nil {
		t.Fatalf("search malformed session event: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("empty derived Job ID must not expose search evidence: %+v", hits)
	}

	cutoff := time.Unix(200, 0)
	preview, err := store.PreviewSessionEventRetention(ctx, "workspace-empty", cutoff)
	if err != nil {
		t.Fatalf("preview malformed session event: %v", err)
	}
	if preview.Events != 0 {
		t.Fatalf("empty derived Job ID must not be eligible for retention: %+v", preview)
	}
	deleted, err := store.PruneSessionEventsBefore(ctx, "workspace-empty", cutoff)
	if err != nil {
		t.Fatalf("prune malformed session event: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("empty derived Job ID must remain unattributed, deleted=%d", deleted)
	}
	var remaining int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_events WHERE id=?", event.ID).Scan(&remaining); err != nil {
		t.Fatalf("count preserved malformed event: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("unattributed event must be preserved, count=%d", remaining)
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

func TestSessionEventRetentionRollsBackWhenDeleteTriggerFails(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "memory-retention-rollback.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-rollback", "retention rollback fixture", "workspace-rollback", "/work/rollback"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.JobEnd("job-rollback", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete job: %v", err)
	}

	event := eventlog.Row{
		ID: "event-rollback", SessionID: "job-rollback:session", Seq: 0,
		Kind: "tool_call", Time: time.Unix(100, 0),
		Payload: `{"text":"retention rollback marker"}`,
	}
	if err := store.AppendEvent(event); err != nil {
		t.Fatalf("append event: %v", err)
	}
	derivedAt := time.Unix(50, 0)
	if err := store.SaveDerivedMemory(ctx, memory.DerivedMemory{
		ID: "memory-rollback-event", WorkspaceID: "workspace-rollback", Kind: memory.MemoryKindFact,
		Content: "must survive failed prune", Sources: []memory.MemorySourceRef{{WorkspaceID: "workspace-rollback", Kind: memory.MemorySourceSessionEvent, ID: event.ID}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: derivedAt, UpdatedAt: derivedAt,
	}); err != nil {
		t.Fatalf("save derived memory: %v", err)
	}
	// Fail inside the existing AFTER DELETE cleanup path, after the raw-row
	// deletion has started and the projection trigger attempts to remove its row.
	// This verifies SQLite rolls back the raw delete as well as derived-index work.
	if _, err := store.DB.Exec(`CREATE TRIGGER reject_retention_projection_delete
		BEFORE DELETE ON session_event_search_projection
		BEGIN
			SELECT RAISE(ABORT, 'injected projection delete failure');
		END`); err != nil {
		t.Fatalf("create projection failure trigger: %v", err)
	}

	if _, err := store.PruneSessionEventsBefore(ctx, "workspace-rollback", time.Unix(200, 0)); err == nil {
		t.Fatal("expected retention delete to fail")
	}

	var rawCount, projectionCount int
	if err := store.DB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM session_events WHERE id=?", event.ID).Scan(&rawCount); err != nil {
		t.Fatalf("count raw event after rollback: %v", err)
	}
	if err := store.DB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", event.ID).Scan(&projectionCount); err != nil {
		t.Fatalf("count projection after rollback: %v", err)
	}
	if rawCount != 1 || projectionCount != 1 {
		t.Fatalf("failed prune must preserve raw event and projection atomically: raw=%d projection=%d",
			rawCount, projectionCount)
	}
	hits, err := store.SearchEvents(ctx, "workspace-rollback", "retention rollback marker", 10)
	if err != nil {
		t.Fatalf("search after failed prune: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != event.ID {
		t.Fatalf("failed prune must preserve searchable projection: hits=%+v", hits)
	}
	derived, err := store.LoadDerivedMemories(ctx, "workspace-rollback")
	if err != nil {
		t.Fatalf("load derived memories after rollback: %v", err)
	}
	if len(derived) != 1 || derived[0].ID != "memory-rollback-event" || derived[0].Status != memory.DerivedMemoryActive {
		t.Fatalf("failed prune must roll back derived-memory invalidation too: %+v", derived)
	}
}
