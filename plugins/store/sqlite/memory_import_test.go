package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

func TestImportEventVerificationUsesSessionOwnershipIndex(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "event-verification-index.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	queries := []struct {
		name string
		sql  string
	}{
		{
			name: "raw events",
			sql: `SELECT COUNT(*) FROM jobs j
				CROSS JOIN session_events e
				WHERE j.workspace_id=? AND (e.session_id=j.id OR
					(e.session_id>=j.id || ':' AND e.session_id<j.id || ';'))`,
		},
		{
			name: "search projections",
			sql: `SELECT COUNT(*) FROM jobs j
				CROSS JOIN session_events e
				CROSS JOIN session_event_search_projection p
				WHERE j.workspace_id=? AND (e.session_id=j.id OR
					(e.session_id>=j.id || ':' AND e.session_id<j.id || ';'))
					AND p.event_id=e.id`,
		},
	}
	for _, query := range queries {
		t.Run(query.name, func(t *testing.T) {
			rows, err := store.DB.Query("EXPLAIN QUERY PLAN "+query.sql, "destination")
			if err != nil {
				t.Fatalf("explain verification query: %v", err)
			}
			defer rows.Close()

			var details []string
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
					t.Fatalf("scan query plan: %v", err)
				}
				details = append(details, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("read query plan: %v", err)
			}
			plan := strings.Join(details, "\n")
			if !strings.Contains(plan, "idx_session_events_session") {
				t.Fatalf("verification query does not use session ownership index: %s", plan)
			}
			if strings.Contains(plan, "SCAN e") {
				t.Fatalf("verification query scans all session events: %s", plan)
			}
		})
	}
}

func TestImportOwnershipLookupUsesJobIndexes(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "ownership-index.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for _, query := range []struct {
		name  string
		sql   string
		index string
	}{
		{name: "usage", sql: "SELECT 1 FROM usage WHERE job=? LIMIT 1", index: "idx_usage_job"},
		{name: "decisions", sql: "SELECT 1 FROM decisions WHERE job=? LIMIT 1", index: "idx_decisions_job"},
		{
			name:  "session events",
			sql:   "SELECT 1 FROM session_events WHERE session_id=? OR (session_id>=? AND session_id<?) LIMIT 1",
			index: "idx_session_events_session",
		},
	} {
		t.Run(query.name, func(t *testing.T) {
			args := []any{"job-a"}
			if query.name == "session events" {
				args = append(args, "job-a:", "job-a;")
			}
			rows, err := store.DB.Query("EXPLAIN QUERY PLAN "+query.sql, args...)
			if err != nil {
				t.Fatalf("explain ownership lookup: %v", err)
			}
			defer rows.Close()

			var details []string
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
					t.Fatalf("scan query plan: %v", err)
				}
				details = append(details, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("read query plan: %v", err)
			}
			if !strings.Contains(strings.Join(details, "\n"), query.index) {
				t.Fatalf("ownership lookup does not use %s: %v", query.index, details)
			}
		})
	}
}

func makeImportSource(t *testing.T) []byte {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-import-a", "historical task", "source-workspace", "/source/workspace"); err != nil {
		t.Fatalf("create source job: %v", err)
	}
	if err := store.SaveStep("job-import-a", "inspect", "", "inspect source", "pending", "", "", nil); err != nil {
		t.Fatalf("create source step: %v", err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "event-import-a", SessionID: "job-import-a:inspect", Seq: 0,
		Kind: "tool_call", Time: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
		Payload: `{"content":"needle phrase","api_key":"secret-value"}`, TraceID: "trace-import-a", SpanID: "span-import-a",
	}); err != nil {
		t.Fatalf("append source event: %v", err)
	}
	var output bytes.Buffer
	if _, err := store.ExportWorkspace(context.Background(), "source-workspace", "/source/workspace", &output); err != nil {
		t.Fatalf("export source workspace: %v", err)
	}
	return output.Bytes()
}

