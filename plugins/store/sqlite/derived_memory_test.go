package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/pack/memory"
)

func TestDerivedMemoryPersistsAcrossReopenAndIsWorkspaceScoped(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "derived-memory.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-a", "task", "workspace-a", "/workspace/a"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	if err := store.AppendEvent(eventlog.Row{ID: "event-a", SessionID: "job-a:session", Seq: 0, Kind: "user", Time: now, Payload: `{"text":"durable preference"}`}); err != nil {
		t.Fatal(err)
	}
	item := memory.DerivedMemory{
		ID: "memory-a", WorkspaceID: "workspace-a", Kind: memory.MemoryKindPreference,
		Content: "Prefer concise implementation plans.", Sources: []memory.MemorySourceRef{{WorkspaceID: "workspace-a", Kind: memory.MemorySourceSessionEvent, ID: "event-a", ObservedAt: now}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveDerivedMemory(ctx, item); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, err := store.LoadDerivedMemories(ctx, "workspace-a")
	if err != nil {
		t.Fatalf("load after reopen: %v", err)
	}
	if len(got) != 1 || got[0].ID != item.ID || got[0].Content != item.Content || got[0].Sources[0].ID != "event-a" {
		t.Fatalf("persisted memory mismatch: %+v", got)
	}
	other, err := store.LoadDerivedMemories(ctx, "workspace-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("cross-workspace memory leakage: %+v", other)
	}
	if err := store.SaveDerivedMemory(ctx, item); err == nil {
		t.Fatal("duplicate immutable memory ID must be rejected")
	}
}

func TestDerivedMemorySaveRequiresExistingWorkspaceEvidence(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "derived-memory-source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	item := memory.DerivedMemory{
		ID: "missing-source", WorkspaceID: "workspace-a", Kind: memory.MemoryKindFact, Content: "unverified",
		Sources:  []memory.MemorySourceRef{{WorkspaceID: "workspace-a", Kind: memory.MemorySourceSessionEvent, ID: "absent"}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveDerivedMemory(ctx, item); err == nil {
		t.Fatal("active memory with a missing source must be rejected")
	}
	item.ID = "incomplete-source"
	item.Status = memory.DerivedMemoryProvenanceIncomplete
	if err := store.SaveDerivedMemory(ctx, item); err != nil {
		t.Fatalf("provenance-incomplete record should preserve unavailable source reference: %v", err)
	}
}

func TestDerivedMemoryInvalidationIsAtomicAndAppendOnly(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "derived-memory-invalidation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	if err := store.JobStart("job-a", "task", "workspace-a", "/workspace/a"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{ID: "event-a", SessionID: "job-a:session", Seq: 0, Kind: "user", Time: now, Payload: `{"text":"sensitive source phrase"}`}); err != nil {
		t.Fatal(err)
	}
	item := memory.DerivedMemory{
		ID: "memory-a", WorkspaceID: "workspace-a", Kind: memory.MemoryKindDecision, Content: "sensitive source phrase",
		Sources:  []memory.MemorySourceRef{{WorkspaceID: "workspace-a", Kind: memory.MemorySourceSessionEvent, ID: "event-a"}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveDerivedMemory(ctx, item); err != nil {
		t.Fatal(err)
	}
	source := []memory.MemorySourceRef{{WorkspaceID: "workspace-a", Kind: memory.MemorySourceSessionEvent, ID: "event-a"}}
	plan, err := store.ApplyDerivedMemorySourceInvalidation(ctx, "workspace-a", source, memory.SourceInvalidationUnavailable, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("mark unavailable: %v", err)
	}
	if len(plan.Successors) != 1 || plan.Successors[0].Status != memory.DerivedMemoryProvenanceIncomplete {
		t.Fatalf("unexpected unavailable plan: %+v", plan)
	}
	got, err := store.LoadDerivedMemories(ctx, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("append-only unavailable transition should retain both revisions: %+v", got)
	}
	erase, err := store.ApplyDerivedMemorySourceInvalidation(ctx, "workspace-a", source, memory.SourceInvalidationErase, time.Time{})
	if err != nil {
		t.Fatalf("erase source lineage: %v", err)
	}
	if len(erase.EraseIDs) != 2 {
		t.Fatalf("erase closure should include both revisions: %+v", erase)
	}
	got, err = store.LoadDerivedMemories(ctx, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("erased source content remains in derived memory: %+v", got)
	}
}

func TestDerivedMemorySourceObservedAtMustMatchAuthoritativeTimestamp(t *testing.T) {
	ctx := context.Background()
	store := openArtifactTestStore(t)
	now := time.Date(2026, 12, 24, 9, 30, 0, 123000000, time.UTC)
	if err := store.JobStart("job-observed-at", "task", "workspace-observed-at", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-observed-at", SessionID: "job-observed-at:session", Seq: 0,
		Kind: "user", Time: now, Payload: `{"text":"timestamp provenance"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "workspace-observed-at", RefID: "artifact-observed-at",
		SourcePath: "out/result.txt", FileName: "result.txt",
		CapturedAt: now, Reader: strings.NewReader("artifact timestamp provenance"), MaxBytes: 1024,
	}); err != nil {
		t.Fatal(err)
	}

	for _, source := range []memory.MemorySourceRef{
		{WorkspaceID: "workspace-observed-at", Kind: memory.MemorySourceSessionEvent, ID: "event-observed-at", ObservedAt: now.Add(time.Second)},
		{WorkspaceID: "workspace-observed-at", Kind: memory.MemorySourceArtifact, ID: "artifact-observed-at", ObservedAt: now.Add(time.Second)},
	} {
		item := memory.DerivedMemory{
			ID: string(source.Kind) + "-wrong-time", WorkspaceID: "workspace-observed-at",
			Kind: memory.MemoryKindFact, Content: "must not accept fabricated source time",
			Sources: []memory.MemorySourceRef{source}, Revision: 1,
			Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.SaveDerivedMemory(ctx, item); err == nil || !strings.Contains(err.Error(), "observedAt does not match authoritative source timestamp") {
			t.Fatalf("expected authoritative timestamp mismatch for %s, got %v", source.Kind, err)
		}
		got, err := store.LoadDerivedMemories(ctx, "workspace-observed-at")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("rejected %s source timestamp must not persist memory: %+v", source.Kind, got)
		}
	}

	for _, source := range []memory.MemorySourceRef{
		{WorkspaceID: "workspace-observed-at", Kind: memory.MemorySourceSessionEvent, ID: "event-observed-at", ObservedAt: now},
		{WorkspaceID: "workspace-observed-at", Kind: memory.MemorySourceArtifact, ID: "artifact-observed-at", ObservedAt: now},
	} {
		item := memory.DerivedMemory{
			ID: string(source.Kind) + "-correct-time", WorkspaceID: "workspace-observed-at",
			Kind: memory.MemoryKindFact, Content: "authoritative source timestamp",
			Sources: []memory.MemorySourceRef{source}, Revision: 1,
			Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.SaveDerivedMemory(ctx, item); err != nil {
			t.Fatalf("correct %s source timestamp should save: %v", source.Kind, err)
		}
	}
	got, err := store.LoadDerivedMemories(ctx, "workspace-observed-at")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected both correctly-provenanced memories, got %+v", got)
	}
}

func TestDerivedMemoryInvalidationSurvivesReopenAndErasure(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "derived-memory-reopen-invalidation.db")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.JobStart("job-reopen", "task", "workspace-reopen", "/workspace/reopen"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-reopen", SessionID: "job-reopen:session", Seq: 0,
		Kind: "user", Time: now, Payload: `{"text":"reopen invalidation source"}`,
	}); err != nil {
		t.Fatal(err)
	}
	item := memory.DerivedMemory{
		ID: "memory-reopen", WorkspaceID: "workspace-reopen",
		Kind: memory.MemoryKindDecision, Content: "reopen invalidation source",
		Sources: []memory.MemorySourceRef{{
			WorkspaceID: "workspace-reopen", Kind: memory.MemorySourceSessionEvent,
			ID: "event-reopen", ObservedAt: now,
		}},
		Revision: 1, Status: memory.DerivedMemoryActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveDerivedMemory(ctx, item); err != nil {
		t.Fatal(err)
	}
	source := []memory.MemorySourceRef{{
		WorkspaceID: "workspace-reopen", Kind: memory.MemorySourceSessionEvent, ID: "event-reopen",
	}}
	plan, err := store.ApplyDerivedMemorySourceInvalidation(
		ctx, "workspace-reopen", source, memory.SourceInvalidationUnavailable, now.Add(time.Minute),
	)
	if err != nil {
		t.Fatalf("mark source unavailable: %v", err)
	}
	if len(plan.Successors) != 1 || plan.Successors[0].Status != memory.DerivedMemoryProvenanceIncomplete {
		t.Fatalf("unexpected unavailable successor: %+v", plan)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadDerivedMemories(ctx, "workspace-reopen")
	if err != nil {
		t.Fatalf("load after unavailable-state reopen: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected original and incomplete successor after reopen, got %+v", got)
	}
	var incomplete int
	for _, record := range got {
		if record.Status == memory.DerivedMemoryProvenanceIncomplete {
			incomplete++
			if len(record.SupersedesIDs) != 1 || record.SupersedesIDs[0] != "memory-reopen" {
				t.Fatalf("incomplete successor lost lineage after reopen: %+v", record)
			}
		}
	}
	if incomplete != 1 {
		t.Fatalf("expected one provenance-incomplete successor, got %d: %+v", incomplete, got)
	}

	erase, err := store.ApplyDerivedMemorySourceInvalidation(
		ctx, "workspace-reopen", source, memory.SourceInvalidationErase, time.Time{},
	)
	if err != nil {
		t.Fatalf("erase source lineage after reopen: %v", err)
	}
	if len(erase.EraseIDs) != 2 {
		t.Fatalf("erasure closure after reopen should include both revisions: %+v", erase)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, err = store.LoadDerivedMemories(ctx, "workspace-reopen")
	if err != nil {
		t.Fatalf("load after erasure reopen: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("erased derived content reappeared after reopen: %+v", got)
	}
}

func TestSaveDerivedMemoryExtendsOnlyCurrentLineageHeads(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "derived-memory-lineage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if err := store.JobStart("job-lineage", "task", "workspace-lineage", "/workspace"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-lineage", SessionID: "job-lineage:session", Seq: 0,
		Kind: "user", Time: now, Payload: `{"text":"lineage source"}`,
	}); err != nil {
		t.Fatal(err)
	}
	source := []memory.MemorySourceRef{{
		WorkspaceID: "workspace-lineage", Kind: memory.MemorySourceSessionEvent,
		ID: "event-lineage", ObservedAt: now,
	}}
	record := func(id string, revision int, parents ...string) memory.DerivedMemory {
		return memory.DerivedMemory{
			ID: id, WorkspaceID: "workspace-lineage", Kind: memory.MemoryKindDecision,
			Content: "one evolving decision", Sources: source, SupersedesIDs: parents,
			Revision: revision, Status: memory.DerivedMemoryActive,
			CreatedAt: now, UpdatedAt: now.Add(time.Duration(revision) * time.Minute),
		}
	}

	if err := store.SaveDerivedMemory(ctx, record("memory-root-invalid", 2)); err == nil ||
		!strings.Contains(err.Error(), "root derived memory revision must be 1") {
		t.Fatalf("expected invalid root revision rejection, got %v", err)
	}
	if err := store.SaveDerivedMemory(ctx, record("memory-v1", 1)); err != nil {
		t.Fatalf("save initial memory: %v", err)
	}
	if err := store.SaveDerivedMemory(ctx, record("memory-v2", 2, "memory-v1")); err != nil {
		t.Fatalf("save first successor: %v", err)
	}
	if err := store.SaveDerivedMemory(ctx, record("memory-branch", 2, "memory-v1")); err == nil ||
		!strings.Contains(err.Error(), "not a current lineage head") {
		t.Fatalf("expected superseded parent rejection, got %v", err)
	}
	if err := store.SaveDerivedMemory(ctx, record("memory-wrong-revision", 4, "memory-v2")); err == nil ||
		!strings.Contains(err.Error(), "must follow parent revision") {
		t.Fatalf("expected non-monotonic revision rejection, got %v", err)
	}
	if err := store.SaveDerivedMemory(ctx, record("memory-v3", 3, "memory-v2")); err != nil {
		t.Fatalf("save current-head successor: %v", err)
	}

	got, err := store.LoadDerivedMemories(ctx, "workspace-lineage")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("rejected lineage writes must not persist; got %d records: %+v", len(got), got)
	}
}


func TestDeleteArtifactRefErasesDerivedLineageAtomically(t *testing.T) {
	ctx := context.Background()
	store := openArtifactTestStore(t)
	now := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	ref, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: "workspace-artifact-erasure", RefID: "artifact-source",
		SourcePath: "notes/decision.txt", FileName: "decision.txt",
		CapturedAt: now, Reader: strings.NewReader("source content"), MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("capture artifact: %v", err)
	}
	source := []memory.MemorySourceRef{{
		WorkspaceID: ref.WorkspaceID, Kind: memory.MemorySourceArtifact,
		ID: ref.ID, ObservedAt: now,
	}}
	root := memory.DerivedMemory{
		ID: "artifact-memory-v1", WorkspaceID: ref.WorkspaceID,
		Kind: memory.MemoryKindDecision, Content: "derived from artifact",
		Sources: source, Revision: 1, Status: memory.DerivedMemoryActive,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.SaveDerivedMemory(ctx, root); err != nil {
		t.Fatalf("save root derived memory: %v", err)
	}
	successor := root
	successor.ID = "artifact-memory-v2"
	successor.SupersedesIDs = []string{root.ID}
	successor.Revision = 2
	successor.UpdatedAt = now.Add(time.Minute)
	if err := store.SaveDerivedMemory(ctx, successor); err != nil {
		t.Fatalf("save derived-memory successor: %v", err)
	}

	if _, err := store.DB.Exec(`CREATE TRIGGER reject_artifact_ref_delete
		BEFORE DELETE ON artifact_refs BEGIN
			SELECT RAISE(ABORT, 'injected artifact deletion failure');
		END`); err != nil {
		t.Fatalf("create deletion failure trigger: %v", err)
	}
	if deleted, err := store.DeleteArtifactRef(ctx, ref.WorkspaceID, ref.ID); err == nil || deleted {
		t.Fatalf("expected artifact deletion failure, deleted=%v err=%v", deleted, err)
	}
	records, err := store.LoadDerivedMemories(ctx, ref.WorkspaceID)
	if err != nil {
		t.Fatalf("load memories after rolled-back deletion: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("failed artifact deletion must roll back derived erasure, got %+v", records)
	}
	var refs int
	if err := store.DB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=? AND id=?", ref.WorkspaceID, ref.ID,
	).Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if refs != 1 {
		t.Fatalf("failed artifact deletion removed its source ref: count=%d", refs)
	}

	if _, err := store.DB.Exec("DROP TRIGGER reject_artifact_ref_delete"); err != nil {
		t.Fatalf("drop deletion failure trigger: %v", err)
	}
	deleted, err := store.DeleteArtifactRef(ctx, ref.WorkspaceID, ref.ID)
	if err != nil || !deleted {
		t.Fatalf("delete artifact and derived lineage: deleted=%v err=%v", deleted, err)
	}
	records, err = store.LoadDerivedMemories(ctx, ref.WorkspaceID)
	if err != nil {
		t.Fatalf("load memories after successful erasure: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("artifact source erasure left derived lineage behind: %+v", records)
	}
}
