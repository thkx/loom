// Package trace 是 Loom 的可观测性骨架：给关键路径（模型调用、工具执行、DAG 步骤）生成
// span，记录耗时、属性、成败，交给一个可插拔的 Exporter。这不是 OpenTelemetry SDK 本身——
// 这个版本故意没有引入 go.opentelemetry.io/otel 作为依赖，原因见下面"为什么不直接接 OTel"；
// 但接口形状（Start/End、Attributes、父子 span、Exporter）照着 OTel 的核心概念设计，
// 真的要接 OTel Collector 时，只需要写一个把 *trace.Span 转成 OTel SDK span 的 Exporter
// 实现，不需要改任何调用方代码（kernel/session、plugins/llm/router 等已经在用这层抽象）。
//
// 为什么不直接接 OTel：
//  1. go.opentelemetry.io/otel 这次没有被加进 go.mod——这个开发环境没有 Go 工具链，
//     没法真的跑一次 `go get` 验证模块版本能解析、`go.sum` 是对的；盲目手写一个
//     go.sum 条目，一旦哈希不对会在用户环境里直接编译失败，比"没有真正的 OTel"更糟。
//  2. 抽象层本身的价值不依赖具体后端：span/属性/父子关系这套概念无论导出到 OTel
//     Collector、还是导出到一个 JSON 文件、还是接到别的追踪系统，调用方代码都一样。
//     先把"关键路径有没有被追踪到"这个问题解决，"追踪数据最终去哪"是可以后续替换的实现细节。
//
// 使用方式：ctx, span := trace.Start(ctx, "router.Do", trace.Attr("route", route));
// defer span.End(err)。导出的属性经过敏感字段过滤和长度限制；错误只记录稳定分类，
// 不记录 err.Error()，避免 provider/tool 错误把凭证、请求内容或用户数据带入诊断文件。
package trace

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thkx/loom/kernel/security"
)

// Span 是一次操作的记录。字段都是导出的，方便 Exporter 实现读取——这个包本身不序列化
// 它们，序列化格式（JSON、OTLP 等）是 Exporter 的职责。
type Span struct {
	TraceID      string
	SpanID       string
	ParentSpanID string // 顶层 span（没有父 span）时为空字符串
	Name         string
	StartTime    time.Time
	EndTime      time.Time // End() 调用前是零值；用 EndTime.IsZero() 判断 span 是否已经结束
	Attributes   map[string]any
	Status       string // "ok" | "error"；span 结束前是空字符串
	Err          string // Status=="error" 时的安全错误分类，不包含原始错误文本

	exporter Exporter
	endOnce  sync.Once
}

// Duration 是 EndTime-StartTime；span 还没结束时返回 0。
func (s *Span) Duration() time.Duration {
	if s == nil || s.EndTime.IsZero() {
		return 0
	}
	return s.EndTime.Sub(s.StartTime)
}

// Attr 是构造属性的小helper，Start(ctx, name, trace.Attr("k", v), ...) 这样用。
type Attribute struct {
	Key   string
	Value any
}

func Attr(key string, value any) Attribute { return Attribute{Key: key, Value: value} }

// Exporter 接收已经结束的 span。实现方自己决定导出到哪——这个包默认提供一个
// JSONLExporter（见 exporter.go），真的要接 OTel Collector 时实现这个接口转发即可。
type Exporter interface {
	Export(s *Span)
}

type ctxKey struct{}

// activeSpan 透传别名，调用方不需要知道 ctx 里存的是什么类型。
func withActive(ctx context.Context, s *Span) context.Context {
	return context.WithValue(ctx, ctxKey{}, s)
}

func activeSpan(ctx context.Context) *Span {
	s, _ := ctx.Value(ctxKey{}).(*Span)
	return s
}

var (
	fallbackIDSequence atomic.Uint64
	defaultMu          sync.RWMutex
	defaultExporter    Exporter = NoopExporter{}
)

