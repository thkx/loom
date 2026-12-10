package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestChatParsesDeepSeekCacheUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"prompt_cache_hit_tokens":70,"prompt_cache_miss_tokens":30}}`)
	}))
	defer server.Close()

	provider := New(server.URL + "/v1")
	resp, err := provider.Chat(context.Background(), "test-key", "deepseek-chat", api.Request{})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if resp.Usage.Prompt != 100 || resp.Usage.Completion != 20 {
		t.Fatalf("unexpected token totals: %+v", resp.Usage)
	}
	if !resp.Usage.CacheAvailable || resp.Usage.CacheHit != 70 || resp.Usage.CacheMiss != 30 {
		t.Fatalf("cache accounting not parsed: %+v", resp.Usage)
	}
}

func TestChatParsesOpenAICachedTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":65}}}`)
	}))
	defer server.Close()

	provider := New(server.URL + "/v1")
	resp, err := provider.Chat(context.Background(), "test-key", "gpt-test", api.Request{})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if !resp.Usage.CacheAvailable || resp.Usage.CacheHit != 65 || resp.Usage.CacheMiss != 35 {
		t.Fatalf("expected cache hit/miss split from cached_tokens, got %+v", resp.Usage)
	}
}

func TestChatLeavesCacheUnavailableWhenProviderOmitsFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`)
	}))
	defer server.Close()

	provider := New(server.URL + "/v1")
	resp, err := provider.Chat(context.Background(), "test-key", "generic-model", api.Request{})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if resp.Usage.CacheAvailable || resp.Usage.CacheHit != 0 || resp.Usage.CacheMiss != 0 {
		t.Fatalf("unsupported cache metrics must remain unavailable, got %+v", resp.Usage)
	}
}
