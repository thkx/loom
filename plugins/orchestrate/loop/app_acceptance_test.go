package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/exec/local"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/model/openai"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/orchestrate/planner"
	"github.com/thkx/loom/plugins/orchestrate/worker"
	"github.com/thkx/loom/plugins/pack/code"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// TestRunTaskUsesOpenAICompatibleProviderAndRealTools exercises the personal
// execution path end to end: HTTP model request -> tool selection -> real
// workspace file read -> model follow-up -> persisted job and session events.
//
// The HTTP server is deliberately local and deterministic. This validates the
// OpenAI-compatible wire contract without requiring a paid API key or making
// the test suite depend on an external model service.
func TestRunTaskUsesOpenAICompatibleProviderAndRealTools(t *testing.T) {
	root := t.TempDir()
	const fileContent = "Loom acceptance fixture: durable state and replay."
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte(fileContent), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	var mu sync.Mutex
	requestCount := 0
	var handlerErr string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer acceptance-key" {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return
		}
		var req struct {
			Model    string        `json:"model"`
			Messages []api.Message `json:"messages"`
			Tools    []api.ToolDef `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request JSON", http.StatusBadRequest)
			return
		}

		mu.Lock()
		requestCount++
		call := requestCount
		if req.Model != "acceptance-model" {
			handlerErr = "unexpected model: " + req.Model
		}
		mu.Unlock()

		var message api.Message
		finishReason := "stop"
		if call == 1 {
			foundReadFile := false
			for _, tool := range req.Tools {
				if tool.Function.Name == "read_file" {
					foundReadFile = true
					break
				}
			}
			if !foundReadFile {
				mu.Lock()
				handlerErr = "first request did not expose read_file"
				mu.Unlock()
				http.Error(w, "read_file tool missing", http.StatusBadRequest)
				return
			}
			var tc api.ToolCall
			tc.ID = "acceptance-call-1"
			tc.Type = "function"
			tc.Function.Name = "read_file"
			tc.Function.Arguments = `{"path":"notes.txt"}`
			message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{tc}}
			finishReason = "tool_calls"
		} else if call == 2 {
			if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "tool" ||
				!strings.Contains(req.Messages[len(req.Messages)-1].Content, fileContent) {
				mu.Lock()
				handlerErr = "second request did not contain the actual read_file result"
				mu.Unlock()
				http.Error(w, "tool result missing from follow-up", http.StatusBadRequest)
				return
			}
			message = api.Message{Role: "assistant", Content: "已读取 notes.txt：" + fileContent}
		} else {
			mu.Lock()
			handlerErr = "unexpected extra model request"
			mu.Unlock()
			http.Error(w, "unexpected extra request", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": message, "finish_reason": finishReason,
			}},
			"usage": map[string]int{"prompt_tokens": 12, "completion_tokens": 8},
		})
	}))
	defer server.Close()

	provider := openai.New(server.URL)
	provider.Client = server.Client()

	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"acceptance": provider.Chat},
		Keys: map[string][]keypool.KeyEntry{
			"acceptance": {{ID: "acceptance-key", Value: "acceptance-key"}},
		},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "acceptance", Name: "acceptance-model"},
		},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure router: %v", err)
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "acceptance.db"))
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	host := plugin.NewHost()
	host.Register(&code.Pack{Exec: local.New(root), Root: root})
	if err := host.Boot(); err != nil {
		t.Fatalf("boot plugin host: %v", err)
	}
	defer host.Shutdown()

	app := &App{
		WorkspaceID: "workspace-acceptance", WorkspacePath: root,
		Host: host, Router: llm, Store: store,
		Gate: perm.NewGate(perm.PersonalIdentity()),
		Sess: session.NewRegistry(), EventLog: store,
	}
	got, err := app.RunTask(context.Background(), "coder", "Read notes.txt and report its contents.")
	if err != nil {
		t.Fatalf("RunTask failed: %v", err)
	}
	if !strings.Contains(got, fileContent) {
		t.Fatalf("final answer did not reflect the file contents: %q", got)
	}

	mu.Lock()
	calls, serverError := requestCount, handlerErr
	mu.Unlock()
	if serverError != "" {
		t.Fatalf("fake OpenAI server observed invalid interaction: %s", serverError)
	}
	if calls != 2 {
		t.Fatalf("expected exactly two model requests (tool selection and final answer), got %d", calls)
	}

	var jobID, status string
	if err := store.DB.QueryRow(`SELECT id, status FROM jobs ORDER BY created_at DESC LIMIT 1`).Scan(&jobID, &status); err != nil {
		t.Fatalf("load persisted job: %v", err)
	}
	if status != "done" {
		t.Fatalf("expected persisted job status done, got %q", status)
	}

	events, err := store.LoadEvents(jobID)
	if err != nil {
		t.Fatalf("load persisted session events: %v", err)
	}
	var sawInput, sawModel, sawTool bool
	for _, event := range events {
		switch event.Kind {
		case "user_input":
			sawInput = true
		case "model_call":
			sawModel = true
		case "tool_call":
			var payload struct {
				Name     string `json:"name"`
				Result   string `json:"result"`
				Executed bool   `json:"executed"`
			}
			if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
				t.Fatalf("decode tool event: %v", err)
			}
			if payload.Name == "read_file" && payload.Executed &&
				strings.Contains(payload.Result, fileContent) {
				sawTool = true
			}
		}
	}
	if !sawInput || !sawModel || !sawTool {
		t.Fatalf("session log incomplete: user_input=%v model_call=%v successful_read_file=%v events=%+v",
			sawInput, sawModel, sawTool, events)
	}

}

// TestRunDAGPersistsCompletedStepAndSessionLog exercises the dynamic-planning
// path through Planner -> DAG Executor -> AgentRunner -> SQLite. The planner
// response is deterministic and the agent model is stubbed; the first test in
// this file separately covers the OpenAI-compatible HTTP/provider boundary.
func TestRunDAGPersistsCompletedStepAndSessionLog(t *testing.T) {
	root := t.TempDir()
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(_ context.Context, _, model string, _ api.Request) (*api.Response, error) {
				return &api.Response{Content: "DAG step completed", Model: model}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{"test": {{ID: "k1", Value: "test-key"}}},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "test", Name: "test-model"},
		},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure router: %v", err)
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "dag-acceptance.db"))
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	host := plugin.NewHost()
	host.Register(&code.Pack{Exec: local.New(root), Root: root})
	if err := host.Boot(); err != nil {
		t.Fatalf("boot plugin host: %v", err)
	}
	defer host.Shutdown()

	app := &App{
		Host: host, Router: llm, Store: store,
		Gate: perm.NewGate(perm.PersonalIdentity()),
		Sess: session.NewRegistry(), EventLog: store,
		Plan: &planner.Planner{
			Route: "plan", Agents: []string{"coder"},
			Call: func(ctx context.Context, _ api.Request) (*api.Response, error) {
				jobID := api.JobIDFrom(ctx)
				if jobID == "" {
					t.Error("Planner call did not receive its durable Job ID")
				} else if agent, err := store.JobAgent(jobID); err != nil {
					t.Errorf("read Planner Job Agent before first model call: %v", err)
				} else if agent != "planner" {
					t.Errorf("Planner Job Agent before first model call = %q, want planner", agent)
				}
				return &api.Response{Content: "[{\"id\":\"inspect\",\"agent\":\"coder\",\"input\":\"Inspect the acceptance workspace.\",\"depends_on\":[]}]"}, nil
			},
		},
	}

	got, err := app.runDAG(context.Background(), "Execute a one-step acceptance plan.")
	if err != nil {
		t.Fatalf("runDAG failed: %v", err)
	}
	if got != "DAG step completed" {
		t.Fatalf("unexpected DAG result: %q", got)
	}

	var jobID, status string
	if err := store.DB.QueryRow("SELECT id, status FROM jobs ORDER BY created_at DESC LIMIT 1").Scan(&jobID, &status); err != nil {
		t.Fatalf("load persisted job: %v", err)
	}
	if status != "done" {
		t.Fatalf("expected persisted DAG job status done, got %q", status)
	}
	if agent, err := store.JobAgent(jobID); err != nil {
		t.Fatalf("read persisted DAG Planner identity: %v", err)
	} else if agent != "planner" {
		t.Fatalf("persisted DAG Job Agent = %q, want planner", agent)
	}

	steps, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load persisted DAG steps: %v", err)
	}
	step, ok := steps["inspect"]
	if !ok || step.Status != "done" || step.Output != "DAG step completed" {
		t.Fatalf("expected completed inspect step in SQLite, got present=%v row=%+v", ok, step)
	}

	events, err := store.LoadEvents(jobID + ":inspect")
	if err != nil {
		t.Fatalf("load DAG step session events: %v", err)
	}
	var sawInput, sawModel bool
	for _, event := range events {
		switch event.Kind {
		case "user_input":
			sawInput = true
		case "model_call":
			sawModel = true
		}
	}
	if !sawInput || !sawModel {
		t.Fatalf("DAG step session log incomplete: user_input=%v model_call=%v events=%+v",
			sawInput, sawModel, events)
	}
}

// TestResumeContinuesPendingDAGSteps verifies the persisted DAG resume path:
// completed upstream work is reused, only pending work calls the model, and
// the resumed result is written back to SQLite.
func TestResumeContinuesPendingDAGSteps(t *testing.T) {
	root := t.TempDir()
	var mu sync.Mutex
	modelCalls := 0
	var userInput string

	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"resume-test": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				modelCalls++
				for _, msg := range req.Messages {
					if msg.Role == "user" {
						userInput = msg.Content
					}
				}
				return &api.Response{Content: "Resumed report", Model: model}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{
			"resume-test": {{ID: "resume-key", Value: "resume-key"}},
		},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "resume-test", Name: "resume-model"},
		},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure router: %v", err)
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "resume-acceptance.db"))
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	const jobID = "resume-dag-acceptance"
	if err := store.JobStart(jobID, "Continue the interrupted acceptance DAG.", "workspace-acceptance", root); err != nil {
		t.Fatalf("create persisted job: %v", err)
	}
	if err := store.SaveStep(jobID, "inspect", "coder", "Inspect the acceptance workspace.", "done", "Inspection already completed", "", nil); err != nil {
		t.Fatalf("persist completed upstream step: %v", err)
	}
	if err := store.SaveStep(jobID, "report", "coder", "Prepare the final report.", "pending", "", "", []string{"inspect"}); err != nil {
		t.Fatalf("persist pending downstream step: %v", err)
	}

	host := plugin.NewHost()
	host.Register(&code.Pack{Exec: local.New(root), Root: root})
	if err := host.Boot(); err != nil {
		t.Fatalf("boot plugin host: %v", err)
	}
	defer host.Shutdown()

	app := &App{
		WorkspaceID: "workspace-acceptance", WorkspacePath: root,
		Host: host, Router: llm, Store: store,
		Gate: perm.NewGate(perm.PersonalIdentity()),
		Sess: session.NewRegistry(), EventLog: store,
	}
	got, err := app.Resume(context.Background(), jobID)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if got != "Resumed report" {
		t.Fatalf("unexpected resumed result: %q", got)
	}

	mu.Lock()
	calls, input := modelCalls, userInput
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected only the pending report step to call the model once, got %d calls", calls)
	}
	if !strings.Contains(input, "Inspection already completed") {
		t.Fatalf("resumed step did not receive the persisted upstream output: %q", input)
	}

	var status string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", jobID).Scan(&status); err != nil {
		t.Fatalf("load resumed job status: %v", err)
	}
	if status != "done" {
		t.Fatalf("expected resumed job status done, got %q", status)
	}
	steps, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load resumed steps: %v", err)
	}
	if step := steps["inspect"]; step.Status != "done" || step.Output != "Inspection already completed" {
		t.Fatalf("completed upstream step was changed: %+v", step)
	}
	if step := steps["report"]; step.Status != "done" || step.Output != "Resumed report" {
		t.Fatalf("pending downstream step was not persisted as done: %+v", step)
	}
}

func TestRunTaskCompletesParentDelegationChildAndIntegrationLoop(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "multi-agent-acceptance.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()
	jobLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatalf("create process-shared Job lock: %v", err)
	}

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the main Agent.", MaxSteps: 4},
		{Name: "worker", Route: "child", System: "You are a focused child Agent.", MaxSteps: 2},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %q: %v", def.Name, err)
		}
	}

	planJSON, err := json.Marshal(struct {
		Plan delegation.Plan `json:"plan"`
	}{Plan: delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{
			{
				ID: "research-a", Agent: "worker", Objective: "Find key facts A.",
				AcceptanceCriteria: []string{"return evidence summary A"},
			},
			{
				ID: "research-b", Agent: "worker", Objective: "Find key facts B.",
				AcceptanceCriteria: []string{"return evidence summary B"},
			},
		},
	}})
	if err != nil {
		t.Fatalf("marshal delegation plan: %v", err)
	}

	var mu sync.Mutex
	var parentCalls, childCalls int
	var childSawDelegationTool bool
	childRelease := make(chan struct{})
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				switch model {
				case "parent-model":
					parentCalls++
					if parentCalls == 1 {
						found := false
						for _, tool := range req.Tools {
							if tool.Function.Name == "delegate_tasks" {
								found = true
							}
						}
						if !found {
							return nil, fmt.Errorf("parent model request did not expose delegate_tasks")
						}
						return &api.Response{
							Model: model,
							ToolCalls: []api.ToolCall{{
								ID: "delegate-call-1", Type: "function",
								Function: struct {
									Name      string `json:"name"`
									Arguments string `json:"arguments"`
								}{Name: "delegate_tasks", Arguments: string(planJSON)},
							}},
						}, nil
					}
					if parentCalls == 2 {
						if len(req.Messages) == 0 || req.Messages[len(req.Messages)-1].Role != "tool" ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, "child evidence summary A") ||
							!strings.Contains(req.Messages[len(req.Messages)-1].Content, "child evidence summary B") {
							return nil, fmt.Errorf("parent did not receive both child reports: %+v", req.Messages)
						}
						return &api.Response{Model: model, Content: "Integrated result accepted by the parent."}, nil
					}
					return nil, fmt.Errorf("unexpected extra parent model call %d", parentCalls)
				case "child-model":
					mu.Lock()
					childCalls++
					for _, tool := range req.Tools {
						if tool.Function.Name == "delegate_tasks" {
							childSawDelegationTool = true
						}
					}
					started := childCalls
					if started == 2 {
						close(childRelease)
					}
					mu.Unlock()

					// Both child model calls must be in flight together. A serial scheduler
					// cannot release the first child and therefore fails this bounded wait.
					select {
					case <-childRelease:
					case <-time.After(5 * time.Second):
						return nil, fmt.Errorf("independent child executions did not overlap")
					}
					input := ""
					if len(req.Messages) > 0 {
						input = req.Messages[len(req.Messages)-1].Content
					}
					if strings.Contains(input, "Find key facts A.") {
						return &api.Response{Model: model, Content: "child evidence summary A"}, nil
					}
					return &api.Response{Model: model, Content: "child evidence summary B"}, nil
				default:
					return nil, fmt.Errorf("unexpected model %q", model)
				}
			},
		},
		Keys: map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "test-key"}}},
		Models: map[string]router.ModelSpec{
			"parent-model": {Provider: "test", Name: "parent-model"},
			"child-model":  {Provider: "test", Name: "child-model"},
		},
		Prices: map[string]router.Price{"parent-model": {}, "child-model": {}},
		Routes: map[string][]string{
			"default": {"parent-model"},
			"parent":  {"parent-model"},
			"child":   {"child-model"},
		},
	}); err != nil {
		t.Fatalf("configure test router: %v", err)
	}

	app := &App{
		Host: host, Router: llm, Store: store, EventLog: store, JobLock: jobLock,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		MaxConcurrentChildren: 2,
		BuildChildTools: func(context.Context, string, string, string) (map[string]*api.Tool, error) {
			return map[string]*api.Tool{}, nil
		},
		Classify: &intent.Classifier{Rules: []intent.Rule{{
			Keywords: []string{"complex"}, Tier: intent.Tier3Dynamic,
		}}},
	}
	got, err := app.RunTask(context.Background(), "parent", "complex research and integrate")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != "Integrated result accepted by the parent." {
		t.Fatalf("unexpected parent result: %q", got)
	}
	mu.Lock()
	gotChildCalls, childHadDelegationTool := childCalls, childSawDelegationTool
	mu.Unlock()
	if parentCalls != 2 || gotChildCalls != 2 {
		t.Fatalf("model calls parent=%d child=%d, want 2 and 2", parentCalls, gotChildCalls)
	}
	if childHadDelegationTool {
		t.Fatal("child Agent inherited the parent-only delegation tool")
	}

	var parentJobID, parentTraceID string
	if err := store.DB.QueryRow("SELECT id, trace_id FROM jobs WHERE task=?", "complex research and integrate").Scan(&parentJobID, &parentTraceID); err != nil {
		t.Fatalf("load parent Job and Trace IDs: %v", err)
	}
	if parentTraceID == "" {
		t.Fatal("parent Job did not persist a TraceID")
	}
	executions, err := store.ListDelegationExecutions(parentJobID, "delegate-call-1")
	if err != nil {
		t.Fatalf("load durable delegation report: %v", err)
	}
	if len(executions) != 2 {
		t.Fatalf("got %d durable child executions, want 2: %+v", len(executions), executions)
	}
	childTraceIDs := make(map[string]string, len(executions))
	for _, execution := range executions {
		var childTraceID string
		if err := store.DB.QueryRow("SELECT trace_id FROM jobs WHERE id=?", execution.ChildJobID).Scan(&childTraceID); err != nil {
			t.Fatalf("load child Job %s TraceID: %v", execution.ChildJobID, err)
		}
		if childTraceID == "" || childTraceID != parentTraceID {
			t.Fatalf("child Job %s TraceID=%q, want persisted parent TraceID %q", execution.ChildJobID, childTraceID, parentTraceID)
		}
		childTraceIDs[execution.ChildJobID] = childTraceID
		if execution.Report == nil || execution.Report.Status != delegation.ReportCompleted {
			t.Fatalf("child %s has no completed durable report: %+v", execution.Task.ID, execution.Report)
		}
		if execution.Task.ID == "research-a" && execution.Report.Summary != "child evidence summary A" {
			t.Fatalf("unexpected report A: %+v", execution.Report)
		}
		if execution.Task.ID == "research-b" && execution.Report.Summary != "child evidence summary B" {
			t.Fatalf("unexpected report B: %+v", execution.Report)
		}
		childStatus, _, _, err := store.JobResult(execution.ChildJobID)
		if err != nil || childStatus != "done" {
			t.Fatalf("child Job %s status=%q err=%v, want done", execution.ChildJobID, childStatus, err)
		}
	}
	parentStatus, _, _, err := store.JobResult(parentJobID)
	if err != nil || parentStatus != "done" {
		t.Fatalf("parent Job status=%q err=%v, want done", parentStatus, err)
	}

	// Trace identity is durable Job state, not process-local context. Reopen the
	// database and verify the parent/child correlation survives a restart.
	if err := store.Close(); err != nil {
		t.Fatalf("close SQLite store before trace persistence check: %v", err)
	}
	reopened, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen SQLite store: %v", err)
	}
	defer reopened.Close()
	var reopenedParentTraceID string
	if err := reopened.DB.QueryRow("SELECT trace_id FROM jobs WHERE id=?", parentJobID).Scan(&reopenedParentTraceID); err != nil {
		t.Fatalf("load parent TraceID after reopen: %v", err)
	}
	if reopenedParentTraceID != parentTraceID {
		t.Fatalf("parent TraceID after reopen=%q, want %q", reopenedParentTraceID, parentTraceID)
	}
	for childJobID, expectedTraceID := range childTraceIDs {
		var gotTraceID string
		if err := reopened.DB.QueryRow("SELECT trace_id FROM jobs WHERE id=?", childJobID).Scan(&gotTraceID); err != nil {
			t.Fatalf("load child Job %s TraceID after reopen: %v", childJobID, err)
		}
		if gotTraceID != expectedTraceID || gotTraceID != reopenedParentTraceID {
			t.Fatalf("child Job %s TraceID after reopen=%q, want %q", childJobID, gotTraceID, reopenedParentTraceID)
		}
	}
}

// TestQueueWorkerRunsReservedJobThroughAppAndPersistsModelResult exercises the
// production queue boundary end to end: SQLite reservation -> Worker lease and
// atomic claim -> App reserved execution -> deterministic model -> durable result.
func TestQueueWorkerRunsReservedJobThroughAppAndPersistsModelResult(t *testing.T) {
	root := t.TempDir()
	var mu sync.Mutex
	modelCalls := 0
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"queue-acceptance": func(_ context.Context, _, model string, _ api.Request) (*api.Response, error) {
				mu.Lock()
				modelCalls++
				mu.Unlock()
				return &api.Response{Content: "Queue worker acceptance completed", Model: model}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{
			"queue-acceptance": {{ID: "queue-key", Value: "queue-test-key"}},
		},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "queue-acceptance", Name: "queue-acceptance-model"},
		},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}, "auto": {"default"}},
	}); err != nil {
		t.Fatalf("configure deterministic model router: %v", err)
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "queue-worker-acceptance.db"))
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	host := plugin.NewHost()
	host.Register(&code.Pack{Exec: local.New(root), Root: root})
	if err := host.Boot(); err != nil {
		t.Fatalf("boot plugin host: %v", err)
	}
	defer host.Shutdown()

	app := &App{
		WorkspaceID: "queue-workspace", WorkspacePath: root,
		Host: host, Router: llm, Store: store,
		Gate: perm.NewGate(perm.PersonalIdentity()),
		Sess: session.NewRegistry(), EventLog: store,
	}
	const jobID = "queue-worker-app-acceptance"
	const task = "Return the deterministic queue acceptance result."
	if err := store.ReserveJobWithAgent(jobID, task, "coder", app.WorkspaceID, root); err != nil {
		t.Fatalf("durably reserve Job: %v", err)
	}

	jobLock := coord.NewInProcessLock()
	w := &worker.Worker{
		Store: store, JobLock: jobLock, WorkspaceID: app.WorkspaceID,
		Concurrency: 1, BatchSize: 1, PollInterval: 5 * time.Millisecond,
		JobTimeout: 5 * time.Second,
		RunJob: func(ctx context.Context, job sqlite.QueuedJob, lease *coord.JobLease) error {
			if job.ID != jobID || job.AgentName != "coder" || job.Task != task {
				return fmt.Errorf("worker received unexpected queued Job: %+v", job)
			}
			_, runErr := app.RunReservedTaskWithLease(ctx, job.ID, job.AgentName, job.Task, lease)
			return runErr
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	workerDone := make(chan error, 1)
	go func() { workerDone <- w.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, _, _, resultErr := store.JobResult(jobID)
		if resultErr != nil {
			t.Fatalf("read persisted Job result: %v", resultErr)
		}
		if status == "done" {
			break
		}
		if status == "failed" || status == "cancelled" {
			_, _, failure, _ := store.JobResult(jobID)
			t.Fatalf("queued Job reached unexpected terminal status %q: %s", status, failure)
		}
		time.Sleep(5 * time.Millisecond)
	}
	status, result, failure, err := store.JobResult(jobID)
	if err != nil {
		t.Fatalf("read final Job result: %v", err)
	}
	if status != "done" {
		t.Fatalf("queued Job status = %q after worker execution, want done", status)
	}
	if !strings.Contains(string(result), "Queue worker acceptance completed") {
		t.Fatalf("durable Job result = %s, want deterministic model output", result)
	}
	if failure != "" {
		t.Fatalf("successful Job retained failure: %q", failure)
	}
	mu.Lock()
	calls := modelCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("deterministic model calls = %d, want exactly one", calls)
	}

	events, err := store.LoadEvents(jobID)
	if err != nil {
		t.Fatalf("load persisted Job session events: %v", err)
	}
	var sawUserInput, sawModelCall bool
	for _, event := range events {
		switch event.Kind {
		case "user_input":
			sawUserInput = true
		case "model_call":
			sawModelCall = true
		}
	}
	if !sawUserInput || !sawModelCall {
		t.Fatalf("persisted session history incomplete: user_input=%v model_call=%v", sawUserInput, sawModelCall)
	}

	cancel()
	select {
	case runErr := <-workerDone:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Worker.Run error = %v, want context.Canceled after clean shutdown", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Worker did not stop after queue acceptance completed")
	}
}

// TestRunTaskUsesOpenAICompatibleProviderForMultiAgentDelegation exercises the
// complete parent/child path through the actual OpenAI-compatible HTTP adapter.
// The local server is scripted rather than a live model, so this is a wire and
// runtime integration gate, not a substitute for external-provider acceptance.
func TestRunTaskUsesOpenAICompatibleProviderForMultiAgentDelegation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "multi-agent-openai-acceptance.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()
	jobLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatalf("create process-shared Job lock: %v", err)
	}

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the main Agent.", MaxSteps: 4},
		{Name: "worker", Route: "child", System: "You are a focused child Agent.", MaxSteps: 2},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %q: %v", def.Name, err)
		}
	}

	planJSON, err := json.Marshal(struct {
		Plan delegation.Plan `json:"plan"`
	}{Plan: delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{
			{ID: "research-a", Agent: "worker", Objective: "Find key facts A."},
			{ID: "research-b", Agent: "worker", Objective: "Find key facts B."},
		},
	}})
	if err != nil {
		t.Fatalf("marshal delegation plan: %v", err)
	}

	var mu sync.Mutex
	parentCalls, childCalls := 0, 0
	var parentResumeMessages []api.Message
	var handlerErr string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer multi-agent-acceptance-key" {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return
		}
		var req struct {
			Model    string
			Messages []api.Message
			Tools    []api.ToolDef
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request JSON", http.StatusBadRequest)
			return
		}

		var message api.Message
		finishReason := "stop"
		mu.Lock()
		switch req.Model {
		case "parent-model":
			parentCalls++
			switch parentCalls {
			case 1:
				hasDelegate := false
				for _, tool := range req.Tools {
					if tool.Function.Name == "delegate_tasks" {
						hasDelegate = true
					}
				}
				if !hasDelegate {
					handlerErr = "parent request did not expose delegate_tasks"
					mu.Unlock()
					http.Error(w, handlerErr, http.StatusBadRequest)
					return
				}
				var call api.ToolCall
				call.ID = "openai-delegate-call"
				call.Type = "function"
				call.Function.Name = "delegate_tasks"
				call.Function.Arguments = string(planJSON)
				message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{call}}
				finishReason = "tool_calls"
			case 2:
				parentResumeMessages = append([]api.Message(nil), req.Messages...)
				message = api.Message{Role: "assistant", Content: "Integrated result accepted by the parent."}
			default:
				handlerErr = fmt.Sprintf("unexpected parent request %d", parentCalls)
				mu.Unlock()
				http.Error(w, handlerErr, http.StatusBadRequest)
				return
			}
		case "child-model":
			childCalls++
			for _, tool := range req.Tools {
				if tool.Function.Name == "delegate_tasks" {
					handlerErr = "child request inherited parent-only delegation capability"
					mu.Unlock()
					http.Error(w, handlerErr, http.StatusBadRequest)
					return
				}
			}
			objective := ""
			for i := len(req.Messages) - 1; i >= 0; i-- {
				if req.Messages[i].Role == "user" {
					objective = req.Messages[i].Content
					break
				}
			}
			switch {
			case strings.Contains(objective, "Find key facts A."):
				message = api.Message{Role: "assistant", Content: "child evidence summary A"}
			case strings.Contains(objective, "Find key facts B."):
				message = api.Message{Role: "assistant", Content: "child evidence summary B"}
			default:
				handlerErr = "child request did not contain a recognized objective"
				mu.Unlock()
				http.Error(w, handlerErr, http.StatusBadRequest)
				return
			}
		default:
			handlerErr = "unexpected model: " + req.Model
			mu.Unlock()
			http.Error(w, handlerErr, http.StatusBadRequest)
			return
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": message, "finish_reason": finishReason,
			}},
			"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 6},
		})
	}))
	defer server.Close()

	provider := openai.New(server.URL)
	provider.Client = server.Client()
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"acceptance": provider.Chat},
		Keys: map[string][]keypool.KeyEntry{
			"acceptance": {{ID: "multi-agent-acceptance-key", Value: "multi-agent-acceptance-key"}},
		},
		Models: map[string]router.ModelSpec{
			"parent-model": {Provider: "acceptance", Name: "parent-model"},
			"child-model":  {Provider: "acceptance", Name: "child-model"},
		},
		Prices: map[string]router.Price{"parent-model": {}, "child-model": {}},
		Routes: map[string][]string{
			"default": {"parent-model"},
			"parent":  {"parent-model"},
			"child":   {"child-model"},
		},
	}); err != nil {
		t.Fatalf("configure OpenAI-compatible router: %v", err)
	}

	app := &App{
		WorkspaceID:   "workspace-multi-agent-acceptance",
		WorkspacePath: t.TempDir(),
		Host:          host, Router: llm, Store: store, EventLog: store, JobLock: jobLock,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		MaxConcurrentChildren: 2,
		BuildChildTools: func(context.Context, string, string, string) (map[string]*api.Tool, error) {
			return map[string]*api.Tool{}, nil
		},
		Classify: &intent.Classifier{Rules: []intent.Rule{{
			Keywords: []string{"complex"}, Tier: intent.Tier3Dynamic,
		}}},
	}
	got, err := app.RunTask(context.Background(), "parent", "complex research and integrate")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if got != "Integrated result accepted by the parent." {
		t.Fatalf("unexpected parent result: %q", got)
	}

	mu.Lock()
	gotParentCalls, gotChildCalls, gotHandlerErr := parentCalls, childCalls, handlerErr
	mu.Unlock()
	if gotHandlerErr != "" {
		t.Fatalf("OpenAI-compatible server observed invalid interaction: %s", gotHandlerErr)
	}
	if gotParentCalls != 2 || gotChildCalls != 2 {
		t.Fatalf("HTTP model calls parent=%d child=%d, want 2 and 2; parent transcript=%+v", gotParentCalls, gotChildCalls, parentResumeMessages)
	}
	var reports []delegation.Report
	for _, message := range parentResumeMessages {
		if message.Role != "tool" {
			continue
		}
		var decoded []delegation.Report
		if err := json.Unmarshal([]byte(message.Content), &decoded); err != nil {
			t.Fatalf("decode parent delegation tool result %q: %v", message.Content, err)
		}
		reports = append(reports, decoded...)
	}
	if len(reports) != 2 {
		t.Fatalf("parent received %d delegation reports, want 2; messages=%+v", len(reports), parentResumeMessages)
	}
	for _, report := range reports {
		if report.Status != delegation.ReportCompleted || report.Summary == "" {
			t.Fatalf("parent received incomplete child report: %+v", report)
		}
	}

	var parentJobID, parentStatus string
	if err := store.DB.QueryRow("SELECT id, status FROM jobs WHERE task=?",
		"complex research and integrate").Scan(&parentJobID, &parentStatus); err != nil {
		t.Fatalf("load parent Job: %v", err)
	}
	if parentStatus != "done" {
		t.Fatalf("parent Job status=%q, want done", parentStatus)
	}
	executions, err := store.ListDelegationExecutions(parentJobID, "openai-delegate-call")
	if err != nil {
		t.Fatalf("load durable child reports: %v", err)
	}
	if len(executions) != 2 {
		t.Fatalf("got %d child executions, want 2: %+v", len(executions), executions)
	}
	for _, execution := range executions {
		if execution.Report == nil || execution.Report.Status != delegation.ReportCompleted {
			t.Fatalf("child %s has no completed durable report: %+v", execution.Task.ID, execution.Report)
		}
	}
}

func TestBuildAgentAllowsJobScopedReplacementOnlyWithoutChangingToolPolicy(t *testing.T) {
	root := t.TempDir()
	globalPack := &code.Pack{Exec: local.New(root), Root: root}
	host := plugin.NewHost()
	host.Register(globalPack)
	if err := host.Boot(); err != nil {
		t.Fatalf("boot plugin host: %v", err)
	}
	defer host.Shutdown()

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "job-scoped-tools.db"))
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	app := &App{
		Host: host, Router: router.New(), Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()),
	}
	jobRoot := t.TempDir()
	jobPack := &code.Pack{Exec: local.New(jobRoot), Root: jobRoot}
	var jobReadFile *api.Tool
	for _, tool := range jobPack.Tools() {
		if tool.Name == "read_file" {
			jobReadFile = tool
			break
		}
	}
	if jobReadFile == nil {
		t.Fatal("job-scoped Code pack did not produce read_file")
	}

	agent, err := app.buildAgentWithExtraTools("coder", "job-scoped-tools", map[string]*api.Tool{
		"read_file": jobReadFile,
	})
	if err != nil {
		t.Fatalf("build Agent with policy-preserving job-scoped replacement: %v", err)
	}
	if agent.Tools["read_file"] != jobReadFile {
		t.Fatal("Agent did not receive the Job-scoped read_file implementation")
	}

	unsafeDescription := *jobReadFile
	unsafeDescription.Description = "A different model-facing tool contract"
	if _, err := app.buildAgentWithExtraTools("coder", "job-scoped-tools-description", map[string]*api.Tool{
		"read_file": &unsafeDescription,
	}); err == nil {
		t.Fatal("build Agent accepted a replacement that changed the tool description")
	}

	// Invocation-only additions must not mutate the shared AgentDef slice stored
	// in the plugin registry, even when its backing array has spare capacity.
	rawDef, ok := host.Slots.Get(api.SlotAgentDef, "coder")
	if !ok {
		t.Fatal("coder AgentDef is not registered")
	}
	registeredDef := rawDef.(api.AgentDef)
	backing := make([]string, len(registeredDef.Tools), len(registeredDef.Tools)+2)
	copy(backing, registeredDef.Tools)
	registeredDef.Tools = backing
	if err := host.Slots.Provide(api.SlotAgentDef, "coder-slice-isolation", registeredDef); err != nil {
		t.Fatalf("register AgentDef slice-isolation fixture: %v", err)
	}
	invocationTool := &api.Tool{Name: "invocation_only", Schema: `{"type":"object"}`}
	if _, err := app.buildAgentWithExtraTools("coder-slice-isolation", "job-scoped-tools-extra", map[string]*api.Tool{
		"invocation_only": invocationTool,
	}); err != nil {
		t.Fatalf("build Agent with invocation-only tool: %v", err)
	}
	storedRaw, ok := host.Slots.Get(api.SlotAgentDef, "coder-slice-isolation")
	if !ok {
		t.Fatal("slice-isolation AgentDef disappeared")
	}
	storedTools := storedRaw.(api.AgentDef).Tools
	if len(storedTools) != len(backing) || storedTools[:cap(storedTools)][len(storedTools)] != "" {
		t.Fatalf("invocation-only tool mutated shared AgentDef backing array: len=%d cap=%d values=%q", len(storedTools), cap(storedTools), storedTools[:cap(storedTools)])
	}

	unsafeReplacement := *jobReadFile
	unsafeReplacement.ReadOnly = false
	if _, err := app.buildAgentWithExtraTools("coder", "job-scoped-tools-unsafe", map[string]*api.Tool{
		"read_file": &unsafeReplacement,
	}); err == nil {
		t.Fatal("build Agent accepted a replacement that changed ReadOnly policy")
	}

	unallowlisted := &api.Tool{Name: "private_tool", Schema: `{"type":"object"}`}
	if err := host.Slots.Provide(api.SlotTool, "private_tool", unallowlisted); err != nil {
		t.Fatalf("register non-allowlisted global tool: %v", err)
	}
	if _, err := app.buildAgentWithExtraTools("coder", "job-scoped-tools-unallowlisted", map[string]*api.Tool{
		"private_tool": unallowlisted,
	}); err == nil {
		t.Fatal("build Agent accepted a global tool not allowlisted by coder")
	}
}
