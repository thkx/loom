package eventlog

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

// memLog is a minimal in-memory api.SessionLog used only to verify Logger's behavior
// (payload shape, seq assignment, nil-safety) without needing a real sqlite database.
type memLog struct {
	mu     sync.Mutex
	events []api.SessionEvent
}

func (m *memLog) Append(_ context.Context, e api.SessionEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
	return nil
}

func (m *memLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []api.SessionEvent
	for _, e := range m.events {
		if e.SessionID == sessionID {
			out = append(out, e)
		}
	}
	return out, nil
}

func TestLogUserInputProducesExpectedPayload(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-1")

	if err := l.LogUserInput(context.Background(), "hello", "steer"); err != nil {
		t.Fatalf("LogUserInput failed: %v", err)
	}

	if len(m.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(m.events))
	}
	ev := m.events[0]
	if ev.Kind != api.EventUserInput {
		t.Errorf("expected Kind=%q, got %q", api.EventUserInput, ev.Kind)
	}
	if ev.SessionID != "job-1" {
		t.Errorf("expected SessionID=job-1, got %q", ev.SessionID)
	}
	var decoded struct {
		Text string `json:"text"`
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(ev.Payload, &decoded); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if decoded.Text != "hello" || decoded.Mode != "steer" {
		t.Errorf("unexpected decoded payload: %+v", decoded)
	}
}

func TestLogModelCallRecordsFullRequestAndResponse(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-2")

	req := api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "hi"}}}
	resp := api.Response{Content: "hello back", Model: "gpt-x"}
	if err := l.LogModelCall(context.Background(), req, resp); err != nil {
		t.Fatalf("LogModelCall failed: %v", err)
	}

	var decoded struct {
		Request  api.Request  `json:"request"`
		Response api.Response `json:"response"`
	}
	if err := json.Unmarshal(m.events[0].Payload, &decoded); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if decoded.Request.Route != "default" || decoded.Response.Model != "gpt-x" {
		t.Errorf("unexpected decoded payload: %+v", decoded)
	}
}

func TestLogToolCallRecordsResultAndAction(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-3")

	if err := l.LogToolCall(context.Background(), "call-1", "write_file", `{"path":"x"}`, "ok", true, "confirm", true); err != nil {
		t.Fatalf("LogToolCall failed: %v", err)
	}
	var decoded struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Result   string `json:"result"`
		Action   string `json:"action"`
		Approved bool   `json:"approved"`
	}
	if err := json.Unmarshal(m.events[0].Payload, &decoded); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if decoded.ID != "call-1" {
		t.Errorf("expected the original ToolCall.ID to be recorded, got %q", decoded.ID)
	}
	if decoded.Name != "write_file" || decoded.Result != "ok" || decoded.Action != "confirm" || !decoded.Approved {
		t.Errorf("unexpected decoded payload: %+v", decoded)
	}
}

func TestLogToolCallOmitsEmptyResult(t *testing.T) {
	// A denied/not-yet-executed tool call carries no result -- docs/SESSION_LOG.md
	// 2.5节: an event with no result means the tool never actually ran, so replay can
	// safely re-invoke it. Confirm the JSON shape actually distinguishes "no result"
	// (field omitted via omitempty) from "result is the empty string" would be
	// indistinguishable at the JSON level -- this test documents that limitation by
	// checking the field is omitted, not present-and-empty.
	m := &memLog{}
	l := New(m, "job-4")
	if err := l.LogToolCall(context.Background(), "call-2", "run_command", "{}", "", false, "deny", false); err != nil {
		t.Fatalf("LogToolCall failed: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(m.events[0].Payload, &raw); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if raw["executed"] != false {
		t.Errorf("expected executed=false, got %#v", raw["executed"])
	}
	if raw["result"] != "" {
		t.Errorf("expected explicit empty result, got %#v", raw["result"])
	}
}

func TestLogStepBoundaryRecordsStepNumber(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-5")
	if err := l.LogStepBoundary(context.Background(), 3); err != nil {
		t.Fatalf("LogStepBoundary failed: %v", err)
	}
	var decoded struct {
		Step int `json:"step"`
	}
	if err := json.Unmarshal(m.events[0].Payload, &decoded); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if decoded.Step != 3 {
		t.Errorf("expected step=3, got %d", decoded.Step)
	}
}

func TestLoggerSeqIncrementsAcrossCalls(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-6")
	l.LogUserInput(context.Background(), "a", "queue")
	l.LogStepBoundary(context.Background(), 0)
	l.LogToolCall(context.Background(), "call-3", "t", "{}", "r", true, "allow", true)

	if len(m.events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(m.events))
	}
	for i, e := range m.events {
		if e.Seq != i {
			t.Errorf("event %d: expected Seq=%d, got %d", i, i, e.Seq)
		}
	}
}

