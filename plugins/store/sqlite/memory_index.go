package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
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
	// Full rebuilds suspend projection triggers inside one writer transaction,
	// then restore them before commit. Normal opens only ensure they exist.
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
		if err := rebuildMemorySearchIndex(db); err != nil {
			return err
		}
	} else {
		// Install projection maintenance triggers only when the current index is
		// already valid. A rebuild installs them atomically before its commit.
		for _, trigger := range triggers[:3] {
			if _, err := db.Exec(trigger); err != nil {
				return err
			}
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
			rowid                             int64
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

// rebuildMemorySearchIndex atomically replaces the redacted projection and FTS
// postings, restoring projection triggers before the writer transaction commits.
func rebuildMemorySearchIndex(db *sql.DB) error {
	tx, err := db.Begin()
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
		return fmt.Errorf("rebuild redacted session event FTS5 index: %w", err)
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

// RebuildEventSearchIndex reconstructs both the redacted projection and FTS postings
// from authoritative raw events, without exposing a trigger-disabled intermediate state.
func (s *Store) RebuildEventSearchIndex() error {
	return rebuildMemorySearchIndex(s.DB)
}

// SearchEvents performs workspace-scoped lexical retrieval over redacted projections.
// Returned payloads are safe-to-search derivatives; callers must not substitute them
// for raw replay evidence, which remains available through LoadEvents.
const maxMemorySearchQueryBytes = 4 * 1024

func (s *Store) SearchEvents(ctx context.Context, workspaceID, query string, limit int) ([]EventSearchHit, error) {
	if ctx == nil {
		return nil, errors.New("memory search context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace_id is required for memory search")
	}
	if len(query) > maxMemorySearchQueryBytes {
		return nil, fmt.Errorf("memory search query exceeds %d bytes", maxMemorySearchQueryBytes)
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

	jobExpr := `NULLIF(CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END, '')`
	strictQuery, relaxedQuery := trigramMatchQueries(query)
	searchFTS := func(match string) ([]EventSearchHit, error) {
		rows, err := s.DB.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, p.payload,
			`+jobExpr+`, bm25(session_event_search_fts)
			FROM session_event_search_fts f
			JOIN session_event_search_projection p ON p.rowid=f.rowid
			JOIN session_events e ON e.id=p.event_id
			JOIN jobs j ON j.id=`+jobExpr+`
			WHERE session_event_search_fts MATCH ? AND j.workspace_id=?
			ORDER BY bm25(session_event_search_fts) ASC,e.ts DESC,e.id ASC
			LIMIT ?`, match, workspaceID, limit)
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

	if strictQuery != "" {
		hits, err := searchFTS(strictQuery)
		if err != nil {
			return nil, err
		}
		if len(hits) > 0 || relaxedQuery == "" || relaxedQuery == strictQuery {
			return hits, nil
		}
		// A strict AND query is precise but brittle for natural-language
		// questions. Only broaden to OR when it produces no evidence at all.
		return searchFTS(relaxedQuery)
	}

	// FTS5 trigram requires at least three runes. If no searchable terms remain,
	// preserve useful behavior with a bounded, workspace-scoped substring scan.
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, e.session_id, e.seq, e.kind, e.ts, p.payload,
		`+jobExpr+`, 0.0
		FROM session_events e
		JOIN session_event_search_projection p ON p.event_id=e.id
		JOIN jobs j ON j.id=`+jobExpr+`
		WHERE j.workspace_id=? AND instr(p.payload, ?)>0
		ORDER BY e.ts DESC,e.id ASC
		LIMIT ?`, workspaceID, query, limit)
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
	strict, _ := trigramMatchQueries(query)
	return strict
}

// trigramMatchQueries returns a precise AND query and a broader pairwise fallback.
// Short stop words and surrounding punctuation are ignored; CJK runs are split
// into overlapping three-rune terms to match SQLite's trigram tokenizer.
func trigramMatchQueries(query string) (strict, relaxed string) {
	rawTerms := make([]string, 0, len(strings.Fields(query)))
	for _, field := range strings.Fields(query) {
		field = strings.Trim(field, ". ,!?;:()[]{}\\\\\"'\x60，。！？；：、（）")
		if field == "" {
			continue
		}
		if containsCJK(field) {
			rawTerms = append(rawTerms, splitCJKQueryTerms(field)...)
		} else if utf8.RuneCountInString(field) >= 3 {
			rawTerms = append(rawTerms, field)
		}
	}

	seen := make(map[string]struct{}, len(rawTerms))
	terms := make([]string, 0, len(rawTerms))
	for _, term := range rawTerms {
		if utf8.RuneCountInString(term) < 3 {
			continue
		}
		if _, ok := seen[term]; ok {
			continue
		}
		seen[term] = struct{}{}
		terms = append(terms, term)
	}
	// Bound strict and fallback query sizes while sampling across long queries.
	if len(terms) > 12 {
		limited := make([]string, 0, 12)
		for i := 0; i < 12; i++ {
			index := i * (len(terms) - 1) / 11
			limited = append(limited, terms[index])
		}
		terms = limited
	}
	if len(terms) == 0 {
		return "", ""
	}
	quoted := make([]string, 0, len(terms))
	for _, term := range terms {
		quoted = append(quoted, "\""+strings.ReplaceAll(term, "\"", "\"\"")+"\"")
	}
	strict = strings.Join(quoted, " AND ")
	if len(quoted) < 3 {
		return strict, strict
	}
	// Require at least two distinct terms in the fallback. A plain OR query
	// is too permissive: one generic word can surface unrelated records.
	pairs := make([]string, 0, len(quoted)*(len(quoted)-1)/2)
	for i := 0; i < len(quoted); i++ {
		for j := i + 1; j < len(quoted); j++ {
			pairs = append(pairs, "("+quoted[i]+" AND "+quoted[j]+")")
		}
	}
	return strict, strings.Join(pairs, " OR ")
}

func containsCJK(value string) bool {
	for _, r := range value {
		if isCJKRune(r) {
			return true
		}
	}
	return false
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

// splitCJKQueryTerms extracts overlapping trigrams from CJK runs and retains
// ordinary non-CJK words in mixed-language queries.
func splitCJKQueryTerms(value string) []string {
	var terms []string
	var run []rune
	var runIsCJK bool
	flush := func() {
		if len(run) >= 3 {
			if runIsCJK {
				for i := 0; i+3 <= len(run); i++ {
					terms = append(terms, string(run[i:i+3]))
				}
			} else {
				terms = append(terms, string(run))
			}
		}
		run = nil
	}
	for _, r := range value {
		if unicode.IsPunct(r) || unicode.IsSpace(r) {
			flush()
			continue
		}
		isCJK := isCJKRune(r)
		if len(run) > 0 && isCJK != runIsCJK {
			flush()
		}
		if len(run) == 0 {
			runIsCJK = isCJK
		}
		run = append(run, r)
	}
	flush()
	return terms
}

// Search combines SessionEvent and explicitly opted-in Artifact evidence.
// Each independent FTS index contributes an ordinal rank; reciprocal-rank fusion
// avoids comparing BM25 scores produced by different corpora.
func (s *Store) Search(ctx context.Context, workspaceID, query string, limit int) ([]api.MemoryHit, error) {
	if ctx == nil {
		return nil, errors.New("memory search context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("workspace_id is required for memory search")
	}
	if len(query) > maxMemorySearchQueryBytes {
		return nil, fmt.Errorf("memory search query exceeds %d bytes", maxMemorySearchQueryBytes)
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

	eventHits, err := s.SearchEvents(ctx, workspaceID, query, limit)
	if err != nil {
		return nil, err
	}
	artifactHits, err := s.SearchArtifactMemory(ctx, workspaceID, query, limit)
	if err != nil {
		return nil, err
	}

	const rrfConstant = 60.0
	type rankedHit struct {
		hit   api.MemoryHit
		score float64
		key   string
	}
	merged := make([]rankedHit, 0, len(eventHits)+len(artifactHits))
	positions := make(map[string]int, len(eventHits)+len(artifactHits))
	add := func(hit api.MemoryHit, kind api.MemoryEvidenceKind, sourceID string, position int) {
		key := string(kind) + ":" + sourceID
		if existing, ok := positions[key]; ok {
			merged[existing].score += 1 / (rrfConstant + float64(position+1))
			return
		}
		hit.EvidenceKind = kind
		hit.SourceID = sourceID
		positions[key] = len(merged)
		merged = append(merged, rankedHit{
			hit: hit, score: 1 / (rrfConstant + float64(position+1)), key: key,
		})
	}
	for i, eventHit := range eventHits {
		add(api.MemoryHit{
			EvidenceKind: api.MemoryEvidenceSessionEvent,
			SourceID:     eventHit.Event.ID,
			JobID:        eventHit.JobID, EventID: eventHit.Event.ID,
			SessionID: eventHit.Event.SessionID, Seq: eventHit.Event.Seq,
			Kind: eventHit.Event.Kind, Time: eventHit.Event.Time,
			Payload: eventHit.Event.Payload, Rank: eventHit.Rank,
		}, api.MemoryEvidenceSessionEvent, eventHit.Event.ID, i)
	}
	for i, artifactHit := range artifactHits {
		add(artifactHit, api.MemoryEvidenceArtifact, artifactHit.SourceID, i)
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].score != merged[j].score {
			return merged[i].score > merged[j].score
		}
		if !merged[i].hit.Time.Equal(merged[j].hit.Time) {
			return merged[i].hit.Time.After(merged[j].hit.Time)
		}
		return merged[i].key < merged[j].key
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	out := make([]api.MemoryHit, 0, len(merged))
	for _, item := range merged {
		// Rank now represents the fused relevance score, not either source's
		// incomparable raw BM25 value.
		item.hit.Rank = item.score
		out = append(out, item.hit)
	}
	return out, nil
}
