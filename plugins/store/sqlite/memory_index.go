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

const sessionEventFTSVersion = 2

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

	var exists int
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='session_events_fts')").Scan(&exists); err != nil {
		return err
	}
	created := exists == 0
	if _, err := db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS session_events_fts USING fts5(
		session_id UNINDEXED,
		kind UNINDEXED,
		payload,
		content='session_events',
		content_rowid='rowid',
		tokenize='trigram'
	)`); err != nil {
		return fmt.Errorf("create session event FTS5 index: %w", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS session_events_fts_ai
		AFTER INSERT ON session_events BEGIN
			INSERT INTO session_events_fts(rowid, session_id, kind, payload)
			VALUES (new.rowid, new.session_id, new.kind, new.payload);
		END`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS session_events_fts_ad
		AFTER DELETE ON session_events BEGIN
			INSERT INTO session_events_fts(session_events_fts, rowid, session_id, kind, payload)
			VALUES ('delete', old.rowid, old.session_id, old.kind, old.payload);
		END`); err != nil {
		return err
	}

	var version int
	err := db.QueryRow("SELECT version FROM memory_index_meta WHERE name='session_events_fts'").Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if created || errors.Is(err, sql.ErrNoRows) || version != sessionEventFTSVersion {
		if _, err := db.Exec("INSERT INTO session_events_fts(session_events_fts) VALUES('rebuild')"); err != nil {
			return fmt.Errorf("rebuild session event FTS5 index: %w", err)
		}
		if _, err := db.Exec(`INSERT INTO memory_index_meta(name,version,updated_at)
			VALUES('session_events_fts',?,?)
			ON CONFLICT(name) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at`,
			sessionEventFTSVersion, time.Now().Unix()); err != nil {
			return err
		}
	}
	return nil
}

// RebuildEventSearchIndex reconstructs the derived index from raw session_events.
// It is safe to call after an interrupted migration or if the index is damaged.
func (s *Store) RebuildEventSearchIndex() error {
	if _, err := s.DB.Exec("INSERT INTO session_events_fts(session_events_fts) VALUES('rebuild')"); err != nil {
		return err
	}
	_, err := s.DB.Exec(`INSERT INTO memory_index_meta(name,version,updated_at)
		VALUES('session_events_fts',?,?)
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
