// plugin.go 实现 docs/SELFHEAL.md 落地顺序第③步：Hook 订阅者 + 决策层。
//
// 这是这次设计里风险最高的一步——不是逻辑复杂，是 kernel/hook.Bus 从写出来到现在
// 从未被真正订阅过（已用 ripgrep 核实，见 docs/SELFHEAL.md 第0节），这个插件会是
// 它的第一个真正消费者，第一次真正验证 Bus.On/Emit 在真实调用链路里能不能正常工作。
//
// 职责划分严格对应 docs/SELFHEAL.md 第1节的修正："Hook 总线只负责触发时机，不负责
// 携带数据"：
//   - 订阅 step.after：收到触发信号后，不看 HookCtx.Data（故意的，那里面只有步数），
//     改读 Log（api.SessionLog）里这个会话到目前为止的全部事件，跑一遍规则，命中就
//     用同一个 Hooks 发一次 anomaly.detected——这是插件自己订阅自己发的事件，不是
//     对外广播，纯粹是为了让"检测"和"决策"两段逻辑解耦成两个独立的 Hook 处理函数
//     （docs/SELFHEAL.md 第4节②的说明）。
//   - 订阅 anomaly.detected：只做 Level 0（记录）/Level 1（原 agent 重试）。Level 1
//     复用 kernel/session.Registry.Send 的 Steer 路径注入一条 user 消息，和
//     `loom steer` 命令触发的是同一条路径，不新开一条注入路径。
//
// Level 2（replan）/Level 4（升级模型）/Level 5（人工介入）这次不接——docs/SELFHEAL.md
// 第4节①说明了原因：接错了比不接更糟（比如把一个误报的"异常"升级成真的 replan，
// 浪费一次规划），先把"检测"这一半做实、做对。
package selfheal

import (
	"context"
	"fmt"
	"sync"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/session"
)

// Plugin 实现 api.Plugin（kernel/plugin.Host.Register 的装配方式，和这个项目里
// general/code/files/research 等场景包用的是同一套机制，不是另开一条特殊路径）。
type Plugin struct {
	// Log 读事件——这里要求 api.SessionLog（Load(ctx, sessionID) 按任意 sessionID
	// 查询），不是某个 agent 自己绑死 SessionID 的 *eventlog.Logger：Hook 触发时
	// 收到的 HookCtx.Session 在运行期才知道是哪个会话，selfheal 不能像每个 agent
	// 自己的 Log 字段那样提前绑定一个固定 ID。main.go 装配时传
	// eventlog.StoreAdapter{Backend: ...} 即可满足这个接口。
	Log api.SessionLog

	// Sess 用于 Level 1 决策：把纠正信息通过 Steer 路径注入回原会话的 Inbox。
	// 为 nil 时 Level 1 直接跳过（只做 Level 0 记录），不会 panic。
	Sess *session.Registry

	// Rules 是这次要跑的检测规则集合。为空时用 DefaultRules()。
	Rules []Rule

	// OnAnomaly 可选：每次命中异常都会调用一次（在 Level 0/1 决策执行之前），
	// 方便调用方做自己的记录/告警，不想接任何外部通知系统时留 nil 即可——
	// 这不是 Level 0"记录"本身的替代，Level 0 就是"命中了但不改变任何行为"，
	// 这个回调是调用方想额外知道的情况下才用。
	OnAnomaly func(sig api.AnomalySignal)

	mu          sync.Mutex
	lastSignals map[string]string
}

func (p *Plugin) Manifest() api.Manifest {
	return api.Manifest{Name: "selfheal", Version: "0.1.0", API: ">=1.0 <2.0", Kind: "inprocess"}
}

func (p *Plugin) Setup(ctx api.Context) error {
	rules := p.Rules
	if len(rules) == 0 {
		rules = DefaultRules()
	}
	ctx.Hook(api.HookStepAfter, func(hookCtx context.Context, hc *api.HookCtx) error {
		return p.onStepAfter(hookCtx, hc, rules)
	})
	ctx.Hook(api.HookAnomalyDetect, func(hookCtx context.Context, hc *api.HookCtx) error {
		return p.onAnomalyDetected(hookCtx, hc)
	})
	return nil
}

func (p *Plugin) Teardown() error { return nil }

// DefaultRules 是没有显式配置时使用的规则集合——三个默认阈值，和 rules.go 里每个
// 规则类型自己的零值默认（Threshold/Multiplier/MinSamples 为零时的兜底）保持一致，
// 这里显式列出来只是为了让"到底在跑哪些规则"这件事可见，不是因为零值不够用。
func DefaultRules() []Rule {
	return []Rule{
		ConsecutiveToolFailure{Threshold: 3},
		TokenSpike{Multiplier: 3.0, MinSamples: 3},
		SlowStep{Multiplier: 3.0, MinSamples: 3},
	}
}

