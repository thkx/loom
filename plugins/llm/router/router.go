// Package router 原样迁移 agentflow internal/llm.Router 的核心调度逻辑：
// 预算预占 → 候选模型排序 → 逐个模型尝试（每个模型最多换 3 次 key）→ 结算记账。
// 这里把它实现为 kernel/session.ModelCaller，供内核 Loop 直接调用，Router 本身对内核无感知。
package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/llm/bandit"
	"github.com/thkx/loom/plugins/llm/budget"
	"github.com/thkx/loom/plugins/llm/keypool"
)

type ModelSpec struct{ Provider, Name string }

// ChatFunc 是 model.provider Slot 的统一签名：OpenAI/Anthropic/Ollama 等 Provider 都实现它。
type ChatFunc func(ctx context.Context, key, model string, req api.Request) (*api.Response, error)

// TokenBudgetStore is the durable accounting boundary used before each provider
// attempt. It is intentionally defined here so the router does not depend on SQLite.
type TokenBudgetStore interface {
	RemainingTokenBudget(ctx context.Context, account string) (int64, error)
	ReserveTokenBudget(ctx context.Context, account, reservationID string, tokens int64) error
	SettleTokenBudget(ctx context.Context, reservationID string, actual *int64) error
}

type Price struct{ In, Out float64 } // USD / 1M tokens

func (p Price) Cost(in, out int) float64 { return (float64(in)*p.In + float64(out)*p.Out) / 1e6 }

type routeTable struct {
	providers map[string]ChatFunc
	pools     map[string]*keypool.Pool
	models    map[string]ModelSpec
	routes    map[string][]string
	prices    map[string]Price
}

type Config struct {
	Providers map[string]ChatFunc
	Keys      map[string][]keypool.KeyEntry // provider -> keys
	Models    map[string]ModelSpec          // alias -> spec
	Prices    map[string]Price
	Routes    map[string][]string // route name -> alias 候选链（按优先级）
}

// UsageRecord is the normalized outcome of one successful provider call.
// It deliberately carries no inferred Job or Agent identity: callers obtain the
// Job ID from the original context and resolve the persisted Agent identity.
type UsageRecord struct {
	CallID       string
	Route        string
	Model        string
	InputTokens  int
	OutputTokens int
	CostUSD      float64
	CostKnown    bool
	Estimated    bool
}

// NormalizeUsage applies the same provider-availability rule used by Router.Do.
// It is also used when a successful pre-Job classifier exchange is persisted
// later, after the owning Job identity has been established.
func NormalizeUsage(route string, req api.Request, resp api.Response, price Price) UsageRecord {
	in, out := resp.Usage.Prompt, resp.Usage.Completion
	estimated := !resp.Usage.TokenUsageAvailable
	if estimated {
		in = estimateTokens(req.Messages)
		out = estimateTokens([]api.Message{{Content: resp.Content}})
	}
	return UsageRecord{
		Route: route, Model: resp.Model, InputTokens: in, OutputTokens: out,
		CostUSD: price.Cost(in, out), CostKnown: true, Estimated: estimated,
	}
}

