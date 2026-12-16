package loop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/model/openai"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// TestParentResumeReconcilesDelegationAndContinuesParent verifies the public
// Resume entry point: a durable terminal child with a missing report is
// reconstructed before replay, then the parent receives the structured tool
// result and continues its model turn without rerunning the child.
func TestParentResumeReconcilesDelegationAndContinuesParent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "parent-resume-delegation.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer store.Close()

	const parentJobID = "parent-resume-job"
	const childJobID = "stable-child-job"
	const toolCallID = "resume-delegate-call"
	if err := store.JobStart(parentJobID, "resume delegated research", "", ""); err != nil {
		t.Fatalf("start parent Job: %v", err)
	}
	if err := store.SetJobAgent(parentJobID, "parent"); err != nil {
		t.Fatalf("persist parent Agent: %v", err)
	}
	plan := delegation.Plan{
		Version: delegation.ContractVersion,
		Tasks: []delegation.Task{{
			ID: "research", Agent: "worker", Objective: "research the topic",
		}},
	}
	if _, err := store.CreateDelegationPlan(parentJobID, toolCallID, plan, map[string]string{
		"research": childJobID,
	}); err != nil {
		t.Fatalf("persist delegation plan: %v", err)
	}
	if _, _, _, err := store.EnsureDelegatedJob(parentJobID, toolCallID, "research"); err != nil {
		t.Fatalf("create stable child Job: %v", err)
	}
	if err := store.SetJobAgent(childJobID, "worker"); err != nil {
		t.Fatalf("persist child Agent: %v", err)
	}
	if err := store.JobEnd(childJobID, "done", 0, "durable child research", ""); err != nil {
		t.Fatalf("persist terminal child result: %v", err)
	}

	planArgs, err := json.Marshal(struct {
		Plan delegation.Plan `json:"plan"`
	}{Plan: plan})
	if err != nil {
		t.Fatalf("marshal delegation plan: %v", err)
	}
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{{
		ID: toolCallID, Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "delegate_tasks", Arguments: string(planArgs)},
	}}}})
	if err != nil {
		t.Fatalf("marshal parent model event: %v", err)
	}
	attemptPayload, err := json.Marshal(map[string]any{
		"id": toolCallID, "name": "delegate_tasks", "args": string(planArgs),
		"idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatalf("marshal parent attempt: %v", err)
	}
	for _, row := range []eventlog.Row{
		{ID: "resume-parent-model", SessionID: parentJobID, Seq: 0, Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(modelPayload)},
		{ID: "resume-parent-attempt", SessionID: parentJobID, Seq: 1, Kind: string(api.EventToolAttemptStarted), Time: time.Now(), Payload: string(attemptPayload)},
	} {
		if err := store.AppendEvent(row); err != nil {
			t.Fatalf("append parent event %s: %v", row.ID, err)
		}
	}

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the main Agent.", MaxSteps: 3},
		{Name: "worker", Route: "child", System: "You are a focused child Agent.", MaxSteps: 2},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register Agent %q: %v", def.Name, err)
		}
	}

	parentCalls, childCalls := 0, 0
	var parentSawRecoveredToolResult bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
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
		if req.Model != "parent-model" {
			childCalls++
			http.Error(w, "unexpected child model call during parent recovery", http.StatusBadRequest)
			return
		}
		parentCalls++
		hasDelegate := false
		for _, tool := range req.Tools {
			if tool.Function.Name == "delegate_tasks" {
				hasDelegate = true
			}
		}
		if !hasDelegate {
			http.Error(w, "resumed parent lost delegate_tasks capability", http.StatusBadRequest)
			return
		}
		for _, message := range req.Messages {
			if message.Role != "tool" {
				continue
			}
			var reports []delegation.Report
			if err := json.Unmarshal([]byte(message.Content), &reports); err != nil {
				http.Error(w, "invalid recovered delegation report", http.StatusBadRequest)
				return
			}
			if len(reports) != 1 || reports[0].TaskID != "research" ||
				reports[0].Status != delegation.ReportCompleted ||
				reports[0].Summary != "durable child research" {
				http.Error(w, "parent received incorrect recovered report", http.StatusBadRequest)
				return
			}
			parentSawRecoveredToolResult = true
		}
		if !parentSawRecoveredToolResult {
			http.Error(w, "parent request omitted recovered tool result", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       api.Message{Role: "assistant", Content: "Parent resumed and accepted the child result."},
				"finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	defer server.Close()

	provider := openai.New(server.URL)
	provider.Client = server.Client()
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"resume-acceptance": provider.Chat},
		Keys: map[string][]keypool.KeyEntry{
			"resume-acceptance": {{ID: "resume-acceptance-key", Value: "resume-acceptance-key"}},
		},
		Models: map[string]router.ModelSpec{
			"parent-model": {Provider: "resume-acceptance", Name: "parent-model"},
		},
		Prices: map[string]router.Price{"parent-model": {}},
		Routes: map[string][]string{"parent": {"parent-model"}, "default": {"parent-model"}},
	}); err != nil {
		t.Fatalf("configure router: %v", err)
	}
	jobLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatalf("create Job lock: %v", err)
	}
	app := &App{
		Host: host, Router: llm, Store: store, EventLog: store, JobLock: jobLock,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
	}

	got, err := app.Resume(context.Background(), parentJobID)
	if err != nil {
		t.Fatalf("public Parent Resume: %v", err)
	}
	if got != "Parent resumed and accepted the child result." {
		t.Fatalf("unexpected resumed Parent result: %q", got)
	}
	if parentCalls != 1 || childCalls != 0 || !parentSawRecoveredToolResult {
		t.Fatalf("model calls parent=%d child=%d recovered_tool_result=%v",
			parentCalls, childCalls, parentSawRecoveredToolResult)
	}

	status, err := store.JobStatus(parentJobID)
	if err != nil {
		t.Fatalf("read Parent Job status: %v", err)
	}
	if status != "done" {
		t.Fatalf("Parent Job status=%q, want done", status)
	}
	executions, err := store.ListDelegationExecutions(parentJobID, toolCallID)
	if err != nil {
		t.Fatalf("load recovered execution: %v", err)
	}
	if len(executions) != 1 || executions[0].ChildJobID != childJobID ||
		executions[0].Status != delegation.ExecutionCompleted ||
		executions[0].Report == nil || executions[0].Report.Summary != "durable child research" {
		t.Fatalf("recovered execution changed identity or lost report: %+v", executions)
	}
	var jobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
		t.Fatalf("count Jobs: %v", err)
	}
	if jobs != 2 {
		t.Fatalf("Parent Resume created duplicate child Jobs: got %d, want 2", jobs)
	}
	events, err := (eventlog.StoreAdapter{Backend: store}).Load(context.Background(), parentJobID)
	if err != nil {
		t.Fatalf("load final Parent transcript: %v", err)
	}
	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatalf("replay final Parent transcript: %v", err)
	}
	if len(replayed.UnknownToolAttempts) != 0 || len(replayed.Messages) < 2 ||
		replayed.Messages[1].Role != "tool" ||
		!strings.Contains(replayed.Messages[1].Content, "durable child research") {
		t.Fatalf("Parent transcript does not contain the recovered report: %+v", replayed)
	}
}
