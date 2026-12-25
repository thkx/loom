package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/pack/memory"
)

func saveGovernanceFixture(t *testing.T, store *Store, workspaceID, jobID, memoryID string, at time.Time) {
	t.Helper()
	if err := store.JobStart(jobID, "governance fixture", workspaceID, "/workspace/"+workspaceID); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "source-" + memoryID, SessionID: jobID + ":session", Seq: 0,
		Kind: "user", Time: at, Payload: `{"text":"governance fixture evidence"}`,
	}); err != nil {
		t.Fatal(err)
	}
	source := memory.MemorySourceRef{
		WorkspaceID: workspaceID, Kind: memory.MemorySourceSessionEvent,
		ID: "source-" + memoryID, ObservedAt: at,
	}
	if err := store.SaveDerivedMemory(context.Background(), memory.DerivedMemory{
		ID: memoryID, WorkspaceID: workspaceID, Kind: memory.MemoryKindFact,
		Content: "governance fixture evidence", Sources: []memory.MemorySourceRef{source},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: at, UpdatedAt: at,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGovernanceLedgerPersistsAndReducesInAppendOrder(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "governance.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	saveGovernanceFixture(t, store, "workspace-governance", "job-governance", "memory-governance", now)

	// Deliberately reverse event timestamps: durable sequence, not wall-clock
	// ordering, determines the effective pin state.
	for _, event := range []memory.GovernanceEvent{
		{
			ID: "pin-1", WorkspaceID: "workspace-governance", Kind: memory.GovernancePin,
			Actor: "local-operator", At: now.Add(2 * time.Minute), Reason: "protect during review",
			TargetMemoryID: "memory-governance",
		},
		{
			ID: "unpin-1", WorkspaceID: "workspace-governance", Kind: memory.GovernanceUnpin,
			Actor: "local-operator", At: now.Add(time.Minute), Reason: "review completed",
			TargetMemoryID: "memory-governance",
		},
	} {
		if err := store.AppendGovernanceEvent(ctx, event); err != nil {
			t.Fatalf("append %s: %v", event.ID, err)
		}
	}
	state, err := store.LoadGovernanceState(ctx, "workspace-governance")
	if err != nil {
		t.Fatal(err)
	}
	if state.PinnedMemoryIDs["memory-governance"] {
		t.Fatal("append-order unpin must win even when its timestamp is earlier")
	}
	events, err := store.LoadGovernanceEvents(ctx, "workspace-governance")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].ID != "pin-1" || events[1].ID != "unpin-1" {
		t.Fatalf("governance ledger order = %+v", events)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state, err = store.LoadGovernanceState(ctx, "workspace-governance")
	if err != nil {
		t.Fatal(err)
	}
	if state.PinnedMemoryIDs["memory-governance"] {
		t.Fatal("unpin state changed after database reopen")
	}
}

func TestGovernanceAppendRejectsCrossWorkspaceTargets(t *testing.T) {
	store := openArtifactTestStore(t)
	now := time.Now().UTC()
	saveGovernanceFixture(t, store, "workspace-owned", "job-owned", "memory-owned", now)

	err := store.AppendGovernanceEvent(context.Background(), memory.GovernanceEvent{
		ID: "cross-workspace-pin", WorkspaceID: "workspace-other", Kind: memory.GovernancePin,
		Actor: "local-operator", At: now, Reason: "must reject foreign target",
		TargetMemoryID: "memory-owned",
	})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected cross-workspace target rejection, got %v", err)
	}
}

func TestGovernanceCorrectionRequiresDirectSuccessorAndCanBeResolved(t *testing.T) {
	store := openArtifactTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	saveGovernanceFixture(t, store, "workspace-relation", "job-relation", "memory-before", now)

	records, err := store.LoadDerivedMemories(ctx, "workspace-relation")
	if err != nil || len(records) != 1 {
		t.Fatalf("load parent memory: records=%+v err=%v", records, err)
	}
	successor := records[0]
	successor.ID = "memory-after"
	successor.SupersedesIDs = []string{"memory-before"}
	successor.Revision = 2
	successor.CreatedAt = now.Add(time.Minute)
	successor.UpdatedAt = now.Add(time.Minute)
	if err := store.SaveDerivedMemory(ctx, successor); err != nil {
		t.Fatal(err)
	}

	relation := memory.GovernanceEvent{
		ID: "correction-1", WorkspaceID: "workspace-relation", Kind: memory.GovernanceCorrection,
		Actor: "local-operator", At: now.Add(2 * time.Minute), Reason: "corrected prior statement",
		TargetMemoryID: "memory-before", RelatedMemoryID: "memory-after",
	}
	if err := store.AppendGovernanceEvent(ctx, relation); err != nil {
		t.Fatalf("append correction relation: %v", err)
	}
	state, err := store.LoadGovernanceState(ctx, "workspace-relation")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := state.UnresolvedRelations["correction-1"]; !ok {
		t.Fatal("correction must remain unresolved until an explicit resolution event")
	}

	if err := store.AppendGovernanceEvent(ctx, memory.GovernanceEvent{
		ID: "resolve-correction-1", WorkspaceID: "workspace-relation",
		Kind: memory.GovernanceRelationResolved, Actor: "local-operator",
		At: now.Add(3 * time.Minute), Reason: "reviewed and acknowledged",
		RelatedEventID: "correction-1",
	}); err != nil {
		t.Fatalf("resolve correction: %v", err)
	}
	state, err = store.LoadGovernanceState(ctx, "workspace-relation")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedRelations) != 0 || !state.ResolvedRelationIDs["correction-1"] {
		t.Fatalf("correction resolution was not reduced: %+v", state)
	}
}

