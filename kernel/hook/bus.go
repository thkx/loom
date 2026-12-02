// Package hook 实现文档第 3.3 节的生命周期 Hook 总线。
// 预算检查、追踪、审批、selfheal 等横切能力都应该挂在这里，而不是写死在 Agent Loop 里。
package hook

import (
	"context"
	"sort"
	"sync"

	"github.com/thkx/loom/kernel/api"
)

type entry struct {
	fn       api.HookFunc
	priority int
	seq      int // 同优先级按注册顺序稳定排序
}

type Bus struct {
	mu   sync.RWMutex
	subs map[api.HookEvent][]entry
	seq  int
}

func NewBus() *Bus { return &Bus{subs: map[api.HookEvent][]entry{}} }

func (b *Bus) On(ev api.HookEvent, fn api.HookFunc, opts ...api.HookOpt) {
	o := api.ApplyHookOpts(opts)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	b.subs[ev] = append(b.subs[ev], entry{fn: fn, priority: o.Priority, seq: b.seq})
	sort.SliceStable(b.subs[ev], func(i, j int) bool {
		if b.subs[ev][i].priority != b.subs[ev][j].priority {
			return b.subs[ev][i].priority > b.subs[ev][j].priority
		}
		return b.subs[ev][i].seq < b.subs[ev][j].seq
	})
}

// Emit 按优先级依次调用订阅者；*Before 事件里任意一个 Block() 会短路后续调用。
func (b *Bus) Emit(ctx context.Context, e *api.HookCtx) (bool, string, error) {
	b.mu.RLock()
	hs := append([]entry(nil), b.subs[e.Event]...)
	b.mu.RUnlock()
	for _, h := range hs {
		if err := h.fn(ctx, e); err != nil {
			return false, "", err
		}
		if blocked, reason := e.Blocked(); blocked {
			return true, reason, nil
		}
	}
	return false, "", nil
}
