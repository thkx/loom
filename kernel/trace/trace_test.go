package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartCreatesNewTraceWithoutParent(t *testing.T) {
	_, s := Start(context.Background(), "op")
	if s.TraceID == "" || s.SpanID == "" {
		t.Fatalf("expected non-empty trace/span IDs, got %+v", s)
	}
	if s.ParentSpanID != "" {
		t.Errorf("expected no parent span at the root, got %q", s.ParentSpanID)
	}
}

func TestStartChildSpanSharesTraceID(t *testing.T) {
	ctx, parent := Start(context.Background(), "parent-op")
	_, child := Start(ctx, "child-op")
	if child.TraceID != parent.TraceID {
		t.Errorf("expected child to share TraceID with parent, got %q vs %q", child.TraceID, parent.TraceID)
	}
	if child.ParentSpanID != parent.SpanID {
		t.Errorf("expected child.ParentSpanID to equal parent.SpanID, got %q vs %q", child.ParentSpanID, parent.SpanID)
	}
	if child.SpanID == parent.SpanID {
		t.Error("expected child and parent to have distinct span IDs")
	}
}

func TestStartWithAttributes(t *testing.T) {
	_, s := Start(context.Background(), "op", Attr("route", "default"), Attr("step", 3))
	if s.Attributes["route"] != "default" || s.Attributes["step"] != 3 {
		t.Errorf("unexpected attributes: %+v", s.Attributes)
	}
}

func TestSetAttrAfterStart(t *testing.T) {
	_, s := Start(context.Background(), "op")
	s.SetAttr("model", "gpt-4o")
	if s.Attributes["model"] != "gpt-4o" {
		t.Errorf("expected SetAttr to add the attribute, got %+v", s.Attributes)
	}
}

func TestEndRecordsSuccess(t *testing.T) {
	_, s := Start(context.Background(), "op")
	s.End(nil)
	if s.Status != "ok" {
		t.Errorf("expected status 'ok', got %q", s.Status)
	}
	if s.EndTime.IsZero() {
		t.Error("expected EndTime to be set after End")
	}
	if s.Duration() <= 0 {
		t.Error("expected a positive duration after End")
	}
}

func TestEndRecordsError(t *testing.T) {
	_, s := Start(context.Background(), "op")
	s.End(errors.New("boom"))
	if s.Status != "error" || !strings.HasPrefix(s.Err, "error:") || strings.Contains(s.Err, "boom") {
		t.Errorf("expected safe error class, got status=%q err=%q", s.Status, s.Err)
	}
}

func TestEndIsIdempotent(t *testing.T) {
	_, s := Start(context.Background(), "op")
	s.End(errors.New("first"))
	firstEnd := s.EndTime
	s.End(errors.New("second")) // should be a no-op
	if s.Err != "error:*errors.errorString" {
		t.Errorf("expected the first End() call's safe error class to win, got err=%q", s.Err)
	}
	if !s.EndTime.Equal(firstEnd) {
		t.Error("expected EndTime to not change on a second End() call")
	}
}

func TestEndOnNilSpanDoesNotPanic(t *testing.T) {
	var s *Span
	s.End(nil) // must not panic
}

func TestNoopExporterDoesNothing(t *testing.T) {
	SetDefaultExporter(NoopExporter{})
	_, s := Start(context.Background(), "op")
	s.End(nil) // should not panic or block, nothing to assert beyond "it returns"
}

func TestJSONLExporterWritesOneLinePerSpan(t *testing.T) {
	var buf bytes.Buffer
	SetDefaultExporter(NewJSONLExporter(&buf))
	defer SetDefaultExporter(NoopExporter{}) // restore default for other tests

	_, s := Start(context.Background(), "my-op", Attr("k", "v"))
	s.End(nil)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly 1 line written, got %d: %q", len(lines), buf.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &parsed); err != nil {
		t.Fatalf("expected valid JSON, got error: %v (line: %q)", err, lines[0])
	}
	if parsed["name"] != "my-op" || parsed["status"] != "ok" {
		t.Errorf("unexpected parsed span: %+v", parsed)
	}
	attrs, ok := parsed["attributes"].(map[string]any)
	if !ok || attrs["k"] != "v" {
		t.Errorf("expected attributes to round-trip through JSON, got %+v", parsed["attributes"])
	}
}

