// Package bandit 的离线策略评估（OPE：Off-Policy Evaluation）。原样迁移 agentflow
// internal/llm/ope.go 的 IPS / SNIPS / DR 三种估计量 + bootstrap 置信区间 + 几个对照策略
// （始终用某模型、按规则二选一、离线回放训练出的 LinUCB），回答"如果当时用另一个策略，
// 奖励会是多少"——不用冒真实花钱、真实任务失败的风险去 A/B 测试，决策日志攒够了就能算。
//
// 迁移时去掉的东西：agentflow 版本挂在 internal/app.App 上、绑定配置文件里的 Bandit.Lambda、
// router.Price 查价格；这里独立成纯函数 + 几个小类型，不依赖 Loom 的 router/main 装配逻辑，
// cmd/loom 的 ope 子命令只需要调 Evaluator.Evaluate 和几个策略构造函数。
package bandit

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
)

// TargetPolicy 待评估的新策略：给出每个候选模型的选择概率 π(a|x)。
type TargetPolicy interface {
	Name() string
	Probs(route string, x Features, cands []string) map[string]float64
}

// RewardModel r̂(x,a)：每个 (route, model) 一个岭回归，用训练集的 (X, Reward) 拟合，
// 结构上和 LinArm 完全一样（复用 newLinArm/score），只是不参与在线选择，只用来预测。
type RewardModel struct{ arms map[string]*LinArm }

// FitRewardModel 用训练集的决策日志拟合一个奖励模型；(route, action) 没有样本的组合，
// Predict 会退回 0.5（和 agentflow 一致：不知道就给中性值，而不是 0 或 1）。
func FitRewardModel(train []DecisionLog) *RewardModel {
	rm := &RewardModel{arms: map[string]*LinArm{}}
	for _, d := range train {
		if len(d.X) != FeatDim {
			continue
		}
		k := d.Route + "|" + d.Action
		a := rm.arms[k]
		if a == nil {
			a = newLinArm()
			rm.arms[k] = a
		}
		for i := 0; i < FeatDim; i++ {
			for j := 0; j < FeatDim; j++ {
				a.A[i][j] += d.X[i] * d.X[j]
			}
			a.B[i] += d.Reward * d.X[i]
		}
		a.N++
	}
	return rm
}

func (rm *RewardModel) Predict(route, model string, x Features) float64 {
	a := rm.arms[route+"|"+model]
	if a == nil {
		return 0.5
	}
	m, _ := a.score(x)
	return math.Max(0, math.Min(1, m))
}

// Estimate 是一个策略在测试集上的离线评估结果。
type Estimate struct {
	Policy             string
	N                  int
	DM, IPS, SNIPS, DR float64
	DRLo, DRHi         float64 // DR 的 95% bootstrap 置信区间
	ESS                float64 // 有效样本数：IPS 权重的方差越大，ESS 越小，结果越不可信
}

// Evaluator 在同一份测试集上对多个策略算 DM/IPS/SNIPS/DR 四种估计量：
//   - DM（Direct Method）：完全信奖励模型，不看线上实际发生了什么，模型不准就整体偏
//   - IPS（Inverse Propensity Scoring）：用重要性权重 π(a|x)/μ(a|x) 重新加权实际奖励，
//     不需要信奖励模型，但候选越多、目标策略和线上策略差异越大，方差越大
//   - SNIPS：IPS 按权重和归一化，比 IPS 方差更小，但略有偏
//   - DR（Doubly Robust）：DM 打底 + IPS 修正残差，奖励模型或重要性权重只要有一个准就行，
//     一般认为是三者里最可靠的，这也是为什么只有 DR 算了置信区间
type Evaluator struct {
	Clip      float64 // 重要性权重截断，例如 20；避免小概率事件的权重把估计值拉爆
	Bootstrap int     // bootstrap 重采样次数，例如 300；<=0 不算置信区间
	RM        *RewardModel
	Seed      int64
}

type opeUnit struct{ dm, wr, w, dr float64 }

func (e *Evaluator) units(p TargetPolicy, logs []DecisionLog) []opeUnit {
	us := make([]opeUnit, 0, len(logs))
	for _, d := range logs {
		mu := d.Probs[d.Action]
		if mu <= 0 || len(d.X) != FeatDim {
			continue
		}
		pi := p.Probs(d.Route, d.X, d.Cands)
		var dm float64
		for _, c := range d.Cands {
			dm += pi[c] * e.RM.Predict(d.Route, c, d.X)
		}
		w := pi[d.Action] / mu
		if e.Clip > 0 {
			w = math.Min(w, e.Clip)
		}
		rhat := e.RM.Predict(d.Route, d.Action, d.X)
		us = append(us, opeUnit{dm: dm, wr: w * d.Reward, w: w, dr: dm + w*(d.Reward-rhat)})
	}
	return us
}

