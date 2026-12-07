package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestAppendEventAndLoadEventsRoundTrip(t *testing.T) {
	st := newTestStore(t)

	ev := eventlog.Row{
		ID: "ev-1", SessionID: "job-1", Seq: 0, Kind: "user_input",
		Time: time.Now(), Payload: `{"text":"hello"}`,
	}
	if err := st.AppendEvent(ev); err != nil {
		t.Fatalf("AppendEvent failed: %v", err)
	}

	got, err := st.LoadEvents("job-1")
	if err != nil {
		t.Fatalf("LoadEvents failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	if got[0].Kind != "user_input" || got[0].Payload != `{"text":"hello"}` {
		t.Errorf("unexpected row: %+v", got[0])
	}

	var rawRowID, projectionRowID int64
	if err := st.DB.QueryRow(`SELECT e.rowid, p.rowid
		FROM session_events e
		JOIN session_event_search_projection p ON p.event_id=e.id
		WHERE e.id=?`, ev.ID).Scan(&rawRowID, &projectionRowID); err != nil {
		t.Fatalf("load raw/projection row IDs: %v", err)
	}
	if rawRowID != projectionRowID {
		t.Fatalf("projection rowid mismatch: raw=%d projection=%d", rawRowID, projectionRowID)
	}
}

func TestLoadEventsOrdersBySeqNotInsertOrder(t *testing.T) {
	st := newTestStore(t)

	// Insert out of seq order on purpose -- LoadEvents must still return them sorted
	// by seq, not by insertion/row order (docs/SESSION_LOG.md: replay depends on seq,
	// not timestamp precision).
	rows := []eventlog.Row{
		{ID: "ev-c", SessionID: "job-2", Seq: 2, Kind: "step_boundary", Time: time.Now(), Payload: "{}"},
		{ID: "ev-a", SessionID: "job-2", Seq: 0, Kind: "user_input", Time: time.Now(), Payload: "{}"},
		{ID: "ev-b", SessionID: "job-2", Seq: 1, Kind: "model_call", Time: time.Now(), Payload: "{}"},
	}
	for _, r := range rows {
		if err := st.AppendEvent(r); err != nil {
			t.Fatalf("AppendEvent(%s) failed: %v", r.ID, err)
		}
	}

	got, err := st.LoadEvents("job-2")
	if err != nil {
		t.Fatalf("LoadEvents failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 events, got %d", len(got))
	}
	wantOrder := []string{"ev-a", "ev-b", "ev-c"}
	for i, id := range wantOrder {
		if got[i].ID != id {
			t.Errorf("position %d: expected ID=%q, got %q", i, id, got[i].ID)
		}
	}
}

func TestLoadEventsForUnknownSessionReturnsEmptyNotError(t *testing.T) {
	st := newTestStore(t)
	got, err := st.LoadEvents("session-that-does-not-exist")
	if err != nil {
		t.Fatalf("expected no error for an unknown session, got %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected zero events, got %d", len(got))
	}
}


func TestAppendEventRejectsDuplicateSessionSequence(t *testing.T) {
	st := newTestStore(t)
	first := eventlog.Row{ID: "seq-first", SessionID: "job-seq", Seq: 4, Kind: "user_input", Payload: "{}"}
	second := eventlog.Row{ID: "seq-second", SessionID: "job-seq", Seq: 4, Kind: "model_call", Payload: "{}"}
	if err := st.AppendEvent(first); err != nil {
		t.Fatalf("append first event: %v", err)
	}
	if err := st.AppendEvent(second); err == nil {
		t.Fatal("expected a different event ID with duplicate (session_id, seq) to fail")
	}
	otherSession := second
	otherSession.ID = "seq-other-session"
	otherSession.SessionID = "another-job"
	if err := st.AppendEvent(otherSession); err != nil {
		t.Fatalf("equal sequence in another session should be valid: %v", err)
	}
}

func TestOpenRejectsLegacyDuplicateSessionSequencesWithoutDeletingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-duplicates.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	if _, err := st.DB.Exec("DROP INDEX idx_session_events_session_seq_unique"); err != nil {
		st.Close()
		t.Fatalf("drop unique index to simulate legacy database: %v", err)
	}
	for _, row := range []eventlog.Row{
		{ID: "legacy-a", SessionID: "legacy-job", Seq: 2, Kind: "user_input", Payload: "{}"},
		{ID: "legacy-b", SessionID: "legacy-job", Seq: 2, Kind: "model_call", Payload: "{}"},
	} {
		if _, err := st.DB.Exec("INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES(?,?,?,?,?,?)",
			row.ID, row.SessionID, row.Seq, row.Kind, 1, row.Payload); err != nil {
			st.Close()
			t.Fatalf("insert legacy duplicate: %v", err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close legacy store: %v", err)
	}
	reopened, err := Open(path)
	if err == nil {
		reopened.Close()
		t.Fatal("expected legacy duplicate sequence to block startup")
	}
	if !strings.Contains(err.Error(), "session event sequence integrity conflict") {
		t.Fatalf("expected actionable integrity error, got %v", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy DB for preservation check: %v", err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM session_events WHERE session_id=? AND seq=?",
		"legacy-job", 2).Scan(&count); err != nil {
		t.Fatalf("count preserved legacy events: %v", err)
	}
	if count != 2 {
		t.Fatalf("legacy rows were changed or removed: got %d, want 2", count)
	}
}

func TestAppendEventRejectsDuplicateID(t *testing.T) {
	// session_events is append-only by design (docs/SESSION_LOG.md) -- there is no
	// ON CONFLICT upsert, unlike SaveStep/Put. A duplicate primary key must surface
	// as an error, not silently overwrite, so a caller bug in seq/ID assignment is
	// caught immediately instead of silently losing a history record.
	st := newTestStore(t)
	ev := eventlog.Row{ID: "dup", SessionID: "job-3", Seq: 0, Kind: "user_input",
		Time: time.Now(), Payload: "{}"}
	if err := st.AppendEvent(ev); err != nil {
		t.Fatalf("first AppendEvent failed: %v", err)
	}
	if err := st.AppendEvent(ev); err == nil {
		t.Fatal("expected the second AppendEvent with a duplicate ID to fail, got nil error")
	}
}

func TestSessionEventsAreIsolatedBySessionID(t *testing.T) {
	st := newTestStore(t)
	st.AppendEvent(eventlog.Row{ID: "e1", SessionID: "job-a", Seq: 0, Kind: "user_input", Payload: "{}"})
	st.AppendEvent(eventlog.Row{ID: "e2", SessionID: "job-b", Seq: 0, Kind: "user_input", Payload: "{}"})
	st.AppendEvent(eventlog.Row{ID: "e3", SessionID: "job-b", Seq: 1, Kind: "model_call", Payload: "{}"})

	a, err := st.LoadEvents("job-a")
	if err != nil {
		t.Fatalf("LoadEvents(job-a) failed: %v", err)
	}
	b, err := st.LoadEvents("job-b")
	if err != nil {
		t.Fatalf("LoadEvents(job-b) failed: %v", err)
	}
	if len(a) != 1 {
		t.Errorf("expected job-a to have 1 event, got %d", len(a))
	}
	if len(b) != 2 {
		t.Errorf("expected job-b to have 2 events, got %d", len(b))
	}
}

func TestAppendEventPreparedHonorsContextCancellation(t *testing.T) {
	st := newTestStore(t)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer tx.Rollback()

	raw, err := tx.Prepare(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES(?,?,?,?,?,?)`)
	if err != nil {
		t.Fatalf("prepare raw event insert: %v", err)
	}
	defer raw.Close()
	projection, err := tx.Prepare(`INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload)
		VALUES(?,?,?,?,?)`)
	if err != nil {
		t.Fatalf("prepare projection insert: %v", err)
	}
	defer projection.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = appendEventTxPrepared(ctx, raw, projection, eventlog.Row{
		ID: "cancelled-event", SessionID: "job-cancelled", Seq: 0,
		Kind: "user_input", Payload: `{"text":"must not persist"}`,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", "cancelled-event").Scan(&count); err != nil {
		t.Fatalf("count raw event: %v", err)
	}
	if count != 0 {
		t.Fatalf("cancelled event was inserted: count=%d", count)
	}
}

func TestAppendEventRollsBackRawWhenProjectionInsertFails(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_search_projection
		BEFORE INSERT ON session_event_search_projection
		BEGIN
			SELECT RAISE(ABORT, 'projection rejected');
		END`); err != nil {
		t.Fatalf("create projection failure trigger: %v", err)
	}

	ev := eventlog.Row{
		ID: "projection-failure-event", SessionID: "job-projection-failure",
		Seq: 0, Kind: "user_input", Payload: `{"text":"atomicity"}`,
	}
	if err := st.AppendEvent(ev); err == nil {
		t.Fatal("expected projection insert failure")
	}
	var rawCount, projectionCount int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", ev.ID).Scan(&rawCount); err != nil {
		t.Fatalf("count raw events: %v", err)
	}
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", ev.ID).Scan(&projectionCount); err != nil {
		t.Fatalf("count projections: %v", err)
	}
	if rawCount != 0 || projectionCount != 0 {
		t.Fatalf("partial event persisted after projection failure: raw=%d projection=%d", rawCount, projectionCount)
	}
}

