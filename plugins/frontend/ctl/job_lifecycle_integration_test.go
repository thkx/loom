package ctl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/orchestrate/worker"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestSubmittedJobRunsThroughWorkerAndAppearsInHistory(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const workspaceID = "workspace-e2e"
	workspacePath := t.TempDir()
	modelRouter := router.New()
	if err := modelRouter.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(context.Context, string, string, api.Request) (*api.Response, error) {
				return &api.Response{
					Content: "completed by worker",
					Model:   "test-model",
					Usage:   api.Usage{Prompt: 7, Completion: 3, TokenUsageAvailable: true},
				}, nil
			},
		},
		Keys:   map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "not-a-real-secret"}}},
		Models: map[string]router.ModelSpec{"test-model": {Provider: "test", Name: "test-model"}},
		Routes: map[string][]string{"default": {"test-model"}},
	}); err != nil {
		t.Fatal(err)
	}

	app := &loop.App{
		Store: store, EventLog: store, Router: modelRouter,
		WorkspaceID: workspaceID, WorkspacePath: workspacePath,
		Classify: &intent.Classifier{Rules: []intent.Rule{{
			Tier: intent.Tier0Direct, Keywords: []string{"answer this"},
		}}},
	}
	submission := &SubmissionServer{
		Queue: store, History: store,
		WorkspaceID: workspaceID, WorkspacePath: workspacePath,
	}
	request := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(`{"task":"answer this integration task"}`))
	response := httptest.NewRecorder()
	submission.handleSubmit(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("submission status=%d body=%s", response.Code, response.Body.String())
	}
	var accepted submitJobResponse
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.ID == "" || accepted.Status != "queued" {
		t.Fatalf("unexpected accepted response: %+v", accepted)
	}

	ctx, cancel := context.WithCancel(context.Background())
	workerDone := make(chan error, 1)
	w := &worker.Worker{
		Store: store, WorkspaceID: workspaceID, Concurrency: 1, BatchSize: 1, PollInterval: time.Millisecond,
		RunJob: func(jobCtx context.Context, job sqlite.QueuedJob) error {
			if job.ID != accepted.ID || job.WorkspaceID != workspaceID || job.WorkspacePath != workspacePath {
				t.Errorf("worker received unexpected durable Job: %+v", job)
				return context.Canceled
			}
			_, err := app.RunReservedTask(jobCtx, job.ID, job.AgentName, job.Task)
			return err
		},
	}
	go func() { workerDone <- w.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	var status string
	var result []byte
	for time.Now().Before(deadline) {
		status, result, _, err = store.JobResult(accepted.ID)
		if err == nil && status == "done" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-workerDone; err != context.Canceled {
		t.Fatalf("worker shutdown error=%v, want context.Canceled", err)
	}
	if status != "done" {
		t.Fatalf("Job status=%q, want done", status)
	}
	var persisted string
	if err := json.Unmarshal(result, &persisted); err != nil {
		t.Fatalf("decode persisted result: %v", err)
	}
	if persisted != "completed by worker" {
		t.Fatalf("persisted result=%q", persisted)
	}

	historyResponse := httptest.NewRecorder()
	submission.handleJobs(historyResponse, httptest.NewRequest(http.MethodGet, "/jobs", nil))
	if historyResponse.Code != http.StatusOK {
		t.Fatalf("history status=%d body=%s", historyResponse.Code, historyResponse.Body.String())
	}
	var history struct {
		Jobs []sqlite.JobSummary `json:"jobs"`
	}
	if err := json.Unmarshal(historyResponse.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if len(history.Jobs) != 1 || history.Jobs[0].ID != accepted.ID || history.Jobs[0].Status != "done" {
		t.Fatalf("history did not reflect completed Job: %+v", history.Jobs)
	}

	var modelCalls int
	if err := store.DB.QueryRow(
		"SELECT COUNT(*) FROM session_events WHERE session_id=? AND kind=?",
		accepted.ID, string(api.EventModelCall),
	).Scan(&modelCalls); err != nil {
		t.Fatal(err)
	}
	if modelCalls != 1 {
		t.Fatalf("model-call event count=%d, want exactly 1", modelCalls)
	}
}
