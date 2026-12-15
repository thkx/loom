package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
)

const sessionEventFTSVersion = 3

// EventSearchHit keeps redacted search evidence and its raw-source provenance together.
// Rank is the FTS5 BM25 score (lower is more relevant); LoadEvents retrieves the raw event.
type EventSearchHit struct {
	JobID string
	Rank  float64
	Event eventlog.Row
}

// ensureSessionEventFTS creates a rebuildable external-content index over the
// redacted search projection. session_events remains the raw source of truth.
func ensureSessionEventFTS(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS memory_index_meta (
		name TEXT PRIMARY KEY,
		version INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	)`); err != nil {
		return err
	}

	// The old index directly referenced raw payloads. It is derived data, so
	// replace it with a separate redacted projection rather than retaining a
	// second plaintext copy in FTS.
	if _, err := db.Exec(`DROP TRIGGER IF EXISTS session_events_fts_ai;
		DROP TRIGGER IF EXISTS session_events_fts_ad;
		DROP TABLE IF EXISTS session_events_fts;`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS session_event_search_projection (
		rowid INTEGER PRIMARY KEY,
		event_id TEXT NOT NULL UNIQUE,
		session_id TEXT NOT NULL,
		kind TEXT NOT NULL,
		payload TEXT NOT NULL
	)`); err != nil {
		return err
	}
	var ftsExists int
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='session_event_search_fts')").Scan(&ftsExists); err != nil {
		return err
	}
	ftsCreated := ftsExists == 0
	if _, err := db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS session_event_search_fts USING fts5(
		session_id UNINDEXED,
		kind UNINDEXED,
		payload,
		content='session_event_search_projection',
		content_rowid='rowid',
		tokenize='trigram'
	)`); err != nil {
		return fmt.Errorf("create redacted session event FTS5 index: %w", err)
	}

	triggers := []string{
		`CREATE TRIGGER IF NOT EXISTS session_event_search_projection_ai
			AFTER INSERT ON session_event_search_projection BEGIN
				INSERT INTO session_event_search_fts(rowid, session_id, kind, payload)
				VALUES (new.rowid, new.session_id, new.kind, new.payload);
			END`,
		`CREATE TRIGGER IF NOT EXISTS session_event_search_projection_ad
			AFTER DELETE ON session_event_search_projection BEGIN
				INSERT INTO session_event_search_fts(session_event_search_fts, rowid, session_id, kind, payload)
				VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
			END`,
		`CREATE TRIGGER IF NOT EXISTS session_event_search_projection_au
			AFTER UPDATE ON session_event_search_projection BEGIN
				INSERT INTO session_event_search_fts(session_event_search_fts, rowid, session_id, kind, payload)
				VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
				INSERT INTO session_event_search_fts(rowid, session_id, kind, payload)
				VALUES (new.rowid, new.session_id, new.kind, new.payload);
			END`,
	}
	// Rebuild the projection without firing FTS maintenance triggers. This is
	// important when the FTS virtual table has just been recreated: delete
	// commands for rows that were never indexed make an external-content FTS5
	// table report SQLITE_CORRUPT_VTAB.
	for _, name := range []string{
		"session_event_search_projection_ai",
		"session_event_search_projection_ad",
		"session_event_search_projection_au",
	} {
		if _, err := db.Exec("DROP TRIGGER IF EXISTS " + name); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`DROP TRIGGER IF EXISTS session_events_search_ai;
		DROP TRIGGER IF EXISTS session_events_search_ad;
		DROP TRIGGER IF EXISTS session_events_search_au;
		CREATE TRIGGER session_events_search_ad
		AFTER DELETE ON session_events BEGIN
			DELETE FROM session_event_search_projection WHERE rowid=old.rowid;
		END;`); err != nil {
		return err
	}

	var version int
	err := db.QueryRow("SELECT version FROM memory_index_meta WHERE name='session_event_search_fts'").Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if ftsCreated || errors.Is(err, sql.ErrNoRows) || version != sessionEventFTSVersion {
		if err := rebuildMemorySearchProjection(db); err != nil {
			return err
		}
		if _, err := db.Exec("INSERT INTO session_event_search_fts(session_event_search_fts) VALUES('rebuild')"); err != nil {
			return fmt.Errorf("rebuild redacted session event FTS5 index: %w", err)
		}
		if _, err := db.Exec(`INSERT INTO memory_index_meta(name,version,updated_at)
			VALUES('session_event_search_fts',?,?)
			ON CONFLICT(name) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at`,
			sessionEventFTSVersion, time.Now().Unix()); err != nil {
			return err
		}
	}
	// Install projection maintenance triggers only after any full rebuild has
	// completed, so subsequent appends/updates/deletes stay incremental.
	for _, trigger := range triggers[:3] {
		if _, err := db.Exec(trigger); err != nil {
			return err
		}
	}
	return nil
}

// rebuildMemorySearchProjection regenerates the search-only projection from raw
// session events. It acquires SQLite's writer reservation before reading the
// source, so concurrent appends cannot commit between the snapshot and replacement.
func rebuildMemorySearchProjection(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockMemorySearchProjection(tx); err != nil {
		return err
	}
	if err := rebuildMemorySearchProjectionTx(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// lockMemorySearchProjection upgrades the deferred transaction to a writer
// before any source rows are read. A read-first transaction can otherwise fail
// with SQLITE_BUSY_SNAPSHOT when another Store commits during index rebuilding.
func lockMemorySearchProjection(tx *sql.Tx) error {
	if _, err := tx.Exec("UPDATE memory_index_meta SET updated_at=updated_at WHERE name='session_event_search_fts'"); err != nil {
		return fmt.Errorf("lock event search projection for rebuild: %w", err)
	}
	return nil
}

// rebuildMemorySearchProjectionTx replaces the derived projection in bounded
// batches. The caller owns the transaction and must disable projection FTS
// triggers before calling it.
func rebuildMemorySearchProjectionTx(tx *sql.Tx) error {
	if _, err := tx.Exec("DELETE FROM session_event_search_projection"); err != nil {
		return err
	}

	const batchSize = 256
	var lastRowID int64
	for {
		rows, err := tx.Query(`SELECT rowid,id,session_id,kind,payload
			FROM session_events WHERE rowid>? ORDER BY rowid LIMIT ?`, lastRowID, batchSize)
		if err != nil {
			return err
		}
		type projectionRow struct {
			rowid int64
			eventID, sessionID, kind, payload string
		}
		batch := make([]projectionRow, 0, batchSize)
		for rows.Next() {
			var item projectionRow
			var raw string
			if err := rows.Scan(&item.rowid, &item.eventID, &item.sessionID, &item.kind, &raw); err != nil {
				rows.Close()
				return err
			}
			item.payload = redactMemoryPayload(raw)
			batch = append(batch, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, item := range batch {
			if _, err := tx.Exec(`INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload)
				VALUES(?,?,?,?,?)`, item.rowid, item.eventID, item.sessionID, item.kind, item.payload); err != nil {
				return err
			}
			lastRowID = item.rowid
		}
	}
}

// RebuildEventSearchIndex reconstructs the redacted projection and its FTS index
// from authoritative raw session_events. Projection triggers are suspended inside
// the same writer transaction so stale/missing FTS rows cannot block recovery.
func (s *Store) RebuildEventSearchIndex() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := lockMemorySearchProjection(tx); err != nil {
		return err
	}
	for _, name := range []string{
		"session_event_search_projection_ai",
		"session_event_search_projection_ad",
		"session_event_search_projection_au",
	} {
		if _, err := tx.Exec("DROP TRIGGER IF EXISTS " + name); err != nil {
			return err
		}
	}
	if err := rebuildMemorySearchProjectionTx(tx); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO session_event_search_fts(session_event_search_fts) VALUES('rebuild')"); err != nil {
		return err
	}

	triggers := []string{
		`CREATE TRIGGER session_event_search_projection_ai
			AFTER INSERT ON session_event_search_projection BEGIN
				INSERT INTO session_event_search_fts(rowid, session_id, kind, payload)
				VALUES (new.rowid, new.session_id, new.kind, new.payload);
			END`,
		`CREATE TRIGGER session_event_search_projection_ad
			AFTER DELETE ON session_event_search_projection BEGIN
				INSERT INTO session_event_search_fts(session_event_search_fts, rowid, session_id, kind, payload)
				VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
			END`,
		`CREATE TRIGGER session_event_search_projection_au
			AFTER UPDATE ON session_event_search_projection BEGIN
				INSERT INTO session_event_search_fts(session_event_search_fts, rowid, session_id, kind, payload)
				VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
				INSERT INTO session_event_search_fts(rowid, session_id, kind, payload)
				VALUES (new.rowid, new.session_id, new.kind, new.payload);
			END`,
	}
	for _, trigger := range triggers {
		if _, err := tx.Exec(trigger); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO memory_index_meta(name,version,updated_at)
		VALUES('session_event_search_fts',?,?)
		ON CONFLICT(name) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at`,
		sessionEventFTSVersion, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// SearchEvents performs workspace-scoped lexical retrieval over redacted projections.
