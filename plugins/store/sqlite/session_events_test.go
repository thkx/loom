package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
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
		TraceID: "trace-1", SpanID: "span-1",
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
	if got[0].TraceID != "trace-1" || got[0].SpanID != "span-1" {
		t.Errorf("trace correlation did not round-trip: trace=%q span=%q", got[0].TraceID, got[0].SpanID)
	}
}

func TestOpenMigratesLegacySessionEventsTable(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE session_events (
		id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
		kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
	)`)
	if err != nil {
		db.Close()
		t.Fatalf("create legacy session_events table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES('legacy-event','legacy-job',0,'user_input',1,'{}')`); err != nil {
		db.Close()
		t.Fatalf("insert legacy event: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open should migrate legacy session_events schema: %v", err)
	}
	defer st.Close()

	got, err := st.LoadEvents("legacy-job")
	if err != nil {
		t.Fatalf("load migrated legacy event: %v", err)
	}
	if len(got) != 1 || got[0].TraceID != "" || got[0].SpanID != "" {
		t.Fatalf("legacy event should remain readable with empty trace IDs: %+v", got)
	}
	if err := st.AppendEvent(eventlog.Row{ID: "new-event", SessionID: "legacy-job", Seq: 1, Kind: "step_boundary", Payload: "{}",
		TraceID: "trace-new", SpanID: "span-new"}); err != nil {
		t.Fatalf("append correlated event after migration: %v", err)
	}
	got, err = st.LoadEvents("legacy-job")
	if err != nil || len(got) != 2 || got[1].TraceID != "trace-new" || got[1].SpanID != "span-new" {
		t.Fatalf("migrated table did not persist new correlation fields: events=%+v err=%v", got, err)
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

func TestAppendEventRejectsDuplicateSessionSequence(t *testing.T) {
	st := newTestStore(t)
	first := eventlog.Row{ID: "seq-first", SessionID: "job-seq", Seq: 7, Kind: "user_input", Payload: `{"text":"first"}`}
	second := eventlog.Row{ID: "seq-second", SessionID: "job-seq", Seq: 7, Kind: "model_call", Payload: `{"response":{}}`}
	if err := st.AppendEvent(first); err != nil {
		t.Fatalf("append first event: %v", err)
	}
	if err := st.AppendEvent(second); err == nil {
		t.Fatal("expected duplicate (session_id, seq) to be rejected")
	}
	got, err := st.LoadEvents("job-seq")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != first.ID {
		t.Fatalf("duplicate sequence changed the durable event history: %+v", got)
	}
}
func TestOpenRejectsLegacyDuplicateSessionSequencesWithoutDeletingHistory(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-duplicate-seq.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE session_events (
		id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
		kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
	)`)
	if err != nil {
		db.Close()
		t.Fatalf("create legacy session_events table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES
		('legacy-a','legacy-job',4,'user_input',1,'{"text":"a"}'),
		('legacy-b','legacy-job',4,'model_call',2,'{"text":"b"}')`); err != nil {
		db.Close()
		t.Fatalf("insert duplicate legacy events: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(dbPath)
	if err == nil {
		st.Close()
		t.Fatal("Open should reject legacy history with duplicate session sequence numbers")
	}
	if !strings.Contains(err.Error(), "legacy-job") || !strings.Contains(err.Error(), "seq 4") {
		t.Fatalf("expected actionable duplicate-sequence diagnostic, got: %v", err)
	}

	check, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("reopen legacy database for preservation check: %v", err)
	}
	defer check.Close()
	var count int
	if err := check.QueryRow("SELECT COUNT(*) FROM session_events WHERE session_id='legacy-job' AND seq=4").Scan(&count); err != nil {
		t.Fatalf("count preserved legacy events: %v", err)
	}
	if count != 2 {
		t.Fatalf("Open must not delete or rewrite ambiguous history; found %d rows", count)
	}
}

func TestAppendEventConcurrentWritesPreserveEverySequence(t *testing.T) {
	st := newTestStore(t)
	const count = 128

	var wg sync.WaitGroup
	errs := make(chan error, count)
	for seq := 0; seq < count; seq++ {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			errs <- st.AppendEvent(eventlog.Row{
				ID:        fmt.Sprintf("concurrent-%03d", seq),
				SessionID: "concurrent-session",
				Seq:       seq,
				Kind:      "step_boundary",
				Time:      time.Now(),
				Payload:   "{}",
			})
		}(seq)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent AppendEvent failed: %v", err)
		}
	}

	got, err := st.LoadEvents("concurrent-session")
	if err != nil {
		t.Fatalf("LoadEvents after concurrent appends: %v", err)
	}
	if len(got) != count {
		t.Fatalf("expected %d durable events, got %d", count, len(got))
	}
	for seq, event := range got {
		if event.Seq != seq {
			t.Fatalf("event at position %d has sequence %d", seq, event.Seq)
		}
		if event.ID != fmt.Sprintf("concurrent-%03d", seq) {
			t.Fatalf("event at sequence %d has ID %q", seq, event.ID)
		}
	}
}

