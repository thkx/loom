// Package bandit 的决策日志：记录一次路由选择用了什么特征、候选有哪些、线上策略选中每个
// 候选的概率 π(a|x)，等奖励算出来之后回填 quality/cost/reward。原样迁移 agentflow
// internal/llm/decision.go 的 DecisionLog/DecisionSink，供离线评估（见 ope.go）使用——
// 没有这份日志，"如果当时用另一个策略会怎样"这个问题没法回答，只能看到实际发生的那条路径。
package bandit

import "time"

// DecisionLog 记录一次路由选择。X/Cands/Probs 是做选择那一刻的信息，
// Executed/Quality/Cost/Reward 是任务跑完之后才知道、回填进去的。
type DecisionLog struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Job   string    `json:"job,omitempty"`
	Route string    `json:"route"`

	X      Features           `json:"x"`
	Cands  []string           `json:"cands"`
	Probs  map[string]float64 `json:"probs"` // 线上策略 μ(a|x)：choose 到的那个模型的概率，以及其余候选的
	Action string             `json:"action"`

	// 拿到奖励后才填：Feedback 不知道"这条日志对应哪次调用"，由调用方（router.Router）
	// 在 Feedback 时查 Sink 补上，而不是 DecisionSink 自己去猜。
	Executed string  `json:"executed"` // 实际执行的模型；正常情况下等于 Action
	Quality  float64 `json:"quality"`
	Cost     float64 `json:"cost"`
	Reward   float64 `json:"reward"`
}

// DecisionSink 由存储插件实现（sqlite.Store 实现了它，见 plugins/store/sqlite/decisions.go）。
type DecisionSink interface {
	WriteDecision(d *DecisionLog) error
}

// ValidateLogs 去掉不一致的记录：概率之和不为 1、动作不在候选里、特征维度不对、
// 中途换过模型（Executed != Action，说明链上第一个模型失败换了下一个，这条决策的归因不干净）。
// 原样迁移 agentflow 的校验逻辑——离线评估的结论只有在输入数据干净时才可信。
func ValidateLogs(logs []DecisionLog) (ok []DecisionLog, dropped int) {
	for _, d := range logs {
		sum := 0.0
		for _, p := range d.Probs {
			sum += p
		}
		if absFloat(sum-1) > 1e-6 || !containsStr(d.Cands, d.Action) || len(d.X) != FeatDim || d.Executed != d.Action {
			dropped++
			continue
		}
		ok = append(ok, d)
	}
	return
}

// WithLambda 按新的 λ 重新计算奖励（quality/cost 分开存，离线复算不需要重新跑任务）。
func WithLambda(logs []DecisionLog, lambda, costRef float64) []DecisionLog {
	out := append([]DecisionLog(nil), logs...)
	for i := range out {
		out[i].Reward = Reward(out[i].Quality, out[i].Cost, lambda, costRef)
	}
	return out
}

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func absFloat(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