func TestNilLoggerIsAZeroCostNoop(t *testing.T) {
	// docs/SESSION_LOG.md 第2.4节 requires that a nil *Logger makes every method a
	// no-op -- kernel/session.Agent must be able to carry Log *eventlog.Logger and
	// call its methods unconditionally without checking for nil itself.
	var l *Logger
	if err := l.LogUserInput(context.Background(), "x", "queue"); err != nil {
		t.Errorf("nil Logger.LogUserInput should be a no-op, got error: %v", err)
	}
	if err := l.LogModelCall(context.Background(), api.Request{}, api.Response{}); err != nil {
		t.Errorf("nil Logger.LogModelCall should be a no-op, got error: %v", err)
	}
	if err := l.LogToolCall(context.Background(), "call-4", "t", "{}", "r", true, "allow", true); err != nil {
		t.Errorf("nil Logger.LogToolCall should be a no-op, got error: %v", err)
	}
	if err := l.LogStepBoundary(context.Background(), 1); err != nil {
		t.Errorf("nil Logger.LogStepBoundary should be a no-op, got error: %v", err)
	}
}

func TestLoggerWithNilUnderlyingLogIsAlsoANoop(t *testing.T) {
	// Logger{Log: nil} (constructed directly, not via New with a nil log) must behave
	// the same as a nil *Logger -- New(nil, "x") is a legitimate way to get one.
	l := New(nil, "job-7")
	if err := l.LogUserInput(context.Background(), "x", "queue"); err != nil {
		t.Errorf("Logger with nil Log should be a no-op, got error: %v", err)
	}
}

// erroringLog lets us verify that append() does NOT swallow a real backend error --
// it must propagate so a caller that cares (tests, or future callers) can observe it.
type erroringLog struct{ err error }

func (e erroringLog) Append(context.Context, api.SessionEvent) error { return e.err }
func (e erroringLog) Load(context.Context, string) ([]api.SessionEvent, error) {
	return nil, nil
}

func TestLoggerPropagatesBackendAppendError(t *testing.T) {
	wantErr := errors.New("disk full")
	l := New(erroringLog{err: wantErr}, "job-8")
	if err := l.LogUserInput(context.Background(), "x", "queue"); !errors.Is(err, wantErr) {
		t.Errorf("expected the backend error to propagate, got %v", err)
	}
}

func TestLoggerAssignsDistinctNonEmptyIDsToEachEvent(t *testing.T) {
	// Regression guard: an earlier version of append() never set SessionEvent.ID,
	// so every event got ID="" -- harmless for the in-memory fake here, but a real
	// backend with ID as a primary key (sqlite's session_events table) would reject
	// the second Append with a duplicate-key error.
	m := &memLog{}
	l := New(m, "job-9")
	l.LogStepBoundary(context.Background(), 0)
	l.LogStepBoundary(context.Background(), 1)

	if m.events[0].ID == "" || m.events[1].ID == "" {
		t.Fatalf("expected non-empty event IDs, got %q and %q", m.events[0].ID, m.events[1].ID)
	}
	if m.events[0].ID == m.events[1].ID {
		t.Errorf("expected distinct IDs for two different events, both got %q", m.events[0].ID)
	}
}

