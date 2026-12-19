package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestDelegatedChildrenExecuteConcurrentlyInDisjointWorkspaces(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "parent")
	childBase := filepath.Join(base, "children")
	if err := os.MkdirAll(parentRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentRoot, "parent-secret.txt"), []byte("parent secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(base, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", System: "You coordinate child work.", MaxSteps: 4},
		{Name: "alpha_worker", System: "You are child alpha.", MaxSteps: 4, Tools: []string{"read_file", "write_file"}},
		{Name: "beta_worker", System: "You are child beta.", MaxSteps: 4, Tools: []string{"read_file", "write_file"}},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %s: %v", def.Name, err)
		}
	}

	var rootsMu sync.Mutex
	roots := make(map[string]string)
	rootsReady := make(chan struct{})
	arrivals := make(chan string, 2)
	releaseWrites := make(chan struct{})
	denials := make(map[string]int)
	var denialsMu sync.Mutex

	var callsMu sync.Mutex
	childCalls := make(map[string]int)
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"test": func(ctx context.Context, _, model string, req api.Request) (*api.Response, error) {
				hasTool := func(name string) bool {
					for _, tool := range req.Tools {
						if tool.Function.Name == name {
							return true
						}
					}
					return false
				}
				if hasTool("delegate_tasks") {
					for _, message := range req.Messages {
						if message.Role == "tool" && message.ToolCallID == "delegate-call" {
							return &api.Response{Model: model, Content: "parent completed"}, nil
						}
					}
					args, _ := json.Marshal(struct {
						Plan delegation.Plan `json:"plan"`
					}{Plan: delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{
						{ID: "alpha", Agent: "alpha_worker", Objective: "alpha child objective"},
						{ID: "beta", Agent: "beta_worker", Objective: "beta child objective"},
					}}})
					return &api.Response{Model: model, ToolCalls: []api.ToolCall{{
						ID: "delegate-call", Type: "function",
						Function: struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						}{Name: "delegate_tasks", Arguments: string(args)},
					}}}, nil
				}

				agentName := ""
				for _, message := range req.Messages {
					if message.Role == "user" {
						switch {
						case strings.Contains(message.Content, "alpha child objective"):
							agentName = "alpha_worker"
						case strings.Contains(message.Content, "beta child objective"):
							agentName = "beta_worker"
						}
					}
				}
				if agentName == "" {
					return &api.Response{Model: model, Content: "parent completed"}, nil
				}

				callsMu.Lock()
				step := childCalls[agentName]
				childCalls[agentName]++
				callsMu.Unlock()

				switch step {
				case 0:
					rootsMu.Lock()
					ownRoot := roots[agentName]
					peerName := "alpha_worker"
					if agentName == peerName {
						peerName = "beta_worker"
					}
					peerRoot := roots[peerName]
					rootsMu.Unlock()
					if ownRoot == "" || peerRoot == "" {
						return nil, fmt.Errorf("child workspaces were not both allocated before execution")
					}
					parentPath := filepath.Join(parentRoot, "parent-secret.txt")
					peerPath := filepath.Join(peerRoot, "peer-secret.txt")
					makeCall := func(id, path string) api.ToolCall {
						encoded, _ := json.Marshal(map[string]string{"path": path})
						return api.ToolCall{
							ID: id, Type: "function",
							Function: struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							}{Name: "read_file", Arguments: string(encoded)},
						}
					}
					return &api.Response{Model: model, ToolCalls: []api.ToolCall{
						makeCall("probe-parent-"+agentName, parentPath),
						makeCall("probe-peer-"+agentName, peerPath),
					}}, nil
				case 1:
					encoded, _ := json.Marshal(map[string]string{"path": "result.txt", "content": agentName})
					return &api.Response{Model: model, ToolCalls: []api.ToolCall{{
						ID: "write-" + agentName, Type: "function",
						Function: struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						}{Name: "write_file", Arguments: string(encoded)},
					}}}, nil
				default:
					return &api.Response{Model: model, Content: agentName + " complete"}, nil
				}
			},
		},
		Keys:   map[string][]keypool.KeyEntry{"test": {{ID: "test-key", Value: "test-key"}}},
		Models: map[string]router.ModelSpec{"default": {Provider: "test", Name: "test-model"}},
		Prices: map[string]router.Price{"default": {}},
		Routes: map[string][]string{"default": {"default"}},
	}); err != nil {
		t.Fatalf("configure test router: %v", err)
	}

	app := &App{
		WorkspaceID: "workspace-e2e", WorkspacePath: parentRoot,
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock:               mustTestJobLock(t, dbPath),
		MaxConcurrentChildren: 2,
		BuildChildTools: func(ctx context.Context, childJobID, agentName, _ string) (map[string]*api.Tool, error) {
			root := filepath.Join(childBase, childJobID)
			if err := os.MkdirAll(root, 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(root, "peer-secret.txt"), []byte(agentName+" secret"), 0o600); err != nil {
				return nil, err
			}
			if err := store.SetJobExecutionPath(childJobID, root); err != nil {
				return nil, err
			}
			rootsMu.Lock()
			roots[agentName] = root
			if len(roots) == 2 {
				close(rootsReady)
			}
			rootsMu.Unlock()
			select {
			case <-rootsReady:
			case <-ctx.Done():
				return nil, ctx.Err()
			}

			readTool := &api.Tool{
				Name: "read_file", Schema: `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
				Idempotent: true, Declared: true, DefaultAction: api.Allow, ReadOnly: true,
				Fn: func(_ context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Path string `json:"path"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					clean := filepath.Clean(input.Path)
					if filepath.IsAbs(input.Path) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
						denialsMu.Lock()
						denials[agentName]++
						denialsMu.Unlock()
						return "denied: path is outside this Child workspace", nil
					}
					data, err := os.ReadFile(filepath.Join(root, clean))
					if err != nil {
						return "", err
					}
					return string(data), nil
				},
			}
			writeTool := &api.Tool{
				Name: "write_file", Schema: `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`,
				Idempotent: true, Declared: true, DefaultAction: api.Allow,
				Fn: func(toolCtx context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Path    string `json:"path"`
						Content string `json:"content"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					select {
					case arrivals <- agentName:
					case <-toolCtx.Done():
						return "", toolCtx.Err()
					}
					select {
					case <-releaseWrites:
					case <-toolCtx.Done():
						return "", toolCtx.Err()
					}
					if filepath.IsAbs(input.Path) || filepath.Clean(input.Path) != input.Path || strings.HasPrefix(input.Path, "..") {
						return "", fmt.Errorf("invalid Child-relative path")
					}
					if err := os.WriteFile(filepath.Join(root, input.Path), []byte(input.Content), 0o600); err != nil {
						return "", err
					}
					return "written", nil
				},
			}
			return map[string]*api.Tool{"read_file": readTool, "write_file": writeTool}, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resultCh := make(chan error, 1)
	go func() {
		result, err := app.RunTask(ctx, "parent", "parent request")
		if err == nil && result != "parent completed" {
			err = fmt.Errorf("parent result = %q", result)
		}
		resultCh <- err
	}()

	seen := make(map[string]bool)
	for range 2 {
		select {
		case name := <-arrivals:
			seen[name] = true
		case err := <-resultCh:
			t.Fatalf("delegated run returned before both Child writes: %v", err)
		case <-ctx.Done():
			t.Fatalf("timed out waiting for concurrent Child writes: %v", ctx.Err())
		}
	}
	if len(seen) != 2 {
		t.Fatalf("Child writes were not concurrent across both agents: %v", seen)
	}
	close(releaseWrites)
	select {
	case err := <-resultCh:
		if err != nil {
			t.Fatalf("delegated RunTask: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("delegated run did not finish: %v", ctx.Err())
	}

	for _, agentName := range []string{"alpha_worker", "beta_worker"} {
		rootsMu.Lock()
		root := roots[agentName]
		rootsMu.Unlock()
		got, err := os.ReadFile(filepath.Join(root, "result.txt"))
		if err != nil {
			t.Fatalf("read %s result: %v", agentName, err)
		}
		if string(got) != agentName {
			t.Fatalf("%s result = %q", agentName, got)
		}
		denialsMu.Lock()
		denied := denials[agentName]
		denialsMu.Unlock()
		if denied != 2 {
			t.Fatalf("%s rejected cross-workspace reads = %d, want parent and peer rejection", agentName, denied)
		}
		secret, err := os.ReadFile(filepath.Join(root, "peer-secret.txt"))
		if err != nil || string(secret) != agentName+" secret" {
			t.Fatalf("%s workspace secret changed: %q, %v", agentName, secret, err)
		}
	}
	parentSecret, err := os.ReadFile(filepath.Join(parentRoot, "parent-secret.txt"))
	if err != nil || string(parentSecret) != "parent secret" {
		t.Fatalf("Parent workspace was modified: %q, %v", parentSecret, err)
	}
}
