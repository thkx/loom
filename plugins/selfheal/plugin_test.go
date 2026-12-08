package selfheal

import (
	"context"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/hook"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
)

// memSessionLog 是 api.SessionLog 的纯内存假实现，按 sessionID 分桶存事件，
// 不需要真实数据库——这个包的测试只关心 Plugin 的调度逻辑对不对，不关心持久化。
type memSessionLog struct {
	events map[string][]api.SessionEvent
}

func newMemSessionLog() *memSessionLog {
	return &memSessionLog{events: map[string][]api.SessionEvent{}}
}

func (m *memSessionLog) Append(ctx context.Context, e api.SessionEvent) error {
	m.events[e.SessionID] = append(m.events[e.SessionID], e)
	return nil
}

func (m *memSessionLog) Load(ctx context.Context, sessionID string) ([]api.SessionEvent, error) {
	return m.events[sessionID], nil
}

// failingSessionLog 的 Load 总是返回错误，用来验证 onStepAfter 在读日志出错时
// 不让 Hook 调用失败（docs/SELFHEAL.md 第4节的"检测是优化不是前提条件"）。
type failingSessionLog struct{}

func (failingSessionLog) Append(ctx context.Context, e api.SessionEvent) error { return nil }
func (failingSessionLog) Load(ctx context.Context, sessionID string) ([]api.SessionEvent, error) {
	return nil, errBoom
}

var errBoom = &boomError{}

type boomError struct{}

func (*boomError) Error() string { return "boom" }

// countingRule 包一个真实规则，顺便数自己被 Check 了多少次——用来验证
// onStepAfter 对多条规则都会跑一遍，不会在第一条命中/出错后就短路。
type countingRule struct {
	inner Rule
	calls *int
}

func (r countingRule) Check(events []api.SessionEvent) (*api.AnomalySignal, error) {
	*r.calls++
	return r.inner.Check(events)
}

// erroringRule 的 Check 总是返回错误，用来验证一条规则出错不会阻止其它规则继续跑。
type erroringRule struct{}

func (erroringRule) Check(events []api.SessionEvent) (*api.AnomalySignal, error) {
	return nil, errBoom
}

func seedFailures(t *testing.T, log *memSessionLog, sessionID, tool string, n int) {
	t.Helper()
	base := time.Now()
	for i := 0; i < n; i++ {
		log.events[sessionID] = append(log.events[sessionID], toolEventWithOutcome(
			sessionID, tool, "error: failed", "allow", true, false, base.Add(time.Duration(i)*time.Second),
		))
	}
}

func TestPluginEndToEndDetectsAndInjectsSteerMessage(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus, Slots: nil}
	log := newMemSessionLog()
	reg := session.NewRegistry()
	_, sess := reg.Start(context.Background(), "job-1")

	seedFailures(t, log, "job-1", "write_file", 3)

	p := &Plugin{Log: log, Sess: reg, Rules: []Rule{ConsecutiveToolFailure{Threshold: 3}}}
	ctx := &pluginContextForTest{host: host}
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	// 真实触发路径：通过总线 Emit 一个 step.after 事件（不是直接调用 p.onStepAfter），
	// 这样才算真正验证了 Bus.On/Emit 这条链路（docs/SELFHEAL.md 第③步的风险点）。
	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-1", Agent: "coder", Data: map[string]any{"step": 2}}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit(step.after) failed: %v", err)
	}

	select {
	case in := <-sess.Inbox:
		if in.Mode != session.Steer {
			t.Errorf("expected Steer mode, got %v", in.Mode)
		}
		if in.Text == "" {
			t.Error("expected non-empty steer text")
		}
	default:
		t.Fatal("expected a message in the session Inbox, found none")
	}
}

func TestPluginDoesNotInjectWhenNoAnomalyDetected(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus}
	log := newMemSessionLog()
	reg := session.NewRegistry()
	_, sess := reg.Start(context.Background(), "job-2")

	// 只有 1 次失败，阈值是 3：不应该触发。
	seedFailures(t, log, "job-2", "write_file", 1)

	p := &Plugin{Log: log, Sess: reg, Rules: []Rule{ConsecutiveToolFailure{Threshold: 3}}}
	ctx := &pluginContextForTest{host: host}
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-2", Data: map[string]any{"step": 1}}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit failed: %v", err)
	}

	select {
	case in := <-sess.Inbox:
		t.Fatalf("expected no steer message, got %+v", in)
	default:
	}
}