func TestImportWorkspaceCreatesArchiveAndRebuildableProjection(t *testing.T) {
	input := makeImportSource(t)
	store, err := Open(filepath.Join(t.TempDir(), "destination.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	summary, err := store.ImportWorkspace(context.Background(), bytes.NewReader(input), "destination-workspace", "/destination/workspace")
	if err != nil {
		t.Fatalf("import workspace: %v", err)
	}
	if summary != (ExportSummary{Jobs: 1, Steps: 1, Events: 1}) {
		t.Fatalf("unexpected import summary: %+v", summary)
	}

	loadedSteps, err := store.LoadSteps("job-import-a")
	if err != nil {
		t.Fatalf("load imported steps: %v", err)
	}
	step, ok := loadedSteps["inspect"]
	if !ok {
		t.Fatal("imported step is missing")
	}
	if step.Agent != "" || step.Input != "inspect source" || step.Status != "pending" ||
		step.Output != "" || step.Error != "" || len(step.DependsOn) != 0 {
		t.Fatalf("imported empty step fields were not preserved: %+v", step)
	}

	mode, err := store.JobExecutionMode("job-import-a")
	if err != nil || mode != "archive" {
		t.Fatalf("imported job must be archive, mode=%q err=%v", mode, err)
	}
	var status, workspaceID, workspacePath string
	if err := store.DB.QueryRow("SELECT status,workspace_id,workspace_path FROM jobs WHERE id=?", "job-import-a").
		Scan(&status, &workspaceID, &workspacePath); err != nil {
		t.Fatalf("read imported job: %v", err)
	}
	if status != "running" || workspaceID != "destination-workspace" || workspacePath != "/destination/workspace" {
		t.Fatalf("historical status or destination mapping changed: status=%q workspace=%q path=%q",
			status, workspaceID, workspacePath)
	}

	events, err := store.LoadEvents("job-import-a:inspect")
	if err != nil || len(events) != 1 || events[0].Payload != `{"content":"needle phrase","api_key":"secret-value"}` || events[0].TraceID != "trace-import-a" || events[0].SpanID != "span-import-a" {
		t.Fatalf("raw event was not preserved: events=%+v err=%v", events, err)
	}
	hits, err := store.SearchEvents(context.Background(), "destination-workspace", "needle phrase", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("redacted projection was not searchable: hits=%+v err=%v", hits, err)
	}
	if bytes.Contains([]byte(hits[0].Event.Payload), []byte("secret-value")) {
		t.Fatalf("search projection leaked raw secret: %s", hits[0].Event.Payload)
	}

	// Imported execution state is historical, so retention may remove its old
	// events even though the source job is still marked running and has a
	// pending step. The job/step history itself must remain intact.
	cutoff := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	deleted, err := store.PruneSessionEventsBefore(context.Background(), "destination-workspace", cutoff)
	if err != nil || deleted != 1 {
		t.Fatalf("prune imported archive events: deleted=%d err=%v", deleted, err)
	}
	events, err = store.LoadEvents("job-import-a:inspect")
	if err != nil || len(events) != 0 {
		t.Fatalf("pruned archive event remains: events=%+v err=%v", events, err)
	}
	hits, err = store.SearchEvents(context.Background(), "destination-workspace", "needle phrase", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("pruned archive event remains searchable: hits=%+v err=%v", hits, err)
	}
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id=?", "job-import-a").Scan(&status); err != nil || status != "running" {
		t.Fatalf("retention must preserve historical job status: status=%q err=%v", status, err)
	}
	loadedSteps, err = store.LoadSteps("job-import-a")
	if err != nil || loadedSteps["inspect"].Status != "pending" {
		t.Fatalf("retention must preserve historical step status: steps=%+v err=%v", loadedSteps, err)
	}
}

func TestImportWorkspaceRollsBackRawRowsWhenProjectionInsertFails(t *testing.T) {
	input := makeImportSource(t)
	store, err := Open(filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	if _, err := store.DB.Exec(`CREATE TRIGGER fail_import_projection
		BEFORE INSERT ON session_event_search_projection
		BEGIN SELECT RAISE(ABORT, 'injected projection failure'); END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	if _, err := store.ImportWorkspace(context.Background(), bytes.NewReader(input), "destination-workspace", "/destination/workspace"); err == nil {
		t.Fatal("expected projection insert failure")
	}
	for _, table := range []string{"jobs", "steps", "session_events", "session_event_search_projection"} {
		var count int
		query := "SELECT COUNT(*) FROM " + table
		if err := store.DB.QueryRow(query).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("transaction left %d rows in %s after failure", count, table)
		}
	}
}

func TestImportWorkspaceRejectsNonEmptyDestinationAndCorruptArchive(t *testing.T) {
	input := makeImportSource(t)
	store, err := Open(filepath.Join(t.TempDir(), "reject.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("existing-job", "existing", "destination-workspace", "/destination/workspace"); err != nil {
		t.Fatalf("create existing destination job: %v", err)
	}
	if _, err := store.ImportWorkspace(context.Background(), bytes.NewReader(input), "destination-workspace", "/destination/workspace"); err == nil {
		t.Fatal("expected non-empty destination to be rejected")
	}

	emptyStore, err := Open(filepath.Join(t.TempDir(), "corrupt.db"))
	if err != nil {
		t.Fatalf("open corrupt destination store: %v", err)
	}
	defer emptyStore.Close()
	corrupt := bytes.Replace(input, []byte("historical task"), []byte("tampered task"), 1)
	if _, err := emptyStore.ImportWorkspace(context.Background(), bytes.NewReader(corrupt), "destination-workspace", "/destination/workspace"); err == nil {
		t.Fatal("expected corrupt archive to be rejected")
	}
	var jobs int
	if err := emptyStore.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("corrupt archive modified destination: jobs=%d err=%v", jobs, err)
	}
}

func TestImportWorkspaceAcceptsV2AndForcesArchiveMode(t *testing.T) {
	job := `{"type":"job","job":{"id":"legacy-job","task":"legacy history","status":"failed","workspace_id":"workspace-a","created_at":10}}`
	step := `{"type":"step","step":{"job_id":"legacy-job","step_id":"legacy-step","input":"legacy input","status":"failed","updated_at":11}}`
	input := memoryExportFixture(t, 2, job, step)

	store, err := Open(filepath.Join(t.TempDir(), "legacy-import.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	if _, err := store.ImportWorkspace(context.Background(), strings.NewReader(input), "destination-workspace", "/destination/workspace"); err != nil {
		t.Fatalf("import V2 archive: %v", err)
	}
	mode, err := store.JobExecutionMode("legacy-job")
	if err != nil || mode != "archive" {
		t.Fatalf("legacy imported job must be archive, mode=%q err=%v", mode, err)
	}
	var status string
	if err := store.DB.QueryRow("SELECT status FROM jobs WHERE id='legacy-job'").Scan(&status); err != nil {
		t.Fatalf("read legacy job status: %v", err)
	}
	if status != "failed" {
		t.Fatalf("historical status should be preserved, got %q", status)
	}
}

func TestImportWorkspaceRejectsOrphanedJobScopedRows(t *testing.T) {
	input := makeImportSource(t)
	fixtures := []struct {
		name string
		sql  string
	}{
		{name: "facts", sql: `INSERT INTO facts(job,key,value,updated_at) VALUES('job-import-a','orphan','{}',1)`},
		{name: "usage", sql: `INSERT INTO usage(ts,day,job) VALUES(1,'2026-12-04','job-import-a')`},
		{name: "decisions", sql: `INSERT INTO decisions(id,ts,job) VALUES('orphan-decision',1,'job-import-a')`},
		{name: "legacy events", sql: `INSERT INTO events(id,ts,type,job) VALUES(1,1,'legacy','job-import-a')`},
		{name: "steps", sql: `INSERT INTO steps(job,id,status,updated_at) VALUES('job-import-a','orphan-step','failed',1)`},
		{name: "session events", sql: `INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
			VALUES('orphan-event','job-import-a:orphan',0,'legacy',1,'{}')`},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			store, err := Open(filepath.Join(t.TempDir(), "orphan.db"))
			if err != nil {
				t.Fatalf("open destination store: %v", err)
			}
			defer store.Close()
			if _, err := store.DB.Exec(fixture.sql); err != nil {
				t.Fatalf("insert orphan fixture: %v", err)
			}
			if _, err := store.ImportWorkspace(context.Background(), bytes.NewReader(input), "destination-workspace", "/destination/workspace"); err == nil {
				t.Fatal("expected orphaned job-scoped data to block import")
			}
			var jobs int
			if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
				t.Fatalf("count jobs: %v", err)
			}
			if jobs != 0 {
				t.Fatalf("failed import left %d jobs behind", jobs)
			}
		})
	}
}

func TestImportJobIDBatchGuardMatchesUnicodePrefixesWithoutAdjacentFalsePositives(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "batch-prefix.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	for i, sessionID := range []string{"job-10:inspect", "job-1x:inspect", "job-1;inspect", "任务:inspect"} {
		if _, err := store.DB.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
			VALUES(?,?,0,'legacy',1,'{}')`, fmt.Sprintf("batch-prefix-%d", i), sessionID); err != nil {
			t.Fatalf("insert session event %q: %v", sessionID, err)
		}
	}
	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatalf("begin batch guard transaction: %v", err)
	}
	defer tx.Rollback()

	if err := ensureImportJobIDsUnclaimed(context.Background(), tx, []string{"job-1", "safe-a", "safe-b"}); err != nil {
		t.Fatalf("adjacent session IDs must not collide with job-1: %v", err)
	}
	err = ensureImportJobIDsUnclaimed(context.Background(), tx, []string{"safe-c", "任务", "safe-d"})
	if err == nil || !strings.Contains(err.Error(), "任务") || !strings.Contains(err.Error(), "session_events") {
		t.Fatalf("expected Unicode session prefix collision, got %v", err)
	}
}

