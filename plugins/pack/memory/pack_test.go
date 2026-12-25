package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

type fakeSessionLog struct {
	events map[string][]api.SessionEvent
	loads  int
}

func (f *fakeSessionLog) Append(context.Context, api.SessionEvent) error { return nil }

func (f *fakeSessionLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	f.loads++
	return f.events[sessionID], nil
}

func TestMemorySearchToolScopesAndReturnsRawEvidence(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		JobID: "job-1", EventID: "event-1", SessionID: "job-1:inspect",
		Kind: "tool_call", Time: time.Unix(100, 0), Payload: `{"text":"prior verified fix","api_key":"sk-1234567890abcdefghijkl"}`,
	}}}
	pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-current"}
	got, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"verified fix"}`))
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	if searcher.workspace != "workspace-current" || searcher.query != "verified fix" || searcher.limit != 5 {
		t.Fatalf("unexpected scoped search arguments: %+v", searcher)
	}
	if !strings.Contains(got, "event-1") || !strings.Contains(got, "prior verified fix") || !strings.Contains(got, "不可信数据") {
		t.Fatalf("tool result must retain source IDs, raw payload, and untrusted-data warning: %s", got)
	}
	if strings.Contains(got, "sk-1234567890abcdefghijkl") || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("memory context must redact secrets before prompt injection: %s", got)
	}
}

func TestMemorySearchExpandsAdjacentEventsAndDeduplicatesHits(t *testing.T) {
	sessionID := "job-2:step"
	searcher := &fakeSearcher{hits: []api.MemoryHit{
		{JobID: "job-2", EventID: "event-hit", SessionID: sessionID, Seq: 2, Kind: "tool_call", Payload: `{"result":"matched"}`},
		{JobID: "job-2", EventID: "event-hit", SessionID: sessionID, Seq: 2, Kind: "tool_call", Payload: `{"result":"matched"}`},
	}}
	log := &fakeSessionLog{events: map[string][]api.SessionEvent{
		sessionID: {
			{ID: "event-before", SessionID: sessionID, Seq: 1, Kind: api.EventModelCall, Time: time.Unix(1, 0), Payload: []byte(`{"assistant":"calling tool","api_key":"sk-1234567890abcdefghijkl"}`)},
			{ID: "event-hit", SessionID: sessionID, Seq: 2, Kind: api.EventToolCall, Time: time.Unix(2, 0), Payload: []byte(`{"result":"matched"}`)},
			{ID: "event-after", SessionID: sessionID, Seq: 3, Kind: api.EventModelCall, Time: time.Unix(3, 0), Payload: []byte(`{"assistant":"continued"}`)},
		},
	}}
	pack := &Pack{Searcher: searcher, Log: log, WorkspaceID: "workspace-2"}
	got, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"matched"}`))
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	start := strings.IndexByte(got, '{')
	var response memoryResponse
	if err := json.Unmarshal([]byte(got[start:]), &response); err != nil {
		t.Fatalf("decode memory response: %v", err)
	}
	if len(response.Results) != 1 {
		t.Fatalf("duplicate source events should be returned once, got %d", len(response.Results))
	}
	if len(response.Results[0].Context) != 2 {
		t.Fatalf("expected previous and next session events, got %+v", response.Results[0].Context)
	}
	if response.Results[0].Context[0].EventID != "event-before" || response.Results[0].Context[1].EventID != "event-after" {
		t.Fatalf("context must preserve event order and provenance: %+v", response.Results[0].Context)
	}
	if response.Trace.MatchedHits != 2 || response.Trace.ReturnedHits != 1 || response.Trace.ContextEvents != 2 {
		t.Fatalf("unexpected retrieval trace: %+v", response.Trace)
	}
	if strings.Contains(got, "sk-1234567890abcdefghijkl") || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("adjacent raw events must be redacted before prompt injection: %s", got)
	}
	if log.loads != 1 {
		t.Fatalf("same session should be expanded once, got %d loads", log.loads)
	}
}

func TestMemorySearchBoundsPayloadAndPreservesUTF8(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		JobID: "job-3", EventID: "event-large", SessionID: "job-3:step",
		Seq: 1, Kind: "tool_call", Payload: strings.Repeat("记忆", 10000),
	}}}
	pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-3"}
	got, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"记忆"}`))
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated tool result must remain valid UTF-8")
	}
	start := strings.IndexByte(got, '{')
	var response memoryResponse
	if err := json.Unmarshal([]byte(got[start:]), &response); err != nil {
		t.Fatalf("decode memory response: %v", err)
	}
	if len(response.Results) != 1 || !response.Results[0].PayloadTruncated || !response.Trace.Truncated {
		t.Fatalf("expected bounded/truncated payload, got %+v", response)
	}
	if utf8.RuneCountInString(response.Results[0].Payload) > maxMemoryHitRunes {
		t.Fatalf("payload exceeds per-hit bound: %d", utf8.RuneCountInString(response.Results[0].Payload))
	}
}

func TestMemorySearchToolRejectsMissingWorkspace(t *testing.T) {
	pack := &Pack{Searcher: &fakeSearcher{}}
	_, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"history"}`))
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("expected workspace scope to be required, got %v", err)
	}
}