func TestJSONLExporterRecordsErrorAndDuration(t *testing.T) {
	var buf bytes.Buffer
	SetDefaultExporter(NewJSONLExporter(&buf))
	defer SetDefaultExporter(NoopExporter{})

	_, s := Start(context.Background(), "failing-op")
	s.End(errors.New("something broke"))

	var parsed map[string]any
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("expected valid JSON, got error: %v", err)
	}
	if parsed["status"] != "error" || parsed["error"] == "something broke" || !strings.HasPrefix(parsed["error"].(string), "error:") {
		t.Errorf("expected safe error class, got %+v", parsed)
	}
	if _, ok := parsed["duration_ms"].(float64); !ok {
		t.Errorf("expected duration_ms to be a number, got %+v", parsed["duration_ms"])
	}
}

func TestSetDefaultExporterNilFallsBackToNoop(t *testing.T) {
	SetDefaultExporter(nil)
	defer SetDefaultExporter(NoopExporter{})
	_, s := Start(context.Background(), "op")
	s.End(nil) // must not panic even though we passed nil to SetDefaultExporter
}

func TestJSONLExporterBoundsLargeSpanAttributes(t *testing.T) {
	var buf bytes.Buffer
	exporter := NewJSONLExporter(&buf)
	_, span := Start(context.Background(), "large-span")
	// Exercise the exporter's record-size guard with many individually safe,
	// bounded scalar attributes. A single payload attribute is intentionally
	// rejected by the privacy filter before it can reach the exporter.
	for i := 0; i < 300; i++ {
		span.Attributes[fmt.Sprintf("safe_%03d", i)] = strings.Repeat("x", maxTraceAttributeStringBytes)
	}
	span.End(nil)
	exporter.Export(span)

	line := strings.TrimSpace(buf.String())
	if len(line)+1 > maxJSONLSpanBytes {
		t.Fatalf("JSONL record size = %d, exceeds %d-byte limit", len(line)+1, maxJSONLSpanBytes)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(line), &parsed); err != nil {
		t.Fatalf("decode bounded span: %v", err)
	}
	if parsed["truncated"] != true {
		t.Fatalf("expected truncated marker, got %+v", parsed)
	}
	if _, ok := parsed["attributes"]; ok {
		t.Fatalf("oversized attributes should be omitted: %+v", parsed)
	}
	if parsed["trace_id"] == "" || parsed["span_id"] == "" || parsed["status"] != "ok" {
		t.Fatalf("bounded record lost correlation/status fields: %+v", parsed)
	}
}

func TestStartWithTraceIDCreatesNewRootSegment(t *testing.T) {
	const traceID = "stable-trace-id"
	ctx, resumed := StartWithTraceID(context.Background(), traceID, "job.resume")
	if resumed.TraceID != traceID {
		t.Fatalf("TraceID = %q, want %q", resumed.TraceID, traceID)
	}
	if resumed.ParentSpanID != "" {
		t.Fatalf("resumed segment must be a new root span, got parent %q", resumed.ParentSpanID)
	}
	if resumed.SpanID == "" {
		t.Fatal("resumed segment has no SpanID")
	}
	_, child := Start(ctx, "child")
	if child.TraceID != traceID {
		t.Fatalf("child TraceID = %q, want %q", child.TraceID, traceID)
	}
	if child.ParentSpanID != resumed.SpanID {
		t.Fatalf("child parent = %q, want resumed span %q", child.ParentSpanID, resumed.SpanID)
	}
}

func TestSpanIDReturnsActiveIdentity(t *testing.T) {
	ctx, span := Start(context.Background(), "span-id")
	if got := SpanID(ctx); got != span.SpanID {
		t.Fatalf("SpanID(ctx) = %q, want %q", got, span.SpanID)
	}
	if got := SpanID(context.Background()); got != "" {
		t.Fatalf("SpanID on untraced context = %q, want empty", got)
	}
	if got := SpanID(nil); got != "" {
		t.Fatalf("SpanID on nil context = %q, want empty", got)
	}
}

func TestTraceIDReturnsActiveIdentity(t *testing.T) {
	const traceID = "stable-trace-id"
	ctx, _ := StartWithTraceID(context.Background(), traceID, "job.resume")
	if got := TraceID(ctx); got != traceID {
		t.Fatalf("TraceID(ctx) = %q, want %q", got, traceID)
	}
	if got := TraceID(context.Background()); got != "" {
		t.Fatalf("TraceID on untraced context = %q, want empty", got)
	}
}

func TestStartWithEmptyTraceIDFallsBackToNewTrace(t *testing.T) {
	_, span := StartWithTraceID(context.Background(), "", "legacy.resume")
	if span.TraceID == "" {
		t.Fatal("legacy resume should receive a generated TraceID")
	}
	if span.ParentSpanID != "" {
		t.Fatalf("legacy resume root unexpectedly has parent %q", span.ParentSpanID)
	}
}