func aggUnits(us []opeUnit) (dm, ips, snips, dr, ess float64) {
	if len(us) == 0 {
		return
	}
	var sw, sw2 float64
	for _, u := range us {
		dm += u.dm
		ips += u.wr
		dr += u.dr
		sw += u.w
		sw2 += u.w * u.w
	}
	n := float64(len(us))
	if sw > 0 {
		snips = ips / sw
	}
	if sw2 > 0 {
		ess = sw * sw / sw2
	}
	return dm / n, ips / n, snips, dr / n, ess
}

// Evaluate 对一个策略算出四种估计量；Bootstrap>0 时额外算 DR 的 95% 置信区间
// （对 DR 单独算是因为它一般最可靠，值得多花一点计算量看它的不确定性有多大）。
func (e *Evaluator) Evaluate(p TargetPolicy, logs []DecisionLog) Estimate {
	us := e.units(p, logs)
	est := Estimate{Policy: p.Name(), N: len(us)}
	est.DM, est.IPS, est.SNIPS, est.DR, est.ESS = aggUnits(us)
	if len(us) == 0 || e.Bootstrap <= 0 {
		return est
	}
	seed := e.Seed
	if seed == 0 {
		seed = 42
	}
	rng := rand.New(rand.NewSource(seed))
	bs := make([]float64, e.Bootstrap)
	sample := make([]opeUnit, len(us))
	for b := range bs {
		for i := range sample {
			sample[i] = us[rng.Intn(len(us))]
		}
		_, _, _, bs[b], _ = aggUnits(sample)
	}
	sort.Float64s(bs)
	est.DRLo = bs[int(0.025*float64(len(bs)))]
	est.DRHi = bs[int(math.Max(0, 0.975*float64(len(bs))-1))]
	return est
}

// Report 把多个策略的 Estimate 排成一张对齐的文本表格，供 CLI 直接打印。
func Report(ests []Estimate) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%-26s %5s %7s %7s %7s %7s  %-17s %7s\n", "policy", "n", "DM", "IPS", "SNIPS", "DR", "DR 95%% CI", "ESS")
	for _, est := range ests {
		fmt.Fprintf(&sb, "%-26s %5d %7.3f %7.3f %7.3f %7.3f  [%.3f, %.3f] %7.1f\n",
			est.Policy, est.N, est.DM, est.IPS, est.SNIPS, est.DR, est.DRLo, est.DRHi, est.ESS)
	}
	return sb.String()
}

// ---------------- 候选策略 ----------------

// Always：始终选某个固定模型；候选里没有这个模型就退回候选的第一个（避免 Probs 返回空图）。
type Always struct{ Model string }

func (a Always) Name() string { return "always:" + a.Model }
func (a Always) Probs(_ string, _ Features, c []string) map[string]float64 {
	if containsStr(c, a.Model) {
		return map[string]float64{a.Model: 1}
	}
	return map[string]float64{c[0]: 1}
}

// Static：原来的静态路由——总是选候选链里排第一的模型（没有 Policy 时 router.Router 的行为）。
type Static struct{}

func (Static) Name() string { return "static:first" }
func (Static) Probs(_ string, _ Features, c []string) map[string]float64 {
	return map[string]float64{c[0]: 1}
}

// RuleHard：分类器判断 hard 或需要工具（特征向量第 1/2 维）就用强模型，其余用便宜模型——
// 对照"不用 LinUCB，只按分类结果走一条简单规则"的效果。
type RuleHard struct{ Strong, Cheap string }

func (r RuleHard) Name() string { return "rule:hard→" + r.Strong }
func (r RuleHard) Probs(_ string, x Features, c []string) map[string]float64 {
	if len(x) > 2 && (x[1] == 1 || x[2] == 1) {
		return Always{r.Strong}.Probs("", x, c)
	}
	return Always{r.Cheap}.Probs("", x, c)
}

// LinGreedy：用 ReplayTrain 在训练集上离线回放出的 LinUCB，贪心选 mean + alpha·unc 最高的模型
// （不采样、不探索，纯粹看这套参数会怎么选，所以叫 Greedy 而不是 LinUCB 本身）。
type LinGreedy struct {
	Label string
	L     *LinUCB
	Alpha float64
}

func (g LinGreedy) Name() string { return g.Label }
func (g LinGreedy) Probs(route string, x Features, c []string) map[string]float64 {
	g.L.mu.Lock()
	defer g.L.mu.Unlock()
	best, bv := c[0], math.Inf(-1)
	for _, m := range c {
		mean, unc := g.L.arm(route, m).score(x)
		if v := mean + g.Alpha*unc; v > bv {
			best, bv = m, v
		}
	}
	return map[string]float64{best: 1}
}

// ReplayTrain 按时间顺序回放训练集的决策日志，喂给一个全新的 LinUCB 学参数
// （日志里的 Reward 应该已经按目标 λ 算好，调用方用 WithLambda 处理）。
// 用来在"测试集上评估一个策略好不好"之前，先在训练集上'训练'出这个策略的参数。
func ReplayTrain(train []DecisionLog, gamma float64) *LinUCB {
	l := NewLinUCB(nil)
	l.Gamma = gamma
	for _, d := range train {
		l.Feedback(WithFeatures(context.Background(), d.X), d.Route, d.Action, d.Reward, d.Cost, 1)
	}
	return l
}