type Router struct {
	tbl    atomic.Pointer[routeTable]
	mu     sync.Mutex
	Budget *budget.Budget // 顶层美元预算（可为 nil：不限额）

	// TokenBudgetStore enables fail-closed durable token accounting. The first
	// implementation reserves the entire remaining account balance per attempt:
	// this avoids treating an approximate prompt estimate as a hard upper bound.
	// The provider can still report usage above the reservation; that overrun is
	// recorded in full and exhausts future capacity, but is not a provider-side cap.
	// Configure both fields together; leaving either unset disables this guard.
	TokenBudgetStore   TokenBudgetStore
	TokenBudgetAccount string
	// OnUsage is retained for existing integrations. New accounting integrations
	// should use OnUsageRecord, which preserves the original call context and the
	// provider-usage estimation status.
	OnUsage       func(route, model string, in, out int, cost float64)
	OnUsageRecord func(context.Context, UsageRecord) error
	// OnUsageError reports persistence/observer failures without changing the
	// successful provider response into a failed model call (and causing retries).
	OnUsageError func(context.Context, error)

	// Policy 决定候选模型的尝试顺序并从反馈里学习（如 bandit.LinUCB）；为 nil 时保持
	// Config.Routes 里声明的固定顺序。Lambda/CostRef 控制 bandit.Reward 怎么权衡质量和成本。
	Policy  bandit.Policy
	Lambda  float64
	CostRef float64

	// Classifier 可选：配置了就用它的 category/difficulty/needs_tools 结构造更准确的
	// 特征向量；为 nil 时退回关键词猜测（bandit.BuildFeatures 的默认行为）。
	//
	// 这里修的是一个比"分类器用关键词猜测"更大的 bug：Do 之前一直没有任何调用方真正调用
	// WithFeatures 把特征向量放进 ctx——bandit.BuildFeatures/router.WithFeatures 两个函数
	// 导出了，但没人调，LinUCB.Order/Feedback 读到的永远是空特征，等于 LinUCB 从来没真正
	// 学习过，Policy 配了也只是摆设。现在 Do 自己在排序和记账前构造特征、调用 WithFeatures，
	// 调用方（kernel/session.Agent）不需要知道 bandit 的存在。
	Classifier *bandit.Classifier

	// Decisions 可选：配置了就把每次路由选择写一条 bandit.DecisionLog（见该文件注释），
	// 供离线评估用。只有 Policy 同时实现了 bandit.ProbPolicy（LinUCB 实现了）才会真正写——
	// 没有线上策略的概率分布，决策日志记了也没法做 IPS/SNIPS/DR。为 nil 就完全不记。
	Decisions bandit.DecisionSink

	// featureCache 把 Do 里为 (route, model) 算出的特征短期存一下，供之后单独一次调用的
	// Feedback 用——Feedback 和产生它的 Do 不在同一个 ctx 里（典型调用方是
	// refine.Loop.OnRound，用的是 context.Background()，见 loop.App.buildReviewedAgent），
	// 没有这层缓存，Feedback 永远读不到特征，LinUCB 的在线学习更新就是摆设。
	// TTL 给足够宽松的几分钟：覆盖一轮 refine 生成-校验的正常耗时，又不会无限堆积内存。
	fcMu sync.Mutex
	fc   map[string]featureEntry
}

type featureEntry struct {
	x   bandit.Features
	set time.Time
	// pending 是 Do 当时写进 Decisions 的那条完整日志（为 nil 表示没有决策日志）。
	// 存完整对象而不是只存 ID，是因为 WriteDecision 对应的 SQL 是整行
	// INSERT OR REPLACE：Feedback 回填 Executed/Quality/Cost/Reward 时如果只传这几个
	// 字段，Cands/Probs/X 会被空值覆盖掉，所以必须把 Do 时写的那份完整对象原样取回来，
	// 只改要改的字段再整个写一遍。
	pending *bandit.DecisionLog
}

const featureCacheTTL = 10 * time.Minute

func featureCacheKey(route, model string) string { return route + "\x00" + model }

// skipClassifyKeyType / noClassify：分类器自己的模型调用要经过 Router.Do 走配额/预算/
// key 轮换这套完整逻辑，但 Do 又会在一开始调用 r.Classifier.Classify——如果分类器调用
// 也原样走到这里，就会递归调用自己分类"要分类这段文字该用什么类别"，
// 虽然实践中分类用的 system prompt+截断片段大多会在分类器内部命中规则或缓存、不会真的
// 无限递归下去，但这是一个脆弱的假设，值得显式断掉：classifierCaller 发起调用前把这个
// 标记放进 ctx，Do 看到了就跳过"再分类一次"，直接按默认关键词猜测的特征走，不改变
// 调用 chain/预算/key 轮换的其它行为。
type skipClassifyKeyType struct{}