type panickingExporter struct{}

func (panickingExporter) Export(*Span) { panic("exporter failure") }

func TestEndIsolatesExporterPanic(t *testing.T) {
	span := &Span{StartTime: time.Now(), exporter: panickingExporter{}}
	span.End(nil)
	if span.EndTime.IsZero() || span.Status != "ok" {
		t.Fatalf("exporter panic changed finalized span state: %+v", span)
	}
	// The first End remains authoritative even when export fails.
	span.End(errors.New("second call"))
	if span.Status != "ok" {
		t.Fatalf("second End changed status after exporter panic: %q", span.Status)
	}
}

type countingExporter struct {
	calls atomic.Int32
}

func (e *countingExporter) Export(*Span) {
	e.calls.Add(1)
}

func TestEndIsConcurrentSafeAndExportsOnce(t *testing.T) {
	exporter := &countingExporter{}
	span := &Span{StartTime: time.Now(), exporter: exporter}
	const callers = 64
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			span.End(nil)
		}()
	}
	wg.Wait()
	if got := exporter.calls.Load(); got != 1 {
		t.Fatalf("export calls = %d, want exactly 1", got)
	}
	if span.EndTime.IsZero() || span.Status != "ok" {
		t.Fatalf("span was not finalized: %+v", span)
	}
}

func TestFallbackIDsRemainUniqueAndStandardWidth(t *testing.T) {
	for _, size := range []int{8, 16} {
		first := fallbackID(size)
		second := fallbackID(size)
		if len(first) != size*2 || len(second) != size*2 {
			t.Fatalf("fallback ID width = %d/%d, want %d hex chars", len(first), len(second), size*2)
		}
		if first == second {
			t.Fatalf("fallback IDs collided for %d-byte identifiers: %q", size, first)
		}
	}
}

func TestTraceAndSpanIDsUseStandardWidths(t *testing.T) {
	ctx, root := Start(context.Background(), "root")
	if len(root.TraceID) != 32 {
		t.Fatalf("TraceID width = %d hex chars, want 32", len(root.TraceID))
	}
	if len(root.SpanID) != 16 {
		t.Fatalf("SpanID width = %d hex chars, want 16", len(root.SpanID))
	}
	_, child := Start(ctx, "child")
	if len(child.TraceID) != 32 || len(child.SpanID) != 16 {
		t.Fatalf("child IDs have non-standard widths: trace=%d span=%d", len(child.TraceID), len(child.SpanID))
	}
	if got := len(NewTraceID()); got != 32 {
		t.Fatalf("NewTraceID width = %d hex chars, want 32", got)
	}
}

func TestTraceFiltersSensitiveAttributesAndRedactsSecretValues(t *testing.T) {
	_, span := Start(context.Background(), "safe-attrs",
		Attr("prompt", "private user prompt"),
		Attr("tool_arguments", "{\"password\":\"hidden\"}"),
		Attr("api_key", "provider-key-must-not-export"),
		Attr("access-key", "access-key-must-not-export"),
		Attr("cookie", "session-cookie-must-not-export"),
		Attr("route", "Bearer abcdefghijklmnopqrstuvwxyz"),
		Attr("model", "model-safe"),
	)
	if _, ok := span.Attributes["prompt"]; ok {
		t.Fatal("prompt attribute must be dropped")
	}
	if _, ok := span.Attributes["tool_arguments"]; ok {
		t.Fatal("tool arguments attribute must be dropped")
	}
	for _, key := range []string{"api_key", "access-key", "cookie"} {
		if _, ok := span.Attributes[key]; ok {
			t.Fatalf("%s attribute must be dropped", key)
		}
	}
	if got := span.Attributes["route"]; got != "[REDACTED]" {
		t.Fatalf("route = %#v, want redacted", got)
	}
	if got := span.Attributes["model"]; got != "model-safe" {
		t.Fatalf("safe model = %#v", got)
	}
	span.SetAttr("completion", "private model output")
	if _, ok := span.Attributes["completion"]; ok {
		t.Fatal("completion attribute must be dropped")
	}
}

func TestStartWithTraceIDAlsoFiltersSensitiveAttributes(t *testing.T) {
	_, span := StartWithTraceID(context.Background(), "stable-trace", "resume",
		Attr("request", "private request"), Attr("resumed", true))
	if _, ok := span.Attributes["request"]; ok {
		t.Fatal("request must be dropped on resumed spans")
	}
	if span.Attributes["resumed"] != true {
		t.Fatalf("safe resumed attribute missing: %+v", span.Attributes)
	}
}

