// Package refine 实现通用的"生成 → 校验 → 修改"循环（原样迁移 agentflow internal/refine
// 的核心逻辑，砍掉了 LinUCB/Policy 反馈学习和决策日志——Loom 现在的路由是固定降级链，
// 没有可以喂反馈的 bandit；这部分一起迁移等 LinUCB 路由迁移时再补）。
//
// 领域包只需要提供生成者（一个 session.Agent）、校验者和一段"修改意见"的提示词模板：
// 写代码时校验者可以是代码审查，旅行规划时可以是行程检查（日期、预算、交通时间）。
package refine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
)

// Verdict 是校验结果。字段名和 agentflow 保持一致，方便理解来源。
type Verdict struct {
	Approved bool     `json:"approved"`
	Score    int      `json:"score"`   // 0-100
	Issues   []string `json:"issues"`  // 必须修改的问题
	Suggest  []string `json:"suggest"` // 可选建议
}

func (v Verdict) Pass(passScore int) bool {
	return v.Approved && len(v.Issues) == 0 && v.Score >= passScore
}

// Verifier 校验一次生成结果。可以是模型驱动的 LLMVerifier，也可以是任何程序性检查
// （跑测试、检查格式）——只要实现这个接口。
type Verifier interface {
	Verify(ctx context.Context, task, output string) (Verdict, error)
}

type Round struct {
	N       int
	Output  string
	Verdict Verdict
	Model   string // 本轮生成实际使用的模型别名（从 session.Agent 最后一次调用的 Response.Model 取）
}

// Params 是跨领域通用的参数。
type Params struct {
	MaxRounds int
	PassScore int
}

// Prompts 由调用方（场景包）提供的领域相关提示词。
type Prompts struct {
	// Revise 校验没通过时发给生成者的消息模板，三个 %v 分别是分数、问题列表、建议列表。
	Revise string
}

const DefaultRevise = "校验未通过（%v 分）。必须修复：\n- %v\n建议：\n- %v\n请输出完整的修改后结果。"

// Loop 执行"生成 → 校验 → 修改"的多轮循环。和文档第 11.2 节的关系：
// 这是 Level 1（原 agent 重试，带着失败原因）的一种具体实现，不是 Level 2 的 replan——
// 失败原因来自校验者而不是异常检测，重试范围是同一个生成者而不是重新规划 DAG。
type Loop struct {
	Params
	Generator *session.Agent
	Sess      *session.Session // 可为 nil：refine 不一定跑在一个顶层 Session 里
	Verifier  Verifier
	Prompts   Prompts

	// OnRound 每轮校验完成后调用（verr==nil 时才有意义的分数），可为 nil。
	// 这是 refine 包和 plugins/llm/bandit 之间的唯一耦合点：refine 本身不 import router/bandit，
	// 调用方（如 loop.App）可以在这里把分数转成 reward 喂给 Router.Feedback，
	// 原样对应 agentflow Loop.learn 的"用校验分数更新路由策略"，只是搬到了调用方负责。
	// model 是这一轮生成实际用的模型别名（session.Agent 的 Call 返回的 Response.Model），
	// 不是 agent 名字——反馈要落到具体的 (route, model) 臂上，而不是 agent 这个更高层的概念。
	OnRound func(round int, score int, approved bool, model string)
}

