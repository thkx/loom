package loop

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/intent"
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
				return &api.Response{Content: "direct answer", Model: "test-model", Usage: api.Usage{Prompt: 10, Completion: 2, TokenUsageAvailable: true}}, nil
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
	var payload []byte
	if err := store.DB.QueryRow(
		"SELECT payload FROM session_events WHERE session_id=? AND kind=?",
		jobID, string(api.EventModelCall),
	).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Response api.Response `json:"response"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		t.Fatal(err)
	}
	if event.Response.Usage.Prompt != 10 || event.Response.Usage.Completion != 2 || !event.Response.Usage.TokenUsageAvailable {
		t.Fatalf("direct model usage not persisted: %+v", event.Response.Usage)
	}
}

func TestRunReservedTaskCompletesExistingQueuedJobWithoutReinserting(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	modelRouter := router.New()
	if err := modelRouter.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(context.Context, string, string, api.Request) (*api.Response, error) {
				return &api.Response{Content: "reserved answer", Model: "test-model"}, nil
			},
		},
		Keys:   map[string][]keypool.KeyEntry{"test": {{ID: "key-1", Value: "secret"}}},
		Models: map[string]router.ModelSpec{"test-model": {Provider: "test", Name: "test-model"}},
		Routes: map[string][]string{"default": {"test-model"}},
	}); err != nil {
		t.Fatal(err)
	}

	const jobID = "queued-direct-job"
	if err := store.ReserveJob(jobID, "answer this", "workspace-1", t.TempDir()); err != nil {
		t.Fatalf("reserve Job: %v", err)
	}
	if claimed, err := store.ClaimQueuedJob(jobID); err != nil || !claimed {
		t.Fatalf("claim reserved Job = %v, %v", claimed, err)
	}

	app := &App{Store: store, Router: modelRouter, EventLog: store, Classify: &intent.Classifier{Rules: []intent.Rule{{Tier: intent.Tier0Direct, Keywords: []string{"answer this"}}}}}
	got, err := app.RunReservedTask(context.Background(), jobID, "general", "answer this")
	if err != nil {
		t.Fatalf("RunReservedTask: %v", err)
	}
	if got != "reserved answer" {
		t.Fatalf("result = %q, want reserved answer", got)
	}
	status, result, errMsg, err := store.JobResult(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "done" || errMsg != "" {
		t.Fatalf("Job terminal state = %q, error %q", status, errMsg)
	}
	var persisted string
	if err := json.Unmarshal(result, &persisted); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if persisted != "reserved answer" {
		t.Fatalf("persisted result = %q", persisted)
	}
	var count int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id=?", jobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("Job rows for reserved ID = %d, want exactly 1", count)
	}
}

func TestRunReservedTaskAcquiresLockBeforeStartingClaimedJob(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJob("locked-claim", "task", "", ""); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJob("locked-claim"); err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	lock := &countingLock{allow: false}
	app := &App{Store: store, JobLock: lock}
	if _, err := app.RunReservedTask(context.Background(), "locked-claim", "general", "task"); err == nil {
		t.Fatal("expected execution lock contention to reject reserved Job")
	}
	status, _, _, err := store.JobResult("locked-claim")
	if err != nil {
		t.Fatal(err)
	}
	if status != "claimed" {
		t.Fatalf("Job status after lock rejection = %q, want claimed", status)
	}
	if lock.acquireCalls != 1 {
		t.Fatalf("lock acquire calls = %d, want 1 before execution start", lock.acquireCalls)
	}
}

// TestRunDirectWithIDDoesNotAcceptResponseAfterCancellation verifies that a
// provider response completed concurrently with cancellation is logged, but
// cannot be accepted as a successful Job result.
func TestRunDirectWithIDDoesNotAcceptResponseAfterCancellation(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	modelRouter := router.New()
	if err := modelRouter.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(context.Context, string, string, api.Request) (*api.Response, error) {
				cancel()
				return &api.Response{Content: "late answer", Model: "test-model"}, nil
			},
		},
		Keys:   map[string][]keypool.KeyEntry{"test": {{ID: "key-1", Value: "secret"}}},
		Models: map[string]router.ModelSpec{"test-model": {Provider: "test", Name: "test-model"}},
		Routes: map[string][]string{"default": {"test-model"}},
	}); err != nil {
		t.Fatal(err)
	}

	const jobID = "cancelled-direct-job"
	app := &App{Store: store, Router: modelRouter, EventLog: store}
	if got, err := app.runDirectWithID(ctx, jobID, "answer this", nil); !errors.Is(err, context.Canceled) || got != "" {
		t.Fatalf("runDirectWithID = (%q, %v), want empty result and context.Canceled", got, err)
	}

	status, result, errMsg, err := store.JobResult(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || (len(result) != 0 && string(result) != "null") || errMsg == "" {
		t.Fatalf("unexpected cancelled Job state: status=%q result=%s error=%q", status, result, errMsg)
	}
	var modelCalls int
	if err := store.DB.QueryRow(
		"SELECT COUNT(*) FROM session_events WHERE session_id=? AND kind=?",
		jobID, string(api.EventModelCall),
	).Scan(&modelCalls); err != nil {
		t.Fatal(err)
	}
	if modelCalls != 1 {
		t.Fatalf("completed provider response should remain logged, got %d model-call events", modelCalls)
	}
	var payload string
	if err := store.DB.QueryRow(
		"SELECT payload FROM session_events WHERE session_id=? AND kind=? ORDER BY seq DESC LIMIT 1",
		jobID, string(api.EventModelCall),
	).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var modelEvent struct {
		Accepted *bool `json:"accepted"`
	}
	if err := json.Unmarshal([]byte(payload), &modelEvent); err != nil {
		t.Fatal(err)
	}
	if modelEvent.Accepted == nil || *modelEvent.Accepted {
		t.Fatal("direct response returned after cancellation must be persisted as unaccepted")
	}
}

// TestRunTaskDoesNotCreateJobWhenClassificationReturnsAfterCancellation
// verifies cancellation is checked before any execution path starts or creates
// its durable Job row.
func TestRunTaskDoesNotCreateJobWhenClassificationReturnsAfterCancellation(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	app := &App{
		Store: store,
		Classify: &intent.Classifier{FallbackCall: func(context.Context, api.Request) (*api.Response, error) {
			cancel()
			return &api.Response{Content: "direct"}, nil
		}},
	}
	const jobID = "cancelled-during-classification"
	if got, err := app.RunTaskWithID(ctx, jobID, "general", "a task requiring fallback classification"); !errors.Is(err, context.Canceled) || got != "" {
		t.Fatalf("RunTaskWithID = (%q, %v), want empty result and context.Canceled", got, err)
	}

	var jobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id=?", jobID).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("cancelled classification created %d Job rows, want 0", jobs)
	}
}

// TestRunReservedTaskFinalizesClaimedJobWhenClassificationReturnsAfterCancellation
// protects the queue handoff: once a claimed Job is started, cancellation before
// execution must still persist a terminal cancelled state.
func TestRunReservedTaskFinalizesClaimedJobWhenClassificationReturnsAfterCancellation(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const jobID = "cancelled-reserved-job"
	if err := store.ReserveJob(jobID, "queued task", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJob(jobID); err != nil || !claimed {
		t.Fatalf("claim reserved Job = %v, %v", claimed, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	app := &App{
		Store: store,
		Classify: &intent.Classifier{FallbackCall: func(context.Context, api.Request) (*api.Response, error) {
			cancel()
			return &api.Response{Content: "single_agent"}, nil
		}},
	}
	if got, err := app.RunReservedTask(ctx, jobID, "general", "task requiring fallback classification"); !errors.Is(err, context.Canceled) || got != "" {
		t.Fatalf("RunReservedTask = (%q, %v), want empty result and context.Canceled", got, err)
	}

	status, _, errMsg, err := store.JobResult(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || errMsg == "" {
		t.Fatalf("claimed Job after cancellation: status=%q error=%q, want cancelled with reason", status, errMsg)
	}
}