func TestImportJobIDGuardMatchesUnicodeSessionPrefixes(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "unicode-orphan.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()
	if _, err := store.DB.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES('unicode-orphan','任务:inspect',0,'legacy',1,'{}')`); err != nil {
		t.Fatalf("insert orphan session event: %v", err)
	}
	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatalf("begin guard transaction: %v", err)
	}
	defer tx.Rollback()
	if err := ensureImportJobIDUnclaimed(context.Background(), tx, "任务"); err == nil {
		t.Fatal("expected unicode job ID prefix collision to be detected")
	}
}

type cancelAfterRead struct {
	cancel context.CancelFunc
	done   bool
}

func (r *cancelAfterRead) Read(p []byte) (int, error) {
	if r.done {
		return 0, context.Canceled
	}
	r.done = true
	n, err := bytes.NewReader([]byte("partial archive")).Read(p)
	r.cancel()
	return n, err
}

func TestImportWorkspaceHonorsCancellationBeforeAndDuringSpooling(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "cancel-import.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.ImportWorkspace(ctx, strings.NewReader("unused"), "destination-workspace", "/destination/workspace"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected pre-canceled import context, got %v", err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	source := &cancelAfterRead{cancel: cancel}
	if _, err := store.ImportWorkspace(ctx, source, "destination-workspace", "/destination/workspace"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during spooling, got %v", err)
	}

	var jobs, events int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&jobs); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM session_events").Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if jobs != 0 || events != 0 {
		t.Fatalf("canceled import modified destination: jobs=%d events=%d", jobs, events)
	}
}

func TestCopyMemoryImportSpoolEnforcesSizeLimit(t *testing.T) {
	var dst bytes.Buffer
	n, err := copyMemoryImportSpool(&dst, strings.NewReader("12345"), 5)
	if err != nil || n != 5 || dst.String() != "12345" {
		t.Fatalf("exact-limit copy failed: n=%d data=%q err=%v", n, dst.String(), err)
	}

	dst.Reset()
	n, err = copyMemoryImportSpool(&dst, strings.NewReader("123456"), 5)
	if err == nil || n != 6 || dst.String() != "123456" {
		t.Fatalf("oversized copy was not rejected: n=%d data=%q err=%v", n, dst.String(), err)
	}
}

func TestValidateMemoryExportRejectsOversizedJSONLRecord(t *testing.T) {
	input := strings.Repeat("x", memoryImportMaxLineBytes+1) + "\n"
	if _, err := validateMemoryExport(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "record exceeds") {
		t.Fatalf("expected oversized JSONL record rejection, got %v", err)
	}
}

func TestImportWorkspaceRejectsJobIDCollisionInAnotherWorkspace(t *testing.T) {
	input := makeImportSource(t)
	store, err := Open(filepath.Join(t.TempDir(), "global-job-collision.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-import-a", "unrelated existing task", "other-workspace", "/other/workspace"); err != nil {
		t.Fatalf("create colliding job in another workspace: %v", err)
	}
	_, err = store.ImportWorkspace(context.Background(), bytes.NewReader(input), "destination-workspace", "/destination/workspace")
	if err == nil || !strings.Contains(err.Error(), "destination already contains job ID") {
		t.Fatalf("expected explicit global job ID collision rejection, got %v", err)
	}
	var destinationJobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE workspace_id='destination-workspace'").Scan(&destinationJobs); err != nil {
		t.Fatalf("count destination jobs: %v", err)
	}
	if destinationJobs != 0 {
		t.Fatalf("failed import left %d destination jobs", destinationJobs)
	}
}

func TestImportWorkspacePreservesOptionalJobErrorAndResult(t *testing.T) {
	source, err := Open(filepath.Join(t.TempDir(), "optional-job-fields-source.db"))
	if err != nil {
		t.Fatalf("open source store: %v", err)
	}
	defer source.Close()

	if err := source.JobStart("job-with-fields", "completed history", "source-workspace", "/source/workspace"); err != nil {
		t.Fatalf("create populated source job: %v", err)
	}
	if _, err := source.DB.Exec("UPDATE jobs SET error=?, result=? WHERE id=?",
		"historical error", "historical result", "job-with-fields"); err != nil {
		t.Fatalf("set populated optional job fields: %v", err)
	}
	if err := source.JobStart("job-without-fields", "running history", "source-workspace", "/source/workspace"); err != nil {
		t.Fatalf("create empty source job: %v", err)
	}

	var archive bytes.Buffer
	if _, err := source.ExportWorkspace(context.Background(), "source-workspace", "/source/workspace", &archive); err != nil {
		t.Fatalf("export source workspace: %v", err)
	}

	destination, err := Open(filepath.Join(t.TempDir(), "optional-job-fields-destination.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer destination.Close()
	if _, err := destination.ImportWorkspace(context.Background(), bytes.NewReader(archive.Bytes()),
		"destination-workspace", "/destination/workspace"); err != nil {
		t.Fatalf("import source workspace: %v", err)
	}

	var gotError, gotResult sql.NullString
	if err := destination.DB.QueryRow("SELECT error,result FROM jobs WHERE id=?", "job-with-fields").
		Scan(&gotError, &gotResult); err != nil {
		t.Fatalf("read populated optional job fields: %v", err)
	}
	if !gotError.Valid || gotError.String != "historical error" ||
		!gotResult.Valid || gotResult.String != "historical result" {
		t.Fatalf("populated optional job fields changed: error=%+v result=%+v", gotError, gotResult)
	}

	if err := destination.DB.QueryRow("SELECT error,result FROM jobs WHERE id=?", "job-without-fields").
		Scan(&gotError, &gotResult); err != nil {
		t.Fatalf("read empty optional job fields: %v", err)
	}
	if gotError.Valid || gotResult.Valid {
		t.Fatalf("empty optional job fields should remain SQL NULL: error=%+v result=%+v", gotError, gotResult)
	}
}

// TestSessionEventJobOwnershipLookupUsesSessionIndex guards the import
// collision check uses the existing session_events index.
func TestSessionEventJobOwnershipLookupUsesSessionIndex(t *testing.T) {
	const query = `EXPLAIN QUERY PLAN
		SELECT EXISTS(SELECT 1 FROM session_events
		WHERE session_id=? OR (session_id>=? AND session_id<?))`

	assertIndexed := func(t *testing.T, store *Store) {
		t.Helper()
		rows, err := store.DB.Query(query, "job-lookup", "job-lookup:", "job-lookup;")
		if err != nil {
			t.Fatalf("explain ownership lookup: %v", err)
		}
		defer rows.Close()

		var equalityIndex, rangeIndex bool
		for rows.Next() {
			var id, parent, notUsed int
			var detail string
			if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
				t.Fatalf("scan query plan: %v", err)
			}
			if strings.Contains(detail, "idx_session_events_session") && strings.Contains(detail, "session_id=?") {
				equalityIndex = true
			}
			if strings.Contains(detail, "idx_session_events_session") && strings.Contains(detail, "session_id>? AND session_id<?") {
				rangeIndex = true
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read query plan: %v", err)
		}
		if !equalityIndex || !rangeIndex {
			t.Fatalf("session event ownership lookup did not use the existing session index for equality and range: equality=%t range=%t", equalityIndex, rangeIndex)
		}
	}

	t.Run("new database", func(t *testing.T) {
		store, err := Open(filepath.Join(t.TempDir(), "query-plan.db"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer store.Close()
		assertIndexed(t, store)
	})

	t.Run("existing database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "legacy-query-plan.db")
		legacy, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatalf("open legacy database: %v", err)
		}
		if _, err := legacy.Exec(`CREATE TABLE session_events (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
			kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL
		)`); err != nil {
			legacy.Close()
			t.Fatalf("create legacy session_events table: %v", err)
		}
		if _, err := legacy.Exec("CREATE INDEX idx_session_events_session ON session_events(session_id, seq)"); err != nil {
			legacy.Close()
			t.Fatalf("create legacy session index: %v", err)
		}
		if err := legacy.Close(); err != nil {
			t.Fatalf("close legacy database: %v", err)
		}

		store, err := Open(path)
		if err != nil {
			t.Fatalf("open existing store: %v", err)
		}
		defer store.Close()
		assertIndexed(t, store)
	})
}

func TestImportJobIDGuardDoesNotMatchAdjacentSessionPrefixes(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "adjacent-prefix.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	for i, sessionID := range []string{"job-10:inspect", "job-1x:inspect", "job-1;inspect"} {
		if _, err := store.DB.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
			VALUES(?,?,0,'legacy',1,'{}')`, fmt.Sprintf("adjacent-%d", i), sessionID); err != nil {
			t.Fatalf("insert adjacent session event %q: %v", sessionID, err)
		}
	}
	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatalf("begin guard transaction: %v", err)
	}
	defer tx.Rollback()
	if err := ensureImportJobIDUnclaimed(context.Background(), tx, "job-1"); err != nil {
		t.Fatalf("adjacent session IDs must not collide with job-1: %v", err)
	}
}