// SetDefaultExporter 设置 Start 创建的 span 结束时默认导出到哪里；为 nil 时等同于
// NoopExporter（什么都不做，追踪完全零开销，适合没有配置可观测性后端的场景）。
// 应该在进程启动时调一次（main.go 装配阶段），不是运行期热切换的接口。
func SetDefaultExporter(e Exporter) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if e == nil {
		e = NoopExporter{}
	}
	defaultExporter = e
}

func currentExporter() Exporter {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultExporter
}

// Start 开始一个 span：ctx 里已经有一个活跃 span 就作为它的子 span（同一个 TraceID，
// ParentSpanID 指向它），否则开一个新的 trace。返回的 ctx 带着新 span，往下传给子调用，
// 它们再调 Start 就会正确地挂在这个 span 下面。
func Start(ctx context.Context, name string, attrs ...Attribute) (context.Context, *Span) {
	parent := activeSpan(ctx)
	s := &Span{SpanID: newSpanID(), Name: name, StartTime: time.Now(),
		Attributes: map[string]any{}, exporter: currentExporter()}
	if parent != nil {
		s.TraceID, s.ParentSpanID = parent.TraceID, parent.SpanID
	} else {
		s.TraceID = newTraceID()
	}
	for _, a := range attrs {
		if key, value, ok := safeAttribute(a.Key, a.Value); ok {
			s.Attributes[key] = value
		}
	}
	return withActive(ctx, s), s
}

// NewTraceID returns a fresh trace identity suitable for durable Job metadata.
func NewTraceID() string { return newTraceID() }

// StartWithTraceID starts a new execution segment under an existing trace identity.
// It deliberately creates a root span (no ParentSpanID): a resumed process cannot
// truthfully claim continuity with an in-memory span that no longer exists.
// An empty ID is rejected by falling back to Start, keeping callers safe for legacy Jobs.
func StartWithTraceID(ctx context.Context, traceID, name string, attrs ...Attribute) (context.Context, *Span) {
	if traceID == "" {
		return Start(ctx, name, attrs...)
	}
	s := &Span{TraceID: traceID, SpanID: newSpanID(), Name: name, StartTime: time.Now(),
		Attributes: map[string]any{}, exporter: currentExporter()}
	for _, a := range attrs {
		if key, value, ok := safeAttribute(a.Key, a.Value); ok {
			s.Attributes[key] = value
		}
	}
	return withActive(ctx, s), s
}

// TraceID returns the active span's trace identity, or an empty string when
// the context is not currently inside a traced execution.
func TraceID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if s := activeSpan(ctx); s != nil {
		return s.TraceID
	}
	return ""
}

// SpanID returns the active span identity, or an empty string when the context
// is not currently inside a traced execution.
func SpanID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if s := activeSpan(ctx); s != nil {
		return s.SpanID
	}
	return ""
}

// SetAttr 在 span 结束前追加一个属性（比如模型调用真正用了哪个模型别名，这个信息要等
// 调用返回才知道，没法在 Start 时就给出）。
func (s *Span) SetAttr(key string, value any) {
	if s == nil {
		return
	}
	if s.Attributes == nil {
		s.Attributes = map[string]any{}
	}
	if safeKey, safeValue, ok := safeAttribute(key, value); ok {
		s.Attributes[safeKey] = safeValue
	}
}

// End 结束 span 并导出。err 为 nil 记成功，否则只记录安全错误分类。重复调用 End 只有第一次
// 生效（和 sync.Once 的"只做一次"是同一个考虑：调用方经常用 defer span.End(err)，
// 如果中途也显式调用过一次，defer 那次应该是no-op，不应该覆盖已经记录的时间/状态）。
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	s.endOnce.Do(func() {
		s.EndTime = time.Now()
		if err != nil {
			s.Status, s.Err = "error", safeErrorClass(err)
		} else {
			s.Status = "ok"
		}
		s.Attributes = sanitizeAttributes(s.Attributes)
		if s.exporter != nil {
			exportSafely(s.exporter, s)
		}
	})
}

func newTraceID() string { return randomID(16) }

func newSpanID() string { return randomID(8) }

