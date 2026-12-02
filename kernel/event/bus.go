// Package event 提供进程内的事件总线（原 agentflow internal/events）。
// Loom 的会话日志（kernel/session）才是"唯一事实源"；这个总线只负责实时广播，
// 方便前端、追踪、Hook 订阅，不承担持久化职责。
package event

import (
	"context"
	"sync"
	"time"
)

type Event struct {
	ID    int64     `json:"id"`
	Time  time.Time `json:"time"`
	Type  string    `json:"type"`
	Job   string    `json:"job,omitempty"`
	Agent string    `json:"agent,omitempty"`
	Data  any       `json:"data,omitempty"`
}

// Bus 是进程内发布订阅，带环形缓冲（用于断线续传）。慢订阅者会被丢事件，绝不阻塞发布方。
// personal profile 下这就是唯一实现；team profile 可以换成一个发到 NATS/Redis 的实现（同一接口）。
type Bus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
	ring []Event
	cap  int
	next int64
}

func NewBus(capacity int) *Bus {
	if capacity <= 0 {
		capacity = 2000
	}
	return &Bus{subs: map[chan Event]struct{}{}, cap: capacity}
}

func (b *Bus) SetNext(n int64) {
	b.mu.Lock()
	b.next = n
	b.mu.Unlock()
}

func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	e.ID = b.next
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b.ring = append(b.ring, e)
	if len(b.ring) > b.cap {
		b.ring = b.ring[len(b.ring)-b.cap:]
	}
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribe 返回 since 之后的历史事件和实时 channel
func (b *Bus) Subscribe(since int64) ([]Event, chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var hist []Event
	for _, e := range b.ring {
		if e.ID > since {
			hist = append(hist, e)
		}
	}
	ch := make(chan Event, 512)
	b.subs[ch] = struct{}{}
	var once sync.Once
	return hist, ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			b.mu.Unlock()
		})
	}
}

type ctxKey struct{}

func With(ctx context.Context, b *Bus) context.Context { return context.WithValue(ctx, ctxKey{}, b) }

func From(ctx context.Context) *Bus {
	b, _ := ctx.Value(ctxKey{}).(*Bus)
	return b
}

// Emit 发布一条带 job/agent 标签的事件；ctx 里没有总线时什么也不做
func Emit(ctx context.Context, job, agent, typ string, data any) {
	b := From(ctx)
	if b == nil {
		return
	}
	b.Publish(Event{Type: typ, Job: job, Agent: agent, Data: data})
}
