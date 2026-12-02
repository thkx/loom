package mcp

import "testing"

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
