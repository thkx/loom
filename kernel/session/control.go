// Package session 实现 agentflow internal/control 的暂停/取消机制，
// 并在此基础上新增文档第 4 节的 Inbox（Steer / Interrupt / Queue）。
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
)

var (
	ErrNotFound       = errors.New("not found")
	ErrCanceledByUser = errors.New("canceled by user")
	ErrInterrupted    = errors.New("interrupted by user")
)

// PauseGate 暂停闸门：暂停时 Wait 阻塞，直到继续或 ctx 取消。原样保留 agentflow 的实现。
type PauseGate struct {
	mu     sync.Mutex
	paused bool
	ch     chan struct{}
}

func (g *PauseGate) Pause() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.paused {
		g.paused, g.ch = true, make(chan struct{})
	}
}

func (g *PauseGate) Resume() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused {
		g.paused = false
		close(g.ch)
	}
}

func (g *PauseGate) Paused() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paused
}

func (g *PauseGate) Wait(ctx context.Context) error {
	g.mu.Lock()
	if !g.paused {
		g.mu.Unlock()
		return nil
	}
	ch := g.ch
	g.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

type gateKey struct{}

// Checkpoint 在每次模型调用、工具调用前调用：已取消则返回错误，暂停则等待。
func Checkpoint(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if g, ok := ctx.Value(gateKey{}).(*PauseGate); ok {
		return g.Wait(ctx)
	}
	return nil
}

func withGate(ctx context.Context, g *PauseGate) context.Context {
	return context.WithValue(ctx, gateKey{}, g)
}

func NewID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------------- Registry：进程内正在运行的会话 ----------------

type Session struct {
	ID     string
	Cancel context.CancelCauseFunc
	Gate   *PauseGate
	Inbox  chan Input
}

// InputMode 对应文档第 4 节：排队 / 转向 / 中断。
type InputMode int

const (
	Queue InputMode = iota
	Steer
	Interrupt
)

type Input struct {
	Mode   InputMode
	Text   string
	Target string // 可选：只发给某个步骤或子 agent
}

// inputModeString 把 InputMode 转成字符串，供 kernel/eventlog.Logger.LogUserInput
// 用（那个包不认识 session.InputMode 这个类型，见 kernel/eventlog 包注释里关于
// 避免循环 import 的说明，这里是转换发生的地方）。
func inputModeString(m InputMode) string {
	switch m {
	case Steer:
		return "steer"
	case Interrupt:
		return "interrupt"
	default:
		return "queue"
	}
}

type Registry struct {
	mu   sync.Mutex
	jobs map[string]*Session
}

func NewRegistry() *Registry { return &Registry{jobs: map[string]*Session{}} }

func (r *Registry) Start(parent context.Context, id string) (context.Context, *Session) {
	ctx, cancel := context.WithCancelCause(parent)
	s := &Session{ID: id, Cancel: cancel, Gate: &PauseGate{}, Inbox: make(chan Input, 16)}
	r.mu.Lock()
	r.jobs[id] = s
	r.mu.Unlock()
	return withGate(ctx, s.Gate), s
}

func (r *Registry) Done(id string) {
	r.mu.Lock()
	if s, ok := r.jobs[id]; ok {
		s.Cancel(nil)
		delete(r.jobs, id)
	}
	r.mu.Unlock()
}

func (r *Registry) Get(id string) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.jobs[id]; ok {
		return s, nil
	}
	return nil, ErrNotFound
}

// Send 把一条输入投递到会话的 Inbox；Interrupt 会额外取消当前上下文。
func (r *Registry) Send(id string, in Input) error {
	// Keep lookup, enqueue, and interrupt cancellation atomic with Done. Otherwise
	// Send can retain a stale Session pointer, enqueue after Done has unregistered
	// it, and incorrectly report that the input was accepted.
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.jobs[id]
	if !ok {
		return ErrNotFound
	}
	select {
	case s.Inbox <- in:
	default:
		// Inbox 满了：丢弃最旧的未处理项，保证最新指令优先（简化实现）
		select {
		case <-s.Inbox:
		default:
		}
		s.Inbox <- in
	}
	if in.Mode == Interrupt {
		s.Cancel(ErrInterrupted)
	}
	return nil
}

// Poll 非阻塞地取一条待处理输入（Loop 每一步开始时调用，文档第 4 节步骤 2）。
func (s *Session) Poll() (Input, bool) {
	select {
	case in := <-s.Inbox:
		return in, true
	default:
		return Input{}, false
	}
}
