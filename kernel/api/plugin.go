package api

import "context"

// Manifest 对应文档第 3.4 节的 plugin.yaml（这里给运行期用的结构体，
// YAML 清单由 kernel/plugin 解析后填充进来）。
type Manifest struct {
	Name     string
	Version  string
	API      string   // 兼容的内核 API 版本范围，比如 ">=1.0 <2.0"
	Kind     string   // inprocess | process | wasm（当前实现：inprocess）
	Requires []string // 依赖的其他插件或 Slot
	Lazy     bool
}

// Plugin 是所有 Loom 插件必须实现的接口。
type Plugin interface {
	Manifest() Manifest
	Setup(ctx Context) error
	Teardown() error
}

// HookEvent 见文档第 3.3 节的生命周期事件名。
type HookEvent string

const (
	HookSessionStart  HookEvent = "session.start"
	HookModelBefore   HookEvent = "model.before"
	HookModelAfter    HookEvent = "model.after"
	HookToolBefore    HookEvent = "tool.before"
	HookToolAfter     HookEvent = "tool.after"
	HookStepAfter     HookEvent = "step.after"
	HookAnomalyDetect HookEvent = "anomaly.detected"
	HookSteerReceived HookEvent = "steer.received"
	HookSessionEnd    HookEvent = "session.end"
)

// HookCtx 是传给 Hook 函数的可变上下文。Block 只在 *Before 类事件里生效。
type HookCtx struct {
	Event   HookEvent
	Session string
	Agent   string
	Data    map[string]any

	blocked bool
	reason  string
}

func (e *HookCtx) Block(reason string)     { e.blocked, e.reason = true, reason }
func (e *HookCtx) Blocked() (bool, string) { return e.blocked, e.reason }

type HookFunc func(ctx context.Context, e *HookCtx) error

// HookOpts 是 HookOpt 可以修改的选项集合，导出以便 kernel/hook 读取。
type HookOpts struct {
	Priority int
}

type HookOpt func(*HookOpts)

func Priority(n int) HookOpt { return func(o *HookOpts) { o.Priority = n } }

// ApplyHookOpts 供 kernel/hook 调用，避免把私有字段暴露给插件。
func ApplyHookOpts(opts []HookOpt) HookOpts {
	o := HookOpts{}
	for _, f := range opts {
		f(&o)
	}
	return o
}

// SlotName 标识一个扩展点（文档第 3.2 节的 Slot 表）。
type SlotName string

const (
	SlotModelProvider SlotName = "model.provider"
	SlotModelRouter   SlotName = "model.router"
	SlotKeyPool       SlotName = "model.keypool"
	SlotTool          SlotName = "tool"
	SlotPolicy        SlotName = "policy"
	SlotExecutor      SlotName = "executor"
	SlotStore         SlotName = "store"
	SlotAgentDef      SlotName = "agent_def"
	SlotFrontend      SlotName = "frontend"
)

// Context 是插件在 Setup 时拿到的句柄，只能通过它和内核交互（Seam 的 Provider 侧）。
type Context interface {
	Provide(slot SlotName, name string, impl any) error
	Hook(ev HookEvent, fn HookFunc, opts ...HookOpt)
	Get(slot SlotName, name string) (any, bool)
	Logger() func(format string, args ...any)
}
