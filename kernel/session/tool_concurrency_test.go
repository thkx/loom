package session

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/perm"
)

func concurrencyToolCall(id, name string) api.ToolCall {
	return api.ToolCall{
		ID: id, Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: name, Arguments: `{}`},
	}
}

func concurrencyAllowGate(names ...string) *perm.Gate {
	gate := perm.NewGate(perm.PersonalIdentity())
	for _, name := range names {
		gate.RegisterOwner(name, func(string, json.RawMessage) (api.Action, string) {
			return api.Allow, ""
		})
	}
	return gate
}

func TestExecAllSerializesAllowedToolsThatAreNotReadOnly(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	defer func() {
		select {
		case <-releaseFirst:
		default:
			close(releaseFirst)
		}
	}()
	secondStarted := make(chan struct{})

	agent := &Agent{
		Gate: concurrencyAllowGate("write_a", "write_b"),
		Tools: map[string]*api.Tool{
			"write_a": {
				Name: "write_a", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					close(firstStarted)
					<-releaseFirst
					return "a", nil
				},
			},
			"write_b": {
				Name: "write_b", Declared: true, DefaultAction: api.Allow,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					close(secondStarted)
					return "b", nil
				},
			},
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := agent.execAll(context.Background(), nil, []api.ToolCall{
			concurrencyToolCall("a", "write_a"), concurrencyToolCall("b", "write_b"),
		})
		done <- err
	}()

	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first side-effecting tool did not start")
	}
	select {
	case <-secondStarted:
		t.Fatal("second side-effecting tool started before the first completed")
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseFirst)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("execAll failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("serialized tool round did not finish")
	}
	select {
	case <-secondStarted:
	default:
		t.Fatal("second side-effecting tool never started")
	}
}

func TestExecAllRunsExplicitlyReadOnlyToolsConcurrently(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})

	agent := &Agent{
		Gate: concurrencyAllowGate("read_a", "read_b"),
		Tools: map[string]*api.Tool{
			"read_a": {
				Name: "read_a", Declared: true, DefaultAction: api.Allow, ReadOnly: true,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					started <- "a"
					<-release
					return "a", nil
				},
			},
			"read_b": {
				Name: "read_b", Declared: true, DefaultAction: api.Allow, ReadOnly: true,
				Fn: func(context.Context, json.RawMessage) (string, error) {
					started <- "b"
					<-release
					return "b", nil
				},
			},
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := agent.execAll(context.Background(), nil, []api.ToolCall{
			concurrencyToolCall("a", "read_a"), concurrencyToolCall("b", "read_b"),
		})
		done <- err
	}()

	seen := map[string]bool{}
	for range 2 {
		select {
		case name := <-started:
			seen[name] = true
		case <-time.After(time.Second):
			close(release)
			t.Fatal("explicitly read-only tools did not start concurrently")
		}
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("execAll failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent read-only tool round did not finish")
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("unexpected concurrently started tools: %+v", seen)
	}
}