// Run 执行循环，直到通过校验、连续两轮分数不再提升、或轮数用完。
// 返回最高分的那一轮输出（即使没通过），以及完整的轮次记录供调用方展示/落库。
func (f *Loop) Run(ctx context.Context, task string) (string, []Round, error) {
	if f.Generator == nil || f.Verifier == nil {
		return "", nil, errors.New("refine: Generator 和 Verifier 都不能为空")
	}
	revise := f.Prompts.Revise
	if revise == "" {
		revise = DefaultRevise
	}
	maxRounds := f.MaxRounds
	if maxRounds <= 0 {
		maxRounds = 3
	}

	var rounds []Round
	history := []api.Message{
		{Role: "system", Content: f.Generator.Def.System},
		{Role: "user", Content: "需求：\n" + task},
	}
	var best Round
	stale := 0

	// usedModel 捕获生成者这一轮实际用的模型别名：包一层 Call，记录最后一次成功调用
	// 返回的 Response.Model，而不是改 session.Agent 的接口（它对外只返回字符串结果）。
	var usedModel string
	origCall := f.Generator.Call
	wrapped := *f.Generator
	wrapped.Call = func(ctx context.Context, req api.Request) (*api.Response, error) {
		resp, err := origCall(ctx, req)
		if err == nil && resp != nil {
			usedModel = resp.Model
		}
		return resp, err
	}

	for n := 1; n <= maxRounds; n++ {
		out, err := wrapped.RunHistory(ctx, f.Sess, history)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, session.ErrInterrupted) {
				return best.Output, rounds, err
			}
			return best.Output, rounds, fmt.Errorf("第 %d 轮生成失败: %w", n, err)
		}
		// A generator may return a response after cancellation (for example, a
		// provider callback that does not honor its context). Never start verification
		// or accept that response as a completed refine round.
		if err := ctx.Err(); err != nil {
			return best.Output, rounds, err
		}

		v, verr := f.Verifier.Verify(ctx, task, out)
		if verr != nil && (errors.Is(verr, context.Canceled) || errors.Is(verr, context.DeadlineExceeded)) {
			return best.Output, rounds, verr
		}
		// Verifiers are caller-supplied and may also ignore cancellation while
		// returning a plausible verdict. Cancellation wins over scoring, callbacks,
		// retry-history mutation, and successful approval.
		if err := ctx.Err(); err != nil {
			return best.Output, rounds, err
		}
		r := Round{N: n, Output: out, Verdict: v, Model: usedModel}
		rounds = append(rounds, r)
		if verr == nil && f.OnRound != nil {
			f.OnRound(n, v.Score, v.Approved, usedModel)
		}

		if verr == nil && v.Pass(f.PassScore) {
			return out, rounds, nil
		}
		if best.N == 0 || v.Score > best.Verdict.Score {
			best, stale = r, 0
		} else {
			stale++
		}

		issues := append([]string(nil), v.Issues...)
		if verr != nil {
			issues = append(issues, "校验失败："+verr.Error())
		}
		history = append(history,
			api.Message{Role: "assistant", Content: out},
			api.Message{Role: "user", Content: fmt.Sprintf(revise, v.Score,
				strings.Join(issues, "\n- "), strings.Join(v.Suggest, "\n- "))})

		if stale >= 2 {
			break // 连续两轮没有提升，再试也不太可能有用，提前结束（原 agentflow 行为保留）
		}
	}
	return best.Output, rounds, fmt.Errorf("经过 %d 轮仍未通过校验，最高分 %d", len(rounds), best.Verdict.Score)
}

// ---------------- LLM 校验者 ----------------

// LLMVerifier 让一个 agent（不带工具）按固定 JSON 格式打分。
type LLMVerifier struct {
	Caller      session.ModelCaller
	Log         *eventlog.Logger
	Route       string
	Criteria    string // 领域相关的审查标准，例如"审查代码是否满足需求、有无 bug……"
	InputFormat string // 生成发给校验者的消息模板，两个 %v 分别是任务和待校验输出
}

const formatSpec = `只输出 JSON：{"approved": bool, "score": 0-100, "issues": ["必须修复的问题"], "suggest": ["可选建议"]}
只有 issues 为空时 approved 才能为 true。`

const DefaultVerifyInput = "需求：\n%v\n\n待校验的结果：\n%v"

var jsonObjRe = regexp.MustCompile(`(?s)\{.*\}`)

// ParseVerdict 从模型输出里提取第一个 JSON 对象并解析成 Verdict。
func ParseVerdict(raw string) (Verdict, error) {
	var v Verdict
	m := jsonObjRe.FindString(raw)
	if m == "" {
		return v, fmt.Errorf("校验结果里没有找到 JSON")
	}
	return v, json.Unmarshal([]byte(m), &v)
}

func (l LLMVerifier) Verify(ctx context.Context, task, output string) (Verdict, error) {
	sys := strings.TrimSpace(l.Criteria) + "\n" + formatSpec
	in := l.InputFormat
	if in == "" {
		in = DefaultVerifyInput
	}
	msgs := []api.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: fmt.Sprintf(in, task, output)},
	}
	var lastErr error
	for try := 0; try < 2; try++ { // JSON 解析失败重试一次
		req := api.Request{Route: l.Route, Messages: msgs}
		resp, err := l.Caller(ctx, req)
		if err != nil {
			return Verdict{}, err
		}
		// Do not log/parse a late response or issue the JSON-repair retry after
		// cancellation. The caller may have returned normally despite ctx being done.
		if err := ctx.Err(); err != nil {
			return Verdict{}, err
		}
		if resp == nil {
			return Verdict{}, fmt.Errorf("refine: verifier model call returned an empty response")
		}
		if err := l.Log.LogModelCall(ctx, req, *resp); err != nil {
			return Verdict{}, fmt.Errorf("refine: log verifier model call: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return Verdict{}, err
		}
		v, perr := ParseVerdict(resp.Content)
		if perr == nil {
			return v, nil
		}
		lastErr = perr
	}
	return Verdict{}, lastErr
}

// Chain 依次运行多个校验者：任何一个不通过就停下，取最低分并合并问题列表。
// 适合"先跑程序检查（测试、预算），再让 LLM 审查"。
type Chain []Verifier

func (c Chain) Verify(ctx context.Context, task, output string) (Verdict, error) {
	out := Verdict{Approved: true, Score: 100}
	for _, v := range c {
		r, err := v.Verify(ctx, task, output)
		if err != nil {
			return out, err
		}
		out.Issues = append(out.Issues, r.Issues...)
		out.Suggest = append(out.Suggest, r.Suggest...)
		if r.Score < out.Score {
			out.Score = r.Score
		}
		if !r.Approved {
			out.Approved = false
			break
		}
	}
	return out, nil
}
