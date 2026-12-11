package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/orchestrate/worker"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// TestWorkerProcessHelper runs the real queue Worker in a subprocess. The
// callback either pauses immediately after the durable claim, or enters the
// real App.RunReservedTask path and blocks inside its model call.
func TestWorkerProcessHelper(t *testing.T) {
	mode := os.Getenv("LOOM_WORKER_PROCESS_HELPER")
	if mode == "" {
		return
	}
	dbPath := os.Getenv("LOOM_WORKER_PROCESS_DB")
	workspace := os.Getenv("LOOM_WORKER_PROCESS_WORKSPACE")
	ready := os.Getenv("LOOM_WORKER_PROCESS_READY")

	store, err := sqlite.Open(dbPath)
	if err != nil {
		os.Exit(20)
	}
	defer store.Close()

	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		os.Exit(21)
	}
	app := &App{
		WorkspaceID:   "workspace-worker-process",
		WorkspacePath: workspace,
		Store:         store,
		JobLock:       lock,
		Classify:      &intent.Classifier{Rules: []intent.Rule{{Keywords: []string{"cross-process-direct"}, Tier: intent.Tier0Direct}}},
	}
	if mode == "running" {
		endpoint := os.Getenv("LOOM_WORKER_PROCESS_ENDPOINT")
		chat := func(ctx context.Context, _, model string, _ api.Request) (*api.Response, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
			if err != nil {
				return nil, err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			var result struct {
				Content string `json:"content"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				return nil, err
			}
			return &api.Response{Content: result.Content, Model: model}, nil
		}
		llm := router.New()
		if err := llm.Apply(router.Config{
			Providers: map[string]router.ChatFunc{"worker-test": chat},
			Keys:      map[string][]keypool.KeyEntry{"worker-test": {{ID: "worker-test-key", Value: "worker-test-key"}}},
			Models:    map[string]router.ModelSpec{"default": {Provider: "worker-test", Name: "worker-test-model"}},
			Prices:    map[string]router.Price{"default": {}},
			Routes:    map[string][]string{"default": {"default"}},
		}); err != nil {
			os.Exit(22)
		}
		app.Router = llm
	}

	w := &worker.Worker{
		Store:        store,
		WorkspaceID:  "workspace-worker-process",
		Concurrency:  1,
		PollInterval: 2 * time.Millisecond,
		RunJob: func(ctx context.Context, job sqlite.QueuedJob) error {
			if mode == "claimed" {
				if err := os.WriteFile(ready, []byte("claimed"), 0o600); err != nil {
					return err
				}
				select {}
			}
			if err := os.WriteFile(ready, []byte("running-entry"), 0o600); err != nil {
				return err
			}
			_, err := app.RunReservedTask(ctx, job.ID, job.AgentName, job.Task)
			return err
		},
	}
	_ = w.Run(context.Background())
	os.Exit(23)
}

func startWorkerProcess(t *testing.T, dbPath, workspace, mode, ready, endpoint string) (*exec.Cmd, <-chan error, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerProcessHelper$")
	cmd.Env = append(os.Environ(),
		"LOOM_WORKER_PROCESS_HELPER="+mode,
		"LOOM_WORKER_PROCESS_DB="+dbPath,
		"LOOM_WORKER_PROCESS_WORKSPACE="+workspace,
		"LOOM_WORKER_PROCESS_READY="+ready,
		"LOOM_WORKER_PROCESS_ENDPOINT="+endpoint,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start Worker subprocess: %v", err)
	}
	waited := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		waited <- cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		select {
		case <-done:
		default:
			_ = cmd.Process.Kill()
			<-done
		}
	})
	return cmd, waited, done
}

func waitForWorkerMarker(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Worker subprocess did not create marker %q", path)
}

func TestWorkerClaimedJobCanBeRecoveredAfterProcessExit(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loom.db")
	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const jobID = "worker-claimed-process-crash"
	if err := store.ReserveJob(jobID, "cross-process-direct claimed crash", "workspace-worker-process", workspace); err != nil {
		t.Fatal(err)
	}

	ready := filepath.Join(dir, "claimed")
	cmd, waited, _ := startWorkerProcess(t, dbPath, workspace, "claimed", ready, "")
	waitForWorkerMarker(t, ready)
	status, err := store.JobStatus(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "claimed" {
		t.Fatalf("Job status before Worker process exit = %q, want claimed", status)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-waited; err == nil {
		t.Fatal("expected Worker process to be killed")
	}

	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store, JobLock: lock, WorkspaceID: "workspace-worker-process", WorkspacePath: workspace}
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("expected Resume to stop after recovery because replay dependencies are not configured")
	}
	status, err = store.JobStatus(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("Resume did not recover the claimed Job after Worker exit: status=%q", status)
	}
}

func TestWorkerRunReservedTaskHoldsCrossProcessLockUntilProcessExit(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loom.db")
	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const jobID = "worker-running-process-crash"
	if err := store.ReserveJob(jobID, "cross-process-direct running crash", "workspace-worker-process", workspace); err != nil {
		t.Fatal(err)
	}

	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRequest) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		select {
		case <-r.Context().Done():
		case <-releaseRequest:
		}
	}))
	defer func() {
		release()
		server.CloseClientConnections()
		server.Close()
	}()

	ready := filepath.Join(dir, "running")
	cmd, waited, _ := startWorkerProcess(t, dbPath, workspace, "running", ready, server.URL)
	waitForWorkerMarker(t, ready)
	select {
	case <-requestStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("RunReservedTask did not reach the model provider")
	}
	status, err := store.JobStatus(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("Job status while model call is blocked = %q, want running", status)
	}

	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store, JobLock: lock, WorkspaceID: "workspace-worker-process", WorkspacePath: workspace}
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("Resume must not recover a running Job while the Worker process owns its execution lock")
	}
	status, err = store.JobStatus(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("rejected Resume changed Job status to %q", status)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-waited; err == nil {
		t.Fatal("expected Worker process to be killed")
	}
	release()
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("expected Resume to stop after recovery because replay dependencies are not configured")
	}
	status, err = store.JobStatus(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("Resume did not recover the running Job after Worker exit: status=%q", status)
	}
}