func TestAppendEventAcrossStoreInstancesRejectsDuplicateSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "duplicate-sequence-multi-store.db")
	first, err := Open(path)
	if err != nil {
		t.Fatalf("open first store: %v", err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer second.Close()
	if err := first.JobStart("job-duplicate-multi", "duplicate sequence race", "workspace-duplicate-multi", "/work/duplicate-multi"); err != nil {
		t.Fatalf("create job: %v", err)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i, store := range []*Store{first, second} {
		wg.Add(1)
		go func(i int, store *Store) {
			defer wg.Done()
			<-start
			errs <- store.AppendEvent(eventlog.Row{
				ID:        fmt.Sprintf("duplicate-race-%d", i),
				SessionID: "job-duplicate-multi:step",
				Seq:       0,
				Kind:      "tool_call",
				Time:      time.Unix(int64(i+1), 0),
				Payload:   fmt.Sprintf(`{"text":"duplicate sequence contender %d"}`, i),
			})
		}(i, store)
	}
	close(start)
	wg.Wait()
	close(errs)

	successes, failures := 0, 0
	for err := range errs {
		if err == nil {
			successes++
		} else {
			failures++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("same sequence race must have exactly one winner: successes=%d failures=%d", successes, failures)
	}

	events, err := first.LoadEvents("job-duplicate-multi:step")
	if err != nil {
		t.Fatalf("load events after duplicate sequence race: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("duplicate sequence race changed append-only history: %+v", events)
	}
	var projectionCount int
	if err := second.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE session_id=?", "job-duplicate-multi:step").Scan(&projectionCount); err != nil {
		t.Fatalf("count search projections: %v", err)
	}
	if projectionCount != 1 {
		t.Fatalf("failed append must not leave a projection: got %d rows", projectionCount)
	}
	hits, err := second.SearchEvents(context.Background(), "workspace-duplicate-multi", "duplicate sequence contender", 10)
	if err != nil {
		t.Fatalf("search after duplicate sequence race: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != events[0].ID {
		t.Fatalf("search projection does not match the winning raw event: events=%+v hits=%+v", events, hits)
	}
}

func TestAppendEventRollsBackRawEventWhenProjectionWriteFails(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_session_event_projection
		BEFORE INSERT ON session_event_search_projection
		BEGIN SELECT RAISE(ABORT, 'injected projection failure'); END`); err != nil {
		t.Fatalf("create projection failure trigger: %v", err)
	}

	event := eventlog.Row{
		ID: "projection-failure", SessionID: "job-projection-failure", Seq: 0,
		Kind: "tool_attempt_started", Time: time.Now(), Payload: `{"id":"call-1"}`,
	}
	if err := st.AppendEvent(event); err == nil {
		t.Fatal("expected projection write failure")
	}

	for _, table := range []string{"session_events", "session_event_search_projection"} {
		var count int
		query := "SELECT COUNT(*) FROM " + table + " WHERE session_id=?"
		if err := st.DB.QueryRow(query, event.SessionID).Scan(&count); err != nil {
			t.Fatalf("count rows in %s after failed append: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("failed append left %d rows in %s; raw event and projection must commit atomically", count, table)
		}
	}

	if _, err := st.DB.Exec("DROP TRIGGER reject_session_event_projection"); err != nil {
		t.Fatalf("drop projection failure trigger: %v", err)
	}
	if err := st.AppendEvent(event); err != nil {
		t.Fatalf("retry append after projection storage recovers: %v", err)
	}
	events, err := st.LoadEvents(event.SessionID)
	if err != nil {
		t.Fatalf("load event after successful retry: %v", err)
	}
	if len(events) != 1 || events[0].ID != event.ID {
		t.Fatalf("successful retry did not persist exactly one raw event: %+v", events)
	}
	var projectionCount int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE session_id=?", event.SessionID).Scan(&projectionCount); err != nil {
		t.Fatalf("count projection after successful retry: %v", err)
	}
	if projectionCount != 1 {
		t.Fatalf("successful retry produced %d projections, want 1", projectionCount)
	}
}

func TestOpenRejectsLegacyDuplicateSessionSequencesWithoutDeletingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-duplicates.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	if _, err := st.DB.Exec("DROP INDEX idx_session_events_session_seq"); err != nil {
		st.Close()
		t.Fatalf("drop unique index to simulate legacy database: %v", err)
	}
	for _, row := range []eventlog.Row{
		{ID: "legacy-a", SessionID: "legacy-job", Seq: 2, Kind: "user_input", Payload: "{}"},
		{ID: "legacy-b", SessionID: "legacy-job", Seq: 2, Kind: "model_call", Payload: "{}"},
	} {
		if _, err := st.DB.Exec("INSERT INTO session_events(id,session_id,seq,kind,ts,payload,trace_id,span_id) VALUES(?,?,?,?,?,? ,'','')",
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
	if !strings.Contains(err.Error(), "cannot enforce unique session event sequence") {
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

func TestAppendEventPreparedHonorsContextCancellation(t *testing.T) {
	st := newTestStore(t)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer tx.Rollback()

	raw, err := tx.Prepare(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload,trace_id,span_id)
		VALUES(?,?,?,?,?,?,?,?)`)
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
	raw, err := tx.PrepareContext(context.Background(), `INSERT INTO session_events(id,session_id,seq,kind,ts,payload,trace_id,span_id) VALUES(?,?,?,?,?,?,?,?)`)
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


func TestOpenIsIdempotentForMigratedLegacySessionEvents(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-reopen.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE session_events (
		id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
		kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
	)`)
	if err != nil {
		db.Close()
		t.Fatalf("create legacy session_events table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES('legacy-reopen-event','legacy-reopen-job',0,'user_input',1,'{}')`); err != nil {
		db.Close()
		t.Fatalf("insert legacy event: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		st, err := Open(dbPath)
		if err != nil {
			t.Fatalf("Open attempt %d should succeed: %v", attempt, err)
		}
		events, err := st.LoadEvents("legacy-reopen-job")
		if err != nil {
			st.Close()
			t.Fatalf("load legacy events on attempt %d: %v", attempt, err)
		}
		if len(events) != 1 || events[0].ID != "legacy-reopen-event" ||
			events[0].TraceID != "" || events[0].SpanID != "" {
			st.Close()
			t.Fatalf("unexpected legacy events on attempt %d: %+v", attempt, events)
		}
		if attempt == 2 {
			if err := st.AppendEvent(eventlog.Row{
				ID: "post-reopen-event", SessionID: "legacy-reopen-job", Seq: 1,
				Kind: "step_boundary", Payload: "{}", TraceID: "trace-after-reopen",
				SpanID: "span-after-reopen",
			}); err != nil {
				st.Close()
				t.Fatalf("append after repeated migration: %v", err)
			}
		}
		if err := st.Close(); err != nil {
			t.Fatalf("close store after attempt %d: %v", attempt, err)
		}
	}
}

func TestOpenCanRetryLegacyMigrationAfterExplicitSequenceRepair(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-repair-retry.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE session_events (
		id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
		kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
	)`)
	if err != nil {
		db.Close()
		t.Fatalf("create legacy session_events table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload) VALUES
		('repair-a','repair-job',3,'user_input',1,'{"text":"keep"}'),
		('repair-b','repair-job',3,'model_call',2,'{"text":"ambiguous"}'),
		('repair-c','other-job',3,'user_input',3,'{"text":"other session"}')`); err != nil {
		db.Close()
		t.Fatalf("insert legacy events: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	if st, err := Open(dbPath); err == nil {
		st.Close()
		t.Fatal("Open should reject duplicate sequence numbers before explicit repair")
	}

	// Simulate an explicit operator decision: retain repair-a and remove only the
	// ambiguous duplicate repair-b. The migration itself must never choose a row.
	repair, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open database for explicit repair: %v", err)
	}
	if _, err := repair.Exec("DELETE FROM session_events WHERE id='repair-b'"); err != nil {
		repair.Close()
		t.Fatalf("apply explicit sequence repair: %v", err)
	}
	if err := repair.Close(); err != nil {
		t.Fatalf("close database after explicit repair: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open should succeed after explicit sequence repair: %v", err)
	}
	defer st.Close()

	kept, err := st.LoadEvents("repair-job")
	if err != nil {
		t.Fatalf("load repaired session history: %v", err)
	}
	if len(kept) != 1 || kept[0].ID != "repair-a" {
		t.Fatalf("explicit repair did not preserve the selected event: %+v", kept)
	}
	other, err := st.LoadEvents("other-job")
	if err != nil {
		t.Fatalf("load independent session history: %v", err)
	}
	if len(other) != 1 || other[0].ID != "repair-c" {
		t.Fatalf("repair unexpectedly changed another session: %+v", other)
	}
	if err := st.AppendEvent(eventlog.Row{
		ID: "repair-next", SessionID: "repair-job", Seq: 4,
		Kind: "step_boundary", Payload: "{}",
	}); err != nil {
		t.Fatalf("unique sequence index was not installed after repair: %v", err)
	}
}