var skipClassifyKey = skipClassifyKeyType{}

func withNoClassify(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipClassifyKey, true)
}

func noClassify(ctx context.Context) bool {
	v, _ := ctx.Value(skipClassifyKey).(bool)
	return v
}

func (r *Router) rememberFeatures(route, model string, pending *bandit.DecisionLog, x bandit.Features) {
	r.fcMu.Lock()
	defer r.fcMu.Unlock()
	if r.fc == nil {
		r.fc = map[string]featureEntry{}
	}
	r.fc[featureCacheKey(route, model)] = featureEntry{x: x, set: time.Now(), pending: pending}
	// 顺手清掉过期项，避免长期运行、路由/模型组合很多时无限增长
	if len(r.fc) > 256 {
		for k, e := range r.fc {
			if time.Since(e.set) > featureCacheTTL {
				delete(r.fc, k)
			}
		}
	}
}

func (r *Router) recallFeatures(route, model string) (bandit.Features, bool) {
	r.fcMu.Lock()
	defer r.fcMu.Unlock()
	e, ok := r.fc[featureCacheKey(route, model)]
	if !ok || time.Since(e.set) > featureCacheTTL {
		return nil, false
	}
	return e.x, true
}

// recallPendingDecision 和 recallFeatures 配对：Feedback 要回填决策日志时，用它查
// Do 当时写进 Decisions 的那条完整 DecisionLog——ok=false 表示这次调用没有对应的决策日志
// （没配 Decisions，或者走了预算降级排序，没有用 Policy 的概率分布做选择）。
func (r *Router) recallPendingDecision(route, model string) (*bandit.DecisionLog, bool) {
	r.fcMu.Lock()
	defer r.fcMu.Unlock()
	e, found := r.fc[featureCacheKey(route, model)]
	if !found || time.Since(e.set) > featureCacheTTL || e.pending == nil {
		return nil, false
	}
	return e.pending, true
}

func newDecisionID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("dec-%d", time.Now().UnixNano())
	}
	return "dec-" + hex.EncodeToString(b)
}

func New() *Router {
	r := &Router{}
	r.tbl.Store(&routeTable{providers: map[string]ChatFunc{}, pools: map[string]*keypool.Pool{},
		models: map[string]ModelSpec{}, routes: map[string][]string{}, prices: map[string]Price{}})
	return r
}

func (r *Router) Apply(c Config) error {
	if len(c.Routes["default"]) == 0 {
		return fmt.Errorf("routes.default 不能为空")
	}
	t := &routeTable{providers: map[string]ChatFunc{}, pools: map[string]*keypool.Pool{},
		models: map[string]ModelSpec{}, routes: map[string][]string{}, prices: map[string]Price{}}
	for name, fn := range c.Providers {
		t.providers[name] = fn
		t.pools[name] = keypool.New(c.Keys[name])
	}
	for k, v := range c.Models {
		if _, ok := t.providers[v.Provider]; !ok {
			return fmt.Errorf("模型 %s 引用了不存在的 provider %s", k, v.Provider)
		}
		t.models[k] = v
	}
	for k, v := range c.Prices {
		if math.IsNaN(v.In) || math.IsInf(v.In, 0) || v.In < 0 ||
			math.IsNaN(v.Out) || math.IsInf(v.Out, 0) || v.Out < 0 {
			return fmt.Errorf("model %q has invalid token price: input and output prices must be finite and non-negative", k)
		}
		t.prices[k] = v
	}
	for k, v := range c.Routes {
		for _, m := range v {
			if _, ok := t.models[m]; !ok {
				return fmt.Errorf("路由 %s 引用了不存在的模型 %s", k, m)
			}
		}
		t.routes[k] = append([]string(nil), v...)
	}
	r.mu.Lock()
	r.tbl.Store(t)
	r.mu.Unlock()
	return nil
}