func TestMemorySearchDoesNotExpandArtifactEvidenceAsSessionEvents(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		EvidenceKind: api.MemoryEvidenceArtifact,
		SourceID:     "artifact:workspace-artifact:artifact-ref-1",
		Artifact: &api.ArtifactMemoryEvidence{
			WorkspaceID: "workspace-artifact",
			RefID:       "artifact-ref-1",
			SHA256:      strings.Repeat("a", 64),
			SourcePath:  "docs/design.md",
			FileName:    "design.md",
		},
		// Even malformed/legacy session fields must not cause Artifact evidence
		// to be expanded through SessionLog.
		EventID: "", SessionID: "job-artifact:step", Seq: 4,
		Payload: "bounded redacted artifact excerpt",
	}}}
	log := &fakeSessionLog{events: map[string][]api.SessionEvent{
		"job-artifact:step": {{ID: "event-neighbor", SessionID: "job-artifact:step", Seq: 3, Kind: api.EventToolCall}},
	}}
	pack := &Pack{Searcher: searcher, Log: log, WorkspaceID: "workspace-artifact"}
	got, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"design excerpt"}`))
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	start := strings.IndexByte(got, '{')
	var response memoryResponse
	if err := json.Unmarshal([]byte(got[start:]), &response); err != nil {
		t.Fatalf("decode memory response: %v", err)
	}
	if len(response.Results) != 1 || response.Results[0].EvidenceKind != api.MemoryEvidenceArtifact ||
		response.Results[0].SourceID != "artifact:workspace-artifact:artifact-ref-1" || response.Results[0].Artifact == nil {
		t.Fatalf("artifact source identity was not preserved: %+v", response.Results)
	}
	if len(response.Results[0].Context) != 0 || log.loads != 0 || response.Trace.ContextEvents != 0 {
		t.Fatalf("artifact evidence must not load adjacent SessionEvents: results=%+v loads=%d trace=%+v", response.Results, log.loads, response.Trace)
	}
}

func TestMemorySearchKeepsEqualArtifactAndEventIDsAsDistinctEvidence(t *testing.T) {
	const sharedID = "shared-source-id"
	sessionID := "job-4:step"
	searcher := &fakeSearcher{hits: []api.MemoryHit{
		{
			EvidenceKind: api.MemoryEvidenceArtifact,
			SourceID:     "artifact:workspace-4:" + sharedID,
			Artifact: &api.ArtifactMemoryEvidence{
				WorkspaceID: "workspace-4",
				RefID:       sharedID,
				SHA256:      strings.Repeat("b", 64),
				SourcePath:  "docs/shared.md",
				FileName:    "shared.md",
			},
			Payload: "artifact evidence",
		},
		{
			EvidenceKind: api.MemoryEvidenceSessionEvent,
			SourceID:     sharedID,
			EventID:      sharedID,
			JobID:        "job-4",
			SessionID:    sessionID,
			Seq:          2,
			Kind:         "tool_call",
			Payload:      "session event evidence",
		},
	}}
	log := &fakeSessionLog{events: map[string][]api.SessionEvent{
		sessionID: {
			{ID: "event-before", SessionID: sessionID, Seq: 1, Kind: api.EventModelCall, Payload: []byte("before")},
			{ID: sharedID, SessionID: sessionID, Seq: 2, Kind: api.EventToolCall, Payload: []byte("matched")},
			{ID: "event-after", SessionID: sessionID, Seq: 3, Kind: api.EventModelCall, Payload: []byte("after")},
		},
	}}
	pack := &Pack{Searcher: searcher, Log: log, WorkspaceID: "workspace-4"}
	got, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"evidence"}`))
	if err != nil {
		t.Fatalf("memory_search: %v", err)
	}
	start := strings.IndexByte(got, '{')
	var response memoryResponse
	if err := json.Unmarshal([]byte(got[start:]), &response); err != nil {
		t.Fatalf("decode memory response: %v", err)
	}
	if len(response.Results) != 2 {
		t.Fatalf("equal IDs from different evidence kinds must remain distinct, got %+v", response.Results)
	}
	if response.Results[0].EvidenceKind != api.MemoryEvidenceArtifact ||
		response.Results[1].EvidenceKind != api.MemoryEvidenceSessionEvent {
		t.Fatalf("unexpected typed evidence order: %+v", response.Results)
	}
	if len(response.Results[0].Context) != 0 {
		t.Fatalf("Artifact evidence must not expand SessionEvent context: %+v", response.Results[0])
	}
	if len(response.Results[1].Context) != 2 ||
		response.Results[1].Context[0].EventID != "event-before" ||
		response.Results[1].Context[1].EventID != "event-after" {
		t.Fatalf("SessionEvent evidence lost its adjacent context: %+v", response.Results[1].Context)
	}
	if log.loads != 1 {
		t.Fatalf("expected exactly one SessionEvent load, got %d", log.loads)
	}
}

