// Package session 实现 agentflow internal/control 的暂停/取消机制，
// 并在此基础上新增文档第 4 节的 Inbox（Steer / Interrupt / Queue）。
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
)

var (
	ErrNotFound               = errors.New("not found")
	ErrAlreadyExists          = errors.New("session already exists")
	ErrInvalidID              = errors.New("session ID is required")
	ErrInvalidInputMode       = errors.New("invalid session input mode")
	ErrUnsupportedInputTarget = errors.New("targeted session input is not supported")
	ErrCanceledByUser         = errors.New("canceled by user")
	ErrInterrupted            = errors.New("interrupted by user")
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
	Target string // Reserved; non-empty values are rejected until targeted routing is implemented.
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

// StartUnique creates a process-local Session only when its ID is not already active.
// The check and registration are atomic, so concurrent starts cannot replace one another.
func (r *Registry) StartUnique(parent context.Context, id string) (context.Context, *Session, error) {
	if id == "" {
		return nil, nil, ErrInvalidID
	}
	if parent == nil {
		return nil, nil, errors.New("session parent context is nil")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.jobs[id]; exists {
		return nil, nil, fmt.Errorf("%w: %s", ErrAlreadyExists, id)
	}
	ctx, cancel := context.WithCancelCause(parent)
	s := &Session{ID: id, Cancel: cancel, Gate: &PauseGate{}, Inbox: make(chan Input, 16)}
	r.jobs[id] = s
	return withGate(ctx, s.Gate), s, nil
}

// Start is retained for source compatibility. New execution paths must use
// StartUnique so duplicate IDs are rejected instead of replacing a live Session.
//
// Deprecated: use StartUnique and handle ErrAlreadyExists.
func (r *Registry) Start(parent context.Context, id string) (context.Context, *Session) {
	ctx, sess, err := r.StartUnique(parent, id)
	if err != nil {
		// Preserve the legacy signature while failing loudly; returning an existing
		// Session would let two executions share one cancellation and Inbox channel.
		panic(err)
	}
	return ctx, sess
}

// DoneSession ends exactly the supplied Session. A stale deferred cleanup cannot
// unregister a newer Session that happens to reuse the same ID.
func (r *Registry) DoneSession(sess *Session) {
	if sess == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sess.Cancel(nil)
	if current, ok := r.jobs[sess.ID]; ok && current == sess {
		delete(r.jobs, sess.ID)
	}
}

// Done ends the currently registered Session for compatibility with ID-based callers.
// New execution paths should use DoneSession with the Session they created.
func (r *Registry) Done(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.jobs[id]; ok {
		s.Cancel(nil)
		delete(r.jobs, id)
	}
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
	if in.Target != "" {
		return fmt.Errorf("%w: %q", ErrUnsupportedInputTarget, in.Target)
	}
	if in.Mode != Queue && in.Mode != Steer && in.Mode != Interrupt {
		return fmt.Errorf("%w: %d", ErrInvalidInputMode, in.Mode)
	}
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
