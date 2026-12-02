// Package slot 实现文档第 3.2 节的插槽注册表：每个 Slot 下可以挂多个具名实现，
// 内核和插件只通过 Slot 名字取用对方，互不 import 具体类型。
package slot

import (
	"fmt"
	"sort"
	"sync"

	"github.com/thkx/loom/kernel/api"
)

type Registry struct {
	mu   sync.RWMutex
	data map[api.SlotName]map[string]any
}

func NewRegistry() *Registry {
	return &Registry{data: map[api.SlotName]map[string]any{}}
}

func (r *Registry) Provide(slot api.SlotName, name string, impl any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.data[slot] == nil {
		r.data[slot] = map[string]any{}
	}
	if _, dup := r.data[slot][name]; dup {
		return fmt.Errorf("slot %s: %q 已经被注册过", slot, name)
	}
	r.data[slot][name] = impl
	return nil
}

func (r *Registry) Get(slot api.SlotName, name string) (any, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.data[slot][name]
	return v, ok
}

// First 返回某个 Slot 下按名字排序的第一个实现，用于"只有一个默认实现就不用指定名字"的场景。
func (r *Registry) First(slot api.SlotName) (any, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m := r.data[slot]
	if len(m) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return m[names[0]], true
}

func (r *Registry) Names(slot api.SlotName) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []string
	for n := range r.data[slot] {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) All(slot api.SlotName) map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]any{}
	for k, v := range r.data[slot] {
		out[k] = v
	}
	return out
}
