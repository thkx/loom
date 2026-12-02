package api

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// memSessionLog is a minimal in-memory SessionLog used only to prove the interface
// is satisfiable and that SessionEvent round-trips through JSON cleanly (Payload is
// json.RawMessage, so a malformed Kind-specific shape would still "compile" but silently
// produce garbage on decode -- this test catches that class of mistake early).
type memSessionLog struct {
	mu     sync.Mutex
	events map[string][]SessionEvent
}

func newMemSessionLog() *memSessionLog {
	return &memSessionLog{events: map[string][]SessionEvent{}}
}

func (l *memSessionLog) Append(_ context.Context, e SessionEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events[e.SessionID] = append(l.events[e.SessionID], e)
	return nil
}

func (l *memSessionLog) Load(_ context.Context, sessionID string) ([]SessionEvent, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Return a copy, not the live slice -- a real backend (e.g. sqlite) would never
	// hand back internal storage by reference, and tests should not rely on that either.
	out := make([]SessionEvent, len(l.events[sessionID]))
	copy(out, l.events[sessionID])
	return out, nil
}

// Compile-time check: *memSessionLog must satisfy SessionLog.
var _ SessionLog = (*memSessionLog)(nil)

func TestSessionLogAppendAndLoadRoundTrip(t *testing.T) {
	log := newMemSessionLog()
	ctx := context.Background()

	payload, _ := json.Marshal(map[string]string{"text": "hello", "mode": "queue"})
	ev := SessionEvent{
		ID:        "ev-1",
		SessionID: "job-1",
		Seq:       0,
		Kind:      EventUserInput,
		Time:      time.Now(),
		Payload:   payload,
	}
	if err := log.Append(ctx, ev); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	got, err := log.Load(ctx, "job-1")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	if got[0].Kind != EventUserInput {
		t.Errorf("expected Kind=%q, got %q", EventUserInput, got[0].Kind)
	}

	var decoded struct {
		Text string `json:"text"`
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(got[0].Payload, &decoded); err != nil {
		t.Fatalf("Payload did not decode as expected user_input shape: %v", err)
	}
	if decoded.Text != "hello" || decoded.Mode != "queue" {
		t.Errorf("unexpected decoded payload: %+v", decoded)
	}
}

func TestSessionLogLoadOnUnknownSessionReturnsEmptyNotError(t *testing.T) {
	log := newMemSessionLog()
	got, err := log.Load(context.Background(), "never-appended-to")
	if err != nil {
		t.Fatalf("expected no error for an unknown session, got %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected zero events for an unknown session, got %d", len(got))
	}
}

func TestSessionLogPreservesSeqOrderAcrossMultipleAppends(t *testing.T) {
	log := newMemSessionLog()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		ev := SessionEvent{ID: "ev", SessionID: "job-2", Seq: i, Kind: EventStepBoundary,
			Time: time.Now(), Payload: json.RawMessage(`{}`)}
		if err := log.Append(ctx, ev); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}

	got, err := log.Load(ctx, "job-2")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 events, got %d", len(got))
	}
	for i, e := range got {
		if e.Seq != i {
			t.Errorf("event %d: expected Seq=%d, got %d (append order must be preserved)", i, i, e.Seq)
		}
	}
}

func TestSessionLogDifferentSessionsAreIsolated(t *testing.T) {
	log := newMemSessionLog()
	ctx := context.Background()

	log.Append(ctx, SessionEvent{SessionID: "job-a", Seq: 0, Kind: EventUserInput, Payload: json.RawMessage(`{}`)})
	log.Append(ctx, SessionEvent{SessionID: "job-b", Seq: 0, Kind: EventUserInput, Payload: json.RawMessage(`{}`)})
	log.Append(ctx, SessionEvent{SessionID: "job-b", Seq: 1, Kind: EventModelCall, Payload: json.RawMessage(`{}`)})

	a, _ := log.Load(ctx, "job-a")
	b, _ := log.Load(ctx, "job-b")
	if len(a) != 1 {
		t.Errorf("expected job-a to have 1 event, got %d", len(a))
	}
	if len(b) != 2 {
		t.Errorf("expected job-b to have 2 events, got %d", len(b))
	}
}

func TestAnomalySignalCarriesKindSessionAndEvidence(t *testing.T) {
	sig := AnomalySignal{
		Kind:        AnomalyConsecutiveToolFailure,
		SessionID:   "job-1:a",
		Description: "工具 write_file 连续失败 3 次",
		Evidence:    map[string]any{"tool": "write_file", "count": 3},
	}
	if sig.Kind != AnomalyConsecutiveToolFailure || sig.SessionID != "job-1:a" {
		t.Errorf("unexpected signal fields: %+v", sig)
	}
	if sig.Evidence["tool"] != "write_file" || sig.Evidence["count"] != 3 {
		t.Errorf("unexpected evidence: %+v", sig.Evidence)
	}
}

func TestAnomalyKindConstantsAreDistinct(t *testing.T) {
	kinds := []AnomalyKind{AnomalyConsecutiveToolFailure, AnomalyTokenSpike, AnomalySlowStep}
	seen := map[AnomalyKind]bool{}
	for _, k := range kinds {
		if seen[k] {
			t.Errorf("duplicate AnomalyKind value: %q", k)
		}
		seen[k] = true
		if k == "" {
			t.Error("AnomalyKind constant must not be the empty string")
		}
	}
}

func TestSessionEventKindConstantsAreDistinct(t *testing.T) {
	kinds := []SessionEventKind{EventUserInput, EventModelCall, EventToolCall, EventStepBoundary}
	seen := map[SessionEventKind]bool{}
	for _, k := range kinds {
		if seen[k] {
			t.Errorf("duplicate SessionEventKind value: %q", k)
		}
		seen[k] = true
		if k == "" {
			t.Error("SessionEventKind constant must not be the empty string")
		}
	}
}