// Returned payloads are safe-to-search derivatives; callers must not substitute them
// for raw replay evidence, which remains available through LoadEvents.
func (s *Store) SearchEvents(ctx context.Context, workspaceID, query string, limit int) ([]EventSearchHit, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace_id is required for memory search")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	jobExpr := `CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END`
	matchQuery := trigramMatchQuery(query)
	var rows *sql.Rows
	var err error
	if matchQuery != "" {
		rows, err = s.DB.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, p.payload,
			`+jobExpr+`, bm25(session_event_search_fts)
			FROM session_event_search_fts f
			JOIN session_event_search_projection p ON p.rowid=f.rowid
			JOIN session_events e ON e.id=p.event_id
			JOIN jobs j ON j.id=`+jobExpr+`
			WHERE session_event_search_fts MATCH ? AND j.workspace_id=?
			ORDER BY bm25(session_event_search_fts) ASC
			LIMIT ?`, matchQuery, workspaceID, limit)
	} else {
		// FTS5 trigram requires at least three runes. Preserve useful behavior for
		// shorter queries with a bounded, workspace-scoped substring scan.
		rows, err = s.DB.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, p.payload,
			`+jobExpr+`, 0.0
			FROM session_events e
			JOIN session_event_search_projection p ON p.event_id=e.id
			JOIN jobs j ON j.id=`+jobExpr+`
			WHERE j.workspace_id=? AND instr(p.payload, ?)>0
			ORDER BY e.ts DESC
			LIMIT ?`, workspaceID, query, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []EventSearchHit
	for rows.Next() {
		var hit EventSearchHit
		var ts int64
		if err := rows.Scan(&hit.Event.ID, &hit.Event.SessionID, &hit.Event.Seq, &hit.Event.Kind,
			&ts, &hit.Event.Payload, &hit.JobID, &hit.Rank); err != nil {
			return nil, err
		}
		hit.Event.Time = time.UnixMilli(ts)
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

func trigramMatchQuery(query string) string {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(terms))
	for _, term := range terms {
		if utf8.RuneCountInString(term) < 3 {
			return ""
		}
		term = strings.ReplaceAll(term, `"`, `""`)
		quoted = append(quoted, `"`+term+`"`)
	}
	return strings.Join(quoted, " AND ")
}

// Search adapts redacted SQLite search hits to the kernel's workspace-scoped memory interface.
func (s *Store) Search(ctx context.Context, workspaceID, query string, limit int) ([]api.MemoryHit, error) {
	hits, err := s.SearchEvents(ctx, workspaceID, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]api.MemoryHit, 0, len(hits))
	for _, hit := range hits {
		out = append(out, api.MemoryHit{
			JobID: hit.JobID, EventID: hit.Event.ID, SessionID: hit.Event.SessionID,
			Seq: hit.Event.Seq, Kind: hit.Event.Kind, Time: hit.Event.Time,
			Payload: hit.Event.Payload, Rank: hit.Rank,
		})
	}
	return out, nil
}
