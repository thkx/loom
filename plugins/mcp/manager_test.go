package mcp

import (
	"context"
	"sync"
	"testing"
)

func TestToolNameAndSplitRoundTrip(t *testing.T) {
	cases := []struct{ server, tool string }{
		{"fs", "read_file"},
		{"git", "commit"},
		{"my_server", "tool_with_underscores"},
	}
	for _, c := range cases {
		full := ToolName(c.server, c.tool)
		server, tool, ok := splitToolName(full)
		if !ok {
			t.Fatalf("splitToolName(%q) returned ok=false", full)
		}
		if server != c.server || tool != c.tool {
			t.Errorf("round trip mismatch for %+v: got server=%q tool=%q", c, server, tool)
		}
	}
}

func TestSplitToolNameRejectsNameWithoutSeparator(t *testing.T) {
	if _, _, ok := splitToolName("no_separator_here"); ok {
		t.Error("expected a name without '__' to fail splitting")
	}
}

func TestSplitToolNameUsesFirstSeparator(t *testing.T) {
	// A tool name that itself contains "__" should still split at the first occurrence,
	// attributing everything after it to the tool name (server names aren't expected to
	// contain "__", but tool names might via their own naming conventions).
	server, tool, ok := splitToolName("srv__sub__tool")
	if !ok {
		t.Fatal("expected split to succeed")
	}
	if server != "srv" || tool != "sub__tool" {
		t.Errorf("expected server=srv tool=sub__tool, got server=%q tool=%q", server, tool)
	}
}

func TestManagerServersSortedAndEmpty(t *testing.T) {
	m := NewManager()
	if got := m.Servers(); len(got) != 0 {
		t.Errorf("expected no servers initially, got %v", got)
	}
}

func TestManagerCallUnknownToolName(t *testing.T) {
	m := NewManager()
	if _, err := m.Call(nil, "not-a-valid-name", nil, 0); err == nil {
		t.Error("expected an error for a tool name without the server__tool format")
	}
}

func TestManagerCallUnconnectedServer(t *testing.T) {
	m := NewManager()
	if _, err := m.Call(nil, "fs__read_file", nil, 0); err == nil {
		t.Error("expected an error when the referenced server is not connected")
	}
}

func TestServerConfigIsHTTP(t *testing.T) {
	stdio := ServerConfig{Name: "fs", Command: "npx"}
	if stdio.isHTTP() {
		t.Error("expected a config with only Command set to not be HTTP")
	}
	http := ServerConfig{Name: "remote", URL: "https://example.com/mcp"}
	if !http.isHTTP() {
		t.Error("expected a config with URL set to be HTTP")
	}
}


type managerTestTransport struct {
	closed bool
}

func (t *managerTestTransport) call(context.Context, string, any) (*rpcMessage, error) {
	return nil, nil
}
func (t *managerTestTransport) notify(context.Context, string, any) error { return nil }
func (t *managerTestTransport) setNotify(func(*rpcMessage))               {}
func (t *managerTestTransport) close() error {
	t.closed = true
	return nil
}

func TestManagerRejectsDuplicateServerNameAndClosesNewConnection(t *testing.T) {
	m := NewManager()
	originalTransport := &managerTestTransport{}
	original := &Client{t: originalTransport, name: "same"}
	if err := m.register("same", original, []rawTool{{Name: "original"}}); err != nil {
		t.Fatalf("register original client: %v", err)
	}

	duplicateTransport := &managerTestTransport{}
	duplicate := &Client{t: duplicateTransport, name: "same"}
	if err := m.register("same", duplicate, []rawTool{{Name: "duplicate"}}); err == nil {
		t.Fatal("expected duplicate server name to be rejected")
	}
	if duplicateTransport.closed != true {
		t.Fatal("rejected duplicate transport was not closed")
	}
	if originalTransport.closed {
		t.Fatal("existing live connection was unexpectedly closed")
	}
	got, ok := m.Client("same")
	if !ok || got != original {
		t.Fatal("duplicate connection replaced the existing client")
	}
	tools := m.Tools()
	if len(tools) != 1 || tools[0].Tool != "original" {
		t.Fatalf("duplicate connection replaced exposed tools: %+v", tools)
	}
}


func TestManagerConcurrentDuplicateRegistrationHasSingleWinner(t *testing.T) {
	m := NewManager()
	clients := []*Client{
		{t: &managerTestTransport{}, name: "shared"},
		{t: &managerTestTransport{}, name: "shared"},
	}
	var wg sync.WaitGroup
	results := make(chan error, len(clients))
	for _, client := range clients {
		wg.Add(1)
		go func(client *Client) {
			defer wg.Done()
			results <- m.register("shared", client, []rawTool{{Name: client.name}})
		}(client)
	}
	wg.Wait()
	close(results)

	successes, failures := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			failures++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("registration outcomes = success:%d failure:%d, want one each", successes, failures)
	}
	got, ok := m.Client("shared")
	if !ok || got == nil {
		t.Fatal("exactly one client should remain registered")
	}
	closed := 0
	for _, client := range clients {
		if client.t.(*managerTestTransport).closed {
			closed++
			if got == client {
				t.Fatal("registered client was closed")
			}
		}
	}
	if closed != 1 {
		t.Fatalf("closed duplicate connections = %d, want 1", closed)
	}
}
