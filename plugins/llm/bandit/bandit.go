package bandit

import (
	"context"
	"math"
	"math/rand"
	"sort"
	"sync"
	"time"
)

type Arm struct {
	Alpha, Beta     float64
	N               int
	AvgRew, AvgCost float64
}

// Bandit 用 Thompson Sampling（Beta-Bernoulli）选模型，不需要特征向量，
// 原样迁移 agentflow internal/llm.Bandit——LinUCB 没有特征时会降级用它（Fallback 字段）。
type Bandit struct {
	Arms      map[string]map[string]*Arm
	Gamma     float64
	MinTrials int

	mu  sync.Mutex
	rng *rand.Rand
}

func NewBandit() *Bandit {
	return &Bandit{Arms: map[string]map[string]*Arm{}, Gamma: 0.98, MinTrials: 3,
		rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
}

func (b *Bandit) arm(route, model string) *Arm {
	if b.Arms == nil {
		b.Arms = map[string]map[string]*Arm{}
	}
	m := b.Arms[route]
	if m == nil {
		m = map[string]*Arm{}
		b.Arms[route] = m
	}
	a := m[model]
	if a == nil {
		a = &Arm{Alpha: 1, Beta: 1}
		m[model] = a
	}
	return a
}

func (b *Bandit) Order(_ context.Context, route string, cands []string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	type sv struct {
		m string
		v float64
	}
	s := make([]sv, 0, len(cands))
	for _, c := range cands {
		a := b.arm(route, c)
		v := betaSample(b.rng, a.Alpha, a.Beta)
		if a.N < b.MinTrials {
			v += 1
		}
		s = append(s, sv{c, v})
	}
	sort.SliceStable(s, func(i, j int) bool { return s[i].v > s[j].v })
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = x.m
	}
	return out
}

func (b *Bandit) Feedback(_ context.Context, route, model string, reward, cost, weight float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.Arms[route] {
		a.Alpha = 1 + (a.Alpha-1)*b.Gamma
		a.Beta = 1 + (a.Beta-1)*b.Gamma
	}
	a := b.arm(route, model)
	a.Alpha += reward * weight
	a.Beta += (1 - reward) * weight
	a.N++
	if a.N == 1 {
		a.AvgRew, a.AvgCost = reward, cost
	} else {
		a.AvgRew = 0.8*a.AvgRew + 0.2*reward
		a.AvgCost = 0.8*a.AvgCost + 0.2*cost
	}
}

func betaSample(r *rand.Rand, a, b float64) float64 {
	x, y := gammaSample(r, a), gammaSample(r, b)
	if x+y == 0 {
		return 0.5
	}
	return x / (x + y)
}

// Marsaglia-Tsang 方法采样 Gamma 分布
func gammaSample(r *rand.Rand, k float64) float64 {
	if k < 1 {
		return gammaSample(r, k+1) * math.Pow(r.Float64(), 1/k)
	}
	d := k - 1.0/3
	c := 1 / math.Sqrt(9*d)
	for {
		x := r.NormFloat64()
		v := 1 + c*x
		if v <= 0 {
			continue
		}
		v = v * v * v
		if math.Log(r.Float64()) < 0.5*x*x+d-d*v+d*math.Log(v) {
			return d * v
		}
	}
}
