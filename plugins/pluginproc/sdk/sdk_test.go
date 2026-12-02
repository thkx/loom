package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func testPlugin() Plugin {
	return Plugin{
		Manifest: api.Manifest{Name: "test-plugin", Version: "1.0.0"},
		Tools: []*api.Tool{
			{
				Name: "echo", Description: "echoes input", DefaultAction: api.Allow, Declared: true,
				Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
					return string(args), nil
				},
			},
			{
				Name: "boom", DefaultAction: api.Confirm, Declared: true,
				Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
					return "", errors.New("tool failed")
				},
			},
		},
	}
}

func toolsMap(p Plugin) map[string]*api.Tool {
	m := map[string]*api.Tool{}
	for _, t := range p.Tools {
		m[t.Name] = t
	}
	return m
}

func TestHandleManifestReturnsPluginManifest(t *testing.T) {
	p := testPlugin()
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 1, Method: "manifest"})
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	var m api.Manifest
	if err := json.Unmarshal(resp.Result, &m); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if m.Name != "test-plugin" || m.Version != "1.0.0" {
		t.Errorf("unexpected manifest: %+v", m)
	}
}

func TestHandleSetupReturnsToolSpecs(t *testing.T) {
	p := testPlugin()
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 2, Method: "setup"})
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	var sr setupResult
	if err := json.Unmarshal(resp.Result, &sr); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(sr.Tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(sr.Tools))
	}
	byName := map[string]toolSpec{}
	for _, ts := range sr.Tools {
		byName[ts.Name] = ts
	}
	if byName["echo"].DefaultAction != int(api.Allow) || !byName["echo"].Declared {
		t.Errorf("unexpected echo spec: %+v", byName["echo"])
	}
	if byName["boom"].DefaultAction != int(api.Confirm) {
		t.Errorf("unexpected boom spec: %+v", byName["boom"])
	}
}

func TestHandleToolCallForwardsToTheRightTool(t *testing.T) {
	p := testPlugin()
	params, _ := json.Marshal(toolCallParams{Name: "echo", Args: json.RawMessage(`{"x":1}`)})
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 3, Method: "tool.call", Params: params})
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	var tr toolCallResult
	if err := json.Unmarshal(resp.Result, &tr); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if tr.Result != `{"x":1}` {
		t.Errorf("expected echoed args, got %q", tr.Result)
	}
}

func TestHandleToolCallCapturesToolLevelError(t *testing.T) {
	p := testPlugin()
	params, _ := json.Marshal(toolCallParams{Name: "boom", Args: json.RawMessage(`{}`)})
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 4, Method: "tool.call", Params: params})
	if resp.Error != "" {
		t.Fatalf("tool-level errors should be inside the result payload, not the RPC error: %s", resp.Error)
	}
	var tr toolCallResult
	if err := json.Unmarshal(resp.Result, &tr); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if tr.Error != "tool failed" {
		t.Errorf("expected tool error 'tool failed', got %q", tr.Error)
	}
}

func TestHandleToolCallUnknownToolReturnsRPCError(t *testing.T) {
	p := testPlugin()
	params, _ := json.Marshal(toolCallParams{Name: "nonexistent", Args: json.RawMessage(`{}`)})
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 5, Method: "tool.call", Params: params})
	if resp.Error == "" {
		t.Fatal("expected an RPC-level error for an unknown tool")
	}
}

func TestHandleToolCallMalformedParamsReturnsRPCError(t *testing.T) {
	p := testPlugin()
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 6, Method: "tool.call", Params: json.RawMessage(`not json`)})
	if resp.Error == "" {
		t.Fatal("expected an RPC-level error for malformed params")
	}
}

func TestHandleTeardownReturnsEmptyResult(t *testing.T) {
	p := testPlugin()
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 7, Method: "teardown"})
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
}

func TestHandleUnknownMethodReturnsRPCError(t *testing.T) {
	p := testPlugin()
	resp := handle(context.Background(), p, toolsMap(p), rpcRequest{ID: 8, Method: "nonexistent"})
	if resp.Error == "" {
		t.Fatal("expected an RPC-level error for an unknown method")
	}
}
