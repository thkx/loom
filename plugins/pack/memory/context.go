package memory

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/security"
)

const (
	maxMemoryResponseRunes = 16000
	maxMemoryHitRunes      = 4000
	maxMemoryContextRunes  = 2000
)

type memoryResponse struct {
	Query       string         `json:"query"`
	WorkspaceID string         `json:"workspace_id"`
	Scope       string         `json:"scope"`
	Strategy    string         `json:"strategy"`
	Results     []memoryResult `json:"results"`
	Trace       memoryTrace    `json:"trace"`
}

type memoryResult struct {
	api.MemoryHit
	PayloadTruncated bool                 `json:"payload_truncated,omitempty"`
	Context          []memoryContextEvent `json:"context,omitempty"`
}

type memoryContextEvent struct {
	EventID   string    `json:"event_id"`
	Seq       int       `json:"seq"`
	Kind      string    `json:"kind"`
	Time      time.Time `json:"time"`
	Payload   string    `json:"payload"`
	Truncated bool      `json:"truncated,omitempty"`
}

type memoryTrace struct {
	MatchedHits   int  `json:"matched_hits"`
	ReturnedHits  int  `json:"returned_hits"`
	ContextEvents int  `json:"context_events"`
	Truncated     bool `json:"truncated"`
}

// buildResponse expands each redacted retrieval hit with at most one adjacent event
// on either side. Hit payloads are search projections; adjacent SessionEvents are loaded
// from the authoritative log and redacted before inclusion. Truncation affects only this
// tool response and never mutates either source.
func (p *Pack) buildResponse(ctx context.Context, query string, hits []api.MemoryHit) (memoryResponse, error) {
	response := memoryResponse{
		Query: query, WorkspaceID: p.WorkspaceID, Scope: "workspace",
		Strategy: "sqlite_fts5_lexical",
		Results:  make([]memoryResult, 0, len(hits)),
		Trace:    memoryTrace{MatchedHits: len(hits)},
	}
	unique := make([]api.MemoryHit, 0, len(hits))
	hitKeys := make(map[string]struct{}, len(hits))
	sessionEventHitIDs := make(map[string]struct{}, len(hits))
	for _, hit := range hits {
		kind := hit.EvidenceKind
		if kind == "" {
			// Empty kind is accepted only for pre-typed SessionEvent records.
			kind = api.MemoryEvidenceSessionEvent
		}
		switch kind {
		case api.MemoryEvidenceSessionEvent:
			if hit.SourceID != "" && hit.EventID != "" && hit.SourceID != hit.EventID {
				return memoryResponse{}, fmt.Errorf("session event source identity %q does not match event ID %q",
					hit.SourceID, hit.EventID)
			}
		case api.MemoryEvidenceArtifact:
			if hit.Artifact == nil || strings.TrimSpace(hit.Artifact.WorkspaceID) == "" ||
				strings.TrimSpace(hit.Artifact.RefID) == "" {
				return memoryResponse{}, fmt.Errorf("artifact memory hit is missing authoritative provenance")
			}
			if hit.Artifact.WorkspaceID != p.WorkspaceID {
				return memoryResponse{}, fmt.Errorf("artifact memory hit belongs to workspace %q, not requested workspace %q",
					hit.Artifact.WorkspaceID, p.WorkspaceID)
			}
			wantSourceID := "artifact:" + hit.Artifact.WorkspaceID + ":" + hit.Artifact.RefID
			if hit.SourceID != wantSourceID {
				return memoryResponse{}, fmt.Errorf("artifact memory hit source identity %q does not match provenance %q",
					hit.SourceID, wantSourceID)
			}
		default:
			return memoryResponse{}, fmt.Errorf("unsupported memory evidence kind %q", kind)
		}
		sourceID := hit.SourceID
		if sourceID == "" {
			sourceID = hit.EventID
		}
		if sourceID == "" {
			unique = append(unique, hit)
			continue
		}
		// Event IDs and Artifact ref IDs belong to separate identity spaces.
		// Keep the evidence kind in the deduplication key so equal strings from
		// different sources cannot silently suppress one another.
		key := string(kind) + ":" + sourceID
		if _, exists := hitKeys[key]; exists {
			continue
		}
		hitKeys[key] = struct{}{}
		if kind == api.MemoryEvidenceSessionEvent {
			sessionEventHitIDs[sourceID] = struct{}{}
		}
		unique = append(unique, hit)
	}

	budget := maxMemoryResponseRunes
	sessionEvents := make(map[string][]api.SessionEvent)
	contextSeen := make(map[string]struct{})
	for _, hit := range unique {
		if budget <= 0 {
			response.Trace.Truncated = true
			break
		}
		result := memoryResult{MemoryHit: hit}
		result.Payload, budget, result.PayloadTruncated = takeText(security.RedactMemoryPayload(hit.Payload), maxMemoryHitRunes, budget)
		if result.PayloadTruncated {
			response.Trace.Truncated = true
		}

		// Only SessionEvent evidence has adjacent session context. Artifact evidence
		// remains a distinct source and must never be expanded as a synthetic event.
		isSessionEvent := hit.EvidenceKind == "" || hit.EvidenceKind == api.MemoryEvidenceSessionEvent
		if isSessionEvent && p.Log != nil && budget > 0 && hit.SessionID != "" {
			if strings.TrimSpace(hit.JobID) == "" || eventlog.JobIDFromSessionID(hit.SessionID) != hit.JobID {
				return memoryResponse{}, fmt.Errorf("session event %q has inconsistent job/session ownership", hit.EventID)
			}
			events, ok := sessionEvents[hit.SessionID]
			if !ok {
				var err error
				events, err = p.Log.Load(ctx, hit.SessionID)
				if err != nil {
					return memoryResponse{}, err
				}
				sessionEvents[hit.SessionID] = events
			}
			for _, event := range events {
				if event.SessionID != hit.SessionID || eventlog.JobIDFromSessionID(event.SessionID) != hit.JobID {
					return memoryResponse{}, fmt.Errorf("loaded session event %q does not belong to requested job/session", event.ID)
				}
				if event.Seq < hit.Seq-1 || event.Seq > hit.Seq+1 || event.Seq == hit.Seq {
					continue
				}
				if _, isHit := sessionEventHitIDs[event.ID]; isHit {
					continue
				}
				if _, seen := contextSeen[event.ID]; seen {
					continue
				}
				if budget <= 0 {
					response.Trace.Truncated = true
					break
				}
				payload, remaining, truncated := takeText(security.RedactMemoryPayload(string(event.Payload)), maxMemoryContextRunes, budget)
				budget = remaining
				result.Context = append(result.Context, memoryContextEvent{
					EventID: event.ID, Seq: event.Seq, Kind: string(event.Kind),
					Time: event.Time, Payload: payload, Truncated: truncated,
				})
				contextSeen[event.ID] = struct{}{}
				response.Trace.ContextEvents++
				if truncated {
					response.Trace.Truncated = true
				}
			}
		}
		response.Results = append(response.Results, result)
	}
	response.Trace.ReturnedHits = len(response.Results)
	return response, nil
}

// takeText truncates on rune boundaries so Chinese and other multibyte text stays valid UTF-8.
// It returns the remaining response budget after accounting for the actual returned text.
func takeText(value string, perItemLimit, budget int) (string, int, bool) {
	limit := perItemLimit
	if budget < limit {
		limit = budget
	}
	if limit <= 0 {
		return "", budget, len(value) > 0
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value, budget - len(runes), false
	}
	const marker = "…[truncated]"
	markerRunes := utf8.RuneCountInString(marker)
	if limit <= markerRunes {
		return string(runes[:limit]), budget - limit, true
	}
	out := string(runes[:limit-markerRunes]) + marker
	return out, budget - utf8.RuneCountInString(out), true
}
