// Package bandit 实现按反馈学习选模型的路由策略（原样迁移 agentflow internal/llm 的
// Features/Bandit/LinUCB）。特征向量有两种构造方式：
//   - BuildFeatures：没配置分类器时的退路，用关键词粗略猜类别，hard/uncertain 固定给中性值 0.5；
//   - BuildFeaturesFromDecision：配置了 bandit.Classifier（classifier.go，原样迁移
//     agentflow llm.Classifier 的规则→缓存→小模型三级分类）时用它的 Decision 构造，
//     hard/uncertain/cat:* 都是真实信号而不是占位值。
// router.Router.Do 决定用哪一种（见该函数），Bandit/LinUCB 本身不关心特征怎么来的。
package bandit

import (
	"context"
	"math"
	"strings"

	"github.com/thkx/loom/kernel/api"
)

type Features []float64

const (
	FeatDim     = 9
	FeatVersion = 1 // 改了特征含义或维度就加 1，旧状态会被视为不兼容而丢弃
)

var FeatNames = [FeatDim]string{"bias", "hard", "tools", "len", "retry", "uncertain", "cat:code", "cat:math", "cat:research"}

// BuildFeatures 从当前请求里能拿到的信号构造特征向量，不依赖分类器。hard/uncertain 两维
// 固定为 0.5（中性值，既不假设简单也不假设困难），类别维度用关键词粗略猜测。
// 配置了 bandit.Classifier 时优先用 BuildFeaturesFromDecision，这个函数作为没配置时的退路。
func BuildFeatures(msgs []api.Message, hasTools bool, round int) Features {
	x := baseFeatures(msgs, hasTools, round)
	x[1] = 0.5 // hard：没有分类器，给中性值而不是瞎猜 0 或 1
	x[5] = 0.5 // uncertain：同上
	switch guessCategory(msgs) {
	case "code":
		x[6] = 1
	case "math":
		x[7] = 1
	case "research":
		x[8] = 1
	}
	return x
}

// BuildFeaturesFromDecision 用 Classifier 的判断结果构造特征向量：hard 维直接来自
// Decision.Difficulty，uncertain 维用 1-Confidence（分类器越不确定，这一维越高，
// LinUCB 的探索项会自然地更谨慎），tools 维在 hasTools 之外再并上 Decision.NeedsTools
// （分类器从任务描述里看出"需要跑命令/读写文件"，即使这一步还没绑定任何工具，也值得
// 当作"这是个需要工具的任务"的信号）。category 维直接查 Decision.Category，
// 不需要再猜——这是和 BuildFeatures 的关键区别。
func BuildFeaturesFromDecision(msgs []api.Message, hasTools bool, round int, d Decision) Features {
	x := baseFeatures(msgs, hasTools, round)
	if d.Difficulty == "hard" {
		x[1] = 1
	} else if d.Difficulty != "" {
		x[1] = 0 // 明确判断为 easy，不是"不知道"
	} else {
		x[1] = 0.5
	}
	if hasTools || d.NeedsTools {
		x[2] = 1
	}
	if d.Confidence > 0 {
		x[5] = math.Max(0, 1-d.Confidence)
	} else {
		x[5] = 0.5
	}
	switch d.Category {
	case "code":
		x[6] = 1
	case "math":
		x[7] = 1
	case "research":
		x[8] = 1
	}
	return x
}

// baseFeatures 构造两种 BuildFeatures 共用的那部分：bias/tools/len/retry，
// category 和 hard/uncertain 维度留给调用方按自己的信号来源填。
func baseFeatures(msgs []api.Message, hasTools bool, round int) Features {
	x := make(Features, FeatDim)
	x[0] = 1 // bias
	if hasTools {
		x[2] = 1
	}
	x[3] = math.Min(math.Log1p(float64(msgLen(msgs)))/math.Log1p(60000), 1)
	if round > 1 {
		x[4] = 1
	}
	return x
}

// guessCategory 用关键词粗略猜测任务类别；猜不出来就是空字符串（对应"其它"）。
// 这是迁移时为了不依赖未迁移的 Classifier 而做的权宜之计，不是 agentflow 原有逻辑。
func guessCategory(msgs []api.Message) string {
	var all strings.Builder
	for _, m := range msgs {
		all.WriteString(m.Content)
		all.WriteString(" ")
	}
	s := strings.ToLower(all.String())
	switch {
	case containsAny(s, "代码", "bug", "函数", "code", "function", "compile", "编译"):
		return "code"
	case containsAny(s, "计算", "公式", "方程", "math", "equation", "概率"):
		return "math"
	case containsAny(s, "搜索", "调研", "资料", "research", "search", "来源"):
		return "research"
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func msgLen(msgs []api.Message) int {
	n := 0
	for _, m := range msgs {
		n += len([]rune(m.Content))
	}
	return n
}

type ctxKey int

const featKey ctxKey = iota

func WithFeatures(ctx context.Context, x Features) context.Context {
	return context.WithValue(ctx, featKey, x)
}

func FeaturesFrom(ctx context.Context) Features {
	x, _ := ctx.Value(featKey).(Features)
	return x
}

// Reward = 质量 − λ·min(cost/costRef, 1)，截断到 [0,1]（原样迁移 agentflow 的公式）。
func Reward(quality, cost, lambda, costRef float64) float64 {
	if costRef <= 0 {
		costRef = 0.05
	}
	r := quality - lambda*math.Min(cost/costRef, 1)
	return math.Max(0, math.Min(1, r))
}