func TestGovernanceHistoryFailsClosedOnMalformedPersistedPayload(t *testing.T) {
	store := openArtifactTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := store.DB.Exec(`INSERT INTO memory_governance_events(
		event_id,workspace_id,kind,actor,occurred_at,payload
	) VALUES(?,?,?,?,?,?)`, "malformed", "workspace-malformed", "pin", "operator",
		now.UnixNano(), "{not-json"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadGovernanceEvents(ctx, "workspace-malformed"); err == nil {
		t.Fatal("malformed governance payload must fail closed")
	}
}

func TestSourceErasureOverridesPinnedGovernanceAndWorkspacePurgeClearsLedger(t *testing.T) {
	store := openArtifactTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	workspaceID := "workspace-erasure"
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-source", SourcePath: "out/result.txt",
		FileName: "result.txt", CapturedAt: now, Reader: strings.NewReader("private artifact evidence"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	source := memory.MemorySourceRef{WorkspaceID: workspaceID, Kind: memory.MemorySourceArtifact, ID: "artifact-source", ObservedAt: now}
	if err := store.SaveDerivedMemory(ctx, memory.DerivedMemory{
		ID: "pinned-artifact-memory", WorkspaceID: workspaceID, Kind: memory.MemoryKindFact,
		Content: "private artifact evidence", Sources: []memory.MemorySourceRef{source},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendGovernanceEvent(ctx, memory.GovernanceEvent{
		ID: "pin-erasure-target", WorkspaceID: workspaceID, Kind: memory.GovernancePin,
		Actor: "local-operator", At: now, Reason: "protect until source erasure",
		TargetMemoryID: "pinned-artifact-memory",
	}); err != nil {
		t.Fatal(err)
	}

	deleted, err := store.DeleteArtifactRef(ctx, workspaceID, "artifact-source")
	if err != nil || !deleted {
		t.Fatalf("erase pinned source: deleted=%v err=%v", deleted, err)
	}
	records, err := store.LoadDerivedMemories(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("source erasure must remove pinned derived content: %+v", records)
	}
	state, err := store.LoadGovernanceState(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if !state.PinnedMemoryIDs["pinned-artifact-memory"] {
		t.Fatal("erasure must not rewrite or silently discard append-only governance history")
	}

	preview, err := store.PreviewWorkspacePurge(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Counts.GovernanceEvents != 1 {
		t.Fatalf("workspace purge preview governance event count = %d, want 1", preview.Counts.GovernanceEvents)
	}
	counts, err := store.ApplyWorkspacePurge(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if counts.GovernanceEvents != 1 {
		t.Fatalf("workspace purge governance event count = %d, want 1", counts.GovernanceEvents)
	}
	events, err := store.LoadGovernanceEvents(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("workspace purge left governance events: %+v", events)
	}
}

func TestErasedDerivedMemoryIdentityCannotBeReused(t *testing.T) {
	store := openArtifactTestStore(t)
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	workspaceID := "workspace-id-reservation"
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-original", SourcePath: "out/original.txt",
		FileName: "original.txt", CapturedAt: now, Reader: strings.NewReader("original identity source"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	originalSource := memory.MemorySourceRef{
		WorkspaceID: workspaceID, Kind: memory.MemorySourceArtifact,
		ID: "artifact-original", ObservedAt: now,
	}
	original := memory.DerivedMemory{
		ID: "stable-memory-id", WorkspaceID: workspaceID, Kind: memory.MemoryKindFact,
		Content: "original identity source", Sources: []memory.MemorySourceRef{originalSource},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveDerivedMemory(ctx, original); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendGovernanceEvent(ctx, memory.GovernanceEvent{
		ID: "pin-stable-id", WorkspaceID: workspaceID, Kind: memory.GovernancePin,
		Actor: "local-operator", At: now, Reason: "protect original identity",
		TargetMemoryID: original.ID,
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.DeleteArtifactRef(ctx, workspaceID, "artifact-original")
	if err != nil || !deleted {
		t.Fatalf("erase original source: deleted=%v err=%v", deleted, err)
	}
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-replacement", SourcePath: "out/replacement.txt",
		FileName: "replacement.txt", CapturedAt: now.Add(time.Minute),
		Reader: strings.NewReader("replacement source"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	replacement := original
	replacement.Content = "replacement source"
	replacement.Sources = []memory.MemorySourceRef{{
		WorkspaceID: workspaceID, Kind: memory.MemorySourceArtifact,
		ID: "artifact-replacement", ObservedAt: now.Add(time.Minute),
	}}
	replacement.CreatedAt = now.Add(time.Minute)
	replacement.UpdatedAt = now.Add(time.Minute)
	if err := store.SaveDerivedMemory(ctx, replacement); err == nil ||
		!strings.Contains(err.Error(), "already used") {
		t.Fatalf("erased memory ID must remain reserved while governance history exists, got %v", err)
	}
	preview, err := store.PreviewWorkspacePurge(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Counts.MemoryIDReservations != 1 {
		t.Fatalf("memory identity reservation preview count = %d, want 1", preview.Counts.MemoryIDReservations)
	}
	counts, err := store.ApplyWorkspacePurge(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if counts.MemoryIDReservations != 1 {
		t.Fatalf("purged memory identity reservation count = %d, want 1", counts.MemoryIDReservations)
	}
}

func TestApplyConsolidationProposalUsesTransactionalGovernanceAndSources(t *testing.T) {
	store := openArtifactTestStore(t)
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	workspaceID := "workspace-apply-consolidation"
	if err := store.JobStart("job-apply-consolidation", "task", workspaceID, "/workspace/apply"); err != nil {
		t.Fatal(err)
	}
	sourceAAt := now
	sourceBAt := now.Add(time.Second)
	for i, item := range []struct {
		id string
		at time.Time
	}{
		{id: "source-a", at: sourceAAt},
		{id: "source-b", at: sourceBAt},
	} {
		if err := store.AppendEvent(eventlog.Row{
			ID: item.id, SessionID: "job-apply-consolidation:session", Seq: i,
			Kind: "user", Time: item.at, Payload: `{"text":"Prefer deterministic bounded implementation."}`,
		}); err != nil {
			t.Fatal(err)
		}
	}
	sourceA := memory.MemorySourceRef{WorkspaceID: workspaceID, Kind: memory.MemorySourceSessionEvent, ID: "source-a", ObservedAt: sourceAAt}
	sourceB := memory.MemorySourceRef{WorkspaceID: workspaceID, Kind: memory.MemorySourceSessionEvent, ID: "source-b", ObservedAt: sourceBAt}
	content := "Prefer deterministic bounded implementation."
	for _, item := range []struct {
		id     string
		source memory.MemorySourceRef
	}{
		{id: "memory-a", source: sourceA},
		{id: "memory-b", source: sourceB},
	} {
		if err := store.SaveDerivedMemory(ctx, memory.DerivedMemory{
			ID: item.id, WorkspaceID: workspaceID, Kind: memory.MemoryKindPreference,
			Content: content, Sources: []memory.MemorySourceRef{item.source},
			Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	memories, err := store.LoadDerivedMemories(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := memory.GenerateConsolidationCandidates(memories, memory.DefaultConsolidationCandidateLimits())
	if err != nil || len(candidates) != 1 {
		t.Fatalf("generate candidate: candidates=%+v err=%v", candidates, err)
	}
	candidate := candidates[0]
	if err := store.AppendGovernanceEvent(ctx, memory.GovernanceEvent{
		ID: "pin-before-apply", WorkspaceID: workspaceID, Kind: memory.GovernancePin,
		Actor: "local-operator", At: now.Add(2 * time.Second), Reason: "hold during review",
		TargetMemoryID: "memory-a",
	}); err != nil {
		t.Fatal(err)
	}
	proposal := memory.DerivedMemory{
		ID: "memory-consolidated", WorkspaceID: workspaceID, Kind: memory.MemoryKindPreference,
		Content: content, Sources: []memory.MemorySourceRef{sourceA, sourceB},
		Claims: []memory.DerivedMemoryClaim{
			{ID: "claim-a", Text: content, Sources: []memory.MemorySourceRef{sourceA}},
			{ID: "claim-b", Text: content, Sources: []memory.MemorySourceRef{sourceB}},
		},
		SupersedesIDs: []string{"memory-a", "memory-b"},
		Revision:      2, Status: memory.DerivedMemoryActive,
		CreatedAt: now.Add(3 * time.Second), UpdatedAt: now.Add(3 * time.Second),
	}
	if err := store.ApplyConsolidationProposal(ctx, candidate, proposal); err == nil {
		t.Fatal("pinned input must block transactional apply")
	}
	if err := store.AppendGovernanceEvent(ctx, memory.GovernanceEvent{
		ID: "unpin-before-apply", WorkspaceID: workspaceID, Kind: memory.GovernanceUnpin,
		Actor: "local-operator", At: now.Add(4 * time.Second), Reason: "review completed",
		TargetMemoryID: "memory-a",
	}); err != nil {
		t.Fatal(err)
	}
	// Two callers may prepare against the same heads. BEGIN IMMEDIATE must
	// serialize them so exactly one successor can be appended.
	secondProposal := proposal
	secondProposal.ID = "memory-consolidated-racer"
	errs := make(chan error, 2)
	go func() { errs <- store.ApplyConsolidationProposal(ctx, candidate, proposal) }()
	go func() { errs <- store.ApplyConsolidationProposal(ctx, candidate, secondProposal) }()
	successes := 0
	for i := 0; i < 2; i++ {
		if err := <-errs; err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent consolidation apply successes = %d, want exactly one", successes)
	}
	got, err := store.LoadDerivedMemories(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("expected two immutable inputs and one successor, got %d records", len(got))
	}
	if got[2].ID != "memory-consolidated" && got[2].ID != "memory-consolidated-racer" {
		t.Fatalf("unexpected appended successor: %+v", got)
	}
	if err := store.ApplyConsolidationProposal(ctx, candidate, proposal); err == nil {
		t.Fatal("stale input heads and already-reserved proposal ID must not apply twice")
	}
}

func TestConsolidationDuplicateSourceTimestampCannotBypassAuthorityCheck(t *testing.T) {
	store := openArtifactTestStore(t)
	defer store.Close()
	ctx := context.Background()
	workspaceID := "workspace-duplicate-source-time"
	if err := store.JobStart("job-duplicate-source-time", "task", workspaceID, "/workspace/duplicate-time"); err != nil {
		t.Fatal(err)
	}
	observedAt := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-duplicate-source-time", SessionID: "job-duplicate-source-time:session",
		Seq: 0, Kind: "user", Time: observedAt, Payload: `{"text":"same source"}`,
	}); err != nil {
		t.Fatal(err)
	}
	sources := []memory.MemorySourceRef{
		{WorkspaceID: workspaceID, Kind: memory.MemorySourceSessionEvent, ID: "event-duplicate-source-time"},
		{WorkspaceID: workspaceID, Kind: memory.MemorySourceSessionEvent, ID: "event-duplicate-source-time", ObservedAt: observedAt.Add(time.Minute)},
	}
	err := withImmediateConnTx(ctx, store.DB, func(conn *sql.Conn) error {
		_, err := loadAvailableMemorySourcesConn(ctx, conn, workspaceID, sources)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "timestamp differs from authoritative evidence") {
		t.Fatalf("duplicate source with forged timestamp must be rejected, got %v", err)
	}
}


func TestGovernanceConflictEpisodesPersistResolveAndReopenInAppendOrder(t *testing.T) {
	store := openArtifactTestStore(t)
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	workspaceID := "workspace-conflict-episodes"
	saveGovernanceFixture(t, store, workspaceID, "job-conflict-left", "memory-conflict-left", now)
	saveGovernanceFixture(t, store, workspaceID, "job-conflict-right", "memory-conflict-right", now.Add(time.Second))

	open := memory.GovernanceEvent{
		ID: "conflict-open-1", WorkspaceID: workspaceID, Kind: memory.GovernanceConflictOpened,
		Actor: "local-operator", At: now.Add(3 * time.Minute), Reason: "contradictory evidence requires review",
		TargetMemoryID: "memory-conflict-left", RelatedMemoryID: "memory-conflict-right",
		ConflictID: "conflict-episode-1",
	}
	if err := store.AppendGovernanceEvent(ctx, open); err != nil {
		t.Fatalf("append conflict opening: %v", err)
	}
	state, err := store.LoadGovernanceState(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	episode, ok := state.Conflicts["conflict-episode-1"]
	if !ok || episode.Resolved || episode.TargetMemoryID != open.TargetMemoryID ||
		episode.RelatedMemoryID != open.RelatedMemoryID {
		t.Fatalf("opened conflict episode not preserved: %+v", state.Conflicts)
	}
	if state.ConsolidationBlockReason(open.TargetMemoryID) == "" ||
		state.ConsolidationBlockReason(open.RelatedMemoryID) == "" {
		t.Fatal("both conflict participants must block consolidation while unresolved")
	}

	// A reopened episode must link to an already resolved prior episode.
	invalidReopen := memory.GovernanceEvent{
		ID: "conflict-reopen-too-early", WorkspaceID: workspaceID, Kind: memory.GovernanceConflictReopened,
		Actor: "local-operator", At: now.Add(4 * time.Minute), Reason: "premature reopen",
		ConflictID: "conflict-episode-invalid", PriorConflictID: "conflict-episode-1",
	}
	if err := store.AppendGovernanceEvent(ctx, invalidReopen); err == nil {
		t.Fatal("unresolved conflict episode must not be reopened")
	}

	resolve := memory.GovernanceEvent{
		ID: "conflict-resolve-1", WorkspaceID: workspaceID, Kind: memory.GovernanceConflictResolved,
		Actor: "local-operator", At: now.Add(5 * time.Minute), Reason: "review established a qualified interpretation",
		ConflictID: "conflict-episode-1", Disposition: memory.GovernanceConflictQualified,
	}
	if err := store.AppendGovernanceEvent(ctx, resolve); err != nil {
		t.Fatalf("resolve conflict episode: %v", err)
	}
	reopen := memory.GovernanceEvent{
		ID: "conflict-reopen-1", WorkspaceID: workspaceID, Kind: memory.GovernanceConflictReopened,
		Actor: "local-operator", At: now.Add(2 * time.Minute), Reason: "new evidence reopened the dispute",
		ConflictID: "conflict-episode-2", PriorConflictID: "conflict-episode-1",
	}
	if err := store.AppendGovernanceEvent(ctx, reopen); err != nil {
		t.Fatalf("reopen resolved conflict episode: %v", err)
	}
	state, err = store.LoadGovernanceState(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	prior := state.Conflicts["conflict-episode-1"]
	current := state.Conflicts["conflict-episode-2"]
	if !prior.Resolved || prior.Disposition != memory.GovernanceConflictQualified {
		t.Fatalf("prior conflict resolution was not preserved: %+v", prior)
	}
	if current.Resolved || current.PriorConflictID != prior.ID ||
		current.TargetMemoryID != prior.TargetMemoryID || current.RelatedMemoryID != prior.RelatedMemoryID {
		t.Fatalf("reopened conflict did not preserve exact prior pair and lineage: %+v", current)
	}
	if state.ConsolidationBlockReason(open.TargetMemoryID) == "" ||
		state.ConsolidationBlockReason(open.RelatedMemoryID) == "" {
		t.Fatal("reopened conflict must block both participants again")
	}
	events, err := store.LoadGovernanceEvents(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{"conflict-open-1", "conflict-resolve-1", "conflict-reopen-1"}
	if len(events) != len(wantOrder) {
		t.Fatalf("governance event count = %d, want %d", len(events), len(wantOrder))
	}
	for i, want := range wantOrder {
		if events[i].ID != want {
			t.Fatalf("governance append order[%d] = %q, want %q", i, events[i].ID, want)
		}
	}
}


func TestGovernanceClaimConflictPersistsExactClaimPair(t *testing.T) {
	store := openArtifactTestStore(t)
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	workspaceID := "workspace-claim-conflict"
	claimIDs := []string{"claim-left-exact", "claim-right-exact"}
	memoryIDs := []string{"memory-claim-left", "memory-claim-right"}
	for i := range memoryIDs {
		jobID := "job-claim-conflict-" + memoryIDs[i]
		sourceID := "source-claim-conflict-" + memoryIDs[i]
		at := now.Add(time.Duration(i) * time.Second)
		if err := store.JobStart(jobID, "claim conflict fixture", workspaceID, "/workspace/"+workspaceID); err != nil {
			t.Fatal(err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: sourceID, SessionID: jobID + ":session", Seq: 0,
			Kind: "user", Time: at, Payload: `{"text":"claim-specific conflict evidence"}`,
		}); err != nil {
			t.Fatal(err)
		}
		source := memory.MemorySourceRef{
			WorkspaceID: workspaceID, Kind: memory.MemorySourceSessionEvent,
			ID: sourceID, ObservedAt: at,
		}
		record := memory.DerivedMemory{
			ID: memoryIDs[i], WorkspaceID: workspaceID, Kind: memory.MemoryKindFact,
			Content: "claim-specific conflict evidence", Sources: []memory.MemorySourceRef{source},
			Claims: []memory.DerivedMemoryClaim{{
				ID: claimIDs[i], Text: "claim-specific conflict evidence", Sources: []memory.MemorySourceRef{source},
			}},
			Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: at, UpdatedAt: at,
		}
		if err := store.SaveDerivedMemory(ctx, record); err != nil {
			t.Fatalf("save claim-bearing memory %q: %v", record.ID, err)
		}
	}

	event := memory.GovernanceEvent{
		ID: "claim-conflict-open", WorkspaceID: workspaceID, Kind: memory.GovernanceConflictOpened,
		Actor: "local-operator", At: now.Add(time.Minute), Reason: "these exact claims conflict",
		TargetMemoryID: memoryIDs[0], TargetClaimID: claimIDs[0],
		RelatedMemoryID: memoryIDs[1], RelatedClaimID: claimIDs[1],
		ConflictID: "claim-conflict-episode",
	}
	if err := store.AppendGovernanceEvent(ctx, event); err != nil {
		t.Fatalf("append exact claim conflict: %v", err)
	}
	invalid := event
	invalid.ID = "claim-conflict-wrong-target"
	invalid.ConflictID = "claim-conflict-invalid-episode"
	invalid.TargetClaimID = "claim-from-another-record"
	if err := store.AppendGovernanceEvent(ctx, invalid); err == nil {
		t.Fatal("claim conflict must reject a claim ID not owned by the exact target memory")
	}
	events, err := store.LoadGovernanceEvents(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].TargetClaimID != claimIDs[0] ||
		events[0].RelatedClaimID != claimIDs[1] {
		t.Fatalf("persisted conflict did not preserve exact claim identity: %+v", events)
	}
	state, err := store.LoadGovernanceState(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	episode := state.Conflicts[event.ConflictID]
	if episode.TargetClaimID != claimIDs[0] || episode.RelatedClaimID != claimIDs[1] {
		t.Fatalf("reduced conflict lost exact claim pair: %+v", episode)
	}
}
