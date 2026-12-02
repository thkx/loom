// Package approval 实现真正阻塞等待人工确认的审批器（原 agentflow internal/control.Approver
// 的简化版）：之前 kernel/session.Agent.execTool 遇到 Confirm 只会返回一句提示字符串，
// 并不会真的停下来等人确认——这个包补上这个缺口。
//
// 骨架版本砍掉的部分：按参数匹配自动放行的"记住我的选择"规则引擎（agentflow 的 RuleSet/Suggest）。
// 先保证"确认" 这件事本身是真的阻塞等待，规则引擎留给后续阶段。
package approval

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/session"
)

var ErrTimeout = errors.New("审批超时")

type Verdict struct {
	Approve bool   `json:"approve"`
	Note    string `json:"note,omitempty"`
	By      string `json:"by,omitempty"`
}

type Request struct {
	ID      string    `json:"id"`
	Job     string    `json:"job"`
	Agent   string    `json:"agent"`
	Tool    string    `json:"tool"`
	Args    string    `json:"args"`
	Reason  string    `json:"reason"`
	Created time.Time `json:"created"`

	ch chan Verdict
}

// Approver 是进程内的审批器：Request 阻塞到超时、被 Resolve，或 ctx 取消。
// personal profile 下审批人就是本机唯一用户（文档第 12.1.1 节），不区分角色。
type Approver struct {
	Timeout time.Duration // 默认等待时长，0 表示用 10 分钟

	mu      sync.Mutex
	pending map[string]*Request
	// OnRequest 在有新的待审批请求时触发，方便前端插件推送通知；可为 nil。
	OnRequest func(r *Request)
}

func New(timeout time.Duration) *Approver {
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	return &Approver{Timeout: timeout, pending: map[string]*Request{}}
}

// Request 提交一个待审批请求并阻塞等待结果。
func (a *Approver) Request(ctx context.Context, job, agent, tool, args, reason string) (Verdict, error) {
	req := &Request{ID: session.NewID(), Job: job, Agent: agent, Tool: tool, Args: args,
		Reason: reason, Created: time.Now(), ch: make(chan Verdict, 1)}
	a.mu.Lock()
	a.pending[req.ID] = req
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, req.ID)
		a.mu.Unlock()
	}()
	if a.OnRequest != nil {
		a.OnRequest(req)
	}

	t := time.NewTimer(a.Timeout)
	defer t.Stop()
	select {
	case v := <-req.ch:
		return v, nil
	case <-t.C:
		return Verdict{Note: "审批超时"}, ErrTimeout
	case <-ctx.Done():
		return Verdict{}, context.Cause(ctx)
	}
}

// Resolve 人工答复某个待审批请求；返回 false 表示这个请求已经被处理过或不存在。
func (a *Approver) Resolve(id string, v Verdict) bool {
	a.mu.Lock()
	req, ok := a.pending[id]
	a.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case req.ch <- v:
		return true
	default:
		return false
	}
}

func (a *Approver) Pending() []*Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*Request, 0, len(a.pending))
	for _, r := range a.pending {
		out = append(out, r)
	}
	return out
}

// apiAdapter 把 *Approver 包成 api.Approver 接口（approved/note/err 三元组）。
// 不能直接让 *Approver 满足该接口，因为它自己的 Request 方法返回更丰富的 Verdict；
// 用这个小 adapter 类型做转换，kernel/session 只认 api.Approver。
type apiAdapter struct{ a *Approver }

func (w apiAdapter) Request(ctx context.Context, job, agent, tool, args, reason string) (bool, string, error) {
	v, err := w.a.Request(ctx, job, agent, tool, args, reason)
	return v.Approve, v.Note, err
}

// AsAPI 返回可以直接赋给 session.Agent.Approver 字段（api.Approver 接口）的适配器。
func (a *Approver) AsAPI() api.Approver {
	return apiAdapter{a: a}
}