func TestPluginReportsEachAnomalyEventOnlyOnce(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus}
	log := newMemSessionLog()
	seedFailures(t, log, "job-dedupe", "write_file", 3)

	anomalyCount := 0
	p := &Plugin{
		Log:       log,
		Rules:     []Rule{ConsecutiveToolFailure{Threshold: 3}},
		OnAnomaly: func(api.AnomalySignal) { anomalyCount++ },
	}
	if err := p.Setup(&pluginContextForTest{host: host}); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-dedupe"}
	for i := 0; i < 2; i++ {
		if _, _, err := bus.Emit(context.Background(), hc); err != nil {
			t.Fatalf("Emit failed: %v", err)
		}
	}
	if anomalyCount != 1 {
		t.Fatalf("same anomaly event was reported %d times, want 1", anomalyCount)
	}

	base := time.Now().Add(10 * time.Second)
	log.events["job-dedupe"] = append(log.events["job-dedupe"],
		toolEvent("job-dedupe", "write_file", "ok", "allow", base))
	for i := 0; i < 3; i++ {
		log.events["job-dedupe"] = append(log.events["job-dedupe"],
			toolEventWithOutcome("job-dedupe", "write_file", "error: failed", "allow", true, false, base.Add(time.Duration(i+1)*time.Second)))
	}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit after a new failure streak failed: %v", err)
	}
	if anomalyCount != 2 {
		t.Fatalf("new anomaly event was suppressed; reports=%d, want 2", anomalyCount)
	}
}

func TestPluginSkipsLevel1WhenSessNil(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus}
	log := newMemSessionLog()
	seedFailures(t, log, "job-3", "write_file", 3)

	anomalyCount := 0
	p := &Plugin{Log: log, Sess: nil, Rules: []Rule{ConsecutiveToolFailure{Threshold: 3}},
		OnAnomaly: func(sig api.AnomalySignal) { anomalyCount++ }}
	ctx := &pluginContextForTest{host: host}
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-3", Data: map[string]any{"step": 2}}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	if anomalyCount != 1 {
		t.Errorf("expected OnAnomaly called once even without Sess, got %d", anomalyCount)
	}
}

func TestPluginToleratesLogLoadError(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus}
	p := &Plugin{Log: failingSessionLog{}, Rules: DefaultRules()}
	ctx := &pluginContextForTest{host: host}
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-4", Data: map[string]any{"step": 1}}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit should not propagate the log read error, got: %v", err)
	}
}

func TestPluginSkipsWhenLogIsNil(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus}
	p := &Plugin{Log: nil, Rules: DefaultRules()}
	ctx := &pluginContextForTest{host: host}
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-5"}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
}

func TestPluginRunsAllRulesEvenWhenOneErrors(t *testing.T) {
	bus := hook.NewBus()
	host := &plugin.Host{Hooks: bus}
	log := newMemSessionLog()
	reg := session.NewRegistry()
	_, sess := reg.Start(context.Background(), "job-6")
	seedFailures(t, log, "job-6", "write_file", 3)

	calls := 0
	rules := []Rule{
		erroringRule{},
		countingRule{inner: ConsecutiveToolFailure{Threshold: 3}, calls: &calls},
	}
	p := &Plugin{Log: log, Sess: reg, Rules: rules}
	ctx := &pluginContextForTest{host: host}
	if err := p.Setup(ctx); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	hc := &api.HookCtx{Event: api.HookStepAfter, Session: "job-6", Data: map[string]any{"step": 2}}
	if _, _, err := bus.Emit(context.Background(), hc); err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	if calls != 1 {
		t.Errorf("expected the second rule to still run once, got %d calls", calls)
	}
	select {
	case <-sess.Inbox:
	default:
		t.Error("expected a steer message from the rule that did trigger despite the other rule erroring")
	}
}

func TestDefaultRulesIsNonEmpty(t *testing.T) {
	rules := DefaultRules()
	if len(rules) != 3 {
		t.Errorf("expected 3 default rules, got %d", len(rules))
	}
}

// pluginContextForTest 实现 api.Context 的最小子集需要的方法——这个包的测试只
// 用到 Hook，其它方法给空实现即可，不需要真实的 Slot 注册表。
type pluginContextForTest struct {
	host *plugin.Host
}

func (c *pluginContextForTest) Provide(slot api.SlotName, name string, impl any) error { return nil }
func (c *pluginContextForTest) Hook(ev api.HookEvent, fn api.HookFunc, opts ...api.HookOpt) {
	c.host.Hooks.On(ev, fn, opts...)
}
func (c *pluginContextForTest) Get(slot api.SlotName, name string) (any, bool) { return nil, false }
func (c *pluginContextForTest) Logger() func(format string, args ...any) {
	return func(format string, args ...any) {}
}
