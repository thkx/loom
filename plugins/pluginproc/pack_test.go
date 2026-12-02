package pluginproc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

// fakeProc 是 childProc 的内存假实现——直接按 method 分发到配置的处理函数，
// 不需要真实子进程，和 plugins/mcp 的 fakeTransport 是同一个既有模式。
type fakeProc struct {
	onCall func(method string, params any) (*rpcResponse, error)
	closed bool
}

func (f *fakeProc) call(ctx context.Context, method string, params any) (*rpcResponse, error) {
	if f.onCall == nil {
		return nil, errors.New("fakeProc: no onCall handler configured")
	}
	return f.onCall(method, params)
}

func (f *fakeProc) close() error {
	f.closed = true
	return nil
}

// fakeContext 实现 api.Context 的最小子集——这个包的测试只关心 Provide 被调用
// 了哪些工具，其它方法给空实现。
type fakeContext struct {
	provided map[string]any
}

func newFakeContext() *fakeContext { return &fakeContext{provided: map[string]any{}} }

func (c *fakeContext) Provide(slot api.SlotName, name string, impl any) error {
	c.provided[name] = impl
	return nil
}
func (c *fakeContext) Hook(ev api.HookEvent, fn api.HookFunc, opts ...api.HookOpt) {}
func (c *fakeContext) Get(slot api.SlotName, name string) (any, bool)             { return nil, false }
func (c *fakeContext) Logger() func(format string, args ...any) {
	return func(format string, args ...any) {}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	return b
}

func TestSetupRegistersToolsFromSubprocess(t *testing.T) {
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		switch method {
		case "manifest":
			return &rpcResponse{Result: mustJSON(t, api.Manifest{Name: "remote-plugin"})}, nil
		case "setup":
			return &rpcResponse{Result: mustJSON(t, setupResult{Tools: []ToolSpec{
				{Name: "remote_tool", Description: "does a thing", DefaultAction: int(api.Confirm), Declared: true},
			}})}, nil
		}
		t.Fatalf("unexpected method %s", method)
		return nil, nil
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	ctx := newFakeContext()
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	impl, ok := ctx.provided["remote_tool"]
	if !ok {
		t.Fatal("expected remote_tool to be provided")
	}
	tool, ok := impl.(*api.Tool)
	if !ok {
		t.Fatalf("expected *api.Tool, got %T", impl)
	}
	if tool.Description != "does a thing" || tool.DefaultAction != api.Confirm || !tool.Declared {
		t.Errorf("unexpected tool metadata: %+v", tool)
	}
}

func TestSetupFailsWhenManifestCallErrors(t *testing.T) {
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		return nil, errors.New("subprocess did not respond")
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	if err := p.Setup(newFakeContext()); err == nil {
		t.Fatal("expected error when manifest call fails")
	}
	if !fp.closed {
		t.Error("expected transport to be closed after a failed Setup")
	}
}

func TestSetupFailsWhenSetupResponseIsMalformed(t *testing.T) {
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		if method == "manifest" {
			return &rpcResponse{Result: mustJSON(t, api.Manifest{})}, nil
		}
		return &rpcResponse{Result: json.RawMessage(`not valid json`)}, nil
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	if err := p.Setup(newFakeContext()); err == nil {
		t.Fatal("expected error for malformed setup response")
	}
	if !fp.closed {
		t.Error("expected transport to be closed after a failed Setup")
	}
}

func TestProxyToolForwardsCallAndReturnsResult(t *testing.T) {
	var capturedArgs json.RawMessage
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		if method != "tool.call" {
			t.Fatalf("expected tool.call, got %s", method)
		}
		tcp := params.(toolCallParams)
		capturedArgs = tcp.Args
		return &rpcResponse{Result: mustJSON(t, toolCallResult{Result: "ok"})}, nil
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	tool := p.newProxyTool(ToolSpec{Name: "echo"})

	out, err := tool.Fn(context.Background(), json.RawMessage(`{"x":1}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "ok" {
		t.Errorf("expected 'ok', got %q", out)
	}
	if string(capturedArgs) != `{"x":1}` {
		t.Errorf("expected args forwarded verbatim, got %s", capturedArgs)
	}
}

func TestProxyToolReturnsToolLevelError(t *testing.T) {
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		return &rpcResponse{Result: mustJSON(t, toolCallResult{Error: "boom"})}, nil
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	tool := p.newProxyTool(ToolSpec{Name: "boomy"})

	_, err := tool.Fn(context.Background(), json.RawMessage(`{}`))
	if err == nil || err.Error() != "boom" {
		t.Errorf("expected tool-level error 'boom', got %v", err)
	}
}

func TestProxyToolPropagatesRPCError(t *testing.T) {
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		return &rpcResponse{Error: "subprocess crashed"}, nil
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	tool := p.newProxyTool(ToolSpec{Name: "any"})

	_, err := tool.Fn(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("expected an error when the RPC response carries Error")
	}
}

func TestTeardownCallsTeardownMethodAndClosesTransport(t *testing.T) {
	var calledTeardown bool
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		if method == "teardown" {
			calledTeardown = true
		}
		return &rpcResponse{Result: json.RawMessage(`{}`)}, nil
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	if err := p.Teardown(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !calledTeardown {
		t.Error("expected teardown method to be called")
	}
	if !fp.closed {
		t.Error("expected transport to be closed")
	}
}

func TestTeardownClosesTransportEvenWhenTeardownCallFails(t *testing.T) {
	fp := &fakeProc{onCall: func(method string, params any) (*rpcResponse, error) {
		return nil, errors.New("subprocess unresponsive")
	}}
	p := &Pack{Command: "irrelevant", t: fp}
	if err := p.Teardown(); err != nil {
		t.Fatalf("Teardown itself should not fail just because the RPC call failed: %v", err)
	}
	if !fp.closed {
		t.Error("expected transport to still be closed")
	}
}

func TestTeardownIsNoOpWhenNeverSetUp(t *testing.T) {
	p := &Pack{Command: "irrelevant"}
	if err := p.Teardown(); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestManifestDefaultsNameFromCommand(t *testing.T) {
	p := &Pack{Command: "my-tool"}
	m := p.Manifest()
	if m.Name != "pluginproc.my-tool" {
		t.Errorf("expected default name, got %q", m.Name)
	}
	if m.Kind != "process" {
		t.Errorf("expected Kind=process, got %q", m.Kind)
	}
}

func TestManifestUsesExplicitName(t *testing.T) {
	p := &Pack{Command: "my-tool", Name: "custom-name"}
	m := p.Manifest()
	if m.Name != "custom-name" {
		t.Errorf("expected explicit name, got %q", m.Name)
	}
}