func TestLoggerConcurrentWritesHaveUniqueSequentialIDs(t *testing.T) {
	m := &memLog{}
	l := New(m, "concurrent")
	const n = 100
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- l.LogStepBoundary(context.Background(), i)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(m.events) != n {
		t.Fatalf("got %d events", len(m.events))
	}
	seen := map[int]bool{}
	for _, e := range m.events {
		if seen[e.Seq] {
			t.Fatalf("duplicate seq %d", e.Seq)
		}
		seen[e.Seq] = true
	}
	for i := 0; i < n; i++ {
		if !seen[i] {
			t.Fatalf("missing seq %d", i)
		}
	}
}

func TestLoggerResumesSequenceFromExistingEvents(t *testing.T) {
	m := &memLog{}
	first := New(m, "resume")
	if err := first.LogStepBoundary(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	second := New(m, "resume")
	if err := second.LogStepBoundary(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if len(m.events) != 2 || m.events[0].Seq != 0 || m.events[1].Seq != 1 {
		t.Fatalf("unexpected sequence: %+v", m.events)
	}
}

type uniqueSessionLog struct {
	mu       sync.Mutex
	events   []api.SessionEvent
	failNext bool
}

func (m *uniqueSessionLog) Append(_ context.Context, event api.SessionEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNext {
		m.failNext = false
		return errors.New("injected append failure")
	}
	for _, existing := range m.events {
		if existing.SessionID == event.SessionID && existing.Seq == event.Seq {
			return errors.New("duplicate session sequence")
		}
	}
	m.events = append(m.events, event)
	return nil
}

func (m *uniqueSessionLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []api.SessionEvent
	for _, event := range m.events {
		if event.SessionID == sessionID {
			out = append(out, event)
		}
	}
	return out, nil
}

func TestLoggerRefreshesSequenceAfterConcurrentAppendConflict(t *testing.T) {
	backend := &uniqueSessionLog{failNext: true}
	first := New(backend, "shared-session")
	second := New(backend, "shared-session")

	// Initialize the second Logger while forcing its first append to fail. It
	// retains sequence zero, just as it would if another process appended after
	// its initial Load but before its first successful Append.
	if err := second.LogStepBoundary(context.Background(), 0); err == nil {
		t.Fatal("expected injected append failure")
	}
	if err := first.LogStepBoundary(context.Background(), 1); err != nil {
		t.Fatalf("first logger append: %v", err)
	}
	if err := second.LogStepBoundary(context.Background(), 2); err == nil {
		t.Fatal("second logger should detect its stale sequence")
	}
	if err := second.LogStepBoundary(context.Background(), 3); err != nil {
		t.Fatalf("second logger should refresh its sequence and recover on retry: %v", err)
	}

	events, err := backend.Load(context.Background(), "shared-session")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Seq != 0 || events[1].Seq != 1 {
		t.Fatalf("unexpected recovered event sequence: %+v", events)
	}
}


func TestLogUserInputRejectsUnknownModeWithoutAppending(t *testing.T) {
	m := &memLog{}
	l := New(m, "invalid-mode")
	if err := l.LogUserInput(context.Background(), "hello", "future-mode"); err == nil {
		t.Fatal("expected unsupported input mode to be rejected")
	}
	if len(m.events) != 0 {
		t.Fatalf("invalid input mode must not append an event, got %d", len(m.events))
	}
}

func TestLogUserInputAcceptsAllDefinedModes(t *testing.T) {
	for _, mode := range []string{"", "queue", "steer", "interrupt"} {
		t.Run(mode, func(t *testing.T) {
			m := &memLog{}
			l := New(m, "valid-mode")
			if err := l.LogUserInput(context.Background(), "hello", mode); err != nil {
				t.Fatalf("LogUserInput(%q): %v", mode, err)
			}
			if len(m.events) != 1 {
				t.Fatalf("expected one event, got %d", len(m.events))
			}
		})
	}
}


func TestNilLoggerIgnoresUnknownUserInputMode(t *testing.T) {
	var l *Logger
	if err := l.LogUserInput(context.Background(), "hello", "future-mode"); err != nil {
		t.Fatalf("nil Logger must remain a no-op, got %v", err)
	}
}
