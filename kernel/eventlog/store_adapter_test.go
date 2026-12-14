package eventlog

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
)

// memBackend is a minimal in-memory Backend used to test StoreAdapter without a real
// sqlite database -- it operates on eventlog.Row, mirroring what sqlite.Store's real
// AppendEvent/LoadEvents would receive and return.
type memBackend struct {
	rows map[string][]Row
}

func newMemBackend() *memBackend { return &memBackend{rows: map[string][]Row{}} }

func (b *memBackend) AppendEvent(e Row) error {
	b.rows[e.SessionID] = append(b.rows[e.SessionID], e)
	return nil
}

func (b *memBackend) LoadEvents(sessionID string) ([]Row, error) {
	return b.rows[sessionID], nil
}

// Compile-time check: StoreAdapter must satisfy api.SessionLog.
var _ api.SessionLog = StoreAdapter{}

func TestStoreAdapterAppendConvertsPayloadWithoutDoubleEncoding(t *testing.T) {
	b := newMemBackend()
	a := StoreAdapter{Backend: b}

	payload := json.RawMessage(`{"text":"hi"}`)
	ev := api.SessionEvent{
		ID: "ev-1", SessionID: "job-1", Seq: 0, Kind: api.EventUserInput,
		Time: time.Now(), Payload: payload,
		TraceID: "trace-adapter", SpanID: "span-adapter",
	}
	if err := a.Append(context.Background(), ev); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	rows := b.rows["job-1"]
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	// This is the exact bug class the package comment warns about: json.Marshal'ing
	// a []byte (json.RawMessage) base64-encodes it. The stored Payload string must be
	// the raw JSON text itself, not a base64 blob.
	if rows[0].Payload != `{"text":"hi"}` {
		t.Errorf("expected raw JSON text stored verbatim, got %q", rows[0].Payload)
	}
	if rows[0].Kind != "user_input" {
		t.Errorf("expected Kind=%q, got %q", "user_input", rows[0].Kind)
	}
	if rows[0].TraceID != "trace-adapter" || rows[0].SpanID != "span-adapter" {
		t.Errorf("trace IDs were not mapped to storage row: %+v", rows[0])
	}
}

func TestStoreAdapterLoadConvertsRowsBackToSessionEvents(t *testing.T) {
	b := newMemBackend()
	b.rows["job-2"] = []Row{
		{ID: "ev-1", SessionID: "job-2", Seq: 0, Kind: "model_call", Time: time.Now(), Payload: `{"a":1}`, TraceID: "trace-load", SpanID: "span-load"},
	}
	a := StoreAdapter{Backend: b}

	got, err := a.Load(context.Background(), "job-2")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	if got[0].Kind != api.EventModelCall {
		t.Errorf("expected Kind=%q, got %q", api.EventModelCall, got[0].Kind)
	}
	if string(got[0].Payload) != `{"a":1}` {
		t.Errorf("expected Payload=%q, got %q", `{"a":1}`, string(got[0].Payload))
	}
	if got[0].TraceID != "trace-load" || got[0].SpanID != "span-load" {
		t.Errorf("trace IDs were not restored from storage row: %+v", got[0])
	}
}

func TestStoreAdapterRoundTripThroughLoggerAndBack(t *testing.T) {
	// End-to-end: Logger -> StoreAdapter -> memBackend -> StoreAdapter.Load, confirming
	// the whole chain preserves the payload shape a real sqlite-backed Logger would.
	b := newMemBackend()
	a := StoreAdapter{Backend: b}
	l := New(a, "job-3")

	if err := l.LogToolCall(context.Background(), "call-5", "read_file", `{"path":"a"}`, "contents", true, "allow", true); err != nil {
		t.Fatalf("LogToolCall failed: %v", err)
	}

	got, err := a.Load(context.Background(), "job-3")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	var decoded struct {
		Name   string `json:"name"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal(got[0].Payload, &decoded); err != nil {
		t.Fatalf("payload did not decode: %v", err)
	}
	if decoded.Name != "read_file" || decoded.Result != "contents" {
		t.Errorf("unexpected decoded payload: %+v", decoded)
	}
}
