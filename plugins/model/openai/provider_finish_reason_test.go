package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
)

func TestChatRejectsIncompleteOrInconsistentFinishReasons(t *testing.T) {
	tests := []struct {
		name         string
		finishReason string
		toolCalls    string
	}{
		{name: "length limit", finishReason: "length"},
		{name: "content filter", finishReason: "content_filter"},
		{name: "missing finish reason"},
		{name: "unknown finish reason", finishReason: "provider_pending"},
		{name: "tool calls without calls", finishReason: "tool_calls"},
		{name: "stop with tool calls", finishReason: "stop", toolCalls: `, "tool_calls":[{"id":"call-1","type":"function","function":{"name":"write_file","arguments":"{}"}}]`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"partial"%s},"finish_reason":%s}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`,
					tt.toolCalls, quoteJSON(tt.finishReason))
			}))
			defer server.Close()

			provider := New(server.URL)
			provider.Client = server.Client()
			got, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{})
			if err == nil {
				t.Fatal("Chat() error = nil, want incomplete response error")
			}
			if got == nil || !got.Usage.TokenUsageAvailable || got.Usage.Prompt != 10 || got.Usage.Completion != 3 {
				t.Fatalf("rejected response must preserve billable usage, got %+v", got)
			}
			var retryable *keypool.RetryableError
			if errors.As(err, &retryable) {
				t.Fatalf("incomplete response was marked retryable: %v", err)
			}
		})
	}
}

func TestChatAcceptsNormalStop(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"complete"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`))
	}))
	defer server.Close()

	provider := New(server.URL)
	provider.Client = server.Client()
	got, err := provider.Chat(context.Background(), "test-key", "test-model", api.Request{})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if got.Content != "complete" || got.FinishReason != "stop" {
		t.Fatalf("response = %+v, want complete stop response", got)
	}
}

func quoteJSON(value string) string {
	if value == "" {
		return "null"
	}
	return fmt.Sprintf("%q", value)
}
