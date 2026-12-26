// Package plugin implements the in-process plugin host: Setup/Teardown,
// Slot registration, and Hook registration. Process and WASM isolation are
// separate execution modes and are not loaded by this Host.
package plugin

import (
	"errors"
	"fmt"
	"sync"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/hook"
	"github.com/thkx/loom/kernel/slot"
)

type Host struct {
	mu sync.Mutex

	plugins       []api.Plugin
	started       []api.Plugin
	bootAttempted bool
	shutdown      bool

	Slots *slot.Registry
	Hooks *hook.Bus
}

func NewHost() *Host {
	return &Host{Slots: slot.NewRegistry(), Hooks: hook.NewBus()}
}

// Register adds an in-process plugin. Plugins must be registered before Boot.
func (h *Host) Register(p api.Plugin) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bootAttempted || h.shutdown {
		panic("plugin host: Register must be called before Boot")
	}
	h.plugins = append(h.plugins, p)
}

// Boot calls Setup in registration order. Requires remains informational: the
// caller owns registration order. A Host is single-use; a failed Boot rolls
// back the failing plugin and all previously started plugins in reverse order.
func (h *Host) Boot() error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.shutdown {
		return fmt.Errorf("plugin host has already been shut down")
	}
	if h.bootAttempted {
		return fmt.Errorf("plugin host Boot may only be called once")
	}
	h.bootAttempted = true

	for _, p := range h.plugins {
		m := p.Manifest()
		ctx := &pluginContext{host: h, name: m.Name}
		if err := p.Setup(ctx); err != nil {
			errs := []error{fmt.Errorf("plugin %s setup failed: %w", m.Name, err)}
			if teardownErr := p.Teardown(); teardownErr != nil {
				errs = append(errs, fmt.Errorf("plugin %s cleanup after failed setup: %w", m.Name, teardownErr))
			}
			for i := len(h.started) - 1; i >= 0; i-- {
				started := h.started[i]
				if teardownErr := started.Teardown(); teardownErr != nil {
					errs = append(errs, fmt.Errorf("plugin %s rollback: %w", started.Manifest().Name, teardownErr))
				}
			}
			h.started = nil
			h.shutdown = true
			return errors.Join(errs...)
		}
		h.started = append(h.started, p)
	}
	return nil
}

// Shutdown tears down every successfully started plugin in reverse order.
// It is idempotent and continues cleanup after an individual Teardown error.
func (h *Host) Shutdown() error {
	h.mu.Lock()
	if h.shutdown {
		h.mu.Unlock()
		return nil
	}
	h.shutdown = true
	started := append([]api.Plugin(nil), h.started...)
	h.started = nil
	h.mu.Unlock()

	var errs []error
	for i := len(started) - 1; i >= 0; i-- {
		p := started[i]
		if err := p.Teardown(); err != nil {
			errs = append(errs, fmt.Errorf("plugin %s teardown failed: %w", p.Manifest().Name, err))
		}
	}
	return errors.Join(errs...)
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
