package session

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
)

func TestExecAllBoundsParallelToolCallsAndPreservesOrder(t *testing.T) {
	const limit = 2
	started := make(chan string, 3)
	release := make(chan struct{}, 3)
	var active, maximum atomic.Int32

	agent := &Agent{MaxConcurrentTools: limit, Gate: perm.NewGate(perm.PersonalIdentity())}
	// RunHistory initializes the validator before dispatching parallel tool calls.
	agent.inputValidator()
	agent.Tools = make(map[string]*api.Tool, 3)
	calls := make([]api.ToolCall, 0, 3)
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("tool-%d", i)
		agent.Gate.RegisterOwner(name, func(string, json.RawMessage) (api.Action, string) {
			return api.Allow, ""
		})
		toolName := name
		agent.Tools[name] = &api.Tool{Name: name, Fn: func(context.Context, json.RawMessage) (string, error) {
			current := active.Add(1)
			defer active.Add(-1)
			for {
				previous := maximum.Load()
				if current <= previous || maximum.CompareAndSwap(previous, current) {
					break
				}
			}
			started <- toolName
			<-release
			return toolName, nil
		}}
		calls = append(calls, api.ToolCall{ID: name, Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: name, Arguments: "{}"}})
	}

	type outcome struct {
		messages []api.Message
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		messages, err := agent.execAll(context.Background(), nil, calls)
		done <- outcome{messages: messages, err: err}
	}()

	for i := 0; i < limit; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("tool worker did not start within the deadline")
		}
	}
	select {
	case name := <-started:
		t.Fatalf("tool %s started while the configured concurrency limit was already occupied", name)
	case <-time.After(50 * time.Millisecond):
	}

	for i := 0; i < limit; i++ {
		release <- struct{}{}
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("queued tool did not start after a worker became available")
	}
	release <- struct{}{}

	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("execAll returned an error: %v", result.err)
		}
		if len(result.messages) != len(calls) {
			t.Fatalf("got %d tool messages, want %d", len(result.messages), len(calls))
		}
		for i, message := range result.messages {
			want := fmt.Sprintf("tool-%d", i)
			if message.Content != want || message.ToolCallID != want {
				t.Fatalf("result[%d] = %+v, want tool-call %q in original order", i, message, want)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("execAll did not finish after all tool calls were released")
	}
	if got := maximum.Load(); got > limit {
		t.Fatalf("maximum active tool calls = %d, limit = %d", got, limit)
	}
}
