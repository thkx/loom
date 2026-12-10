package api

import (
	"context"
	"testing"
)

func TestToolCallIDContext(t *testing.T) {
	ctx := context.Background()
	if got := ToolCallIDFrom(ctx); got != "" {
		t.Fatalf("ToolCallIDFrom(empty) = %q, want empty", got)
	}
	ctx = WithToolCallID(ctx, "call-123")
	if got := ToolCallIDFrom(ctx); got != "call-123" {
		t.Fatalf("ToolCallIDFrom() = %q, want %q", got, "call-123")
	}
	if got := JobIDFrom(ctx); got != "" {
		t.Fatalf("ToolCallID context unexpectedly changed JobIDFrom(): %q", got)
	}
	ctx = WithJobID(ctx, "job-456")
	if got := ToolCallIDFrom(ctx); got != "call-123" {
		t.Fatalf("WithJobID unexpectedly changed ToolCallIDFrom(): %q", got)
	}
}
