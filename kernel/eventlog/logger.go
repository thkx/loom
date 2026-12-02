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
	"time"

	"github.com/thkx/loom/kernel/api"
)

// Logger 包一个 api.SessionLog 实现。SessionID 是构造时就确定的（一个 Logger 实例
// 对应一个会话），调用方不需要每次调用都重复传——这和 kernel/session.Session 一个会话
// 一个 ID 的设计一致。为 nil（*Logger 为 nil 或字段未赋值）时每个方法都是零开销跳过，
// 这是 docs/SESSION_LOG.md 第2.4节对 kernel/session.Agent.Log 字段的要求。
type Logger struct {
	Log       api.SessionLog
	SessionID string

	// seq 是下一条要写入事件的序号，从 0 开始递增。只在同一个 Logger 实例内使用，
	// 不需要跨进程/跨实例同步——一个会话在同一时刻只应该有一个 Logger 实例在写
	// （DAG 的每个步骤有自己的子会话、自己的 Logger，互不共享）。
	seq int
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

// nextSeq 返回并递增序号；只在持有 Logger 的那个 goroutine 里调用（一个会话一个
// Logger 实例，不跨 goroutine 共享），所以不需要加锁——如果以后出现"同一个会话的
// 事件要从多个 goroutine 并发写"的需求，要在这里补 sync.Mutex，而不是假装不存在。
func (l *Logger) nextSeq() int {
	s := l.seq
	l.seq++
	return s
}

// newEventID 生成一个事件的唯一 ID（session_events 表的主键）。不复用
// kernel/session.NewID——那会 import kernel/session，形成包注释里说明过的循环
// import。实现上和它一样简单（随机字节转十六进制），不需要密码学强度，只需要
// 在同一个会话里实际不重复。
func newEventID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// append 是四个 LogXxx 方法共用的最后一步：组装 SessionEvent 并调用底层 Append。
// kind/payload 由各自的 LogXxx 方法负责生成；err 不做特殊处理（直接原样返回）——
// 日志写入失败目前不应该让调用方的主流程失败（见 LogXxx 方法的调用方 kernel/session
// 的使用方式：忽略返回的 error，日志是辅助能力，不是会话能正常运行的前提条件），
// 但 append 本身仍然诚实地把错误返回给调用方，让需要关心的调用方（比如单元测试）
// 能检查到。
func (l *Logger) append(ctx context.Context, kind api.SessionEventKind, payload any) error {
	if l == nil || l.Log == nil {
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return l.Log.Append(ctx, api.SessionEvent{
		SessionID: l.SessionID,
		Seq:       l.nextSeq(),
		ID:        newEventID(),
		Kind:      kind,
		Time:      time.Now(),
		Payload:   json.RawMessage(b),
	})
}

// LogUserInput 记一条用户/上游输入事件。mode 是字符串而不是 session.InputMode
// （见包注释：避免循环 import），调用方传 "queue"/"steer"/"interrupt" 这几个值，
// 和 kernel/session.InputMode 的三个取值对应，但这个包本身不认识 session 包的类型。
func (l *Logger) LogUserInput(ctx context.Context, text, mode string) error {
	return l.append(ctx, api.EventUserInput, struct {
		Text string `json:"text"`
		Mode string `json:"mode"`
	}{Text: text, Mode: mode})
}

// LogModelCall 记一次模型请求+响应。记录完整的 Request/Response（包括工具定义列表），
// 不是只记对话文本——docs/SESSION_LOG.md 2.1节：回放时要知道当时模型能看到哪些工具。
func (l *Logger) LogModelCall(ctx context.Context, req api.Request, resp api.Response) error {
	return l.append(ctx, api.EventModelCall, struct {
		Request  api.Request  `json:"request"`
		Response api.Response `json:"response"`
	}{Request: req, Response: resp})
}

// LogToolCall 记一次工具调用的完整结果，包括被拒绝/被审批的情况——result 为空字符串
// 且 action 不是 "allow" 时，表示这次调用在真正执行工具 Fn 之前就被挡掉了（权限网关
// 拒绝、Hook 拦截、审批未通过），这是第2.5节"重放时判断能不能安全重新调用"的关键信息：
// 没有 result 的 tool_call 事件说明工具本身没有真正跑过，重放/resume 时重新调用它
// 不会产生第二次副作用；有 result 的必须用这条记录的结果，不能重新调用。
// id 是原始 api.ToolCall.ID——重放时要靠它重建 api.Message.ToolCallID，让回放出来的
// "assistant 发起调用"和"tool 返回结果"两条消息能对上号（模型 API 本身靠这个字段
// 配对，缺了它回放出来的历史在格式上就是错的，不只是信息不全）。
func (l *Logger) LogToolCall(ctx context.Context, id, name, args, result, action string, approved bool) error {
	return l.append(ctx, api.EventToolCall, struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Args     string `json:"args"`
		Result   string `json:"result,omitempty"`
		Action   string `json:"action"`
		Approved bool   `json:"approved"`
	}{ID: id, Name: name, Args: args, Result: result, Action: action, Approved: approved})
}

// LogStepBoundary 记一个 ReAct 循环的步数边界，纯粹的标记，不影响重放逻辑，
// 只用来在回放 UI 里分段显示。
func (l *Logger) LogStepBoundary(ctx context.Context, step int) error {
	return l.append(ctx, api.EventStepBoundary, struct {
		Step int `json:"step"`
	}{Step: step})
}
