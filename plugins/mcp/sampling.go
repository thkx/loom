// Package mcp 的 sampling 支持：MCP 服务器可以请客户端代为调用模型（规范在 2026-07-28
// 已标记为不推荐，但仍然有效、仍然有服务器在用）。原样迁移 agentflow
// internal/mcp/sampling.go 的解析和校验：只支持纯文本、不带工具的采样，带工具或要求
// 其它上下文的请求直接拒绝。由上层实现 Sampler 接口真正调用模型（走哪个 Router/预算，
// 调用方自己决定），这里只管协议层。
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrSamplingDeclined：用户拒绝，或者客户端没有配置 Sampler（默认不支持）。
var ErrSamplingDeclined = errors.New("用户拒绝了 MCP 服务器的模型调用请求")

// Sampler 由调用方实现：决定要不要批准、选哪个模型、真正调用。
type Sampler interface {
	Sample(ctx context.Context, server string, req SampleRequest) (SampleResult, error)
}

type SampleMessage struct {
	Role string `json:"role"` // user | assistant
	Text string `json:"text"`
}

type SampleRequest struct {
	System        string          `json:"system,omitempty"`
	Messages      []SampleMessage `json:"messages"`
	MaxTokens     int             `json:"max_tokens"`
	Temperature   *float64        `json:"temperature,omitempty"`
	Stop          []string        `json:"stop,omitempty"`
	Hints         []string        `json:"hints,omitempty"` // 服务器建议的模型，只作参考，不强制
	CostPriority  *float64        `json:"cost_priority,omitempty"`
	SpeedPriority *float64        `json:"speed_priority,omitempty"`
	Intelligence  *float64        `json:"intelligence_priority,omitempty"`
}

type SampleResult struct {
	Text       string
	Model      string
	StopReason string // endTurn | maxTokens | stopSequence
}

const (
	maxSampleMessages = 100
	maxSampleChars    = 200000
)

// parseSample 只接受纯文本消息；带工具、图片、音频或要求包含其他服务器上下文的请求一律拒绝——
// 客户端没有声明支持这些能力，收到了也不该当真去满足。
func parseSample(raw json.RawMessage) (SampleRequest, error) {
	var p struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		SystemPrompt     string          `json:"systemPrompt"`
		MaxTokens        int             `json:"maxTokens"`
		Temperature      *float64        `json:"temperature"`
		StopSequences    []string        `json:"stopSequences"`
		IncludeContext   string          `json:"includeContext"`
		Tools            json.RawMessage `json:"tools"`
		ModelPreferences *struct {
			Hints []struct {
				Name string `json:"name"`
			} `json:"hints"`
			CostPriority         *float64 `json:"costPriority"`
			SpeedPriority        *float64 `json:"speedPriority"`
			IntelligencePriority *float64 `json:"intelligencePriority"`
		} `json:"modelPreferences"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return SampleRequest{}, fmt.Errorf("采样请求不合法：%w", err)
	}
	if len(p.Tools) > 0 && string(p.Tools) != "null" && string(p.Tools) != "[]" {
		return SampleRequest{}, errors.New("不支持带工具的采样")
	}
	if p.IncludeContext != "" && p.IncludeContext != "none" {
		return SampleRequest{}, errors.New("不提供其他服务器的上下文（includeContext）")
	}
	if p.MaxTokens <= 0 {
		return SampleRequest{}, errors.New("maxTokens 必须大于 0")
	}
	if len(p.Messages) == 0 || len(p.Messages) > maxSampleMessages {
		return SampleRequest{}, fmt.Errorf("消息数必须在 1~%d 之间", maxSampleMessages)
	}
	r := SampleRequest{System: p.SystemPrompt, MaxTokens: p.MaxTokens, Temperature: p.Temperature, Stop: p.StopSequences}
	total := len([]rune(p.SystemPrompt))
	for _, m := range p.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			return r, fmt.Errorf("不支持的角色 %q", m.Role)
		}
		text, err := sampleTextOnly(m.Content)
		if err != nil {
			return r, err
		}
		total += len([]rune(text))
		r.Messages = append(r.Messages, SampleMessage{Role: m.Role, Text: text})
	}
	if total > maxSampleChars {
		return r, fmt.Errorf("采样内容太长（%d 字）", total)
	}
	if mp := p.ModelPreferences; mp != nil {
		for _, h := range mp.Hints {
			if h.Name != "" {
				r.Hints = append(r.Hints, h.Name)
			}
		}
		r.CostPriority, r.SpeedPriority, r.Intelligence = mp.CostPriority, mp.SpeedPriority, mp.IntelligencePriority
	}
	return r, nil
}

// sampleTextOnly：content 可以是单个内容块或数组，只接受 text 类型。
func sampleTextOnly(raw json.RawMessage) (string, error) {
	var blocks []contentBlock
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &blocks); err != nil {
			return "", err
		}
	} else {
		var b contentBlock
		if err := json.Unmarshal(raw, &b); err != nil {
			return "", err
		}
		blocks = []contentBlock{b}
	}
	var parts []string
	for _, b := range blocks {
		if b.Type != "text" {
			return "", fmt.Errorf("只支持文本内容，不支持 %s", b.Type)
		}
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "\n"), nil
}

func (r SampleResult) wire() map[string]any {
	stop := r.StopReason
	if stop == "" {
		stop = "endTurn"
	}
	return map[string]any{"role": "assistant", "content": map[string]any{"type": "text", "text": r.Text},
		"model": r.Model, "stopReason": stop}
}

// sample 解析、交给调用方实现的 Sampler；没有配置 Sampler 时直接拒绝。
func (c *Client) sample(ctx context.Context, params json.RawMessage) (map[string]any, error) {
	if c.sampler == nil {
		return nil, ErrSamplingDeclined
	}
	req, err := parseSample(params)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrSamplingDeclined, err)
	}
	res, err := c.sampler.Sample(ctx, c.name, req)
	if err != nil {
		return nil, err
	}
	return res.wire(), nil
}
