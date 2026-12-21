package sqlite

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestBeginChildArtifactAcceptanceResolvesPersistedTaskAndIsIdempotent(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "parent task", "workspace", "/workspace/parent"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{ID: "deliver", Agent: "worker", Objective: "deliver"}}}
	if _, err := store.CreateDelegationPlan("parent", "call-round-2", plan, map[string]string{"deliver": "child"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent", "call-round-2", "deliver"); err != nil {
		t.Fatal(err)
	}
	sha := "0123456789012345678901234567890123456789012345678901234567890123"
	first, created, err := store.BeginChildArtifactAcceptance(context.Background(), "workspace", "parent", "child", "ref", sha, "result.txt", 12)
	if err != nil {
		t.Fatal(err)
	}
	if !created || first.ToolCallID != "call-round-2" || first.TaskID != "deliver" || first.Status != "publishing" {
		t.Fatalf("first acceptance = %+v created=%v", first, created)
	}
	second, created, err := store.BeginChildArtifactAcceptance(context.Background(), "workspace", "parent", "child", "ref", sha, "result.txt", 12)
	if err != nil {
		t.Fatal(err)
	}
	if created || second.ToolCallID != first.ToolCallID || second.TaskID != first.TaskID || second.Status != "publishing" {
		t.Fatalf("idempotent acceptance = %+v created=%v", second, created)
	}
	if err := store.SetChildArtifactAcceptanceStatus(context.Background(), first, "accepted"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetChildArtifactAcceptanceStatus(context.Background(), first, "accepted"); err != nil {
		t.Fatalf("repeated completion should be idempotent: %v", err)
	}
	third, created, err := store.BeginChildArtifactAcceptance(context.Background(), "workspace", "parent", "child", "ref", sha, "result.txt", 12)
	if err != nil || created || third.Status != "accepted" {
		t.Fatalf("accepted retry = %+v created=%v err=%v", third, created, err)
	}
	if _, _, err := store.BeginChildArtifactAcceptance(context.Background(), "wrong-workspace", "parent", "child", "ref", sha, "result.txt", 12); err == nil {
		t.Fatal("cross-workspace Child was accepted")
	}
	if _, _, err := store.BeginChildArtifactAcceptance(context.Background(), "workspace", "parent", "child", "ref", "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", "result.txt", 12); err == nil {
		t.Fatal("same acceptance identity accepted different content digest")
	}
}

func TestChildArtifactAcceptanceStatusCannotMoveBetweenTerminalStates(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance-terminal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "parent task", "workspace", "/workspace/parent"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{ID: "task", Agent: "worker", Objective: "work"}}}
	if _, err := store.CreateDelegationPlan("parent", "call", plan, map[string]string{"task": "child"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent", "call", "task"); err != nil {
		t.Fatal(err)
	}
	a, _, err := store.BeginChildArtifactAcceptance(context.Background(), "workspace", "parent", "child", "ref", "0123456789012345678901234567890123456789012345678901234567890123", "result.txt", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetChildArtifactAcceptanceStatus(context.Background(), a, "conflict"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetChildArtifactAcceptanceStatus(context.Background(), a, "accepted"); err == nil {
		t.Fatal("conflict state was changed to accepted")
	}
}

func TestBeginChildArtifactAcceptanceConcurrentCallsShareOneDurableIdentity(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance-concurrent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent", "parent task", "workspace", "/workspace/parent"); err != nil {
		t.Fatal(err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "deliver", Agent: "worker", Objective: "deliver",
	}}}
	if _, err := store.CreateDelegationPlan("parent", "call", plan, map[string]string{"deliver": "child"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent", "call", "deliver"); err != nil {
		t.Fatal(err)
	}

	type result struct {
		acceptance ChildArtifactAcceptance
		created    bool
		err        error
	}
	const workers = 12
	start := make(chan struct{})
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			a, created, err := store.BeginChildArtifactAcceptance(
				context.Background(), "workspace", "parent", "child", "ref",
				"0123456789012345678901234567890123456789012345678901234567890123",
				"result.txt", 12,
			)
			results <- result{acceptance: a, created: created, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	createdCount := 0
	for got := range results {
		if got.err != nil {
			t.Fatalf("concurrent BeginChildArtifactAcceptance: %v", got.err)
		}
		if got.created {
			createdCount++
		}
		if got.acceptance.Status != "publishing" ||
			got.acceptance.ToolCallID != "call" ||
			got.acceptance.TaskID != "deliver" {
			t.Fatalf("concurrent acceptance identity = %+v", got.acceptance)
		}
	}
	if createdCount != 1 {
		t.Fatalf("durable acceptance rows created = %d, want exactly one", createdCount)
	}
	var rows int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM child_artifact_acceptances").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("persisted acceptance rows = %d, want 1", rows)
	}
}
