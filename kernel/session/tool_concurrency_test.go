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
		agent.Tools[name] = &api.Tool{Name: name, ReadOnly: true, Fn: func(context.Context, json.RawMessage) (string, error) {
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

func TestExecAllSerializesToolsUnlessExplicitlyReadOnly(t *testing.T) {
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	startedSecond := make(chan struct{})
	gate := perm.NewGate(perm.PersonalIdentity())
	for _, name := range []string{"write_a", "write_b"} {
		gate.RegisterOwner(name, func(string, json.RawMessage) (api.Action, string) {
			return api.Allow, ""
		})
	}
	agent := &Agent{Gate: gate, Tools: map[string]*api.Tool{
		"write_a": {Name: "write_a", Fn: func(context.Context, json.RawMessage) (string, error) {
			close(startedFirst)
			<-releaseFirst
			return "a", nil
		}},
		"write_b": {Name: "write_b", Fn: func(context.Context, json.RawMessage) (string, error) {
			close(startedSecond)
			return "b", nil
		}},
	}}
	calls := []api.ToolCall{
		{ID: "a", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "write_a", Arguments: "{}"}},
		{ID: "b", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "write_b", Arguments: "{}"}},
	}
	done := make(chan error, 1)
	go func() {
		_, err := agent.execAll(context.Background(), nil, calls)
		done <- err
	}()
	select {
	case <-startedFirst:
	case <-time.After(time.Second):
		t.Fatal("first tool did not start")
	}
	select {
	case <-startedSecond:
		t.Fatal("second side-effecting tool started concurrently")
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseFirst)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("serialized round did not finish")
	}
	select {
	case <-startedSecond:
	default:
		t.Fatal("second tool never started")
	}
}

func TestExecAllRunsExplicitlyReadOnlyToolsConcurrently(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	gate := perm.NewGate(perm.PersonalIdentity())
	tools := make(map[string]*api.Tool)
	for _, name := range []string{"read_a", "read_b"} {
		toolName := name
		gate.RegisterOwner(toolName, func(string, json.RawMessage) (api.Action, string) {
			return api.Allow, ""
		})
		tools[toolName] = &api.Tool{Name: toolName, ReadOnly: true, Fn: func(context.Context, json.RawMessage) (string, error) {
			started <- toolName
			<-release
			return toolName, nil
		}}
	}
	agent := &Agent{Gate: gate, Tools: tools}
	calls := []api.ToolCall{
		{ID: "a", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "read_a", Arguments: "{}"}},
		{ID: "b", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "read_b", Arguments: "{}"}},
	}
	done := make(chan error, 1)
	go func() {
		_, err := agent.execAll(context.Background(), nil, calls)
		done <- err
	}()
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case name := <-started:
			seen[name] = true
		case <-time.After(time.Second):
			close(release)
			t.Fatal("read-only tools did not start concurrently")
		}
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent round did not finish")
	}
	if !seen["read_a"] || !seen["read_b"] {
		t.Fatalf("unexpected concurrent starts: %v", seen)
	}
}
