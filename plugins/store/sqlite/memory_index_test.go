package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	// These fixtures model recurring engineering investigations. Each query
	// has an explicit relevant set; unrelated records deliberately share some
	// vocabulary to exercise false-positive control.
	fixtures := []struct {
		job, workspace, payload string
	}{
		{"job-pg-pool", "workspace-a", `{"text":"PostgreSQL connection pool saturation pgx MaxConns timeout investigation"}`},
		{"job-pg-tuning", "workspace-a", `{"text":"PostgreSQL connection pool sizing and idle connection tuning"}`},
		{"job-pg-index", "workspace-a", `{"text":"PostgreSQL query planner and composite index regression"}`},
		{"job-sqlite-wal", "workspace-a", `{"text":"SQLite WAL checkpoint busy timeout and backup recovery"}`},
		{"job-sqlite-lock", "workspace-a", `{"text":"SQLite database is locked busy_timeout transaction retry"}`},
		{"job-dag-resume", "workspace-a", `{"text":"DAG resume retry idempotency after worker interruption"}`},
		{"job-sandbox", "workspace-a", `{"text":"Docker sandbox permission denied workspace mount troubleshooting"}`},
		{"job-other", "workspace-b", `{"text":"PostgreSQL connection pool saturation in another project"}`},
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
		{"pool saturation diagnosis", "workspace-a", "PostgreSQL connection pool", []string{"event-job-pg-pool", "event-job-pg-tuning"}},
		{"wal checkpoint recovery", "workspace-a", "SQLite WAL checkpoint", []string{"event-job-sqlite-wal"}},
		{"sqlite lock retry", "workspace-a", "SQLite busy_timeout", []string{"event-job-sqlite-lock"}},
		{"dag interrupted resume", "workspace-a", "DAG resume retry idempotency", []string{"event-job-dag-resume"}},
		{"sandbox mount permissions", "workspace-a", "Docker sandbox permission denied", []string{"event-job-sandbox"}},
		{"workspace isolation", "workspace-b", "PostgreSQL connection pool saturation", []string{"event-job-other"}},
		{"unrelated query", "workspace-a", "Redis vector database", nil},
	}
	var precisionSum, recallSum float64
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
			truePositive := 0
			want := make(map[string]struct{}, len(tc.want))
			for _, id := range tc.want {
				want[id] = struct{}{}
				if _, ok := got[id]; ok {
					truePositive++
				}
			}
			precision, recall := 1.0, 1.0
			if len(got) > 0 {
				precision = float64(truePositive) / float64(len(got))
			}
			if len(want) > 0 {
				recall = float64(truePositive) / float64(len(want))
			}
			if precision != 1 || recall != 1 {
				t.Fatalf("precision/recall mismatch for %q: precision=%.2f recall=%.2f got=%v want=%v", tc.query, precision, recall, got, want)
			}
			precisionSum += precision
			recallSum += recall
		})
	}
	if precisionSum/float64(len(cases)) != 1 || recallSum/float64(len(cases)) != 1 {
		t.Fatalf("offline set macro metrics must be 1.0: precision=%.3f recall=%.3f",
			precisionSum/float64(len(cases)), recallSum/float64(len(cases)))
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
