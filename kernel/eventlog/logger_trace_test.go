package eventlog

import (
	"context"
	"testing"

	"github.com/thkx/loom/kernel/trace"
)

func TestLoggerCapturesActiveTraceAndSpan(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-traced")
	ctx, span := trace.Start(context.Background(), "test.event")
	defer span.End(nil)

	if err := l.LogStepBoundary(ctx, 1); err != nil {
		t.Fatalf("LogStepBoundary failed: %v", err)
	}
	if len(m.events) != 1 {
		t.Fatalf("expected one event, got %d", len(m.events))
	}
	got := m.events[0]
	if got.TraceID != span.TraceID || got.SpanID != span.SpanID {
		t.Fatalf("event correlation = (%q,%q), want (%q,%q)", got.TraceID, got.SpanID, span.TraceID, span.SpanID)
	}
}

func TestLoggerLeavesTraceCorrelationEmptyWithoutActiveSpan(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-untraced")
	if err := l.LogStepBoundary(context.Background(), 1); err != nil {
		t.Fatalf("LogStepBoundary failed: %v", err)
	}
	if len(m.events) != 1 || m.events[0].TraceID != "" || m.events[0].SpanID != "" {
		t.Fatalf("untraced event should remain valid with empty correlation IDs: %+v", m.events)
	}
}
