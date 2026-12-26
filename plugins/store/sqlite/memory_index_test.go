package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/security"
)

func TestSearchEventsReturnsEvidenceWithinWorkspace(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-a", "inspect project A", "workspace-a", "/work/a"); err != nil {
		t.Fatalf("create job A: %v", err)
	}
	if err := store.JobStart("job-b", "inspect project B", "workspace-b", "/work/b"); err != nil {
		t.Fatalf("create job B: %v", err)
	}
	rawA := `{"text":"项目记忆检索与 PostgreSQL 连接池分析"}`
	rawB := `{"text":"SQLite 数据库备份与恢复"}`
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-a", SessionID: "job-a:inspect", Seq: 0, Kind: "tool_call",
		Time: time.Unix(100, 0), Payload: rawA,
	}); err != nil {
		t.Fatalf("append event A: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-b", SessionID: "job-b:inspect", Seq: 0, Kind: "tool_call",
		Time: time.Unix(101, 0), Payload: rawB,
	}); err != nil {
		t.Fatalf("append event B: %v", err)
	}

	hits, err := store.SearchEvents(context.Background(), "workspace-a", "记忆检索", 10)
	if err != nil {
		t.Fatalf("search workspace A: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected one workspace A result, got %d: %+v", len(hits), hits)
	}
	if hits[0].JobID != "job-a" || hits[0].Event.ID != "event-a" || hits[0].Event.SessionID != "job-a:inspect" {
		t.Fatalf("unexpected source provenance: %+v", hits[0])
	}
	rawEvents, err := store.LoadEvents("job-a:inspect")
	if err != nil || len(rawEvents) != 1 || rawEvents[0].Payload != rawA {
		t.Fatalf("raw source must remain unchanged: events=%+v err=%v", rawEvents, err)
	}

	other, err := store.SearchEvents(context.Background(), "workspace-b", "记忆检索", 10)
	if err != nil {
		t.Fatalf("search workspace B: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("workspace B must not see workspace A evidence: %+v", other)
	}

	short, err := store.SearchEvents(context.Background(), "workspace-b", "备份", 10)
	if err != nil {
		t.Fatalf("short query fallback: %v", err)
	}
	if len(short) != 1 || short[0].Event.ID != "event-b" {
		t.Fatalf("expected short-query fallback to find event B, got %+v", short)
	}
}

