// Package planner 实现文档第 5 节 Tier3（动态规划）：调用一次模型，
// 让它把任务拆成 JSON 格式的步骤列表，再转换成 dag.DAG。也用于 replan：
// 把已完成步骤的结果和失败原因喂回模型，让它重新规划剩余步骤。
package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/dag"
)

// Caller 复用 kernel/session.ModelCaller 的签名，不直接 import session 包避免循环依赖。
type Caller func(ctx context.Context, req api.Request) (*api.Response, error)

type Planner struct {
	Call    Caller
	Route   string   // 规划用的路由，建议配一个强模型
	Agents  []string // 可用的 agent 名字，写进提示里
}

type planStep struct {
	ID        string   `json:"id"`
	Agent     string   `json:"agent"`
	Input     string   `json:"input"`
	DependsOn []string `json:"depends_on"`
}

const systemPrompt = `你是任务规划器。把用户的任务拆成若干步骤，输出 JSON 数组，每个元素包含：
id（字符串，步骤唯一标识）、agent（必须是给定的 agent 名字之一）、input（这一步具体要做什么，
写清楚、不依赖对话上下文）、depends_on（依赖的其它步骤 id 数组，没有依赖就是空数组）。
只输出 JSON 数组本身，不要任何其他文字、不要 markdown 代码块标记。`

// Plan 对一个新任务生成 DAG（文档第 5.1 节 Tier3）。
func (p *Planner) Plan(ctx context.Context, jobID, task string) (*dag.DAG, error) {
	steps, err := p.ask(ctx, fmt.Sprintf("可用的 agent：%s\n\n任务：%s", strings.Join(p.Agents, "、"), task))
	if err != nil {
		return nil, err
	}
	return toDAG(jobID, steps)
}

// Replan 在某一步失败后重新规划剩余步骤（文档第 11.1 节 Level 2，原 agentflow replan 的最小版本）。
// 已完成步骤的结果和失败步骤的错误原因都喂给模型，模型只需要返回"剩余要做的步骤"。
func (p *Planner) Replan(ctx context.Context, d *dag.DAG, failed *dag.Step, task string) (*dag.DAG, error) {
	if failed == nil {
		return nil, fmt.Errorf("failed step is required")
	}
	// Replanning may overlap with operator Steer. Read one consistent state snapshot
	// instead of accessing mutable Step fields through d.Steps.
	snapshot := d.SnapshotSteps()
	var failedStep *dag.Step
	var b strings.Builder
	b.WriteString("原始任务：" + task + "\n\n已完成的步骤和结果：\n")
	for i := range snapshot {
		step := &snapshot[i]
		if step.Status == dag.Done {
			fmt.Fprintf(&b, "- %s（%s）：%s\n", step.ID, step.Agent, trunc(step.Output, 500))
		}
		if failed != nil && step.ID == failed.ID {
			failedCopy := *step
			failedStep = &failedCopy
		}
	}
	if failedStep == nil {
		return nil, fmt.Errorf("failed step %q is not present in the DAG snapshot", failed.ID)
	}
	fmt.Fprintf(&b, "\n失败的步骤 %s（%s）：%s\n\n请只规划剩余需要做的步骤（不要重复已完成的步骤），"+
		"换一种方式避免同样的失败。", failedStep.ID, failedStep.Agent, failedStep.Error)

	steps, err := p.ask(ctx, b.String())
	if err != nil {
		return nil, err
	}
	// 保留同一快照中已完成的步骤，避免模型调用期间状态变化造成混合计划。
	var all []*dag.Step
	for i := range snapshot {
		if snapshot[i].Status == dag.Done {
			step := snapshot[i]
			all = append(all, &step)
		}
	}
	rest, err := toDAG(d.JobID, steps)
	if err != nil {
		return nil, err
	}
	all = append(all, rest.Steps...)
	return dag.New(d.JobID, all)
}

func (p *Planner) ask(ctx context.Context, userMsg string) ([]planStep, error) {
	resp, err := p.Call(ctx, api.Request{Route: p.Route, Messages: []api.Message{
		{Role: "system", Content: systemPrompt}, {Role: "user", Content: userMsg},
	}})
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(resp.Content)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	var steps []planStep
	if err := json.Unmarshal([]byte(raw), &steps); err != nil {
		return nil, fmt.Errorf("规划器输出不是合法 JSON：%w（原始输出：%s）", err, trunc(raw, 300))
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("规划器没有输出任何步骤")
	}
	return steps, nil
}

func toDAG(jobID string, steps []planStep) (*dag.DAG, error) {
	var out []*dag.Step
	for _, s := range steps {
		if s.ID == "" || s.Agent == "" {
			return nil, fmt.Errorf("规划器输出的步骤缺少 id 或 agent")
		}
		out = append(out, &dag.Step{ID: s.ID, Agent: s.Agent, Input: s.Input, DependsOn: s.DependsOn})
	}
	return dag.New(jobID, out)
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
