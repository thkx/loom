package bandit

import (
	"context"
	"math"
	"math/rand"
	"sort"
	"sync"
	"time"
)

type LinArm struct {
	A [][]float64
	B []float64
	N int
}

func newLinArm() *LinArm {
	a := &LinArm{A: make([][]float64, FeatDim), B: make([]float64, FeatDim)}
	for i := range a.A {
		a.A[i] = make([]float64, FeatDim)
		a.A[i][i] = 1
	}
	return a
}

func (a *LinArm) score(x Features) (mean, unc float64) {
	theta := solve(a.A, a.B)
	z := solve(a.A, x)
	return dot(theta, x), math.Sqrt(math.Max(dot(x, z), 0))
}

// LinUCB：每个 (route, model) 一个岭回归，score = θᵀx + α·√(xᵀA⁻¹x)
// 原样迁移 agentflow internal/llm.LinUCB，去掉了离线评估（OPE）相关的决策日志写入——
// 那部分依赖 agentflow 的 store.decisions 表和 DecisionSink 接口，Loom 还没有迁移这一层，
// 等做评测/离线分析时再补。核心的在线学习（Order 选、Feedback 学）原样保留。
type LinUCB struct {
	Arms      map[string]map[string]*LinArm
	Alpha     float64
	Gamma     float64
	Tau       float64 // softmax 温度，越小越接近只选最高分
	Eps       float64 // 最低探索比例：每个模型至少 Eps/K 的概率
	MinTrials int
	Fallback  Policy // 没有特征时使用（骨架版本里 BuildFeatures 总是能产出满维特征，基本不会走到这里）

	// AutoSave 配置好之后，Feedback 会定期自动存盘，降低进程被强杀（kill -9，没走到
	// defer closeFn()）时丢失学习进度的风险——见 EnableAutoSave。为 nil 时不自动存，
	// 只有调用方自己调 SaveTo 才会存（比如正常退出时存一次）。
	autoSave      StateStore
	saveEvery     int           // 每隔多少次 Feedback 存一次；<=0 表示不按次数触发
	saveInterval  time.Duration // 距上次保存超过这个时长，下一次 Feedback 顺便存一次；<=0 表示不按时间触发
	feedbackCount int
	lastSaved     time.Time
	stopTicker    chan struct{} // 后台定时保存协程的停止信号；没启动后台协程时为 nil

	mu  sync.Mutex
	rng *rand.Rand
}

func NewLinUCB(fallback Policy) *LinUCB {
	return &LinUCB{Arms: map[string]map[string]*LinArm{}, Alpha: 0.6, Gamma: 0.99, Tau: 0.1, Eps: 0.1, MinTrials: 3,
		Fallback: fallback, rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
}

// SaveTo 把学到的 Arms 序列化存起来（不存 Alpha/Gamma/Tau/Eps 这些运行参数——那些是配置，
// 不是学到的状态；也不存 Fallback，它是个接口，不能直接序列化）。
// 深拷贝之后才解锁再序列化：StartBackgroundSave 的定时协程和正常的 Feedback 调用来自不同
// goroutine，如果只拷贝 map 的引用、在锁外对同一份底层切片做 json.Marshal，
// 和另一个 goroutine 同时对这些切片做 Feedback 更新会是一次真实的数据竞争。
func (l *LinUCB) SaveTo(s StateStore) error {
	l.mu.Lock()
	snapshot := cloneArms(l.Arms)
	l.mu.Unlock()
	return s.SaveState("linucb", FeatVersion, snapshot)
}

func cloneArms(src map[string]map[string]*LinArm) map[string]map[string]*LinArm {
	out := make(map[string]map[string]*LinArm, len(src))
	for route, models := range src {
		om := make(map[string]*LinArm, len(models))
		for model, a := range models {
			cp := &LinArm{A: make([][]float64, len(a.A)), B: append([]float64(nil), a.B...), N: a.N}
			for i, row := range a.A {
				cp.A[i] = append([]float64(nil), row...)
			}
			om[model] = cp
		}
		out[route] = om
	}
	return out
}

// LoadFrom 读回之前存的 Arms；version 不匹配（特征维度变了）或没存过都会保持当前的空状态，
// 从头学习，而不是报错。
func (l *LinUCB) LoadFrom(s StateStore) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	arms := map[string]map[string]*LinArm{}
	ok, err := s.LoadState("linucb", FeatVersion, &arms)
	if err != nil {
		return err
	}
	if ok {
		l.Arms = arms
	}
	return nil
}