func TestSearchEventsCanRebuildIndexFromRawEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rebuild.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.JobStart("job-rebuild", "rebuild index", "workspace-rebuild", "/work/rebuild"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-rebuild", SessionID: "job-rebuild:step", Seq: 0, Kind: "tool_call",
		Time: time.Now(), Payload: `{"text":"rebuildable raw evidence"}`,
	}); err != nil {
		t.Fatalf("append raw event: %v", err)
	}
	if _, err := store.DB.Exec("DROP TRIGGER session_event_search_projection_ai"); err != nil {
		t.Fatalf("drop FTS trigger: %v", err)
	}
	if _, err := store.DB.Exec("DROP TABLE session_event_search_fts"); err != nil {
		t.Fatalf("drop derived index: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	rebuilt, err := Open(path)
	if err != nil {
		t.Fatalf("reopen store and rebuild FTS: %v", err)
	}
	defer rebuilt.Close()
	hits, err := rebuilt.SearchEvents(context.Background(), "workspace-rebuild", "rebuildable", 10)
	if err != nil {
		t.Fatalf("search rebuilt index: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != "event-rebuild" {
		t.Fatalf("expected raw event to be indexed after rebuild, got %+v", hits)
	}
}

// TestSearchEventsOfflineQuerySet is a small deterministic regression set for
// lexical retrieval: expected evidence must be found, unrelated records and
// other workspaces must not leak into the result.
func TestSearchEventsOfflineQuerySet(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-query-set.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	fixtures := []struct {
		job, workspace, payload string
	}{
		{"job-pg", "workspace-a", `{"text":"PostgreSQL connection pool saturation and pgx limits"}`},
		{"job-sqlite", "workspace-a", `{"text":"SQLite WAL checkpoint and database backup"}`},
		{"job-dag", "workspace-a", `{"text":"DAG resume replays complete tool call rounds"}`},
		{"job-other", "workspace-b", `{"text":"PostgreSQL connection pool configuration"}`},
	}
	for i, fixture := range fixtures {
		if err := store.JobStart(fixture.job, "offline retrieval fixture", fixture.workspace, "/work/"+fixture.workspace); err != nil {
			t.Fatalf("create fixture job %s: %v", fixture.job, err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: "event-" + fixture.job, SessionID: fixture.job + ":step",
			Seq: 0, Kind: "tool_call", Time: time.Unix(int64(100+i), 0),
			Payload: fixture.payload,
		}); err != nil {
			t.Fatalf("append fixture event %s: %v", fixture.job, err)
		}
	}

	cases := []struct {
		name, workspace, query string
		want                   []string
	}{
		{"postgres connection pool", "workspace-a", "PostgreSQL connection pool", []string{"event-job-pg"}},
		{"sqlite checkpoint", "workspace-a", "SQLite WAL checkpoint", []string{"event-job-sqlite"}},
		{"dag resume", "workspace-a", "DAG resume", []string{"event-job-dag"}},
		{"other workspace", "workspace-b", "PostgreSQL connection pool", []string{"event-job-other"}},
		{"unrelated query", "workspace-a", "Redis vector database", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits, err := store.SearchEvents(context.Background(), tc.workspace, tc.query, 10)
			if err != nil {
				t.Fatalf("search %q: %v", tc.query, err)
			}
			got := make(map[string]struct{}, len(hits))
			for _, hit := range hits {
				got[hit.Event.ID] = struct{}{}
			}
			if len(got) != len(hits) {
				t.Fatalf("query returned duplicate event IDs: %+v", hits)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("precision/recall mismatch for %q: got %v want %v", tc.query, got, tc.want)
			}
			for _, want := range tc.want {
				if _, ok := got[want]; !ok {
					t.Fatalf("query %q missed expected evidence %q; got %v", tc.query, want, got)
				}
			}
		})
	}
}

func TestDeletingRawEventRemovesDerivedSearchEntry(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-delete.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-delete", "retention fixture", "workspace-delete", "/work/delete"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-delete", SessionID: "job-delete:step", Seq: 0, Kind: "tool_call",
		Time: time.Now(), Payload: `{"text":"unique retention marker"}`,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	before, err := store.SearchEvents(context.Background(), "workspace-delete", "retention marker", 10)
	if err != nil {
		t.Fatalf("search before delete: %v", err)
	}
	if len(before) != 1 || before[0].Event.ID != "event-delete" {
		t.Fatalf("expected event before delete, got %+v", before)
	}

	if _, err := store.DB.Exec("DELETE FROM session_events WHERE id=?", "event-delete"); err != nil {
		t.Fatalf("delete raw event: %v", err)
	}
	after, err := store.SearchEvents(context.Background(), "workspace-delete", "retention marker", 10)
	if err != nil {
		t.Fatalf("search after delete: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("deleted raw event remains in FTS search results: %+v", after)
	}

	if err := store.RebuildEventSearchIndex(); err != nil {
		t.Fatalf("rebuild index after delete: %v", err)
	}
	afterRebuild, err := store.SearchEvents(context.Background(), "workspace-delete", "retention marker", 10)
	if err != nil {
		t.Fatalf("search after rebuild: %v", err)
	}
	if len(afterRebuild) != 0 {
		t.Fatalf("deleted raw event reappeared after index rebuild: %+v", afterRebuild)
	}
}

func TestFTSVersionUpgradeRebuildsAwayStaleDeletedEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory-upgrade.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.JobStart("job-upgrade", "legacy index fixture", "workspace-upgrade", "/work/upgrade"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-stale", SessionID: "job-upgrade:step", Seq: 0, Kind: "tool_call",
		Time: time.Now(), Payload: `{"text":"legacy stale index marker"}`,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}
	if _, err := store.DB.Exec("DROP TRIGGER session_events_search_ad"); err != nil {
		t.Fatalf("drop delete trigger to simulate legacy index: %v", err)
	}
	if _, err := store.DB.Exec("DELETE FROM session_events WHERE id=?", "event-stale"); err != nil {
		t.Fatalf("delete raw event without legacy trigger: %v", err)
	}
	if _, err := store.DB.Exec("UPDATE memory_index_meta SET version=2 WHERE name='session_event_search_fts'"); err != nil {
		t.Fatalf("mark legacy index version: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close legacy store: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen store and migrate FTS: %v", err)
	}
	defer reopened.Close()
	hits, err := reopened.SearchEvents(context.Background(), "workspace-upgrade", "legacy stale index", 10)
	if err != nil {
		t.Fatalf("search after FTS version upgrade: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("stale FTS posting survived version upgrade: %+v", hits)
	}
}

func TestMemorySearchProjectionRedactsSecretsButPreservesRawEvidence(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-redaction.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-redact", "redaction fixture", "workspace-redact", "/work/redact"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	raw := `{"text":"database connection diagnostics","api_key":"sk-1234567890abcdefghijkl","nested":{"Authorization":"Bearer abcdefghijklmnopqrstuvwxyz012345","note":"password=hunter2"}}`
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-redact", SessionID: "job-redact:step", Seq: 0, Kind: "tool_call",
		Time: time.Now(), Payload: raw,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	var projected string
	if err := store.DB.QueryRow("SELECT payload FROM session_event_search_projection WHERE event_id=?", "event-redact").Scan(&projected); err != nil {
		t.Fatalf("load search projection: %v", err)
	}
	for _, secret := range []string{"sk-1234567890abcdefghijkl", "Bearer abcdefghijklmnopqrstuvwxyz012345", "hunter2"} {
		if strings.Contains(projected, secret) {
			t.Fatalf("search projection contains secret %q: %s", secret, projected)
		}
	}
	if !strings.Contains(projected, security.RedactedValue) {
		t.Fatalf("expected redaction marker in projection, got %s", projected)
	}

	hits, err := store.SearchEvents(context.Background(), "workspace-redact", "database connection", 10)
	if err != nil {
		t.Fatalf("search redacted projection: %v", err)
	}
	if len(hits) != 1 || strings.Contains(hits[0].Event.Payload, "sk-1234567890abcdefghijkl") {
		t.Fatalf("search returned missing or unsafe evidence: %+v", hits)
	}

	secretHits, err := store.SearchEvents(context.Background(), "workspace-redact", "hunter2", 10)
	if err != nil {
		t.Fatalf("search secret value: %v", err)
	}
	if len(secretHits) != 0 {
		t.Fatalf("secret value must not be searchable: %+v", secretHits)
	}

	rawEvents, err := store.LoadEvents("job-redact:step")
	if err != nil {
		t.Fatalf("load raw source: %v", err)
	}
	if len(rawEvents) != 1 || rawEvents[0].Payload != raw {
		t.Fatalf("raw evidence must remain unchanged: %+v", rawEvents)
	}

	if err := store.RebuildEventSearchIndex(); err != nil {
		t.Fatalf("rebuild redacted projection: %v", err)
	}
	var rebuilt string
	if err := store.DB.QueryRow("SELECT payload FROM session_event_search_projection WHERE event_id=?", "event-redact").Scan(&rebuilt); err != nil {
		t.Fatalf("load rebuilt projection: %v", err)
	}
	if strings.Contains(rebuilt, "sk-1234567890abcdefghijkl") {
		t.Fatalf("rebuild reintroduced a secret into projection: %s", rebuilt)
	}
}

func TestRebuildEventSearchIndexConcurrentWithAppends(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-rebuild-concurrent.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("job-rebuild-concurrent", "rebuild concurrent index", "workspace-rebuild-concurrent", "/work/rebuild-concurrent"); err != nil {
		t.Fatalf("create job: %v", err)
	}

	const appendCount = 64
	const rebuildCount = 8
	var wg sync.WaitGroup
	errs := make(chan error, appendCount+rebuildCount)
	for i := 0; i < appendCount; i++ {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			errs <- store.AppendEvent(eventlog.Row{
				ID:        "event-rebuild-concurrent-" + strconv.Itoa(seq),
				SessionID: "job-rebuild-concurrent:step",
				Seq:       seq, Kind: "tool_call", Time: time.Unix(int64(seq+1), 0),
				Payload: `{"text":"concurrentprojectiontoken durable evidence"}`,
			})
		}(i)
	}
	for i := 0; i < rebuildCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.RebuildEventSearchIndex()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent append or index rebuild failed: %v", err)
		}
	}

	var rawCount, projectionCount int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE session_id=?", "job-rebuild-concurrent:step").Scan(&rawCount); err != nil {
		t.Fatalf("count raw events: %v", err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE session_id=?", "job-rebuild-concurrent:step").Scan(&projectionCount); err != nil {
		t.Fatalf("count search projections: %v", err)
	}
	if rawCount != appendCount || projectionCount != rawCount {
		t.Fatalf("raw/projection counts diverged: raw=%d projection=%d want=%d", rawCount, projectionCount, appendCount)
	}

	hits, err := store.SearchEvents(context.Background(), "workspace-rebuild-concurrent", "concurrentprojectiontoken", appendCount)
	if err != nil {
		t.Fatalf("search after concurrent rebuilds: %v", err)
	}
	if len(hits) != appendCount {
		t.Fatalf("search lost events after concurrent rebuilds: got %d want %d", len(hits), appendCount)
	}
}