func TestAppendEventPreparedRollsBackRawWhenProjectionInsertFails(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_prepared_search_projection
		BEFORE INSERT ON session_event_search_projection
		BEGIN
			SELECT RAISE(ABORT, 'prepared projection rejected');
		END`); err != nil {
		t.Fatalf("create projection failure trigger: %v", err)
	}

	tx, err := st.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer tx.Rollback()
	raw, err := tx.PrepareContext(context.Background(), `INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		tx.Rollback()
		t.Fatalf("prepare raw insert: %v", err)
	}
	projection, err := tx.PrepareContext(context.Background(), `INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload) VALUES(?,?,?,?,?)`)
	if err != nil {
		raw.Close()
		tx.Rollback()
		t.Fatalf("prepare projection insert: %v", err)
	}
	ev := eventlog.Row{
		ID: "prepared-projection-failure-event", SessionID: "job-prepared-projection-failure",
		Seq: 0, Kind: "user_input", Payload: `{"text":"prepared atomicity"}`,
	}
	writeErr := appendEventTxPrepared(context.Background(), raw, projection, ev)
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw statement: %v", err)
	}
	if err := projection.Close(); err != nil {
		t.Fatalf("close projection statement: %v", err)
	}
	if writeErr == nil {
		t.Fatal("expected prepared projection insert failure")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback failed transaction: %v", err)
	}

	var rawCount, projectionCount int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id=?", ev.ID).Scan(&rawCount); err != nil {
		t.Fatalf("count raw events: %v", err)
	}
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?", ev.ID).Scan(&projectionCount); err != nil {
		t.Fatalf("count projections: %v", err)
	}
	if rawCount != 0 || projectionCount != 0 {
		t.Fatalf("partial prepared event persisted after projection failure: raw=%d projection=%d", rawCount, projectionCount)
	}
}
