// Package eventlog 的存储适配层：把 sqlite.Store 的 AppendEvent/LoadEvents（操作
// 本文件里定义的 Row，字符串 Kind + 原始 JSON 文本）适配成 api.SessionLog（操作
// api.SessionEvent，类型化的 Kind + json.RawMessage）。
//
// 和 plugins/facts.Adapter 的做法不完全一样：facts 包定义自己的 Row（facts.Row），
// sqlite 包反过来 import facts 并直接返回 facts.Row（sqlite.Store.ListFacts 的
// 签名就是 `([]facts.Row, error)`）。这里延续的是同一个"sqlite 返回消费者包的行类型"
// 模式——Row 定义在这个包（kernel/eventlog），sqlite.Store.AppendEvent/LoadEvents
// 直接操作 eventlog.Row（sqlite import eventlog，不是反过来），所以 Backend 接口
// 现在只是形式上的解耦（kernel 不能 import plugins/store/sqlite，所以这里仍然
// 用接口而不是直接引用 *sqlite.Store 类型），不是"行类型不同需要转换"的那种适配。
package eventlog

import (
	"context"
	"encoding/json"
	"time"

	"github.com/thkx/loom/kernel/api"
)

// Row 是 session_events 表一行的原始映射：Kind 是字符串而不是 api.SessionEventKind，
// Payload 是原始 JSON 文本而不是 json.RawMessage——plugins/store/sqlite.Store 的
// AppendEvent/LoadEvents 直接操作这个类型（sqlite import eventlog，参见本文件开头
// 的包注释），不需要 eventlog 反过来认识 sqlite 的任何类型。
type Row struct {
	ID        string
	SessionID string
	TraceID   string
	SpanID    string
	Seq       int
	Kind      string
	Time      time.Time
	Payload   string
}

// Backend 是本包依赖的最小存储能力，sqlite.Store 满足这个接口。
type Backend interface {
	AppendEvent(e Row) error
	LoadEvents(sessionID string) ([]Row, error)
}

// StoreAdapter 实现 api.SessionLog，内部转发给 Backend。命名 StoreAdapter 而不是
// Adapter（facts 包里用的名字），是因为 eventlog 包里已经有一个更常用的导出类型
// 叫 Logger，避免两个意思不同的类型在同一个包里都叫"Adapter"/"Logger"造成混淆。
type StoreAdapter struct{ Backend Backend }

func (a StoreAdapter) Append(ctx context.Context, e api.SessionEvent) error {
	// e.Payload 已经是 json.RawMessage（也就是 []byte 的已序列化 JSON 文本）——
	// 直接转成字符串存进 Row.Payload，不能走 json.Marshal(e.Payload)：那样会把这段
	// []byte 当成二进制数据再包一层 JSON 字符串（base64 编码），不是我们想要的
	// "原始 JSON 文本原样存进去"。
	return a.Backend.AppendEvent(Row{
		ID: e.ID, SessionID: e.SessionID, Seq: e.Seq,
		TraceID: e.TraceID, SpanID: e.SpanID,
		Kind: string(e.Kind), Time: e.Time, Payload: string(e.Payload),
	})
}

func (a StoreAdapter) Load(ctx context.Context, sessionID string) ([]api.SessionEvent, error) {
	rows, err := a.Backend.LoadEvents(sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]api.SessionEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.SessionEvent{
			ID: r.ID, SessionID: r.SessionID, Seq: r.Seq,
			TraceID: r.TraceID, SpanID: r.SpanID,
			Kind: api.SessionEventKind(r.Kind), Time: r.Time,
			Payload: json.RawMessage(r.Payload),
		})
	}
	return out, nil
}