func TestRebuildEventSearchIndexAcrossStoreInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory-rebuild-multi-store.db")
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

	if err := first.JobStart("job-rebuild-multi", "rebuild across stores", "workspace-rebuild-multi", "/work/rebuild-multi"); err != nil {
		t.Fatalf("create job: %v", err)
	}

	const appendCount = 96
	const rebuildCount = 8
	var wg sync.WaitGroup
	errs := make(chan error, appendCount+rebuildCount)
	for i := 0; i < appendCount; i++ {
		store := first
		if i%2 != 0 {
			store = second
		}
		wg.Add(1)
		go func(store *Store, seq int) {
			defer wg.Done()
			errs <- store.AppendEvent(eventlog.Row{
				ID:        "event-rebuild-multi-" + strconv.Itoa(seq),
				SessionID: "job-rebuild-multi:step",
				Seq:       seq,
				Kind:      "tool_call",
				Time:      time.Unix(int64(seq+1), 0),
				Payload:   `{"text":"multistoreprojectiontoken durable evidence"}`,
			})
		}(store, i)
	}
	for i := 0; i < rebuildCount; i++ {
		store := first
		if i%2 != 0 {
			store = second
		}
		wg.Add(1)
		go func(store *Store) {
			defer wg.Done()
			errs <- store.RebuildEventSearchIndex()
		}(store)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("multi-store append or index rebuild failed: %v", err)
		}
	}

	// Do not run a final rebuild here: the assertions below must verify that
	// concurrent appends and rebuilds leave the live FTS index synchronized,
	// rather than allowing a cleanup rebuild to hide stale-index races.

	var rawCount, projectionCount int
	if err := first.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE session_id=?", "job-rebuild-multi:step").Scan(&rawCount); err != nil {
		t.Fatalf("count raw events: %v", err)
	}
	if err := first.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE session_id=?", "job-rebuild-multi:step").Scan(&projectionCount); err != nil {
		t.Fatalf("count search projections: %v", err)
	}
	if rawCount != appendCount || projectionCount != rawCount {
		t.Fatalf("raw/projection counts diverged: raw=%d projection=%d want=%d", rawCount, projectionCount, appendCount)
	}

	hits, err := second.SearchEvents(context.Background(), "workspace-rebuild-multi", "multistoreprojectiontoken", appendCount)
	if err != nil {
		t.Fatalf("search after multi-store rebuilds: %v", err)
	}
	if len(hits) != appendCount {
		t.Fatalf("search lost events after multi-store rebuilds: got %d want %d", len(hits), appendCount)
	}
}

