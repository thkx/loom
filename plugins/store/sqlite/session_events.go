// Package sqlite 的会话事件日志存取：docs/SESSION_LOG.md 设计的 session_events 表。
// 跟 facts.Row/dag.StepRow 是同一个模式（这个包已经在用：ListFacts 返回 facts.Row，
// LoadSteps 返回 dag.StepRow）——sqlite 包反过来 import 消费者包并直接使用它的行类型，
// 而不是自己再定义一个字段形状相同但类型不同的行类型，否则两者之间还需要一层转换代码，
// 纯粹多余（最初的实现确实多定义了一个 SessionEventRow，发现这个落差后改成直接用
// eventlog.Row，删掉了那层没必要的转换）。
package sqlite

import (
	"database/sql"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
)

// AppendEvent 在一个事务中写入 raw session event 和脱敏 search projection。
// session_events 是只追加的日志（docs/SESSION_LOG.md 的核心设计原则），所以这里没有
// ON CONFLICT 覆盖逻辑——和 SaveStep/Put 不一样，
// 同一个 (session_id, seq) 理论上不应该被写两次；如果调用方真的传了重复的
// (session_id, seq)，让它用主键 ID 冲突的方式报错，而不是静默覆盖，这样能第一时间
// 发现调用方的序号分配逻辑有 bug，而不是悄悄丢失一条历史记录。
func (s *Store) AppendEvent(e eventlog.Row) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := appendEventTx(tx, e); err != nil {
		return err
	}
	return tx.Commit()
}

// appendEventTx writes both the authoritative raw event and its redacted
// search projection using the caller's transaction.
func appendEventTx(tx *sql.Tx, e eventlog.Row) error {
	return appendEventTxExec(tx, tx, e)
}

// appendEventTxPrepared is the import hot-path variant. The statements are
// prepared once for the enclosing transaction and reused for every event.
func appendEventTxPrepared(raw, projection *sql.Stmt, e eventlog.Row) error {
	return appendEventTxExec(raw, projection, e)
}

type eventExec interface {
	Exec(query string, args ...any) (sql.Result, error)
}

type eventStmtExec interface {
	Exec(args ...any) (sql.Result, error)
}

func appendEventTxExec(raw, projection any, e eventlog.Row) error {
	ts := e.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	var result sql.Result
	var err error
	if stmt, ok := raw.(*sql.Tx); ok {
		result, err = stmt.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
			VALUES(?,?,?,?,?,?)`, e.ID, e.SessionID, e.Seq, e.Kind, ts.UnixMilli(), e.Payload)
	} else {
		result, err = raw.(*sql.Stmt).Exec(e.ID, e.SessionID, e.Seq, e.Kind, ts.UnixMilli(), e.Payload)
	}
	if err != nil {
		return err
	}
	rowid, err := result.LastInsertId()
	if err != nil {
		return err
	}
	projectionPayload := redactMemoryPayload(e.Payload)
	if stmt, ok := projection.(*sql.Tx); ok {
		_, err = stmt.Exec(`INSERT INTO session_event_search_projection(rowid,event_id,session_id,kind,payload)
			VALUES(?,?,?,?,?)`, rowid, e.ID, e.SessionID, e.Kind, projectionPayload)
	} else {
		_, err = projection.(*sql.Stmt).Exec(rowid, e.ID, e.SessionID, e.Kind, projectionPayload)
	}
	return err
}

// LoadEvents 按 session_id 读出全部事件，按 seq 升序——docs/SESSION_LOG.md 第2.2节：
// 一个会话的事件量级不会大到需要分页，这里不做范围查询/LIMIT。
func (s *Store) LoadEvents(sessionID string) ([]eventlog.Row, error) {
	rows, err := s.DB.Query(`SELECT id, session_id, seq, kind, ts, payload
		FROM session_events WHERE session_id=? ORDER BY seq ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []eventlog.Row
	for rows.Next() {
		var r eventlog.Row
		var ts int64
		if err := rows.Scan(&r.ID, &r.SessionID, &r.Seq, &r.Kind, &ts, &r.Payload); err != nil {
			return nil, err
		}
		r.Time = time.UnixMilli(ts)
		out = append(out, r)
	}
	return out, rows.Err()
}