// EnableAutoSave 打开定期自动存盘：every>0 表示每隔这么多次 Feedback 存一次；
// interval>0 表示即使没凑够次数，距上次保存超过这个时长也会在下一次 Feedback 时顺便存一次。
// 两个条件任意一个满足就存，都设为 0/负数就是关闭按次数/按时间触发（仍然可以手动调 SaveTo）。
// 必须在第一次 Feedback 之前调用——并发安全，但为了行为可预期，建议装配阶段一次性设好。
func (l *LinUCB) EnableAutoSave(s StateStore, every int, interval time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.autoSave, l.saveEvery, l.saveInterval = s, every, interval
	l.lastSaved = time.Now()
}

// StartBackgroundSave 额外起一个后台协程，每隔 interval 无条件存一次——即使这段时间里一次
// Feedback 都没发生（比如一个长任务只跑一轮生成，中途没有触发反馈）也能兜底保存。
// 返回的 stop 函数用来停止协程，调用方应该在进程退出前调用它（或者让它随进程退出自然结束，
// 协程本身不持有需要显式释放的资源）。和 EnableAutoSave 可以同时用，互不冲突。
func (l *LinUCB) StartBackgroundSave(s StateStore, interval time.Duration) (stop func()) {
	if interval <= 0 {
		return func() {}
	}
	stopCh := make(chan struct{})
	l.mu.Lock()
	l.stopTicker = stopCh
	l.mu.Unlock()
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if err := l.SaveTo(s); err == nil {
					l.mu.Lock()
					l.lastSaved = time.Now()
					l.mu.Unlock()
				}
			case <-stopCh:
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(stopCh) }) }
}

// SetParams 热更新探索参数。
func (l *LinUCB) SetParams(alpha, eps, tau float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if alpha > 0 {
		l.Alpha = alpha
	}
	if eps >= 0 && eps <= 1 {
		l.Eps = eps
	}
	if tau > 0 {
		l.Tau = tau
	}
}

func (l *LinUCB) arm(route, model string) *LinArm {
	if l.Arms == nil {
		l.Arms = map[string]map[string]*LinArm{}
	}
	m := l.Arms[route]
	if m == nil {
		m = map[string]*LinArm{}
		l.Arms[route] = m
	}
	a := m[model]
	if a == nil || len(a.B) != FeatDim {
		a = newLinArm()
		m[model] = a
	}
	return a
}

// Order 实现 Policy。ctx 里要有通过 WithFeatures 放进去的特征向量，没有就退回 Fallback。
func (l *LinUCB) Order(ctx context.Context, route string, cands []string) []string {
	ordered, _, _ := l.orderWithProbs(ctx, route, cands)
	return ordered
}

// OrderProbs 实现 ProbPolicy（见 policy.go）：和 Order 一样选模型，同时把这次选择用的
// 概率分布 π(a|x) 和实际抽中的模型一起返回，供 router.Router 写决策日志（见 decision.go/
// ope.go）。没有决策日志就没法做离线评估，所以这个接口不是可选的美化，是 OPE 的数据来源。
func (l *LinUCB) OrderProbs(ctx context.Context, route string, cands []string) (ordered []string, probs map[string]float64, chosen string) {
	return l.orderWithProbs(ctx, route, cands)
}

func (l *LinUCB) orderWithProbs(ctx context.Context, route string, cands []string) (ordered []string, probs map[string]float64, chosen string) {
	x := FeaturesFrom(ctx)
	if len(x) != FeatDim || len(cands) == 0 {
		if l.Fallback != nil {
			ordered = l.Fallback.Order(ctx, route, cands)
		} else {
			ordered = cands
		}
		if len(ordered) > 0 {
			chosen = ordered[0]
			probs = map[string]float64{chosen: 1} // 退回固定顺序时，相当于以概率 1 选中第一个
		}
		return
	}
	l.mu.Lock()
	scores := map[string]float64{}
	for _, c := range cands {
		a := l.arm(route, c)
		mean, unc := a.score(x)
		scores[c] = mean + l.Alpha*unc
		if a.N < l.MinTrials {
			scores[c] += 10 // 冷启动：强制优先尝试没试过几次的模型
		}
	}
	probs = softmaxProbs(scores, cands, l.Tau, l.Eps)
	u, acc := l.rng.Float64(), 0.0
	chosen = cands[len(cands)-1]
	for _, c := range cands {
		acc += probs[c]
		if u < acc {
			chosen = c
			break
		}
	}
	l.mu.Unlock()

	rest := append([]string(nil), cands...)
	sort.SliceStable(rest, func(i, j int) bool { return scores[rest[i]] > scores[rest[j]] })
	ordered = moveFront(rest, chosen) // 抽中的排第一，其余按得分作为失败时的备用链
	return
}

