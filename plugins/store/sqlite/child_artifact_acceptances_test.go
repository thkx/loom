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

func TestFindChildArtifactAcceptanceConflictsIsReadOnlyAndWorkspaceScoped(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "acceptance-audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, item := range []struct{ id, workspace string }{
		{"parent-a", "workspace-a"},
		{"parent-b", "workspace-b"},
	} {
		if err := store.JobStart(item.id, "parent task", item.workspace, "/workspace/"+item.id); err != nil {
			t.Fatal(err)
		}
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
		{ID: "task-a", Agent: "worker", Objective: "deliver A"},
		{ID: "task-b", Agent: "worker", Objective: "deliver B"},
	}}
	if _, err := store.CreateDelegationPlan("parent-a", "call-a", plan, map[string]string{
		"task-a": "child-a", "task-b": "child-b",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent-a", "call-a", "task-a"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.EnsureDelegatedJob("parent-a", "call-a", "task-b"); err != nil {
		t.Fatal(err)
	}

	const digest = "0123456789012345678901234567890123456789012345678901234567890123"
	for _, row := range []struct {
		toolCall, task, child, ref, workspace string
	}{
		{"call-a", "task-a", "child-a", "artifact-a", "workspace-a"},
		{"call-a", "task-b", "child-b", "artifact-b", "workspace-a"},
	} {
		_, err := store.DB.Exec(`INSERT INTO child_artifact_acceptances(
			workspace_id,parent_job,tool_call_id,task_id,child_job,artifact_ref,
			artifact_sha256,target_name,size,status,created_at,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,'accepted',1,1)`,
			row.workspace, "parent-a", row.toolCall, row.task, row.child, row.ref,
			digest, "shared.txt", 10)
		if err != nil {
			t.Fatalf("insert historical duplicate acceptance %s: %v", row.ref, err)
		}
	}

	conflicts, err := store.FindChildArtifactAcceptanceConflicts(context.Background(), "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0].ParentJobID != "parent-a" ||
		conflicts[0].TargetName != "shared.txt" || len(conflicts[0].Acceptances) != 2 {
		t.Fatalf("workspace A conflict report = %+v", conflicts)
	}
	if conflicts[0].Acceptances[0].ArtifactRefID != "artifact-a" ||
		conflicts[0].Acceptances[1].ArtifactRefID != "artifact-b" {
		t.Fatalf("conflict records are not deterministic: %+v", conflicts[0].Acceptances)
	}
	other, err := store.FindChildArtifactAcceptanceConflicts(context.Background(), "workspace-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("workspace B received workspace A conflicts: %+v", other)
	}
	var rows int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM child_artifact_acceptances WHERE workspace_id='workspace-a'").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("audit mutated acceptance ledger: rows=%d, want 2", rows)
	}
	if _, err := store.FindChildArtifactAcceptanceConflicts(context.Background(), " "); err == nil {
		t.Fatal("empty workspace ID should be rejected")
	}
}
