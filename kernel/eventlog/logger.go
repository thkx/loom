// Package eventlog 包装 api.SessionLog，提供贴近调用方场景的便捷方法
// （docs/SESSION_LOG.md 第2.3节）：调用方（kernel/session）只管"发生了什么"，
// 不用自己拼 Payload 的 JSON 形状。
//
// 这个包不 import kernel/session——如果 kernel/session.Agent 持有一个
// *eventlog.Logger 字段（第④步会这么做），而 eventlog 又 import kernel/session，
// 会形成 session → eventlog → session 的循环 import。所以这里凡是需要"输入模式"
// 这类原本定义在 kernel/session 里的概念，都收窄成字符串参数，调用方（session 包）
// 自己把 session.InputMode 转成字符串再传进来。
package eventlog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/trace"
)

// Logger 包一个 api.SessionLog 实现。SessionID 是构造时就确定的（一个 Logger 实例
// 对应一个会话），调用方不需要每次调用都重复传——这和 kernel/session.Session 一个会话
// 一个 ID 的设计一致。为 nil（*Logger 为 nil 或字段未赋值）时每个方法都是零开销跳过，
// 这是 docs/SESSION_LOG.md 第2.4节对 kernel/session.Agent.Log 字段的要求。
type Logger struct {
	Log       api.SessionLog
	SessionID string

	mu          sync.Mutex
	initialized bool
	seq         int
}

// LoadEvents 读出这个 Logger 绑定会话的全部历史事件，按 Seq 升序（委托给底层
// api.SessionLog.Load）。为 nil（*Logger 为 nil 或 Log 字段未设置）时返回空切片、
// 不报错——和其它 LogXxx 方法一样的"零开销跳过"行为，调用方（dag.Executor.runOne
// 的 resume 重放逻辑）不需要先判断 Logger 是否可用。
func (l *Logger) LoadEvents(ctx context.Context) ([]api.SessionEvent, error) {
	if l == nil || l.Log == nil {
		return nil, nil
	}
	return l.Log.Load(ctx, l.SessionID)
}

// New 创建一个绑定到某个 SessionID 的 Logger。log 为 nil 时返回的 *Logger 的所有方法
// 都是空操作（见下面每个方法的 nil 检查），调用方不需要在调用前自己判断"要不要记日志"。
func New(log api.SessionLog, sessionID string) *Logger {
	return &Logger{Log: log, SessionID: sessionID}
}

var eventIDFallbackSequence atomic.Uint64

// newEventID 生成事件 ID。随机源不可用时使用进程内单调序列兜底，
// 避免所有事件退化为相同的全零 ID 并触发持久化主键冲突。
func newEventID() string {
	return newEventIDFrom(rand.Reader)
}

func newEventIDFrom(reader io.Reader) string {
	b := make([]byte, 8)
	if _, err := io.ReadFull(reader, b); err != nil {
		return fmt.Sprintf("fallback-%x-%x", time.Now().UnixNano(), eventIDFallbackSequence.Add(1))
	}
	return hex.EncodeToString(b)
}