// Feedback 实现 Policy：用一次调用的结果更新对应 (route, model) 的岭回归参数，
// 并对所有臂做轻微的指数衰减（Gamma），让策略能跟上时间推移中的模型表现变化。
// 更新完之后，如果配置了 EnableAutoSave，还会检查是否该顺便存一次盘。
func (l *LinUCB) Feedback(ctx context.Context, route, model string, reward, cost, weight float64) {
	if l.Fallback != nil {
		l.Fallback.Feedback(ctx, route, model, reward, cost, weight)
	}
	x := FeaturesFrom(ctx)
	if len(x) != FeatDim {
		return
	}
	l.mu.Lock()
	for _, a := range l.Arms[route] {
		for i := range a.A {
			for j := range a.A[i] {
				id := 0.0
				if i == j {
					id = 1
				}
				a.A[i][j] = id + l.Gamma*(a.A[i][j]-id)
			}
			a.B[i] *= l.Gamma
		}
	}
	a := l.arm(route, model)
	for i := 0; i < FeatDim; i++ {
		for j := 0; j < FeatDim; j++ {
			a.A[i][j] += weight * x[i] * x[j]
		}
		a.B[i] += weight * reward * x[i]
	}
	a.N++

	store, every, interval := l.autoSave, l.saveEvery, l.saveInterval
	l.feedbackCount++
	shouldSave := store != nil && ((every > 0 && l.feedbackCount%every == 0) ||
		(interval > 0 && time.Since(l.lastSaved) >= interval))
	l.mu.Unlock()

	if shouldSave {
		// 存盘发生在锁外：SaveTo 自己会再取锁拿快照，避免长时间持锁阻塞别的请求选模型。
		// 存失败只是这一轮没存上，下一轮达到条件还会再试，不中断正常的 Feedback 流程。
		if err := l.SaveTo(store); err == nil {
			l.mu.Lock()
			l.lastSaved = time.Now()
			l.mu.Unlock()
		}
	}
}

// solve 用部分主元高斯消元解 A·z = v（原样迁移，LinUCB 自己的小型线性代数，不依赖外部库）。
func solve(A [][]float64, v []float64) []float64 {
	n := len(v)
	m := make([][]float64, n)
	for i := range m {
		m[i] = append(append([]float64{}, A[i]...), v[i])
	}
	for c := 0; c < n; c++ {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[p][c]) {
				p = r
			}
		}
		m[c], m[p] = m[p], m[c]
		if math.Abs(m[c][c]) < 1e-12 {
			continue
		}
		for r := 0; r < n; r++ {
			if r == c {
				continue
			}
			f := m[r][c] / m[c][c]
			for k := c; k <= n; k++ {
				m[r][k] -= f * m[c][k]
			}
		}
	}
	z := make([]float64, n)
	for i := range z {
		if m[i][i] != 0 {
			z[i] = m[i][n] / m[i][i]
		}
	}
	return z
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// softmaxProbs 把分数转成概率分布：先 softmax（温度 tau），再和均匀分布按 eps 混合，
// 保证每个候选至少有 eps/K 的概率被选中（持续探索，不会收敛到完全贪心）。
func softmaxProbs(scores map[string]float64, cands []string, tau, eps float64) map[string]float64 {
	if tau <= 0 {
		tau = 0.1
	}
	max := -math.MaxFloat64
	for _, c := range cands {
		if scores[c] > max {
			max = scores[c]
		}
	}
	sum := 0.0
	raw := map[string]float64{}
	for _, c := range cands {
		v := math.Exp((scores[c] - max) / tau)
		raw[c] = v
		sum += v
	}
	k := float64(len(cands))
	out := map[string]float64{}
	for _, c := range cands {
		soft := 0.0
		if sum > 0 {
			soft = raw[c] / sum
		}
		out[c] = (1-eps)*soft + eps/k
	}
	return out
}
