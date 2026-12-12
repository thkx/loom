package trace

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

const maxJSONLSpanBytes = 64 << 10

// NoopExporter 什么都不做——没有配置可观测性后端时的默认值，追踪调用本身的开销几乎为零
// （只是分配一个 Span 结构体和生成两个随机 ID，不会有 IO）。
type NoopExporter struct{}

func (NoopExporter) Export(*Span) {}

// jsonSpan 是 Span 对外输出的 JSON 形状，字段名特意贴近 OTel 的习惯叫法
// （trace_id/span_id/parent_span_id/start_time/end_time/duration_ms），这样以后想换成
// 真正导出到 OTel Collector（比如先落盘 JSONL，再用 Collector 的 filelog receiver +
// 一个小的转换处理器读进去）时，字段名不需要大改。
type jsonSpan struct {
	TraceID      string         `json:"trace_id"`
	SpanID       string         `json:"span_id"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	Name         string         `json:"name"`
	StartTime    string         `json:"start_time"`
	EndTime      string         `json:"end_time"`
	DurationMS   float64        `json:"duration_ms"`
	Status       string         `json:"status"`
	Error        string         `json:"error,omitempty"`
	Attributes   map[string]any `json:"attributes,omitempty"`
	Truncated    bool           `json:"truncated,omitempty"`
}

// JSONLExporter 把每个结束的 span 写一行 JSON 到 w（典型用法：os.Stderr，或者一个专门的
// 追踪日志文件）。并发安全：多个 goroutine 的 span 同时结束时，写操作本身加锁，
// 不会把两行 JSON 交织在一起。单条记录最多保留 64KiB；超出时保留关联和状态字段，
// 丢弃可能很大的错误文本与属性，避免单条记录突破文件容量边界。
type JSONLExporter struct {
	W  io.Writer
	mu sync.Mutex
}

func NewJSONLExporter(w io.Writer) *JSONLExporter { return &JSONLExporter{W: w} }

func (e *JSONLExporter) Export(s *Span) {
	if e.W == nil || s == nil {
		return
	}
	js := jsonSpan{
		TraceID: s.TraceID, SpanID: s.SpanID, ParentSpanID: s.ParentSpanID, Name: s.Name,
		StartTime:  s.StartTime.Format("2006-01-02T15:04:05.000Z07:00"),
		EndTime:    s.EndTime.Format("2006-01-02T15:04:05.000Z07:00"),
		DurationMS: float64(s.Duration().Microseconds()) / 1000,
		Status:     s.Status, Error: s.Err, Attributes: s.Attributes,
	}
	b, err := json.Marshal(js)
	if err != nil {
		return // 序列化失败不应该让调用方的正常流程出错，追踪数据丢一条不是致命问题
	}
	if len(b)+1 > maxJSONLSpanBytes {
		js.Error = ""
		js.Attributes = nil
		js.Truncated = true
		b, err = json.Marshal(js)
		if err != nil || len(b)+1 > maxJSONLSpanBytes {
			return
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = fmt.Fprintln(e.W, string(b))
}