func randomID(size int) string {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return fallbackID(size)
	}
	return hex.EncodeToString(b)
}

// fallbackID preserves identifier width and uniqueness within this process when
// the system RNG is unavailable. Span IDs use a monotonic sequence; trace IDs
// combine wall-clock nanoseconds with that sequence.
func fallbackID(size int) string {
	b := make([]byte, size)
	sequence := fallbackIDSequence.Add(1)
	if size >= 16 {
		binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint64(b[size-8:], sequence)
	} else if size >= 8 {
		binary.BigEndian.PutUint64(b[size-8:], sequence)
	} else {
		for i := size - 1; i >= 0; i-- {
			b[i] = byte(sequence)
			sequence >>= 8
		}
	}
	return hex.EncodeToString(b)
}

// exportSafely prevents exporter failures from affecting business execution.
func exportSafely(exporter Exporter, span *Span) {
	defer func() { _ = recover() }()
	exporter.Export(span)
}

const maxTraceAttributeStringBytes = 256

// safeAttribute filters payload-like fields and bounds scalar values before
// they can reach any exporter. Trace attributes are diagnostic metadata only.
func safeAttribute(key string, value any) (string, any, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", nil, false
	}
	normalized := strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "").Replace(key))
	for _, sensitive := range []string{
		"prompt", "completion", "content", "argument", "args", "result", "output",
		"message", "request", "response", "authorization", "token", "secret",
		"password", "credential", "private", "payload", "body", "input", "query", "data",
		"apikey", "accesskey", "cookie",
	} {
		if strings.Contains(normalized, sensitive) {
			return "", nil, false
		}
	}
	switch v := value.(type) {
	case string:
		v = security.RedactMemoryPayload(v)
		if len(v) > maxTraceAttributeStringBytes {
			v = v[:maxTraceAttributeStringBytes]
		}
		return key, v, true
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return key, value, true
	default:
		return "", nil, false
	}
}

// safeErrorClass records a stable class, never the arbitrary error message.
// Provider and tool errors can embed request bodies, credentials, or user data.
// SafeErrorClass returns a stable error category without exposing arbitrary error text.
// It is suitable for durable status summaries and diagnostic projections.
func SafeErrorClass(err error) string {
	if err == nil {
		return "none"
	}
	return safeErrorClass(err)
}

func safeErrorClass(err error) string {
	leaves := make([]string, 0, 1)
	collectErrorClasses(err, 0, &leaves)
	if len(leaves) == 0 {
		return "error:unknown"
	}
	sort.Strings(leaves)
	unique := leaves[:0]
	for _, class := range leaves {
		if len(unique) == 0 || unique[len(unique)-1] != class {
			unique = append(unique, class)
		}
	}
	if len(unique) == 1 {
		return unique[0]
	}
	return "error:joined[" + strings.Join(unique, ",") + "]"
}

// collectErrorClasses walks standard Go error wrapping and joining contracts.
// It records only leaf types / known sentinel classes, never Error() text.
// The depth bound also prevents pathological custom errors from recursing forever.
func collectErrorClasses(err error, depth int, classes *[]string) {
	if err == nil {
		return
	}
	if depth >= 32 {
		*classes = append(*classes, "error:unwrap_depth_exceeded")
		return
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		if len(children) == 0 {
			*classes = append(*classes, classifyLeafError(err))
			return
		}
		for _, child := range children {
			collectErrorClasses(child, depth+1, classes)
		}
		return
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		child := wrapped.Unwrap()
		if child != nil {
			collectErrorClasses(child, depth+1, classes)
			return
		}
	}
	*classes = append(*classes, classifyLeafError(err))
}

func classifyLeafError(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	default:
		return "error:" + reflect.TypeOf(err).String()
	}
}

func sanitizeAttributes(attributes map[string]any) map[string]any {
	if len(attributes) == 0 {
		return nil
	}
	safe := make(map[string]any, len(attributes))
	for key, value := range attributes {
		if safeKey, safeValue, ok := safeAttribute(key, value); ok {
			safe[safeKey] = safeValue
		}
	}
	return safe
}
