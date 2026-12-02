// Package plugin 实现文档第 3.1/3.4 节的插件宿主：加载、Setup/Teardown、
// 把 Slot 注册表和 Hook 总线包装成插件可用的 Context。
// 当前实现只做 inprocess 级别（编译进二进制、Go init 或显式 Register 注册）；
// process（gRPC/MCP）和 wasm 级别见文档第 3.4 节，留作后续阶段。
package plugin

import (
	"fmt"
	"sync"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/hook"
	"github.com/thkx/loom/kernel/slot"
)

type Host struct {
	mu      sync.Mutex
	plugins []api.Plugin
	started map[string]bool

	Slots *slot.Registry
	Hooks *hook.Bus
}

func NewHost() *Host {
	return &Host{started: map[string]bool{}, Slots: slot.NewRegistry(), Hooks: hook.NewBus()}
}

// Register 把一个插件加入宿主（inprocess 级别：直接传 Go 对象）。
func (h *Host) Register(p api.Plugin) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.plugins = append(h.plugins, p)
}

// Boot 按注册顺序调用每个插件的 Setup。简化实现：不做拓扑排序，
// 要求调用方按依赖顺序 Register（manifest.Requires 仅用于文档化和未来校验）。
func (h *Host) Boot() error {
	h.mu.Lock()
	ps := append([]api.Plugin(nil), h.plugins...)
	h.mu.Unlock()
	for _, p := range ps {
		m := p.Manifest()
		ctx := &pluginContext{host: h, name: m.Name}
		if err := p.Setup(ctx); err != nil {
			return fmt.Errorf("插件 %s 启动失败: %w", m.Name, err)
		}
		h.started[m.Name] = true
	}
	return nil
}

func (h *Host) Shutdown() error {
	h.mu.Lock()
	ps := append([]api.Plugin(nil), h.plugins...)
	h.mu.Unlock()
	// 逆序关闭（后注册的先关）
	for i := len(ps) - 1; i >= 0; i-- {
		if err := ps[i].Teardown(); err != nil {
			return err
		}
	}
	return nil
}

type pluginContext struct {
	host *Host
	name string
}

func (c *pluginContext) Provide(s api.SlotName, name string, impl any) error {
	return c.host.Slots.Provide(s, name, impl)
}

func (c *pluginContext) Hook(ev api.HookEvent, fn api.HookFunc, opts ...api.HookOpt) {
	c.host.Hooks.On(ev, fn, opts...)
}

func (c *pluginContext) Get(s api.SlotName, name string) (any, bool) {
	return c.host.Slots.Get(s, name)
}

func (c *pluginContext) Logger() func(format string, args ...any) {
	return func(format string, args ...any) {
		fmt.Printf("[%s] "+format+"\n", append([]any{c.name}, args...)...)
	}
}
