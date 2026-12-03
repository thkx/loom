package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
)

type fakeSearcher struct {
	workspace string
	query     string
	limit     int
	hits      []api.MemoryHit
}

func (f *fakeSearcher) Search(_ context.Context, workspace, query string, limit int) ([]api.MemoryHit, error) {
	f.workspace, f.query, f.limit = workspace, query, limit
	return f.hits, nil
}

func TestMemorySearchToolScopesAndReturnsRawEvidence(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		JobID: "job-1", EventID: "event-1", SessionID: "job-1:inspect",
		Kind: "tool_call", Time: time.Unix(100, 0), Payload: `{"text":"prior verified fix"}`,
	}}}
	pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-current"}
	tool := pack.searchTool()
	got, err := tool.Fn(context.Background(), json.RawMessage(`{"query":"verified fix"}`))
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	if searcher.workspace != "workspace-current" || searcher.query != "verified fix" || searcher.limit != 5 {
		t.Fatalf("unexpected scoped search arguments: %+v", searcher)
	}
	if !strings.Contains(got, "event-1") || !strings.Contains(got, "prior verified fix") || !strings.Contains(got, "不可信数据") {
		t.Fatalf("tool result must retain source IDs, raw payload, and untrusted-data warning: %s", got)
	}
}

func TestMemorySearchToolRejectsMissingWorkspace(t *testing.T) {
	pack := &Pack{Searcher: &fakeSearcher{}}
	_, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"history"}`))
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("expected workspace scope to be required, got %v", err)
	}
}