func TestTraceErrorStoresClassificationNotRawMessage(t *testing.T) {
	_, span := Start(context.Background(), "sensitive-error")
	span.End(errors.New("request failed with Bearer abcdefghijklmnopqrstuvwxyz and private user data"))
	if strings.Contains(span.Err, "Bearer") || strings.Contains(span.Err, "private user data") {
		t.Fatalf("raw error leaked: %q", span.Err)
	}
	if !strings.HasPrefix(span.Err, "error:") {
		t.Fatalf("expected error class, got %q", span.Err)
	}
}

func TestTraceClassifiesContextErrors(t *testing.T) {
	_, canceled := Start(context.Background(), "canceled")
	canceled.End(context.Canceled)
	if canceled.Err != "context_canceled" {
		t.Fatalf("canceled class = %q", canceled.Err)
	}
	_, deadline := Start(context.Background(), "deadline")
	deadline.End(context.DeadlineExceeded)
	if deadline.Err != "deadline_exceeded" {
		t.Fatalf("deadline class = %q", deadline.Err)
	}
}

func TestTraceAttributeValuesAreBoundedAndScalarOnly(t *testing.T) {
	_, span := Start(context.Background(), "bounded-attrs",
		Attr("route", strings.Repeat("r", maxTraceAttributeStringBytes+40)),
		Attr("details", map[string]string{"private": "value"}))
	if got := span.Attributes["route"]; got != strings.Repeat("r", maxTraceAttributeStringBytes) {
		t.Fatalf("route not bounded: %#v", got)
	}
	if _, ok := span.Attributes["details"]; ok {
		t.Fatal("structured values must not enter trace attributes")
	}
}

func TestEndSanitizesDirectAttributeMapMutations(t *testing.T) {
	_, span := Start(context.Background(), "direct-mutation")
	span.Attributes["prompt"] = "private prompt"
	span.Attributes["credential"] = "secret"
	span.Attributes["route"] = "Bearer abcdefghijklmnopqrstuvwxyz"
	span.Attributes["safe_flag"] = true
	span.End(nil)
	if _, ok := span.Attributes["prompt"]; ok {
		t.Fatal("direct prompt mutation must be removed")
	}
	if _, ok := span.Attributes["credential"]; ok {
		t.Fatal("direct credential mutation must be removed")
	}
	if got := span.Attributes["route"]; got != "[REDACTED]" {
		t.Fatalf("direct secret = %#v, want redacted", got)
	}
	if span.Attributes["safe_flag"] != true {
		t.Fatalf("safe scalar lost: %+v", span.Attributes)
	}
}

func TestSafeErrorClassUnwrapsWrappedErrorsWithoutLeakingMessages(t *testing.T) {
	const secret = "provider-body-secret-marker"
	err := fmt.Errorf("request failed: %w", fmt.Errorf("private detail %s: %w", secret, errors.New("root cause")))
	got := SafeErrorClass(err)
	if got != "error:*errors.errorString" {
		t.Fatalf("SafeErrorClass(wrapped error) = %q, want underlying leaf type", got)
	}
	if strings.Contains(got, secret) || strings.Contains(got, "private detail") || strings.Contains(got, "request failed") {
		t.Fatalf("safe error class leaked message content: %q", got)
	}
}

func TestSafeErrorClassPreservesWrappedSentinelCategories(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "wrapped cancellation", err: fmt.Errorf("worker: %w", context.Canceled), want: "context_canceled"},
		{name: "wrapped deadline", err: fmt.Errorf("provider: %w", context.DeadlineExceeded), want: "deadline_exceeded"},
		{name: "wrapped permission", err: fmt.Errorf("open file: %w", os.ErrPermission), want: "permission_denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SafeErrorClass(tt.err); got != tt.want {
				t.Fatalf("SafeErrorClass() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSafeErrorClassSummarizesJoinedErrorsDeterministically(t *testing.T) {
	const secret = "joined-provider-secret"
	err := errors.Join(
		fmt.Errorf("provider response %s: %w", secret, errors.New("provider failure")),
		fmt.Errorf("worker: %w", context.DeadlineExceeded),
	)
	got := SafeErrorClass(err)
	want := "error:joined[deadline_exceeded,error:*errors.errorString]"
	if got != want {
		t.Fatalf("SafeErrorClass(joined error) = %q, want %q", got, want)
	}
	if strings.Contains(got, secret) || strings.Contains(got, "provider response") {
		t.Fatalf("joined error class leaked message content: %q", got)
	}
}