// onStepAfter 是 step.after 的订阅者：触发信号本身不携带数据，真正要分析的数据
// 从 p.Log.Load 读。读/跑规则出错时不让这次 Hook 调用失败（resume 重放那次设计
// 的同一个原则：检测是优化，不是前提条件，不能因为日志读取出问题就把整个 ReAct
// 步骤卡住或者报错中断）。
func (p *Plugin) onStepAfter(ctx context.Context, hc *api.HookCtx, rules []Rule) error {
	if p.Log == nil || hc.Session == "" {
		return nil
	}
	events, err := p.Log.Load(ctx, hc.Session)
	if err != nil {
		return nil // 见上面的函数注释：检测出问题不该让整个步骤跟着失败
	}
	for _, r := range rules {
		sig, err := r.Check(events)
		if err != nil {
			continue // 同理：一个规则本身解析出错，不影响其它规则继续跑
		}
		if sig == nil {
			continue
		}
		sig.SessionID = hc.Session // 规则看到的 ev.SessionID 应该已经是这个值，这里兜底保证一致
		if !p.markSignalReported(sig) {
			continue
		}
		// 复用同一个 Hooks（通过 emit 一个新的 HookCtx）广播 anomaly.detected，
		// 而不是在这里直接内联决策逻辑——这是 docs/SELFHEAL.md 第4节②特意要的
		// "检测"和"决策"两段解耦，方便以后有其它订阅者也能收到这个信号，不用改
		// onStepAfter 本身。
		anomalyCtx := &api.HookCtx{Event: api.HookAnomalyDetect, Session: hc.Session, Agent: hc.Agent,
			Data: map[string]any{"signal": *sig}}
		p.emit(ctx, hc, anomalyCtx)
	}
	return nil
}

// emit 需要拿到注册这个 Hook 的总线才能再发一次事件，但 api.Context/HookFunc
// 都不会把 *hook.Bus 本身传给订阅者（设计上订阅者只应该"响应"事件，不应该拿着总线
// 到处乱发）。这里借用一个事实：Setup 时传入的两个 HookFunc 闭包本身就绑在同一个
// Plugin 实例上，要触发第二个事件，不需要总线引用——直接同步调用自己的
// onAnomalyDetected 方法，效果和"发一次事件、总线路由回同一个订阅者"完全一样，
// 因为这个插件是 anomaly.detected 当前唯一的订阅者。如果以后出现第二个
// anomaly.detected 订阅者，需要的是真正通过总线 Emit（那时 Plugin 需要在 Setup
// 时保留一份 Hooks 引用），这里先不做这个扩展——没有第二个订阅者的具体需求，
// 不提前设计。

func (p *Plugin) markSignalReported(sig *api.AnomalySignal) bool {
	if sig == nil {
		return false
	}
	eventID, _ := sig.Evidence["event_id"].(string)
	if eventID == "" {
		if seq, ok := sig.Evidence["event_seq"]; ok {
			eventID = fmt.Sprint(seq)
		}
	}
	if eventID == "" {
		eventID = sig.Description
	}
	key := sig.SessionID + "\x00" + string(sig.Kind)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastSignals == nil {
		p.lastSignals = make(map[string]string)
	}
	if p.lastSignals[key] == eventID {
		return false
	}
	p.lastSignals[key] = eventID
	return true
}

func (p *Plugin) emit(ctx context.Context, _ *api.HookCtx, anomalyCtx *api.HookCtx) {
	_ = p.onAnomalyDetected(ctx, anomalyCtx)
}

// onAnomalyDetected 是 anomaly.detected 的订阅者：决策层，这次只做 Level 0/1。
func (p *Plugin) onAnomalyDetected(ctx context.Context, hc *api.HookCtx) error {
	sigAny, ok := hc.Data["signal"]
	if !ok {
		return nil
	}
	sig, ok := sigAny.(api.AnomalySignal)
	if !ok {
		return nil
	}

	if p.OnAnomaly != nil {
		p.OnAnomaly(sig)
	}

	// Level 1：原 agent 重试，带上失败原因。复用 Steer 路径，和 `loom steer` 走
	// 的是同一条路径（kernel/session.Registry.Send），不新开一条注入路径。
	// p.Sess 为 nil（比如调用方没打算接 Level 1，只想要 Level 0 记录）时直接跳过。
	if p.Sess == nil {
		return nil
	}
	text := fmt.Sprintf("[selfheal] 检测到异常（%s）：%s，请重新评估当前步骤的做法，不要重复同样的动作。",
		sig.Kind, sig.Description)
	// Send 的返回错误只在"会话已经不存在"时发生（比如任务已经跑完了，异常检测这时
	// 才算出来，是正常的时间竞态，不是需要上报的失败）——不把这个错误往上传播。
	_ = p.Sess.Send(sig.SessionID, session.Input{Mode: session.Steer, Text: text})
	return nil
}
