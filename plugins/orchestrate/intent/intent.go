// Package intent 实现文档第 5.1 节"意图分档"：Tier0 直答、Tier1 单 Agent、
// Tier2 模板任务、Tier3 复杂自主任务。Tier3 交给主 Agent 自主规划并按需委派，
// 而不是由分类器预先决定 Agent 数量。先做规则匹配，模型兜底分类做了两层容错：
// 一是对模型输出做更宽松的解析（允许标点/多余文字包裹答案词），二是瞬时错误（超时、
// 限流）重试一次——都不行就退回最安全的默认档 Tier1，不会因为分类失败就拒绝执行任务。
// 文档建议的完整三层（规则 → 嵌入相似度 → fast 模型兜底）里，嵌入相似度那一层还没做。
package intent

import (
	"context"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
)

type Tier int

const (
	Tier0Direct   Tier = iota // 直答，不规划不带工具
	Tier1Single               // 单 Agent + 工具
	Tier2Template             // 模板任务（当前尚未接入模板存储）
	Tier3Dynamic              // 复杂自主任务（主 Agent 自主规划并按需委派）
)

func (t Tier) String() string {
	switch t {
	case Tier0Direct:
		return "direct"
	case Tier1Single:
		return "single_agent"
	case Tier2Template:
		return "template"
	case Tier3Dynamic:
		return "dynamic_plan"
	}
	return "unknown"
}

// Rule 是一条关键词规则：命中 Keywords 任意一个就判给 Tier。
type Rule struct {
	Keywords []string
	Tier     Tier
}

// Classifier 先过规则，规则没命中就用一个 fast 模型做兜底分类。
type Classifier struct {
	Rules         []Rule
	FallbackCall  func(ctx context.Context, req api.Request) (*api.Response, error) // 可为 nil：没有兜底就默认 Tier1
	FallbackRoute string
}

// DefaultRules 给出一组保守的默认规则：复杂、多步骤的任务词命中就交给主 Agent 自主规划；
// 简单问候语/概念问题直接判给 Tier0；其余默认 Tier1（单 Agent 带工具，最常见也最安全的默认档）。
func DefaultRules() []Rule {
	return []Rule{
		{Tier: Tier0Direct, Keywords: []string{"你好", "你是谁", "什么是", "解释一下", "介绍一下"}},
		{Tier: Tier3Dynamic, Keywords: []string{"帮我完成", "分几步", "先...再", "规划一下", "拆解任务",
			"重构", "完整实现", "调研并", "调研、", "写一份报告并"}},
	}
}

// fallbackMaxRetries 瞬时错误（网络超时、限流等）最多重试这么多次；重试间隔很短，
// 因为分类这一步本身就应该快，用户已经在等结果，不值得为了分类重试拖慢整个任务。
const fallbackMaxRetries = 1

// ClassificationTrace preserves the fallback model exchange so the owning Job can
// include its tokens in execution usage after the Job has been created.
type ClassificationTrace struct {
	Request  api.Request
	Response api.Response
}

func (c *Classifier) Classify(ctx context.Context, task string) Tier {
	tier, _ := c.ClassifyWithTrace(ctx, task)
	return tier
}

// ClassifyWithTrace applies the same conservative classification policy as Classify,
// and returns the successful fallback exchange when one was needed.
func (c *Classifier) ClassifyWithTrace(ctx context.Context, task string) (Tier, *ClassificationTrace) {
	for _, r := range c.Rules {
		for _, kw := range r.Keywords {
			if strings.Contains(task, kw) {
				return r.Tier, nil
			}
		}
	}
	if c.FallbackCall == nil {
		return Tier1Single, nil
	}
	var resp *api.Response
	var req api.Request
	var err error
	for attempt := 0; attempt <= fallbackMaxRetries; attempt++ {
		req = api.Request{Route: c.FallbackRoute, Messages: []api.Message{
			{Role: "system", Content: "判断下面这句话属于哪一档，只回答一个词：direct / single_agent / dynamic_plan。" +
				"direct：闲聊或概念问答，不需要工具。single_agent：需要查资料或跑一两个工具就能完成。" +
				"dynamic_plan：需要拆成多个有依赖关系的步骤才能完成，由主 Agent 自主规划并按需委派。不要输出任何其它文字或标点，只输出这一个词。"},
			{Role: "user", Content: task},
		}}
		resp, err = c.FallbackCall(ctx, req)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			break // ctx 已经取消/超时，重试没有意义
		}
		if attempt < fallbackMaxRetries {
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
			}
		}
	}
	if err != nil || resp == nil {
		return Tier1Single, nil // 模型调用失败或没有响应：退回最安全的默认档
	}
	trace := &ClassificationTrace{Request: req, Response: *resp}
	if tier, ok := parseTierWord(resp.Content); ok {
		return tier, trace
	}
	return Tier1Single, trace // 解析失败仍保留真实调用，不能漏掉它的 Token 用量
}

// parseTierWord 从模型输出里找 direct/single_agent/dynamic_plan 三个词之一，容忍模型
// 没有严格照指示只回答一个词的情况——多余的标点、解释性文字、大小写都不影响识别，
// 只要这个词作为独立的词出现在输出里就算命中。优先级：先找更具体的 dynamic_plan，
// 避免 "single_agent" 的输出里意外包含 "direct" 子串之类的误判（目前这三个词互不是
// 子串关系，这里的顺序更多是保险而不是必需）。
func parseTierWord(content string) (Tier, bool) {
	s := strings.ToLower(content)
	switch {
	case strings.Contains(s, "dynamic_plan"):
		return Tier3Dynamic, true
	case strings.Contains(s, "single_agent"):
		return Tier1Single, true
	case strings.Contains(s, "direct"):
		return Tier0Direct, true
	}
	return Tier0Direct, false
}

// Escalate 对应文档第 5.1 节"执行中升级"：Tier1 的 agent 判断自己搞不定时，
// 调用方可以直接把当前 Tier 升一级，而不用重新分类。
func Escalate(t Tier) Tier {
	if t < Tier3Dynamic {
		return t + 1
	}
	return t
}