func (r *Router) RouteNames() []string {
	var out []string
	for k := range r.tbl.Load().routes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *Router) KeyStatus(provider string) []keypool.KeyStatus {
	if p := r.tbl.Load().pools[provider]; p != nil {
		return p.Status()
	}
	return nil
}

// Price 返回某个模型别名的单价；没配置过就是零值（In/Out 都是 0），不是错误——
// 调用方（比如 cmd/loom 的 ope 子命令挑"最贵/最便宜的模型"）要自己判断零值是否合理。
func (r *Router) Price(alias string) Price {
	return r.tbl.Load().prices[alias]
}

// HasPrice reports whether an alias has an explicit price entry. A configured zero price is known; an absent entry is unknown.
func (r *Router) HasPrice(alias string) bool {
	_, ok := r.tbl.Load().prices[alias]
	return ok
}

// Do 实现 kernel/session.ModelCaller 签名。span 覆盖整个调用（排序 + 逐个模型尝试），
// 结束时记录实际选用的模型（成功时）——调用方（kernel/session.Agent）不需要自己包一层
// span，Router 这一层就是"一次模型调用"的自然边界。
func (r *Router) Do(ctx context.Context, req api.Request) (resp *api.Response, err error) {
	ctx, span := trace.Start(ctx, "router.Do", trace.Attr("route", req.Route))
	defer func() {
		if resp != nil {
			span.SetAttr("model", resp.Model)
		}
		span.End(err)
	}()

	t := r.tbl.Load()
	route := req.Route
	chain, ok := t.routes[route]
	if !ok {
		route, chain = "default", t.routes["default"]
	}
	if len(chain) == 0 {
		return nil, fmt.Errorf("route %q has no models", route)
	}
	chain = append([]string(nil), chain...)

	downgraded := false
	if r.Budget != nil && r.Budget.Ratio() >= 0.8 {
		sort.SliceStable(chain, func(i, j int) bool { return t.prices[chain[i]].Out < t.prices[chain[j]].Out })
		downgraded = true
	}
	// 特征向量在排序之前就要算好：Policy.Order 要读 ctx 里的特征（LinUCB.Order 用
	// bandit.FeaturesFrom(ctx)），不提前放进去它只能退回 Fallback/固定顺序。
	// 有 Classifier 就用它的 category/difficulty/needs_tools，没有就退回关键词猜测
	// （bandit.BuildFeatures 的默认行为，见该函数注释）。
	hasTools := len(req.Tools) > 0
	var x bandit.Features
	if r.Classifier != nil && !noClassify(ctx) {
		d := r.Classifier.Classify(ctx, lastUserContent(req.Messages))
		x = bandit.BuildFeaturesFromDecision(req.Messages, hasTools, 0, d)
	} else {
		x = bandit.BuildFeatures(req.Messages, hasTools, 0)
	}
	ctx = bandit.WithFeatures(ctx, x)

	// 预算吃紧时按价格降级排序优先；没有吃紧才让 Policy（比如 LinUCB）决定顺序——
	// 和 agentflow 的优先级一致：省钱比"选一个预期更好的模型"更紧急。决策日志只在
	// "真的用了 Policy 的概率分布做选择"时才写——预算降级时排序依据是价格不是概率，
	// 写了反而是假数据，会污染离线评估。
	var pending *bandit.DecisionLog
	if !downgraded && r.Policy != nil {
		if pp, ok := r.Policy.(bandit.ProbPolicy); ok && r.Decisions != nil {
			cands := append([]string(nil), chain...)
			var probs map[string]float64
			var action string
			chain, probs, action = pp.OrderProbs(ctx, route, chain)
			pending = &bandit.DecisionLog{ID: newDecisionID(), Time: time.Now(), Route: route,
				X: x, Cands: cands, Probs: probs, Action: action}
			r.Decisions.WriteDecision(pending)
		} else {
			chain = r.Policy.Order(ctx, route, chain)
		}
	}

	estIn := estimateTokens(req.Messages)
	var lastErr error
	for _, alias := range chain {
		spec, ok := t.models[alias]
		if !ok {
			lastErr = fmt.Errorf("unknown model %q", alias)
			continue
		}
		chat, pool := t.providers[spec.Provider], t.pools[spec.Provider]
		if chat == nil || pool == nil || pool.Len() == 0 {
			lastErr = fmt.Errorf("provider %q not configured or has no keys", spec.Provider)
			continue
		}
		price, priceConfigured := t.prices[alias]
		commit := func(float64) {}
		if r.Budget != nil {
			// A missing price is unknown, not free. A cost budget cannot safely
			// authorize a call whose reservation amount cannot be estimated.
			if !priceConfigured {
				lastErr = fmt.Errorf("model %q has no configured price; cannot enforce cost budget", alias)
				continue
			}
			c, err := r.Budget.Reserve(price.Cost(estIn, 2000))
			if err != nil {
				lastErr = err
				continue
			}
			commit = c
		}
		// Release the reservation on every non-success exit, including a provider
		// panic. The once-only settlement below makes this a no-op after success
		// or an ordinary provider error.
		defer commit(0)
		resp, err := r.callModel(ctx, alias, spec.Name, chat, pool, req)
		if resp != nil {
			resp.Model = alias
			record := NormalizeUsage(route, req, *resp, price)
			record.CallID = newDecisionID()
			record.CostKnown = priceConfigured
			resp.Accounting = &api.UsageAccounting{
				CallID: record.CallID, Route: record.Route, Model: record.Model,
				InputTokens: record.InputTokens, OutputTokens: record.OutputTokens,
				CostUSD: record.CostUSD, CostKnown: record.CostKnown, Estimated: record.Estimated,
			}
			commit(record.CostUSD)
			if r.OnUsage != nil {
				r.OnUsage(route, alias, record.InputTokens, record.OutputTokens, record.CostUSD)
			}
			if r.OnUsageRecord != nil {
				if usageErr := r.OnUsageRecord(ctx, record); usageErr != nil {
					span.SetAttr("usage.observer_error", trace.SafeErrorClass(usageErr))
					if r.OnUsageError != nil {
						r.OnUsageError(ctx, usageErr)
					}
				}
			}
			if err == nil {
				// Remember only accepted responses for later policy feedback.
				r.rememberFeatures(route, alias, pending, x)
				return resp, nil
			}
			// The response is billable but rejected. Preserve it alongside the
			// error so the session loop can durably log its accounting receipt.
			// Do not fall through to another model: the provider has already
			// completed this request and may have charged for it.
			if ctx.Err() != nil {
				return resp, context.Cause(ctx)
			}
			return resp, fmt.Errorf("provider response rejected by model %s: %w", alias, err)
		}
		commit(0)
		lastErr = err
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
	}
	return nil, fmt.Errorf("all models failed for route %s: %w", route, lastErr)
}