func TestImportJobIDGuardMatchesExactSessionID(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "exact-session-id.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	if _, err := store.DB.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES('exact-session','job-exact',0,'legacy',1,'{}')`); err != nil {
		t.Fatalf("insert exact session event: %v", err)
	}
	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatalf("begin guard transaction: %v", err)
	}
	defer tx.Rollback()
	if err := ensureImportJobIDUnclaimed(context.Background(), tx, "job-exact"); err == nil {
		t.Fatal("expected exact session ID collision to be detected")
	}
}

func TestImportWorkspaceConcurrentSameDestinationIsAtomic(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "concurrent-import.db")
	firstStore, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open first store: %v", err)
	}
	defer firstStore.Close()
	secondStore, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer secondStore.Close()

	archive := makeImportSource(t)
	start := make(chan struct{})
	type result struct {
		summary ExportSummary
		err     error
	}
	results := make(chan result, 2)
	importArchive := func(store *Store) {
		<-start
		summary, err := store.ImportWorkspace(context.Background(), bytes.NewReader(archive), "destination-workspace", "/destination/workspace")
		results <- result{summary: summary, err: err}
	}
	go importArchive(firstStore)
	go importArchive(secondStore)
	close(start)

	successes := 0
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err == nil {
			successes++
			if got.summary.Jobs == 0 {
				t.Fatalf("successful import returned empty summary: %+v", got.summary)
			}
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly one import to win, got %d successes", successes)
	}

	var jobs, steps, events, projections int
	if err := firstStore.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE workspace_id=?", "destination-workspace").Scan(&jobs); err != nil {
		t.Fatalf("count imported jobs: %v", err)
	}
	if err := firstStore.DB.QueryRow("SELECT COUNT(*) FROM steps s JOIN jobs j ON j.id=s.job WHERE j.workspace_id=?", "destination-workspace").Scan(&steps); err != nil {
		t.Fatalf("count imported steps: %v", err)
	}
	if err := firstStore.DB.QueryRow("SELECT COUNT(*) FROM session_events e JOIN jobs j ON (e.session_id=j.id OR (e.session_id>=j.id || ':' AND e.session_id<j.id || ';')) WHERE j.workspace_id=?", "destination-workspace").Scan(&events); err != nil {
		t.Fatalf("count imported events: %v", err)
	}
	if err := firstStore.DB.QueryRow("SELECT COUNT(*) FROM session_event_search_projection p JOIN session_events e ON e.id=p.event_id JOIN jobs j ON (e.session_id=j.id OR (e.session_id>=j.id || ':' AND e.session_id<j.id || ';')) WHERE j.workspace_id=?", "destination-workspace").Scan(&projections); err != nil {
		t.Fatalf("count imported projections: %v", err)
	}
	if jobs == 0 || steps == 0 || events == 0 || projections != events {
		t.Fatalf("concurrent import left partial/inconsistent data: jobs=%d steps=%d events=%d projections=%d", jobs, steps, events, projections)
	}
}


