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

// EventSearchHit keeps the raw event and its provenance together. Rank is the
// FTS5 BM25 score (lower is more relevant); Event.Payload remains the original JSON.
type EventSearchHit struct {
	JobID string
	Rank  float64
	Event eventlog.Row
}

// ensureSessionEventFTS creates a rebuildable external-content index over the
// append-only session_events table. The event table remains the source of truth;
// the FTS table stores only its derived search index.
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
		`CREATE TRIGGER IF NOT EXISTS session_events_search_ai
			AFTER INSERT ON session_events BEGIN
				INSERT INTO session_event_search_projection(rowid, event_id, session_id, kind, payload)
				VALUES (new.rowid, new.id, new.session_id, new.kind, redact_memory_payload(new.payload));
			END`,
		`CREATE TRIGGER IF NOT EXISTS session_events_search_ad
			AFTER DELETE ON session_events BEGIN
				DELETE FROM session_event_search_projection WHERE rowid=old.rowid;
			END`,
		`CREATE TRIGGER IF NOT EXISTS session_events_search_au
			AFTER UPDATE ON session_events BEGIN
				UPDATE session_event_search_projection
				SET event_id=new.id, session_id=new.session_id, kind=new.kind,
					payload=redact_memory_payload(new.payload)
				WHERE rowid=old.rowid;
			END`,
	}
	// SQLite triggers cannot call Go functions. Raw-event triggers are installed
	// by the application write path instead; projection triggers remain SQL-only.
	for _, trigger := range triggers[:3] {
		if _, err := db.Exec(trigger); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`DROP TRIGGER IF EXISTS session_events_search_ai;
		DROP TRIGGER IF EXISTS session_events_search_ad;
		DROP TRIGGER IF EXISTS session_events_search_au;`); err != nil {
		return err
	}

	var version int
	err := db.QueryRow("SELECT version FROM memory_index_meta WHERE name='session_event_search_fts'").Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) || version != sessionEventFTSVersion {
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
	return nil
}

// rebuildMemorySearchProjection regenerates the search-only projection from raw
// session events. Raw payloads are never rewritten or deleted by this operation.
func rebuildMemorySearchProjection(db *sql.DB) error {
	rows, err := db.Query("SELECT rowid,id,session_id,kind,payload FROM session_events ORDER BY rowid")
	if err != nil {
		return err
	}
	type projectionRow struct {
		rowid int64
		eventID, sessionID, kind, payload string
	}
	var source []projectionRow
	for rows.Next() {
		var item projectionRow
		var raw string
		if err := rows.Scan(&item.rowid, &item.eventID, &item.sessionID, &item.kind, &raw); err != nil {
			rows.Close()
			return err
		}
		item.payload = redactMemoryPayload(raw)
		source = append(source, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM session_event_search_projection"); err != nil {
		return err
	}
	for _, item := range source {
		if _, err := tx.Exec(`INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload)
			VALUES(?,?,?,?,?)`, item.rowid, item.eventID, item.sessionID, item.kind, item.payload); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RebuildEventSearchIndex reconstructs the redacted projection and its FTS index
// from authoritative raw session_events.
func (s *Store) RebuildEventSearchIndex() error {
	if err := rebuildMemorySearchProjection(s.DB); err != nil {
		return err
	}
	if _, err := s.DB.Exec("INSERT INTO session_event_search_fts(session_event_search_fts) VALUES('rebuild')"); err != nil {
		return err
	}
	_, err := s.DB.Exec(`INSERT INTO memory_index_meta(name,version,updated_at)
		VALUES('session_event_search_fts',?,?)
		ON CONFLICT(name) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at`,
		sessionEventFTSVersion, time.Now().Unix())
	return err
}

// SearchEvents performs workspace-scoped lexical retrieval. The returned payload
// is not summarized or rewritten; callers can use Event.SessionID with LoadEvents
// to expand the surrounding conversation before assembling model context.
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
		rows, err = s.DB.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, e.payload,
			`+jobExpr+`, bm25(session_events_fts)
			FROM session_events_fts
			JOIN session_events e ON e.rowid=session_events_fts.rowid
			JOIN jobs j ON j.id=`+jobExpr+`
			WHERE session_events_fts MATCH ? AND j.workspace_id=?
			ORDER BY bm25(session_events_fts) ASC
			LIMIT ?`, matchQuery, workspaceID, limit)
	} else {
		// FTS5 trigram requires at least three runes. Preserve useful behavior for
		// shorter queries with a bounded, workspace-scoped substring scan.
		rows, err = s.DB.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, e.payload,
			`+jobExpr+`, 0.0
			FROM session_events e
			JOIN jobs j ON j.id=`+jobExpr+`
			WHERE j.workspace_id=? AND instr(e.payload, ?)>0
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

// Search adapts raw SQLite event hits to the kernel's workspace-scoped memory interface.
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
