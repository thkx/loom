package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
)

func TestChatParsesProviderUsageDetails(t *testing.T) {
	tests := []struct {
		name  string
		usage string
		want  api.Usage
	}{
		{
			name:  "DeepSeek cache hit and miss",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_hit_tokens":70,"prompt_cache_miss_tokens":30}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true, CacheHit: 70, CacheMiss: 30, CacheUsageAvailable: true},
		},
		{
			name:  "OpenAI cached tokens and derived miss",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":60},"completion_tokens_details":{"reasoning_tokens":8}}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true, CacheHit: 60, CacheMiss: 40, CacheUsageAvailable: true, Reasoning: 8, ReasoningUsageAvailable: true},
		},
		{
			name:  "provider without optional metrics",
			usage: `{"prompt_tokens":100,"completion_tokens":20}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
		{
			name:  "cache miss without hit is unavailable",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_miss_tokens":30}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
		{
			name:  "invalid cache hit is unavailable",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_hit_tokens":120}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
		{
			name:  "inconsistent cache hit and miss is unavailable",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_hit_tokens":70,"prompt_cache_miss_tokens":20}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
		{
			name:  "negative token counts are unavailable",
			usage: `{"prompt_tokens":-1,"completion_tokens":20}`,
			want:  api.Usage{},
		},
		{
			name:  "negative cache miss is unavailable",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_hit_tokens":70,"prompt_cache_miss_tokens":-1}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
		{
			name:  "negative reasoning tokens are unavailable",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"completion_tokens_details":{"reasoning_tokens":-1}}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
		{
			name:  "reasoning tokens above completion are unavailable",
			usage: `{"prompt_tokens":100,"completion_tokens":20,"completion_tokens_details":{"reasoning_tokens":21}}`,
			want:  api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":` + tt.usage + `}`))
			}))
			defer server.Close()

			provider := New(server.URL)
			provider.Client = server.Client()
			got, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{})
			if err != nil {
				t.Fatalf("Chat() error = %v", err)
			}
			if got.Usage != tt.want {
				t.Errorf("Usage = %+v, want %+v", got.Usage, tt.want)
			}
		})
	}
}

func TestChatPreservesToolCallingWireContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("Authorization = %q, want bearer test key", got)
		}
		var request struct {
			Model       string        `json:"model"`
			Messages    []api.Message `json:"messages"`
			Tools       []api.ToolDef `json:"tools"`
			Temperature float32       `json:"temperature"`
			MaxTokens   int           `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if request.Model != "integration-model" || request.MaxTokens != 321 || request.Temperature != 0.25 {
			t.Errorf("request settings = model:%q max_tokens:%d temperature:%v", request.Model, request.MaxTokens, request.Temperature)
		}
		if len(request.Messages) != 2 ||
			request.Messages[0].Role != "assistant" ||
			len(request.Messages[0].ToolCalls) != 1 ||
			request.Messages[0].ToolCalls[0].ID != "call-1" ||
			request.Messages[0].ToolCalls[0].Function.Name != "write_file" ||
			request.Messages[1].Role != "tool" ||
			request.Messages[1].ToolCallID != "call-1" {
			t.Errorf("tool transcript was not preserved: %+v", request.Messages)
		}
		if len(request.Tools) != 1 ||
			request.Tools[0].Function.Name != "write_file" ||
			string(request.Tools[0].Function.Parameters) != `{"type":"object","properties":{"path":{"type":"string"}}}` {
			t.Errorf("tool definition was not preserved: %+v", request.Tools)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-2","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"out.txt\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":5}}`))
	}))
	defer server.Close()

	provider := New(server.URL)
	provider.Client = server.Client()
	var call api.ToolCall
	call.ID = "call-1"
	call.Type = "function"
	call.Function.Name = "write_file"
	call.Function.Arguments = `{"path":"in.txt"}`
	got, err := provider.Chat(context.Background(), "test-key", "integration-model", api.Request{
		Messages: []api.Message{
			{Role: "assistant", ToolCalls: []api.ToolCall{call}},
			{Role: "tool", ToolCallID: "call-1", Content: "written"},
		},
		Tools: []api.ToolDef{{
			Type: "function",
			Function: api.FunctionDef{
				Name:       "write_file",
				Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			},
		}},
		Temperature: 0.25,
		MaxTokens:   321,
	})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if got.FinishReason != "tool_calls" || len(got.ToolCalls) != 1 ||
		got.ToolCalls[0].ID != "call-2" ||
		got.ToolCalls[0].Function.Name != "write_file" ||
		got.ToolCalls[0].Function.Arguments != `{"path":"out.txt"}` {
		t.Fatalf("tool response = %+v", got)
	}
	if !got.Usage.TokenUsageAvailable || got.Usage.Prompt != 12 || got.Usage.Completion != 5 {
		t.Fatalf("tool response usage = %+v", got.Usage)
	}
}

