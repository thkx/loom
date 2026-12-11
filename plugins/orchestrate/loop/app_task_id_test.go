package loop

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestRunTaskWithIDValidatesCallerReservedIdentity(t *testing.T) {
	app := &App{}
	if _, err := app.RunTaskWithID(context.Background(), "", "coder", "do work"); err == nil {
		t.Fatal("expected missing Job ID to be rejected")
	}
	if _, err := app.RunTaskWithID(context.Background(), "job-1", "coder", "  "); err == nil {
		t.Fatal("expected empty task to be rejected")
	}
}

func TestRunDirectWithIDPersistsDurableJobLifecycle(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	modelRouter := router.New()
	if err := modelRouter.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(context.Context, string, string, api.Request) (*api.Response, error) {
				return &api.Response{Content: "direct answer", Model: "test-model"}, nil
			},
		},
		Keys:   map[string][]keypool.KeyEntry{"test": {{ID: "key-1", Value: "secret"}}},
		Models: map[string]router.ModelSpec{"test-model": {Provider: "test", Name: "test-model"}},
		Routes: map[string][]string{"default": {"test-model"}},
	}); err != nil {
		t.Fatal(err)
	}

	app := &App{
		Store:         store,
		Router:        modelRouter,
		WorkspaceID:   "workspace-1",
		WorkspacePath: t.TempDir(),
		EventLog:      store,
	}
	const jobID = "reserved-job-id"
	got, err := app.runDirectWithID(context.Background(), jobID, "answer this", nil)
	if err != nil {
		t.Fatalf("runDirectWithID: %v", err)
	}
	if got != "direct answer" {
		t.Fatalf("result = %q, want direct answer", got)
	}

	status, result, errMsg, err := store.JobResult(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "done" || errMsg != "" {
		t.Fatalf("unexpected terminal Job state: status=%q error=%q", status, errMsg)
	}
	var persisted string
	if err := json.Unmarshal(result, &persisted); err != nil {
		t.Fatalf("decode durable result: %v", err)
	}
	if persisted != "direct answer" {
		t.Fatalf("durable result = %q", persisted)
	}
	agent, err := store.JobAgent(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if agent != "direct" {
		t.Fatalf("persisted Agent identity = %q, want direct", agent)
	}
	var modelCallEvents int
	if err := store.DB.QueryRow(
		"SELECT COUNT(*) FROM session_events WHERE session_id=? AND kind=?",
		jobID, string(api.EventModelCall),
	).Scan(&modelCallEvents); err != nil {
		t.Fatal(err)
	}
	if modelCallEvents != 1 {
		t.Fatalf("persisted model-call events = %d, want 1", modelCallEvents)
	}
}