func TestImportWorkspaceRejectsJobIDCollisionWithArtifactProvenance(t *testing.T) {
	input := makeImportSource(t)
	store, err := Open(filepath.Join(t.TempDir(), "artifact-collision.db"))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	defer store.Close()

	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := store.DB.Exec(`INSERT INTO artifact_blobs(workspace_id,sha256,size,payload,media_type,created_at)
		VALUES('destination-workspace',?,1,?,'application/octet-stream',?)`, digest, []byte("x"), time.Now().UnixMilli()); err != nil {
		t.Fatalf("create existing artifact blob: %v", err)
	}
	if _, err := store.DB.Exec(`INSERT INTO artifact_refs(
		workspace_id,id,sha256,job_id,source_path,file_name,captured_at
	) VALUES('destination-workspace','existing-ref',?,'job-import-a','src.txt','src.txt',?)`, digest, time.Now().UnixMilli()); err != nil {
		t.Fatalf("create orphaned artifact provenance: %v", err)
	}

	_, err = store.ImportWorkspace(context.Background(), bytes.NewReader(input), "destination-workspace", "/destination/workspace")
	if err == nil || !strings.Contains(err.Error(), "artifact_refs") {
		t.Fatalf("expected Artifact provenance collision to reject import, got %v", err)
	}
	var jobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM jobs WHERE id='job-import-a'").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("collision failure partially imported Job: count=%d", jobs)
	}
}