func TestChatClassifiesHTTPFailures(t *testing.T) {
	tests := []struct {
		status    int
		retryable bool
	}{
		{status: http.StatusBadRequest, retryable: false},
		{status: http.StatusNotFound, retryable: false},
		{status: http.StatusRequestTimeout, retryable: false},
		{status: http.StatusTooEarly, retryable: false},
		{status: http.StatusUnauthorized, retryable: true},
		{status: http.StatusForbidden, retryable: true},
		{status: http.StatusPaymentRequired, retryable: true},
		{status: http.StatusTooManyRequests, retryable: true},
		{status: http.StatusInternalServerError, retryable: true},
	}

	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "provider failure", tt.status)
			}))
			defer server.Close()

			provider := New(server.URL)
			provider.Client = server.Client()
			_, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{})
			if err == nil {
				t.Fatal("Chat() error = nil, want HTTP error")
			}
			var retryable *keypool.RetryableError
			gotRetryable := errors.As(err, &retryable)
			if gotRetryable != tt.retryable {
				t.Fatalf("RetryableError = %v, want %v (err: %v)", gotRetryable, tt.retryable, err)
			}
			if tt.retryable && retryable.Status != tt.status {
				t.Errorf("retryable status = %d, want %d", retryable.Status, tt.status)
			}
		})
	}
}

func TestChatDoesNotFollowRedirects(t *testing.T) {
	var redirected bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/completions":
			http.Redirect(w, r, "/redirect-target", http.StatusTemporaryRedirect)
		case "/redirect-target":
			redirected = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"unexpected"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// Keep New's default client so this verifies the production redirect policy.
	provider := New(server.URL)
	_, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{})
	if err == nil || !strings.Contains(err.Error(), "http 307") {
		t.Fatalf("Chat() error = %v, want HTTP 307 response", err)
	}
	if redirected {
		t.Fatal("provider followed a redirect for a non-idempotent chat request")
	}
}

func TestChatReturnsContextCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	provider := New(server.URL)
	provider.Client = server.Client()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := provider.Chat(ctx, "test-key", "test-model", api.Request{})
		done <- err
	}()

	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Chat() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Chat() did not return after context cancellation")
	}
}

func TestChatBoundsResponseBodyReadWithClientTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()

	provider := New(server.URL)
	if provider.Client.Timeout != maxProviderRequestDuration {
		t.Fatalf("client timeout = %s, want %s", provider.Client.Timeout, maxProviderRequestDuration)
	}
	// Keep this regression test fast while exercising the same whole-request
	// timeout that protects callers whose contexts have no deadline.
	provider.Client.Timeout = 25 * time.Millisecond
	started := time.Now()
	if _, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{}); err == nil {
		t.Fatal("Chat() error = nil, want timeout while reading response body")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("Chat() took %s after the client timeout", elapsed)
	}
}

func TestChatRejectsMalformedAndTrailingJSON(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"choices":[`},
		{name: "trailing JSON", body: `{"choices":[{"message":{"role":"assistant","content":"ok"}}]} {}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			provider := New(server.URL)
			provider.Client = server.Client()
			if _, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{}); err == nil {
				t.Fatal("Chat() error = nil, want invalid JSON error")
			}
		})
	}
}

func TestChatRejectsOversizedProviderResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"padding":"` + strings.Repeat("x", maxProviderResponseBytes) + `"}`))
	}))
	defer server.Close()
	provider := New(server.URL)
	provider.Client = server.Client()
	if _, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{}); err == nil {
		t.Fatal("Chat() error = nil, want oversized response error")
	}
}