// lastUserContent 取最后一条 user 消息的内容喂给分类器——分类器关心的是"这次要做什么"，
// 通常就是最新的用户输入；拿不到就退回拼接全部消息（分类器本身对长文本有截断，不会爆）。
func lastUserContent(msgs []api.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	var all string
	for _, m := range msgs {
		all += m.Content + " "
	}
	return all
}

func markTokenReservationUnknown(ctx context.Context, store TokenBudgetStore, reservationID string) error {
	return store.SettleTokenBudget(context.WithoutCancel(ctx), reservationID, nil)
}

func (r *Router) callModel(ctx context.Context, alias, model string, chat ChatFunc, pool *keypool.Pool, req api.Request) (*api.Response, error) {
	var lastErr error
	var lastKey string
	var lastRetryable bool
	for attempt := 0; attempt < 3; attempt++ {
		key, acqErr := pool.Acquire()
		if acqErr != nil {
			var retryErr *keypool.RetryableError
			reuseLastKey := lastRetryable && lastKey != "" &&
				(!errors.As(lastErr, &retryErr) || (retryErr.Status != 401 && retryErr.Status != 402 && retryErr.Status != 403))
			if reuseLastKey {
				key = lastKey
			} else {
				if lastErr == nil {
					lastErr = acqErr
				}
				break
			}
		}

		// With durable token accounting, every actual provider attempt gets its
		// own reservation. We reserve the full remaining balance because prompt
		// token estimates are not a hard bound. An ambiguous error or missing
		// usage becomes unknown and stops retries; otherwise a retry could spend
		// against capacity whose previous outcome is not known.
		reservationID := ""
		if r.TokenBudgetStore != nil || r.TokenBudgetAccount != "" {
			if r.TokenBudgetStore == nil || r.TokenBudgetAccount == "" {
				return nil, fmt.Errorf("durable token budget requires both store and account")
			}
			remaining, err := r.TokenBudgetStore.RemainingTokenBudget(ctx, r.TokenBudgetAccount)
			if err != nil {
				return nil, fmt.Errorf("read durable token budget: %w", err)
			}
			if remaining <= 0 {
				return nil, fmt.Errorf("durable token budget %q has no available capacity", r.TokenBudgetAccount)
			}
			reservationID = "provider-" + newDecisionID()
			if err := r.TokenBudgetStore.ReserveTokenBudget(ctx, r.TokenBudgetAccount, reservationID, remaining); err != nil {
				return nil, fmt.Errorf("reserve durable token budget: %w", err)
			}
		}

		resp, err := chat(ctx, key, model, req)
		if err != nil {
			pool.Report(key, err)
		} else {
			pool.Report(key, nil)
		}
		if reservationID != "" {
			if err != nil && (resp == nil || !resp.Usage.TokenUsageAvailable) {
				// An error without trustworthy response usage remains ambiguous.
				// Retain the reservation rather than pretending the call was free.
				if settleErr := markTokenReservationUnknown(ctx, r.TokenBudgetStore, reservationID); settleErr != nil {
					return nil, fmt.Errorf("provider attempt failed (%v); mark token reservation unknown: %w", err, settleErr)
				}
				return resp, fmt.Errorf("provider attempt outcome is unknown; automatic retry stopped to protect token budget: %w", err)
			}
			if resp == nil || !resp.Usage.TokenUsageAvailable {
				if settleErr := markTokenReservationUnknown(ctx, r.TokenBudgetStore, reservationID); settleErr != nil {
					return nil, fmt.Errorf("provider returned no trustworthy usage; mark token reservation unknown: %w", settleErr)
				}
				return resp, fmt.Errorf("provider returned no trustworthy token usage; reservation retained as unknown")
			}
			prompt, completion := int64(resp.Usage.Prompt), int64(resp.Usage.Completion)
			if prompt < 0 || completion < 0 || prompt > math.MaxInt64-completion {
				if settleErr := markTokenReservationUnknown(ctx, r.TokenBudgetStore, reservationID); settleErr != nil {
					return nil, fmt.Errorf("provider returned invalid token usage; mark reservation unknown: %w", settleErr)
				}
				resp.Usage.Prompt, resp.Usage.Completion = 0, 0
				resp.Usage.TokenUsageAvailable = false
				return resp, fmt.Errorf("provider returned invalid or overflowing token usage; reservation retained as unknown")
			}
			actual := prompt + completion
			if err := r.TokenBudgetStore.SettleTokenBudget(ctx, reservationID, &actual); err != nil {
				// The provider succeeded, but durable accounting did not. Best-effort
				// transition to unknown so the operator can reconcile the known usage;
				// never release the reservation just because settlement persistence failed.
				markErr := markTokenReservationUnknown(ctx, r.TokenBudgetStore, reservationID)
				if markErr != nil {
					return nil, fmt.Errorf("settle durable token usage: %w (also failed to mark reservation unknown: %v)", err, markErr)
				}
				return nil, fmt.Errorf("settle durable token usage failed; reservation retained as unknown for reconciliation: %w", err)
			}
		}

		if err == nil {
			return resp, nil
		}
		if resp != nil {
			// A provider supplied a billable but semantically rejected response.
			// Do not retry it: the request was completed and may already be charged.
			return resp, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr, lastKey = err, key
		var re *keypool.RetryableError
		lastRetryable = errors.As(err, &re)
		if !lastRetryable {
			break
		}
	}
	return nil, lastErr
}

func estimateTokens(msgs []api.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content)/3 + 4 // 简化估算，足够骨架使用
	}
	return n
}

