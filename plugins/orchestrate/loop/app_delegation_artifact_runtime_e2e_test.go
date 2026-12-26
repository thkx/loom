package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/model/openai"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestDelegatedChildArtifactCaptureReportReadAndAcceptRuntimeE2E(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "parent")
	childBase := filepath.Join(base, "children")
	if err := os.MkdirAll(parentRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(base, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const workspaceID = "workspace-artifact-runtime-e2e"
	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", System: "Coordinate the child and inspect its deliverable.", MaxSteps: 8},
		{Name: "child_worker", System: "Write the requested deliverable and capture it.", MaxSteps: 6, Tools: []string{"write_file", "capture_artifact"}},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %s: %v", def.Name, err)
		}
	}

	const artifactRef = "artifact-child-runtime-e2e"
	var parentRead, parentAccept bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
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
		hasTool := func(name string) bool {
			for _, tool := range req.Tools {
				if tool.Function.Name == name {
					return true
				}
			}
			return false
		}
		lastToolCallID := ""
		for _, message := range req.Messages {
			if message.Role == "tool" {
				lastToolCallID = message.ToolCallID
			}
		}
		makeCall := func(id, name string, args any) api.ToolCall {
			raw, _ := json.Marshal(args)
			return api.ToolCall{
				ID: id, Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: name, Arguments: string(raw)},
			}
		}
		var message api.Message
		finishReason := "stop"
		if hasTool("delegate_tasks") {
			switch lastToolCallID {
			case "delegate-call":
				message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{
					makeCall("read-call", "read_child_artifact", map[string]string{"ref": artifactRef}),
				}}
				finishReason = "tool_calls"
			case "read-call":
				message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{
					makeCall("accept-call", "accept_child_artifact", map[string]string{"ref": artifactRef, "target_name": "accepted.txt"}),
				}}
				finishReason = "tool_calls"
			case "accept-call":
				message = api.Message{Role: "assistant", Content: "child artifact reviewed and accepted"}
			default:
				args, _ := json.Marshal(struct {
					Plan delegation.Plan `json:"plan"`
				}{Plan: delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
					ID: "deliver", Agent: "child_worker", Objective: "produce the child artifact deliverable",
				}}}})
				message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{{
					ID: "delegate-call", Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: "delegate_tasks", Arguments: string(args)},
				}}}
				finishReason = "tool_calls"
			}
		} else {
			isChild := false
			for _, item := range req.Messages {
				if item.Role == "user" && strings.Contains(item.Content, "child artifact deliverable") {
					isChild = true
					break
				}
			}
			if !isChild {
				http.Error(w, "unexpected Agent tool set", http.StatusBadRequest)
				return
			}
			switch lastToolCallID {
			case "write-call":
				message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{
					makeCall("capture-call", "capture_artifact", map[string]string{"path": "deliverable.txt"}),
				}}
				finishReason = "tool_calls"
			case "capture-call":
				message = api.Message{Role: "assistant", Content: "deliverable written and captured"}
			default:
				message = api.Message{Role: "assistant", ToolCalls: []api.ToolCall{
					makeCall("write-call", "write_file", map[string]string{"path": "deliverable.txt", "content": "verified child output"}),
				}}
				finishReason = "tool_calls"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": message, "finish_reason": finishReason}},
			"usage":   map[string]int{"prompt_tokens": 8, "completion_tokens": 5},
		})
	}))
	defer server.Close()

	provider := openai.New(server.URL)
	provider.Client = server.Client()
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"test": provider.Chat},
		Keys:      map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "test-key"}}},
		Models:    map[string]router.ModelSpec{"default": {Provider: "test", Name: "test-model"}},
		Prices:    map[string]router.Price{"default": {}},
		Routes:    map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure OpenAI-compatible HTTP provider: %v", err)
	}

	approver := approval.New(time.Minute)
	approver.OnRequest = func(request *approval.Request) {
		approver.Resolve(request.ID, approval.Verdict{Approve: true, By: "runtime-e2e-test"})
	}
	app := &App{
		WorkspaceID: workspaceID, WorkspacePath: parentRoot,
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath), Approver: approver, MaxConcurrentChildren: 1,
		BuildChildTools: func(ctx context.Context, childJobID, agentName, _ string) (map[string]*api.Tool, error) {
			if agentName != "child_worker" {
				return nil, fmt.Errorf("unexpected child Agent %q", agentName)
			}
			childRoot := filepath.Join(childBase, childJobID)
			if err := os.MkdirAll(childRoot, 0o700); err != nil {
				return nil, err
			}
			if err := store.SetJobExecutionPath(childJobID, childRoot); err != nil {
				return nil, err
			}
			write := &api.Tool{
				Name: "write_file", Schema: `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`,
				Idempotent: true, Declared: true, DefaultAction: api.Allow,
				Fn: func(_ context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Path    string `json:"path"`
						Content string `json:"content"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					if filepath.Base(input.Path) != input.Path || input.Path == "." || input.Path == ".." {
						return "", fmt.Errorf("write path must be a plain filename")
					}
					if err := os.WriteFile(filepath.Join(childRoot, input.Path), []byte(input.Content), 0o600); err != nil {
						return "", err
					}
					return "written", nil
				},
			}
			capture := &api.Tool{
				Name: "capture_artifact", Schema: `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`,
				Declared: true, DefaultAction: api.Allow,
				Fn: func(toolCtx context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Path string `json:"path"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					ref, err := store.CaptureArtifactFromWorkspace(toolCtx, childRoot, sqlite.ArtifactCapture{
						WorkspaceID: workspaceID, RefID: artifactRef, JobID: childJobID,
						SourcePath: input.Path, FileName: filepath.Base(input.Path), MaxBytes: 1024,
					})
					if err != nil {
						return "", err
					}
					encoded, err := json.Marshal(ref)
					return string(encoded), err
				},
			}
			return map[string]*api.Tool{"write_file": write, "capture_artifact": capture}, nil
		},
		CollectChildArtifacts: func(ctx context.Context, childJobID string) ([]delegation.Artifact, error) {
			hits, err := store.SearchArtifacts(ctx, workspaceID, childJobID, 100)
			if err != nil {
				return nil, err
			}
			artifacts := make([]delegation.Artifact, 0, len(hits))
			for _, hit := range hits {
				if hit.Ref.JobID == childJobID {
					artifacts = append(artifacts, delegation.Artifact{Kind: "file", Ref: hit.Ref.ID})
				}
			}
			return artifacts, nil
		},
		ReadChildArtifact: func(ctx context.Context, refID string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			ref, payload, err := store.ReadArtifact(ctx, workspaceID, refID, 128<<10)
			if err != nil {
				return "", err
			}
			owned, err := store.IsDelegatedChildOf(parentJobID, ref.JobID)
			if err != nil {
				return "", err
			}
			if !owned {
				return "", fmt.Errorf("artifact is not owned by a direct Child of Parent %q", parentJobID)
			}
			parentRead = string(payload) == "verified child output"
			return string(payload), nil
		},
		AcceptChildArtifact: func(ctx context.Context, refID, targetName string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			ref, payload, err := store.ReadArtifact(ctx, workspaceID, refID, 8<<20)
			if err != nil {
				return "", err
			}
			owned, err := store.IsDelegatedChildOf(parentJobID, ref.JobID)
			if err != nil {
				return "", fmt.Errorf("check direct Child ownership for Parent %q: %w", parentJobID, err)
			}
			if !owned {
				return "", fmt.Errorf("artifact is not owned by a direct Child of Parent %q", parentJobID)
			}
			if filepath.Base(targetName) != targetName || targetName == "." || targetName == ".." {
				return "", fmt.Errorf("target must be a plain filename")
			}
			file, err := os.OpenFile(filepath.Join(parentRoot, targetName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return "", err
			}
			if _, err := file.Write(payload); err != nil {
				_ = file.Close()
				return "", err
			}
			if err := file.Close(); err != nil {
				return "", err
			}
			parentAccept = true
			return ref.ID, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := app.RunTaskWithID(ctx, "parent-job", "parent", "delegate one child deliverable, inspect it, and accept it")
	if err != nil {
		t.Fatalf("RunTaskWithID: %v", err)
	}
	if result != "child artifact reviewed and accepted" {
		t.Fatalf("parent result = %q", result)
	}
	if !parentRead || !parentAccept {
		t.Fatalf("Parent read/accept callbacks were not both invoked: read=%v accept=%v", parentRead, parentAccept)
	}
	accepted, err := os.ReadFile(filepath.Join(parentRoot, "accepted.txt"))
	if err != nil || string(accepted) != "verified child output" {
		t.Fatalf("accepted Parent artifact = %q, %v", accepted, err)
	}
	executions, err := store.ListDelegationExecutions("parent-job", "delegate-call")
	if err != nil || len(executions) != 1 || executions[0].Report == nil {
		t.Fatalf("persisted delegation report = %+v, err=%v", executions, err)
	}
	if len(executions[0].Report.Artifacts) != 1 || executions[0].Report.Artifacts[0].Ref != artifactRef {
		t.Fatalf("persisted Child report lost artifact ref: %+v", executions[0].Report.Artifacts)
	}
}
