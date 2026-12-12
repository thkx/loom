package session

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestInvokeToolConvertsPanicToError(t *testing.T) {
	fn := func(context.Context, json.RawMessage) (string, error) {
		panic("simulated plugin panic")
	}

	_, err := invokeTool(fn, context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("expected a tool panic to become an error")
	}
	if !strings.Contains(err.Error(), "simulated plugin panic") {
		t.Fatalf("panic error = %q, want panic value", err)
	}
}

func TestInvokeToolPreservesNormalResult(t *testing.T) {
	fn := func(context.Context, json.RawMessage) (string, error) {
		return "completed", nil
	}

	got, err := invokeTool(fn, context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("invokeTool returned error: %v", err)
	}
	if got != "completed" {
		t.Fatalf("invokeTool result = %q, want completed", got)
	}
}