// append 是四个 LogXxx 方法共用的最后一步：组装 SessionEvent 并调用底层 Append。
// kind/payload 由各自的 LogXxx 方法负责生成；err 不做特殊处理（直接原样返回）——
// 日志写入失败会原样返回给调用方；当前 kernel/session.Agent 会将关键事件日志写入失败
// 作为本次运行错误处理，避免在无法可靠记录执行状态时继续运行。
func (l *Logger) append(ctx context.Context, kind api.SessionEventKind, payload any) error {
	if l == nil || l.Log == nil {
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.initialized {
		events, err := l.Log.Load(ctx, l.SessionID)
		if err != nil {
			return fmt.Errorf("load session event sequence: %w", err)
		}
		for _, event := range events {
			if event.Seq >= l.seq {
				l.seq = event.Seq + 1
			}
		}
		l.initialized = true
	}

	event := api.SessionEvent{
		SessionID: l.SessionID,
		Seq:       l.seq,
		ID:        newEventID(),
		TraceID:   trace.TraceID(ctx),
		SpanID:    trace.SpanID(ctx),
		Kind:      kind,
		Time:      time.Now(),
		Payload:   json.RawMessage(b),
	}
	if err := l.Log.Append(ctx, event); err != nil {
		// Another Logger instance may have appended to this same SessionID after
		// our initial sequence load. Refresh before returning so a caller that
		// handles a uniqueness conflict can retry without this Logger remaining
		// permanently stuck on a stale sequence number.
		events, loadErr := l.Log.Load(ctx, l.SessionID)
		if loadErr != nil {
			return fmt.Errorf("append session event: %w (also failed to refresh sequence: %v)", err, loadErr)
		}
		for _, persisted := range events {
			if persisted.Seq >= l.seq {
				l.seq = persisted.Seq + 1
			}
		}
		return err
	}
	l.seq++
	return nil
}

// LogUserInput 记一条用户/上游输入事件。mode 是字符串而不是 session.InputMode
// （见包注释：避免循环 import），调用方传 "queue"/"steer"/"interrupt" 这几个值，
// 和 kernel/session.InputMode 的三个取值对应，但这个包本身不认识 session 包的类型。
func (l *Logger) LogUserInput(ctx context.Context, text, mode string) error {
	if l == nil || l.Log == nil {
		return nil
	}
	// Empty mode remains accepted for legacy callers; Replay also accepts it for
	// historical events. New non-empty values must be one of the defined modes so
	// invalid input cannot be durably appended and only discovered during Resume.
	switch mode {
	case "", "queue", "steer", "interrupt":
	default:
		return fmt.Errorf("unsupported user input mode %q", mode)
	}
	return l.append(ctx, api.EventUserInput, struct {
		Text string `json:"text"`
		Mode string `json:"mode"`
	}{Text: text, Mode: mode})
}

// LogModelCall 记一次模型请求+响应。记录完整的 Request/Response（包括工具定义列表），
// 不是只记对话文本——docs/SESSION_LOG.md 2.1节：回放时要知道当时模型能看到哪些工具。
func (l *Logger) LogModelCall(ctx context.Context, req api.Request, resp api.Response) error {
	return l.LogModelCallWithAcceptance(ctx, req, resp, true)
}

// LogModelCallWithAcceptance records whether the execution loop accepted the
// provider response after checking cancellation. Older events omit this field
// and remain accepted for backward compatibility.
func (l *Logger) LogModelCallWithAcceptance(ctx context.Context, req api.Request, resp api.Response, accepted bool) error {
	return l.LogModelCallWithAcceptanceAndPurpose(ctx, req, resp, accepted, "")
}

// LogModelCallWithAcceptanceAndPurpose records an accepted model exchange and
// optionally labels non-conversational calls. Classifier calls belong in the
// durable event stream for accounting/observability, but must not become
// conversational replay boundaries.
func (l *Logger) LogModelCallWithAcceptanceAndPurpose(ctx context.Context, req api.Request, resp api.Response, accepted bool, purpose string) error {
	return l.append(ctx, api.EventModelCall, struct {
		Request        api.Request  `json:"request"`
		Response       api.Response `json:"response"`
		Accepted       bool         `json:"accepted"`
		ToolsAvailable bool         `json:"tools_available"`
		Purpose        string       `json:"purpose,omitempty"`
	}{Request: req, Response: resp, Accepted: accepted, ToolsAvailable: len(req.Tools) > 0, Purpose: purpose})
}

// LogToolCall 明确记录工具函数是否实际执行；兼容旧调用方，executed=true 也视为已返回。
func (l *Logger) LogToolCall(ctx context.Context, id, name, args, result string, executed bool, action string, approved bool) error {
	return l.LogToolCallOutcome(ctx, id, name, args, result, executed, executed, action, approved)
}

// LogToolCallOutcome distinguishes entering the tool function from returning from it.
// A panic or tool error after a side effect may have begun leaves completed=false and must be reconciled.
func (l *Logger) LogToolCallOutcome(ctx context.Context, id, name, args, result string, executed, completed bool, action string, approved bool) error {
	return l.append(ctx, api.EventToolCall, struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Args      string `json:"args"`
		Result    string `json:"result"`
		Executed  bool   `json:"executed"`
		Completed bool   `json:"completed"`
		Action    string `json:"action"`
		Approved  bool   `json:"approved"`
	}{
		ID: id, Name: name, Args: args, Result: result,
		Executed: executed, Completed: completed, Action: action, Approved: approved,
	})
}

// LogToolAttemptStarted 在调用外部工具函数之前持久化执行意图。
// 如果进程随后中断且没有对应的 EventToolCall，恢复必须将结果视为未知，不能自动重试。
func (l *Logger) LogToolAttemptStarted(ctx context.Context, id, name, args string, idempotent, irreversible bool) error {
	return l.append(ctx, api.EventToolAttemptStarted, struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Args         string `json:"args"`
		Idempotent   bool   `json:"idempotent"`
		Irreversible bool   `json:"irreversible"`
	}{ID: id, Name: name, Args: args, Idempotent: idempotent, Irreversible: irreversible})
}

// LogStepBoundary 记一个 ReAct 循环的步数边界，纯粹的标记，不影响重放逻辑，
// 只用来在回放 UI 里分段显示。
func (l *Logger) LogStepBoundary(ctx context.Context, step int) error {
	return l.append(ctx, api.EventStepBoundary, struct {
		Step int `json:"step"`
	}{Step: step})
}
