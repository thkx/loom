// 同一个包里的 Asker：向用户提问并阻塞等待文字回答（原 agentflow internal/control.Asker 的
// 简化版）。和 Approver 分开成两个类型，因为一个是"是否批准"的二元判定，一个是"请回答这个问题"
// 的开放式回答，字段和使用场景都不一样，没必要强行合并成一个类型。
package approval

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/session"
)

var ErrAskTimeout = errors.New("提问超时，没有得到回答")

type Question struct {
	ID      string    `json:"id"`
	Job     string    `json:"job"`
	Agent   string    `json:"agent"`
	Text    string    `json:"text"`
	Options []string  `json:"options,omitempty"`
	Created time.Time `json:"created"`

	ch chan string
}

type Asker struct {
	Timeout time.Duration

	mu      sync.Mutex
	pending map[string]*Question
	// OnAsk 在有新问题时触发，方便前端插件推送通知；可为 nil。
	OnAsk func(q *Question)
}

func NewAsker(timeout time.Duration) *Asker {
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	return &Asker{Timeout: timeout, pending: map[string]*Question{}}
}

// Ask 实现 api.Asker：阻塞直到有人用 Answer 回复、超时，或 ctx 取消。
func (a *Asker) Ask(ctx context.Context, job, agent, text string, options []string) (string, error) {
	q := &Question{ID: session.NewID(), Job: job, Agent: agent, Text: text, Options: options,
		Created: time.Now(), ch: make(chan string, 1)}
	a.mu.Lock()
	a.pending[q.ID] = q
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, q.ID)
		a.mu.Unlock()
	}()
	if a.OnAsk != nil {
		a.OnAsk(q)
	}

	t := time.NewTimer(a.Timeout)
	defer t.Stop()
	select {
	case ans := <-q.ch:
		return ans, nil
	case <-t.C:
		return "", ErrAskTimeout
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

// Answer 人工回答某个待回复的问题；返回 false 表示问题不存在或已经被回答过。
func (a *Asker) Answer(id, text string) bool {
	a.mu.Lock()
	q, ok := a.pending[id]
	a.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case q.ch <- text:
		return true
	default:
		return false
	}
}

func (a *Asker) Pending() []*Question {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*Question, 0, len(a.pending))
	for _, q := range a.pending {
		out = append(out, q)
	}
	return out
}

var _ api.Asker = (*Asker)(nil) // 编译期确认 *Asker 满足 api.Asker