func TestRebuildEventSearchIndexRecoversFromMissingFTSEntries(t *testing.T) {
	store := newTestStore(t)
	if err := store.JobStart("job-index-recovery", "index recovery fixture", "workspace-index-recovery", "/work/index-recovery"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.JobEnd("job-index-recovery", "done", 0, nil, ""); err != nil {
		t.Fatalf("complete job: %v", err)
	}
	event := eventlog.Row{
		ID: "event-index-recovery", SessionID: "job-index-recovery:session",
		Seq: 0, Kind: "tool_call", Payload: `{"text":"recoverable projection marker"}`,
	}
	if err := store.AppendEvent(event); err != nil {
		t.Fatalf("append event: %v", err)
	}

	// Simulate a lost derived index while its external-content projection remains.
	if _, err := store.DB.Exec("DROP TABLE session_event_search_fts"); err != nil {
		t.Fatalf("drop derived FTS index: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE VIRTUAL TABLE session_event_search_fts USING fts5(
		session_id UNINDEXED,
		kind UNINDEXED,
		payload,
		content='session_event_search_projection',
		content_rowid='rowid',
		tokenize='trigram'
	)`); err != nil {
		t.Fatalf("recreate empty derived FTS index: %v", err)
	}
	if err := store.RebuildEventSearchIndex(); err != nil {
		t.Fatalf("rebuild stale FTS index: %v", err)
	}
	hits, err := store.SearchEvents(context.Background(), "workspace-index-recovery", "recoverable projection marker", 10)
	if err != nil {
		t.Fatalf("search rebuilt index: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != event.ID {
		t.Fatalf("rebuilt index did not recover source event: %+v", hits)
	}
	loaded, err := store.LoadEvents(event.SessionID)
	if err != nil {
		t.Fatalf("load authoritative event: %v", err)
	}
	if len(loaded) != 1 || loaded[0].Payload != event.Payload {
		t.Fatalf("index rebuild changed raw event payload: %+v", loaded)
	}
}

func TestRebuildEventSearchIndexFailureRollsBackProjectionAndTriggers(t *testing.T) {
	store := newTestStore(t)
	if err := store.JobStart("job-rebuild-rollback", "rebuild rollback fixture", "workspace-rebuild-rollback", "/work/rebuild-rollback"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	first := eventlog.Row{
		ID: "event-before-failed-rebuild", SessionID: "job-rebuild-rollback:session",
		Seq: 0, Kind: "tool_call", Payload: `{"text":"existing projection survives failed rebuild"}`,
	}
	if err := store.AppendEvent(first); err != nil {
		t.Fatalf("append initial event: %v", err)
	}

	// Force the projection replacement to fail after RebuildEventSearchIndex
	// has transactionally dropped its maintenance triggers.
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_projection_rebuild
		BEFORE INSERT ON session_event_search_projection
		BEGIN
			SELECT RAISE(ABORT, 'injected projection rebuild failure');
		END`); err != nil {
		t.Fatalf("install failure trigger: %v", err)
	}
	if err := store.RebuildEventSearchIndex(); err == nil {
		t.Fatal("expected injected projection rebuild failure")
	}

	// The failed transaction must restore both the old projection/index and
	// the projection maintenance triggers.
	hits, err := store.SearchEvents(context.Background(), "workspace-rebuild-rollback", "existing projection survives", 10)
	if err != nil {
		t.Fatalf("search after failed rebuild: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != first.ID {
		t.Fatalf("failed rebuild changed the previous searchable projection: %+v", hits)
	}

	if _, err := store.DB.Exec("DROP TRIGGER fail_projection_rebuild"); err != nil {
		t.Fatalf("remove injected failure trigger: %v", err)
	}
	second := eventlog.Row{
		ID: "event-after-failed-rebuild", SessionID: first.SessionID,
		Seq: 1, Kind: "tool_call", Payload: `{"text":"append after failed rebuild"}`,
	}
	if err := store.AppendEvent(second); err != nil {
		t.Fatalf("append event after failed rebuild: %v", err)
	}
	appended, err := store.SearchEvents(context.Background(), "workspace-rebuild-rollback", "append after failed rebuild", 10)
	if err != nil {
		t.Fatalf("search event appended after failed rebuild: %v", err)
	}
	if len(appended) != 1 || appended[0].Event.ID != second.ID {
		t.Fatalf("projection maintenance trigger was not restored after rollback: %+v", appended)
	}
}

func TestRebuildMemorySearchProjectionUsesBoundedBatches(t *testing.T) {
	store := newTestStore(t)
	if err := store.JobStart("job-batched-rebuild", "batched rebuild fixture", "workspace-batched-rebuild", "/work/batched-rebuild"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	const eventCount = 600
	for i := 0; i < eventCount; i++ {
		event := eventlog.Row{
			ID:        "event-batched-" + strconv.Itoa(i),
			SessionID: "job-batched-rebuild:session",
			Seq:       i, Kind: "tool_call", Time: time.Unix(int64(i+1), 0),
			Payload: `{"text":"batched projection rebuild marker"}`,
		}
		if err := store.AppendEvent(event); err != nil {
			t.Fatalf("append event %d: %v", i, err)
		}
	}
	if err := store.RebuildEventSearchIndex(); err != nil {
		t.Fatalf("rebuild large projection: %v", err)
	}
	var rawCount, projectionCount int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE session_id=?", "job-batched-rebuild:session").Scan(&rawCount); err != nil {
		t.Fatalf("count raw events: %v", err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection WHERE session_id=?", "job-batched-rebuild:session").Scan(&projectionCount); err != nil {
		t.Fatalf("count projected events: %v", err)
	}
	if rawCount != eventCount || projectionCount != eventCount {
		t.Fatalf("batched rebuild lost events: raw=%d projection=%d want=%d", rawCount, projectionCount, eventCount)
	}
	hits, err := store.SearchEvents(context.Background(), "workspace-batched-rebuild", "batched projection rebuild", 100)
	if err != nil {
		t.Fatalf("search after batched rebuild: %v", err)
	}
	if len(hits) != 100 {
		t.Fatalf("expected bounded search result of 100, got %d", len(hits))
	}
}

func TestSearchEventsFallsBackForNaturalLanguageQueries(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-natural-query.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-recovery", "recover interrupted tool", "workspace-a", "/work/a"); err != nil {
		t.Fatalf("create recovery job: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-recovery", SessionID: "job-recovery:step", Seq: 0, Kind: "tool_call",
		Time:    time.Unix(100, 0),
		Payload: `{"text":"tool_attempt_started executed completed unknown tool outcome must block automatic retry to avoid duplicate side effects"}`,
	}); err != nil {
		t.Fatalf("append recovery event: %v", err)
	}

	query := "How does Loom prevent duplicate tool side effects after an interrupted tool call?"
	hits, err := store.SearchEvents(context.Background(), "workspace-a", query, 5)
	if err != nil {
		t.Fatalf("search natural-language query: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != "event-recovery" {
		t.Fatalf("expected relaxed lexical fallback to find recovery evidence, got %+v", hits)
	}
}

func TestSearchEventsFallsBackForCJKNaturalLanguageQueries(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-cjk-query.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	fixtures := []struct {
		job, id, payload string
	}{
		{"job-cjk-recovery", "event-cjk-recovery", `{"text":"未知工具执行结果时必须阻止自动重试，防止重复副作用"}`},
		{"job-cjk-decoy", "event-cjk-decoy", `{"text":"只记录副作用信息，不执行重试"}`},
	}
	for _, fixture := range fixtures {
		if err := store.JobStart(fixture.job, "CJK retrieval fixture", "workspace-cjk", "/work/cjk"); err != nil {
			t.Fatalf("create job %s: %v", fixture.job, err)
		}
		if err := store.AppendEvent(eventlog.Row{
			ID: fixture.id, SessionID: fixture.job + ":step", Seq: 0, Kind: "tool_call",
			Time: time.Unix(100, 0), Payload: fixture.payload,
		}); err != nil {
			t.Fatalf("append event %s: %v", fixture.id, err)
		}
	}

	query := "工具调用中断后如何避免重复副作用"
	hits, err := store.SearchEvents(context.Background(), "workspace-cjk", query, 5)
	if err != nil {
		t.Fatalf("search CJK natural-language query: %v", err)
	}
	if len(hits) != 1 || hits[0].Event.ID != "event-cjk-recovery" {
		t.Fatalf("expected CJK pairwise fallback to find only recovery evidence, got %+v", hits)
	}
}

func TestMemorySearchAdapterTagsSessionEventEvidence(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-evidence-contract.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("job-evidence", "typed evidence fixture", "workspace-evidence", "/work/evidence"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-evidence", SessionID: "job-evidence:step", Seq: 0,
		Kind: "tool_call", Time: time.Unix(123, 0), Payload: `{"text":"typed source evidence"}`,
	}); err != nil {
		t.Fatal(err)
	}
	hits, err := store.Search(context.Background(), "workspace-evidence", "typed source evidence", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected one typed evidence hit, got %+v", hits)
	}
	if hits[0].EvidenceKind != api.MemoryEvidenceSessionEvent || hits[0].SourceID != "event-evidence" ||
		hits[0].EventID != "event-evidence" || hits[0].Artifact != nil {
		t.Fatalf("unexpected typed evidence contract: %+v", hits[0])
	}
}

func TestSearchEventsRejectsNilAndCanceledContexts(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-search-context.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.SearchEvents(nil, "workspace-context", "searchable", 5); err == nil || !strings.Contains(err.Error(), "context is required") {
		t.Fatalf("expected nil context rejection, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.SearchEvents(ctx, "workspace-context", "searchable", 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled context propagation, got %v", err)
	}
}

func TestSearchEventsShortQueryBreaksEqualTimestampTiesDeterministically(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-short-query-ties.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	const workspace = "short-query-ties-workspace"
	const jobID = "short-query-ties-job"
	if err := store.JobStart(jobID, "short query tie fixtures", workspace, "/work/short-query-ties"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	for i, id := range []string{"short-tie-c", "short-tie-a", "short-tie-b"} {
		if err := store.AppendEvent(eventlog.Row{
			ID: id, SessionID: jobID + ":step", Seq: i + 1,
			Kind: "tool_call", Time: time.Unix(700, 0),
			Payload: `{"text":"xy short-query matching evidence"}`,
		}); err != nil {
			t.Fatalf("append event %s: %v", id, err)
		}
	}

	want := []string{"short-tie-a", "short-tie-b", "short-tie-c"}
	for attempt := 0; attempt < 5; attempt++ {
		hits, err := store.SearchEvents(context.Background(), workspace, "xy", 10)
		if err != nil {
			t.Fatalf("search short query attempt %d: %v", attempt, err)
		}
		if len(hits) != len(want) {
			t.Fatalf("expected %d short-query hits, got %d: %+v", len(want), len(hits), hits)
		}
		for i, id := range want {
			if hits[i].Event.ID != id {
				t.Fatalf("attempt %d rank %d: got %q, want %q", attempt, i, hits[i].Event.ID, id)
			}
		}
	}
}

func TestSearchEventsRejectsOversizedQuery(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory-search-query-limit.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for name, query := range map[string]string{
		"content":           strings.Repeat("a", maxMemorySearchQueryBytes+1),
		"whitespace prefix": strings.Repeat(" ", maxMemorySearchQueryBytes) + "x",
		"whitespace only":   strings.Repeat(" ", maxMemorySearchQueryBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := store.SearchEvents(context.Background(), "workspace-query-limit", query, 5); err == nil ||
				!strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("expected oversized query rejection, got %v", err)
			}
		})
	}
}
