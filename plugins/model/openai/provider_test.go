package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thkx/loom/kernel/api"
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