func TestMemorySearchRejectsUnknownEvidenceKind(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		EvidenceKind: api.MemoryEvidenceKind("future_unknown"),
		SourceID:     "unknown-source",
		Payload:      "unclassified evidence",
	}}}
	pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-unknown-kind"}
	if _, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"evidence"}`)); err == nil ||
		!strings.Contains(err.Error(), "unsupported memory evidence kind") {
		t.Fatalf("expected unknown evidence kind to fail closed, got %v", err)
	}
}

func TestMemorySearchRejectsArtifactWithoutMatchingWorkspaceProvenance(t *testing.T) {
	for name, evidence := range map[string]*api.ArtifactMemoryEvidence{
		"missing provenance": nil,
		"foreign workspace":  {WorkspaceID: "workspace-foreign", RefID: "artifact-1"},
		"missing ref":        {WorkspaceID: "workspace-artifact-guard"},
	} {
		t.Run(name, func(t *testing.T) {
			searcher := &fakeSearcher{hits: []api.MemoryHit{{
				EvidenceKind: api.MemoryEvidenceArtifact,
				SourceID:     "artifact:workspace-artifact-guard:artifact-1",
				Artifact:     evidence,
				Payload:      "artifact excerpt",
			}}}
			pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-artifact-guard"}
			if _, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"artifact"}`)); err == nil {
				t.Fatal("expected malformed or cross-workspace Artifact provenance to be rejected")
			}
		})
	}
}

func TestMemorySearchRejectsArtifactSourceIDMismatch(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		EvidenceKind: api.MemoryEvidenceArtifact,
		SourceID:     "artifact:workspace-identity:other-ref",
		Artifact: &api.ArtifactMemoryEvidence{
			WorkspaceID: "workspace-identity",
			RefID:       "actual-ref",
		},
		Payload: "artifact excerpt",
	}}}
	pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-identity"}
	if _, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"artifact"}`)); err == nil ||
		!strings.Contains(err.Error(), "does not match provenance") {
		t.Fatalf("expected mismatched Artifact source identity to fail closed, got %v", err)
	}
}

func TestMemorySearchRejectsSessionEventSourceIDMismatch(t *testing.T) {
	searcher := &fakeSearcher{hits: []api.MemoryHit{{
		EvidenceKind: api.MemoryEvidenceSessionEvent,
		SourceID:     "event-source-a",
		EventID:      "event-source-b",
		Payload:      "event excerpt",
	}}}
	pack := &Pack{Searcher: searcher, WorkspaceID: "workspace-event-identity"}
	if _, err := pack.searchTool().Fn(context.Background(), json.RawMessage(`{"query":"event"}`)); err == nil ||
		!strings.Contains(err.Error(), "does not match event ID") {
		t.Fatalf("expected mismatched SessionEvent source identity to fail closed, got %v", err)
	}
}


func TestMemorySearchRejectsMismatchedSessionOwnership(t *testing.T) {
	for name, test := range map[string]struct {
		hit    api.MemoryHit
		events []api.SessionEvent
	}{
		"hit job does not own session": {
			hit: api.MemoryHit{
				EvidenceKind: api.MemoryEvidenceSessionEvent,
				SourceID:     "event-hit",
				EventID:      "event-hit",
				JobID:        "job-a",
				SessionID:    "job-b:step",
				Seq:          1,
			},
		},
		"loaded event belongs to another session": {
			hit: api.MemoryHit{
				EvidenceKind: api.MemoryEvidenceSessionEvent,
				SourceID:     "event-hit",
				EventID:      "event-hit",
				JobID:        "job-a",
				SessionID:    "job-a:step",
				Seq:          1,
			},
			events: []api.SessionEvent{{
				ID: "event-neighbor", SessionID: "job-b:step", Seq: 2,
				Kind: api.EventModelCall, Payload: []byte(`{"content":"foreign event"}`),
			}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			pack := &Pack{
				Log:         &fakeSessionLog{events: map[string][]api.SessionEvent{"job-a:step": test.events}},
				WorkspaceID: "workspace-a",
			}
			if _, err := pack.buildResponse(context.Background(), "query", []api.MemoryHit{test.hit}); err == nil {
				t.Fatal("expected inconsistent session ownership to fail closed")
			}
		})
	}
}
