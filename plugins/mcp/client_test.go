package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// fakeTransport is an in-memory transport.Spawn one directly inside a test
// and wire its handler functions, instead of starting a real subprocess or
// HTTP server -- Client's negotiation/listing/calling logic is pure protocol
// handling and shouldn't need a real transport to exercise.
type fakeTransport struct {
	onCall   func(method string, params any) (*rpcMessage, error)
	onNotify func(method string, params any) error
	closed   bool
}

func (f *fakeTransport) call(ctx context.Context, method string, params any) (*rpcMessage, error) {
	if f.onCall == nil {
		return nil, errors.New("fakeTransport: no onCall handler configured")
	}
	return f.onCall(method, params)
}

func (f *fakeTransport) notify(ctx context.Context, method string, params any) error {
	if f.onNotify == nil {
		return nil
	}
	return f.onNotify(method, params)
}

func (f *fakeTransport) setNotify(func(*rpcMessage)) {}

func (f *fakeTransport) close() error {
	f.closed = true
	return nil
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	return b
}

func TestNegotiateLegacySucceeds(t *testing.T) {
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		if method != "initialize" {
			t.Fatalf("expected initialize, got %s", method)
		}
		return &rpcMessage{Result: mustJSON(t, initializeResult{ProtocolVersion: LegacyVersion})}, nil
	}}
	c := &Client{name: "srv"}
	if _, err := c.finishConnect(context.Background(), ft); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.modern {
		t.Error("expected legacy negotiation, got modern=true")
	}
	if c.version != LegacyVersion {
		t.Errorf("expected version %s, got %s", LegacyVersion, c.version)
	}
}

func TestNegotiateFallsBackToModernOnMethodNotFound(t *testing.T) {
	calls := []string{}
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		calls = append(calls, method)
		switch method {
		case "initialize":
			return &rpcMessage{Error: &RPCError{Code: CodeMethodNotFound, Message: "no such method"}}, nil
		case "server/discover":
			return &rpcMessage{Result: mustJSON(t, discoverResult{})}, nil
		}
		t.Fatalf("unexpected method %s", method)
		return nil, nil
	}}
	c := &Client{name: "srv"}
	if _, err := c.finishConnect(context.Background(), ft); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !c.modern {
		t.Error("expected to fall back to modern protocol")
	}
	if len(calls) != 2 || calls[0] != "initialize" || calls[1] != "server/discover" {
		t.Errorf("expected [initialize, server/discover] in order, got %v", calls)
	}
}

func TestNegotiateDoesNotFallBackOnOtherErrors(t *testing.T) {
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		if method == "initialize" {
			return &rpcMessage{Error: &RPCError{Code: -32000, Message: "internal error"}}, nil
		}
		t.Fatalf("should not have tried %s after a non-method-not-found error", method)
		return nil, nil
	}}
	c := &Client{name: "srv"}
	if _, err := c.finishConnect(context.Background(), ft); err == nil {
		t.Fatal("expected negotiate to surface the non-method-not-found error")
	}
}

func TestNegotiateModernPicksServerSupportedVersion(t *testing.T) {
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		switch method {
		case "initialize":
			return &rpcMessage{Error: &RPCError{Code: CodeMethodNotFound}}, nil
		case "server/discover":
			return &rpcMessage{Result: mustJSON(t, discoverResult{SupportedVersions: []string{"2025-01-01"}})}, nil
		}
		return nil, nil
	}}
	c := &Client{name: "srv"}
	if _, err := c.finishConnect(context.Background(), ft); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.version != "2025-01-01" {
		t.Errorf("expected to adopt server's supported version, got %s", c.version)
	}
}

func TestListToolsFollowsPagination(t *testing.T) {
	page := 0
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		switch method {
		case "initialize":
			return &rpcMessage{Result: mustJSON(t, initializeResult{ProtocolVersion: LegacyVersion})}, nil
		case "tools/list":
			page++
			if page == 1 {
				return &rpcMessage{Result: mustJSON(t, listToolsResult{
					Tools: []rawTool{{Name: "tool1"}}, NextCursor: "cursor2"})}, nil
			}
			return &rpcMessage{Result: mustJSON(t, listToolsResult{Tools: []rawTool{{Name: "tool2"}}})}, nil
		}
		return nil, nil
	}}
	c, err := connectFake(ft)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	tools, err := c.ListTools(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "tool1" || tools[1].Name != "tool2" {
		t.Errorf("expected both pages of tools, got %v", tools)
	}
	if page != 2 {
		t.Errorf("expected exactly 2 tools/list calls, got %d", page)
	}
}

func TestCallToolFormatsTextResult(t *testing.T) {
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		switch method {
		case "initialize":
			return &rpcMessage{Result: mustJSON(t, initializeResult{ProtocolVersion: LegacyVersion})}, nil
		case "tools/call":
			return &rpcMessage{Result: mustJSON(t, callResult{
				Content: []contentBlock{{Type: "text", Text: "hello world"}}})}, nil
		}
		return nil, nil
	}}
	c, err := connectFake(ft)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out, err := c.CallTool(context.Background(), "echo", json.RawMessage(`{"x":1}`), 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "hello world" {
		t.Errorf("expected formatted text result, got %q", out)
	}
}

func TestCallToolReportsToolLevelError(t *testing.T) {
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		switch method {
		case "initialize":
			return &rpcMessage{Result: mustJSON(t, initializeResult{ProtocolVersion: LegacyVersion})}, nil
		case "tools/call":
			return &rpcMessage{Result: mustJSON(t, callResult{
				Content: []contentBlock{{Type: "text", Text: "boom"}}, IsError: true})}, nil
		}
		return nil, nil
	}}
	c, err := connectFake(ft)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_, err = c.CallTool(context.Background(), "bad_tool", nil, 0)
	if err == nil {
		t.Fatal("expected an error when the tool reports isError=true")
	}
}

func TestServeRequestRejectsUnsupportedMethodsByDefault(t *testing.T) {
	c := &Client{name: "srv"} // no Elicitor/Sampler configured
	_, rpcErr := c.serveRequest(context.Background(), "elicitation/create", nil)
	if rpcErr == nil || rpcErr.Code != CodeMethodNotFound {
		t.Errorf("expected method-not-found for elicitation without an Elicitor, got %v", rpcErr)
	}
	_, rpcErr = c.serveRequest(context.Background(), "sampling/createMessage", nil)
	if rpcErr == nil || rpcErr.Code != CodeMethodNotFound {
		t.Errorf("expected method-not-found for sampling without a Sampler, got %v", rpcErr)
	}
}

func TestServeRequestAnswersPing(t *testing.T) {
	c := &Client{name: "srv"}
	res, rpcErr := c.serveRequest(context.Background(), "ping", nil)
	if rpcErr != nil {
		t.Fatalf("unexpected error answering ping: %v", rpcErr)
	}
	if res == nil {
		t.Error("expected a non-nil result for ping")
	}
}

func TestCloseClosesUnderlyingTransport(t *testing.T) {
	ft := &fakeTransport{onCall: func(method string, params any) (*rpcMessage, error) {
		return &rpcMessage{Result: mustJSON(t, initializeResult{ProtocolVersion: LegacyVersion})}, nil
	}}
	c, err := connectFake(ft)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ft.closed {
		t.Error("expected Close() to close the underlying transport")
	}
}

// connectFake drives Client through finishConnect with a fakeTransport, factoring out the
// repeated "new Client + finishConnect" pattern used by several tests above.
func connectFake(ft *fakeTransport) (*Client, error) {
	c := &Client{name: "srv"}
	return c.finishConnect(context.Background(), ft)
}