// Feedback 用一次任务的质量分数（0-1）更新 Policy（原样迁移 agentflow Loop.learn 的核心逻辑）。
// 调用方（比如 refine.Loop 校验通过/失败后）负责算出 quality；cost 从 Trace 里取
// （见 WithTrace/Trace），这里简化成直接传总花费。
//
// ctx 通常和产生这次结果的 Do 调用不是同一个（典型调用方用 context.Background()），
// 所以这里不依赖 ctx 里有没有特征，而是用 Router.recallFeatures 查 Do 当时存下来的那份——
// 查不到（缓存过期，或者这个 (route, model) 从没通过 Do 调用过）就带着空特征往下传，
// LinUCB.Feedback 会在特征维度不对时直接跳过，不会用错的特征污染学习状态。
//
// 同时回填决策日志（如果 Do 当时写了的话）：Executed 填 model（这次真正算出奖励、
// 实际执行的模型），Quality/Cost/Reward 一起写进去。model 和决策时的 Action 不一致
// （链上第一个候选失败、换了后备模型）时原样记录不一致，交给 ValidateLogs 在离线评估时
// 丢弃这条记录，而不是在这里悄悄篡改 Action 掩盖它。
func (r *Router) Feedback(ctx context.Context, route, model string, quality, cost, weight float64) {
	if r.Policy == nil {
		return
	}
	if x, ok := r.recallFeatures(route, model); ok {
		ctx = bandit.WithFeatures(ctx, x)
	}
	reward := bandit.Reward(quality, cost, r.Lambda, r.CostRef)
	r.Policy.Feedback(ctx, route, model, reward, cost, weight)

	if r.Decisions != nil {
		if pending, ok := r.recallPendingDecision(route, model); ok {
			// 整个对象拷贝一份再改要改的字段：WriteDecision 对应 INSERT OR REPLACE 整行覆盖，
			// 只传部分字段会把 Cands/Probs 洗成空值（见 featureEntry.pending 的说明）。
			updated := *pending
			updated.Executed, updated.Quality, updated.Cost, updated.Reward = model, quality, cost, reward
			r.Decisions.WriteDecision(&updated)
		}
	}
}

// WithFeatures/FeaturesFrom 是 bandit 包的透传别名，调用方不需要再单独 import bandit
// 只为了在调一次 Do 之前塞特征向量进 ctx。
func WithFeatures(ctx context.Context, x bandit.Features) context.Context {
	return bandit.WithFeatures(ctx, x)
}

func BuildFeatures(msgs []api.Message, hasTools bool, round int) bandit.Features {
	return bandit.BuildFeatures(msgs, hasTools, round)
}

// WithNoClassify 标记一次 Do 调用不要触发 r.Classifier.Classify——分类器自己调模型
// 时用它包一下 ctx 再调 Do，断开"分类调用也要先被分类"的递归（见 skipClassifyKey 的说明）。
func WithNoClassify(ctx context.Context) context.Context {
	return withNoClassify(ctx)
}
