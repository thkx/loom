package bandit

import "context"

// Policy 决定候选模型的尝试顺序，并从调用结果里学习（原样迁移 agentflow internal/llm.Policy
// 接口）。router.Router.Policy 字段接受这个接口；Policy 为 nil 时 Router 保持固定顺序。
type Policy interface {
	Order(ctx context.Context, route string, cands []string) []string
	Feedback(ctx context.Context, route, model string, reward, cost, weight float64)
}

// ProbPolicy 是 Policy 的可选扩展：除了排序，还能说清楚"这次选择用的概率分布是什么、
// 抽中了谁"，这是写决策日志（decision.go）、做离线评估（ope.go）必须的信息——固定顺序或者
// 只排序不给概率的策略没法满足它。router.Router.Do 用类型断言检测 Policy 是否也实现了
// ProbPolicy：实现了就记完整的决策日志（概率、候选、实际选择都有），没实现就不记
// （没有线上策略的概率，IPS/SNIPS/DR 都没法算，记了也没用）。LinUCB 实现了这个接口。
type ProbPolicy interface {
	Policy
	OrderProbs(ctx context.Context, route string, cands []string) (ordered []string, probs map[string]float64, chosen string)
}

// StateStore 由 store 插件实现，用来持久化学习状态（原样迁移 agentflow internal/llm.StateStore）。
// sqlite.Store 实现了这个接口。
type StateStore interface {
	SaveState(name string, version int, v any) error
	LoadState(name string, version int, v any) (bool, error)
}

func moveFront(s []string, x string) []string {
	out := make([]string, 0, len(s))
	out = append(out, x)
	for _, v := range s {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}
