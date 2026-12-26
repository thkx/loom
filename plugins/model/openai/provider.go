// Package openai 原样迁移 agentflow internal/llm.OpenAICompat：适用于 OpenAI、
// DeepSeek、通义千问兼容模式、Moonshot 等任何 OpenAI 兼容接口。非流式版本（骨架先不接流式）。
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/keypool"
)

const (
	maxProviderResponseBytes   = 32 << 20
	maxProviderRequestDuration = 10 * time.Minute
)

type Provider struct {
	BaseURL string
	Client  *http.Client
}

func New(baseURL string) *Provider {
	return &Provider{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client: &http.Client{
			Timeout: maxProviderRequestDuration,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				// Provider calls are non-idempotent POSTs. Do not silently replay them
				// or rewrite their method when an endpoint responds with a redirect.
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ResponseHeaderTimeout: 90 * time.Second,
				IdleConnTimeout:       90 * time.Second,
			}},
	}
}

type wireReq struct {
	Model       string        `json:"model"`
	Messages    []api.Message `json:"messages"`
	Tools       []api.ToolDef `json:"tools,omitempty"`
	Temperature float32       `json:"temperature,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

func (p *Provider) Chat(ctx context.Context, key string, model string, req api.Request) (*api.Response, error) {
	body, err := json.Marshal(wireReq{Model: model, Messages: req.Messages, Tools: req.Tools,
		Temperature: req.Temperature, MaxTokens: req.MaxTokens})
	if err != nil {
		return nil, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Authorization", "Bearer "+key)
	hr.Header.Set("Content-Type", "application/json")
	resp, err := p.Client.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &keypool.RetryableError{Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		e := fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
		if resp.StatusCode == 429 || resp.StatusCode == 401 || resp.StatusCode == 402 || resp.StatusCode == 403 || resp.StatusCode >= 500 {
			return nil, &keypool.RetryableError{Status: resp.StatusCode, Err: e}
		}
		return nil, e
	}
	var out struct {
		Choices []struct {
			Message      api.Message `json:"message"`
			FinishReason string      `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     *int `json:"prompt_tokens"`
			CompletionTokens *int `json:"completion_tokens"`
			PromptCacheHit   *int `json:"prompt_cache_hit_tokens"`
			PromptCacheMiss  *int `json:"prompt_cache_miss_tokens"`
			PromptDetails    struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionDetails struct {
				ReasoningTokens *int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderResponseBytes+1))
	if err != nil {
		return nil, &keypool.RetryableError{Err: err}
	}
	if len(raw) > maxProviderResponseBytes {
		return nil, fmt.Errorf("provider response exceeds %d bytes", maxProviderResponseBytes)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, &keypool.RetryableError{Err: err}
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("empty choices")
	}
	c := out.Choices[0]
	// Parse accounting data before validating whether the response is safe to
	// expose. A rejected completion can still incur billable provider usage.
	usage := api.Usage{}
	if out.Usage.PromptTokens != nil && out.Usage.CompletionTokens != nil &&
		*out.Usage.PromptTokens >= 0 && *out.Usage.CompletionTokens >= 0 {
		usage.Prompt = *out.Usage.PromptTokens
		usage.Completion = *out.Usage.CompletionTokens
		usage.TokenUsageAvailable = true
	}
	cacheHit := out.Usage.PromptCacheHit
	if cacheHit == nil {
		cacheHit = out.Usage.PromptDetails.CachedTokens
	}
	cacheMiss := out.Usage.PromptCacheMiss
	if cacheHit != nil && *cacheHit >= 0 {
		switch {
		case cacheMiss != nil && *cacheMiss >= 0:
			// When total input usage is known, hit + miss must account for it
			// exactly. Reject inconsistent provider metrics instead of showing
			// a plausible but incorrect cache ratio.
			if !usage.TokenUsageAvailable ||
				(*cacheHit <= usage.Prompt && *cacheMiss == usage.Prompt-*cacheHit) {
				usage.CacheHit = *cacheHit
				usage.CacheMiss = *cacheMiss
				usage.CacheUsageAvailable = true
			}
		case cacheMiss == nil && usage.TokenUsageAvailable && *cacheHit <= usage.Prompt:
			usage.CacheHit = *cacheHit
			usage.CacheMiss = usage.Prompt - *cacheHit
			usage.CacheUsageAvailable = true
		}
	}
	if reasoning := out.Usage.CompletionDetails.ReasoningTokens; reasoning != nil &&
		*reasoning >= 0 && (!usage.TokenUsageAvailable || *reasoning <= usage.Completion) {
		usage.Reasoning = *reasoning
		usage.ReasoningUsageAvailable = true
	}
	result := &api.Response{
		Content: c.Message.Content, ToolCalls: c.Message.ToolCalls, FinishReason: c.FinishReason,
		Usage: usage, Model: model,
	}
	// Only a provider-declared normal stop or completed tool-call turn is safe
	// to expose as a successful response. Return the response alongside the
	// error so the Router can account for trustworthy usage without executing it.
	switch c.FinishReason {
	case "stop":
		if len(c.Message.ToolCalls) != 0 {
			return result, fmt.Errorf("provider response has tool calls with finish reason stop")
		}
	case "tool_calls":
		if len(c.Message.ToolCalls) == 0 {
			return result, fmt.Errorf("provider response has finish reason tool_calls without tool calls")
		}
	default:
		return result, fmt.Errorf("provider response is incomplete: finish reason %q", c.FinishReason)
	}
	return result, nil
}
