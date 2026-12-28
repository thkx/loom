// Package sqlite 实现 personal profile 下的默认 store.* Slot（文档第 12.3.1 节）：
// 单进程、单文件，原样迁移 agentflow internal/store 的 schema 和基础 Job 操作。
// team profile 换成 Postgres 实现时，只需提供同样的方法集，不改动调用方。
package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/facts"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY, task TEXT NOT NULL, status TEXT NOT NULL,
  workspace_id TEXT NOT NULL DEFAULT '', workspace_path TEXT NOT NULL DEFAULT '',
  spent REAL DEFAULT 0, error TEXT, result TEXT,
  created_at INTEGER NOT NULL, ended_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);

CREATE TABLE IF NOT EXISTS usage (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, day TEXT NOT NULL,
  job TEXT, agent TEXT, route TEXT, model TEXT,
  tok_in INTEGER, tok_out INTEGER, cost REAL, cost_known INTEGER NOT NULL DEFAULT 0, estimated INTEGER,
  call_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_usage_day ON usage(day);
CREATE INDEX IF NOT EXISTS idx_usage_job ON usage(job);

-- token_budget_accounts and token_budget_reservations are the durable accounting
-- authority for hard token ceilings. Unknown outcomes retain their reservation.
CREATE TABLE IF NOT EXISTS token_budget_accounts (
  name TEXT PRIMARY KEY,
  limit_tokens INTEGER NOT NULL CHECK (limit_tokens > 0),
  spent_tokens INTEGER NOT NULL DEFAULT 0 CHECK (spent_tokens >= 0),
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS token_budget_reservations (
  id TEXT PRIMARY KEY,
  account TEXT NOT NULL,
  reserved_tokens INTEGER NOT NULL CHECK (reserved_tokens > 0),
  actual_tokens INTEGER,
  status TEXT NOT NULL CHECK (status IN ('reserved', 'settled', 'unknown', 'released')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  FOREIGN KEY (account) REFERENCES token_budget_accounts(name)
);
CREATE INDEX IF NOT EXISTS idx_token_budget_reservations_account
  ON token_budget_reservations(account, status);

-- Local operator audit trail for explicit Token Budget administration.
CREATE TABLE IF NOT EXISTS token_budget_audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts INTEGER NOT NULL,
  actor TEXT NOT NULL,
  action TEXT NOT NULL,
  account TEXT NOT NULL,
  subject TEXT NOT NULL DEFAULT '',
  details TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_token_budget_audit_account_ts
  ON token_budget_audit(account, ts DESC, id DESC);

CREATE TABLE IF NOT EXISTS facts (
  job TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, source TEXT, agent TEXT,
  version INTEGER NOT NULL DEFAULT 1, updated_at INTEGER NOT NULL,
  PRIMARY KEY (job, key)
);

CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY, ts INTEGER, type TEXT, job TEXT, agent TEXT, data TEXT
);
CREATE INDEX IF NOT EXISTS idx_events_job ON events(job, id);

-- session_events：docs/SESSION_LOG.md 设计的会话事件日志（api.SessionEvent 的持久化）。
-- 和上面的 events 表是两个不同的东西：events 是从未被实际使用过的死 schema（已核实整个
-- 代码库没有一条 INSERT/SELECT 碰过它），这里新增一张表而不是复用它，是因为 events 的列
-- 形状本来就不对（没有 seq 列，没有 kind 概念）——复用一张死表的名字只会让人以为它曾经
-- 被用过，不如另起一个准确描述用途的名字。
-- seq 是同一个 session_id 内的序号（从 0 开始），回放/resume 按它排序，不依赖 ts 的精度
-- （同一毫秒内快速发生的多个事件，ts 可能相同，seq 保证顺序不丢）。
CREATE TABLE IF NOT EXISTS session_events (
  id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
  kind TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL,
  trace_id TEXT NOT NULL DEFAULT '', span_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_session_events_session ON session_events(session_id, seq);

-- steps：DAG 执行的步骤级状态，用于 resume（文档第 11.2 节、第 5.2 节）。
-- 新写入的 depends_on 使用带格式标记的 JSON 数组；旧数据库的 CSV 行按 legacy_csv 继续读取。
CREATE TABLE IF NOT EXISTS steps (
  job TEXT NOT NULL, id TEXT NOT NULL, agent TEXT, input TEXT NOT NULL DEFAULT '', status TEXT NOT NULL,
  output TEXT, error TEXT, depends_on TEXT,
  generation INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (job, id)
);
CREATE INDEX IF NOT EXISTS idx_steps_job ON steps(job);

-- dag_plans marks plans written through the atomic path. Legacy jobs without a
-- marker remain readable; marked jobs must have exactly the declared row count.
CREATE TABLE IF NOT EXISTS dag_plans (
  job TEXT PRIMARY KEY, step_count INTEGER NOT NULL, created_at INTEGER NOT NULL
);
-- Keep generation high-water marks for removed steps so a later replan cannot
-- accidentally reuse an old session-event history for the same step ID.
CREATE TABLE IF NOT EXISTS dag_step_generations (
  job TEXT NOT NULL, step_id TEXT NOT NULL, generation INTEGER NOT NULL,
  PRIMARY KEY (job, step_id)
);

CREATE TABLE IF NOT EXISTS delegation_plans (
  parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL,
  version INTEGER NOT NULL, plan_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (parent_job, tool_call_id)
);
CREATE TABLE IF NOT EXISTS delegation_tasks (
  parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL, task_id TEXT NOT NULL,
  ordinal INTEGER NOT NULL, child_job TEXT NOT NULL UNIQUE,
  task_json TEXT NOT NULL, status TEXT NOT NULL, report_json TEXT,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY (parent_job, tool_call_id, task_id),
  FOREIGN KEY (parent_job, tool_call_id)
    REFERENCES delegation_plans(parent_job, tool_call_id)
);
CREATE INDEX IF NOT EXISTS idx_delegation_tasks_parent
  ON delegation_tasks(parent_job, created_at, ordinal);
CREATE TABLE IF NOT EXISTS delegation_reviews (
  id TEXT PRIMARY KEY,
  parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL, task_id TEXT NOT NULL,
  child_job TEXT NOT NULL, artifact_ref TEXT NOT NULL, artifact_sha256 TEXT NOT NULL,
  verification_id TEXT NOT NULL DEFAULT '', artifact_set_sha256 TEXT NOT NULL DEFAULT '',
  criterion TEXT NOT NULL, outcome TEXT NOT NULL
    CHECK (outcome IN ('accepted', 'rejected', 'needs_work')),
  evidence TEXT NOT NULL, created_at INTEGER NOT NULL,
  FOREIGN KEY (parent_job, tool_call_id, task_id)
    REFERENCES delegation_tasks(parent_job, tool_call_id, task_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_delegation_reviews_task
  ON delegation_reviews(parent_job, tool_call_id, task_id, created_at);

CREATE TABLE IF NOT EXISTS delegation_verifications (
  id TEXT PRIMARY KEY,
  parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL, task_id TEXT NOT NULL,
  child_job TEXT NOT NULL, artifact_ref TEXT NOT NULL, artifact_sha256 TEXT NOT NULL,
  criterion TEXT NOT NULL, command TEXT NOT NULL, args_json TEXT NOT NULL,
  executor TEXT NOT NULL, isolated INTEGER NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('running', 'unknown', 'passed', 'failed', 'error')),
  exit_code INTEGER NOT NULL, stdout TEXT NOT NULL, stderr TEXT NOT NULL,
  stdout_sha256 TEXT NOT NULL, stderr_sha256 TEXT NOT NULL,
  stdout_truncated INTEGER NOT NULL, stderr_truncated INTEGER NOT NULL,
  error TEXT NOT NULL, started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL,
  FOREIGN KEY (parent_job, tool_call_id, task_id)
    REFERENCES delegation_tasks(parent_job, tool_call_id, task_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_delegation_verifications_task
  ON delegation_verifications(parent_job, tool_call_id, task_id, started_at);

-- policy_state：任意插件要跨进程重启保留的学习状态（比如 LinUCB 的岭回归参数），
-- 按名字存一份 JSON。version 变了说明状态的含义或维度变了，旧状态要当作不兼容丢弃
-- （原样迁移 agentflow internal/store 的同名表和 StateStore 接口）。
CREATE TABLE IF NOT EXISTS policy_state (
  name TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL, updated_at INTEGER NOT NULL
);

-- decisions：路由选择的决策日志，供离线评估（IPS/SNIPS/DR，plugins/llm/bandit/ope.go）使用，
-- 原样迁移 agentflow internal/store 的同名表。feat_version 对应写入时的 bandit.FeatVersion——
-- 特征含义/维度变了之后，旧记录的 X 和新代码的特征向量不是一回事，离线评估按版本过滤，
-- 不是直接删掉旧数据（它们仍然是历史事实，只是不该和新特征的记录混在一起算）。
CREATE TABLE IF NOT EXISTS decisions (
  id TEXT PRIMARY KEY, ts INTEGER NOT NULL, feat_version INTEGER, job TEXT,
  route TEXT, action TEXT, executed TEXT, x TEXT, cands TEXT, probs TEXT,
  quality REAL, cost REAL, reward REAL
);
CREATE INDEX IF NOT EXISTS idx_dec_route_ts ON decisions(route, ts);
CREATE INDEX IF NOT EXISTS idx_decisions_job ON decisions(job);

-- users：team profile 的 basic 认证用户表。password_hash 使用标准库 crypto/pbkdf2
-- 提供的 PBKDF2-HMAC-SHA256，哈希字段带算法前缀，salt/iterations 单独存储。
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, role TEXT NOT NULL,
  password_hash TEXT NOT NULL, salt TEXT NOT NULL, iterations INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_name ON users(name);
`

type Store struct{ DB *sql.DB }

func Open(path string) (*Store, error) {
	dsnPath := path
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		dsnPath = sqliteFileURI(path)
	}
	dsn := dsnPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureDelegationVerificationRunningStatus(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureDelegationVerificationReconciliationSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade delegation verification reconciliation schema: %w", err)
	}
	if err := ensureStepInputColumn(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "steps", "generation", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "steps", "depends_on_format", "TEXT NOT NULL DEFAULT 'legacy_csv'"); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade step dependency format: %w", err)
	}
	if err := ensureColumn(db, "jobs", "execution_mode", "TEXT NOT NULL DEFAULT 'live' CHECK (execution_mode IN ('live', 'archive'))"); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade job execution mode: %w", err)
	}
	if err := ensureJobWorkspaceColumns(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "usage", "cost_known", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade usage cost-known status: %w", err)
	}
	if err := ensureColumn(db, "usage", "call_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade usage call identity: %w", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_call_id ON usage(call_id) WHERE call_id <> ''`); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade usage call identity index: %w", err)
	}
	if err := ensureColumn(db, "jobs", "agent", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureColumn(db, "jobs", "trace_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, err
	}
	for _, column := range []string{"trace_id", "span_id"} {
		if err := ensureColumn(db, "session_events", column, "TEXT NOT NULL DEFAULT ''"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := ensureSessionEventSequenceIndex(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureSessionEventFTS(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureArtifactSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade artifact schema: %w", err)
	}
	if err := ensureDerivedMemorySchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade derived memory schema: %w", err)
	}
	if err := ensureChildArtifactAcceptanceSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade Child artifact acceptance schema: %w", err)
	}
	if err := ensureDelegationVerificationArtifactSet(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade delegation verification artifact sets: %w", err)
	}
	if err := ensureColumn(db, "delegation_reviews", "verification_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade delegation review verification identity: %w", err)
	}
	if err := ensureColumn(db, "delegation_reviews", "artifact_set_sha256", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade delegation review artifact set digest: %w", err)
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_jobs_workspace_created ON jobs(workspace_id, created_at DESC)"); err != nil {
		db.Close()
		return nil, err
	}
	// Raw session events may contain user code and tool output. Keep the local
	// database owner-readable only on Unix-like systems; Windows uses its ACLs.
	if runtime.GOOS != "windows" && path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.Chmod(path, 0o600); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{DB: db}, nil
}

// ensureStepInputColumn upgrades databases created before DAG steps persisted
// their original input. SQLite has no portable ADD COLUMN IF NOT EXISTS, so
// inspect the table first and only run the ALTER for legacy databases.
func ensureStepInputColumn(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(steps)")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "input" {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = db.Exec("ALTER TABLE steps ADD COLUMN input TEXT NOT NULL DEFAULT ''")
	return err
}

func (s *Store) Close() error { return s.DB.Close() }

// RecoverJob repairs only one Job after the caller has acquired that Job's execution lock.
// It deliberately does not inspect or mutate any other Job: another Loom process may still
// be executing those Jobs. The transaction keeps the Job and its running Steps consistent.
func (s *Store) RecoverJob(jobID string) (int64, error) {
	if strings.TrimSpace(jobID) == "" {
		return 0, fmt.Errorf("job ID is required")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin recovery for job %s: %w", jobID, err)
	}
	defer tx.Rollback()

	result, err := tx.Exec(`UPDATE jobs SET status='failed', error='process restarted', ended_at=?
		WHERE id=? AND status IN ('running','claimed') AND execution_mode='live'`, time.Now().Unix(), jobID)
	if err != nil {
		return 0, fmt.Errorf("recover job %s: %w", jobID, err)
	}
	recovered, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count recovered job %s: %w", jobID, err)
	}
	// Only recover child state when this call actually recovered the Parent Job.
	// A completed or concurrently active Job must retain its in-flight attempts.
	if recovered > 0 {
		if _, err := tx.Exec(`UPDATE delegation_verifications
			SET status='unknown', error='process restarted before verification result was committed', finished_at=?
			WHERE parent_job=? AND status='running'`, time.Now().UTC().UnixMilli(), jobID); err != nil {
			return 0, fmt.Errorf("mark interrupted verification attempts for Job %s: %w", jobID, err)
		}
		if _, err := tx.Exec(`UPDATE steps SET status='pending'
			WHERE job=? AND status='running'
			AND EXISTS (SELECT 1 FROM jobs WHERE id=? AND status='failed' AND execution_mode='live')`, jobID, jobID); err != nil {
			return 0, fmt.Errorf("reset running steps for job %s: %w", jobID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit recovery for job %s: %w", jobID, err)
	}
	return recovered, nil
}

// Recover 进程重启后，把中断的任务标记为失败（对应文档第 11.2 节"崩溃/中断"场景的最小实现；
// 完整的步骤级快照/回滚留给 M3+ 阶段）。
// Recover performs a database-wide, unlocked recovery of running Jobs.
//
// Deprecated: this is unsafe when another Loom process may be executing Jobs.
// Prefer RecoverJob for one Job after acquiring its canonical execution lock.
// Use this method only when the caller has exclusive ownership of the database.
func (s *Store) Recover() (int64, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Repair steps only for Jobs that are actually interrupted live executions.
	// Keep both changes in one transaction so a failed step repair cannot leave
	// a partially recovered Job. Archive Jobs are immutable historical records.
	if _, err := tx.Exec(`UPDATE steps SET status='pending'
		WHERE status='running' AND job IN (
			SELECT id FROM jobs WHERE status='running' AND execution_mode='live'
		)`); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE delegation_verifications
		SET status='unknown', error='process restarted before verification result was committed', finished_at=?
		WHERE status='running' AND parent_job IN (
			SELECT id FROM jobs WHERE status='running' AND execution_mode='live'
		)`, time.Now().UTC().UnixMilli()); err != nil {
		return 0, err
	}
	r, err := tx.Exec(`UPDATE jobs SET status='failed', error='process restarted', ended_at=?
		WHERE status='running' AND execution_mode='live'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	recovered, err := r.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return recovered, nil
}

// StartClaimedJob is called only after the worker has acquired the JobLock.
// It closes the claim-to-execution handoff: Resume can safely recover a claimed
// Job only when it wins the same lock before a worker begins execution.
func (s *Store) StartClaimedJob(id string) error {
	result, err := s.DB.Exec("UPDATE jobs SET status='running' WHERE id=? AND status='claimed' AND execution_mode='live'", id)
	if err != nil {
		return fmt.Errorf("start claimed Job %s: %w", id, err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect claimed Job start %s: %w", id, err)
	}
	if updated != 1 {
		return fmt.Errorf("Job %s is not in claimed state", id)
	}
	return nil
}

func (s *Store) JobStart(id, task, workspaceID, workspacePath string) error {
	_, err := s.DB.Exec(`INSERT INTO jobs(id,task,status,workspace_id,workspace_path,created_at) VALUES(?,?,?,?,?,?)`,
		id, task, "running", workspaceID, workspacePath, time.Now().Unix())
	return err
}

// GetOrCreateJobTraceID assigns one stable trace identity to a durable Job.
// Existing identities win so concurrent entry points cannot split a Job across traces.
func (s *Store) GetOrCreateJobTraceID(id, candidate string) (string, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(candidate) == "" {
		return "", fmt.Errorf("job ID and candidate trace ID are required")
	}
	_, err := s.DB.Exec("UPDATE jobs SET trace_id=? WHERE id=? AND (trace_id IS NULL OR length(trace_id)=0)", candidate, id)
	if err != nil {
		return "", fmt.Errorf("persist trace identity for Job %s: %w", id, err)
	}
	var traceID string
	if err := s.DB.QueryRow("SELECT trace_id FROM jobs WHERE id=?", id).Scan(&traceID); err != nil {
		return "", fmt.Errorf("read trace identity for Job %s: %w", id, err)
	}
	if strings.TrimSpace(traceID) == "" {
		return "", fmt.Errorf("Job %s has no persisted trace identity", id)
	}
	return traceID, nil
}

// JobStatus returns the durable lifecycle state used to authorize Resume.
func (s *Store) JobStatus(id string) (string, error) {
	var status string
	if err := s.DB.QueryRow("SELECT status FROM jobs WHERE id=?", id).Scan(&status); err != nil {
		return "", err
	}
	return status, nil
}

func (s *Store) JobWorkspace(id string) (string, string, error) {
	var workspaceID, workspacePath string
	err := s.DB.QueryRow("SELECT workspace_id, workspace_path FROM jobs WHERE id=?", id).Scan(&workspaceID, &workspacePath)
	return workspaceID, workspacePath, err
}

// SetJobExecutionPath assigns the physical execution directory once. Repeating
// the same assignment is idempotent; changing an existing assignment is rejected.
func (s *Store) SetJobExecutionPath(id, executionPath string) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(executionPath) == "" {
		return fmt.Errorf("job ID and execution path are required")
	}
	if !filepath.IsAbs(executionPath) || filepath.Clean(executionPath) != executionPath {
		return fmt.Errorf("job execution path must be absolute and clean: %q", executionPath)
	}
	result, err := s.DB.Exec(`UPDATE jobs SET execution_path=?
		WHERE id=? AND (execution_path='' OR execution_path=?)`, executionPath, id, executionPath)
	if err != nil {
		return fmt.Errorf("assign execution path for Job %s: %w", id, err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect execution path assignment for Job %s: %w", id, err)
	}
	if updated > 0 {
		return nil
	}
	var existing string
	if err := s.DB.QueryRow("SELECT execution_path FROM jobs WHERE id=?", id).Scan(&existing); err != nil {
		return fmt.Errorf("read execution path for Job %s: %w", id, err)
	}
	if existing != executionPath {
		return fmt.Errorf("Job %s already has a different execution path assigned", id)
	}
	return nil
}

// JobExecutionPath returns the persisted physical execution directory.
func (s *Store) JobExecutionPath(id string) (string, error) {
	var executionPath string
	if err := s.DB.QueryRow("SELECT execution_path FROM jobs WHERE id=?", id).Scan(&executionPath); err != nil {
		return "", err
	}
	return executionPath, nil
}

// SetJobAgent persists the Agent definition name needed to resume a single-Agent Job.
func (s *Store) SetJobAgent(id, agent string) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(agent) == "" {
		return fmt.Errorf("job ID and Agent name are required")
	}
	result, err := s.DB.Exec("UPDATE jobs SET agent=? WHERE id=?", agent, id)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return fmt.Errorf("job %s does not exist", id)
	}
	return nil
}

// JobAgent returns the persisted Agent definition name for a Job.
func (s *Store) JobAgent(id string) (string, error) {
	var agent string
	if err := s.DB.QueryRow("SELECT agent FROM jobs WHERE id=?", id).Scan(&agent); err != nil {
		return "", err
	}
	if strings.TrimSpace(agent) == "" {
		return "", fmt.Errorf("job %s has no persisted Agent identity", id)
	}
	return agent, nil
}

func ensureJobWorkspaceColumns(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS job_workspace_snapshots (
		job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
		execution_path TEXT NOT NULL,
		source_root TEXT NOT NULL,
		source_commit TEXT NOT NULL,
		manifest_version INTEGER NOT NULL,
		manifest_digest TEXT NOT NULL,
		entries_json TEXT NOT NULL,
		allocation_state TEXT NOT NULL DEFAULT 'pending' CHECK (allocation_state IN ('pending','ready')),
		created_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("create Job workspace snapshot table: %w", err)
	}
	if err := ensureColumn(db, "job_workspace_snapshots", "allocation_state", "TEXT NOT NULL DEFAULT 'pending' CHECK (allocation_state IN ('pending','ready'))"); err != nil {
		return fmt.Errorf("upgrade Job workspace allocation state: %w", err)
	}
	for _, column := range []struct {
		name       string
		definition string
	}{
		{name: "workspace_id", definition: "TEXT NOT NULL DEFAULT ''"},
		{name: "workspace_path", definition: "TEXT NOT NULL DEFAULT ''"},
		{name: "execution_path", definition: "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureColumn(db, "jobs", column.name, column.definition); err != nil {
			return err
		}
	}
	return nil
}

// ensureSessionEventSequenceIndex upgrades legacy session event tables only
// after checking their existing history. Duplicate sequence numbers make replay
// order ambiguous; refuse to rewrite or discard those events automatically.
func ensureSessionEventSequenceIndex(db *sql.DB) error {
	var sessionID string
	var seq, count int
	err := db.QueryRow(`SELECT session_id, seq, COUNT(*)
		FROM session_events
		GROUP BY session_id, seq
		HAVING COUNT(*) > 1
		ORDER BY session_id, seq
		LIMIT 1`).Scan(&sessionID, &seq, &count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("inspect session event sequence history: %w", err)
	}
	if err == nil {
		return fmt.Errorf("cannot enforce unique session event sequence: session %q has %d events at seq %d; resolve the ambiguous history explicitly before reopening this database",
			sessionID, count, seq)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_session_events_session_seq
		ON session_events(session_id, seq)`); err != nil {
		return fmt.Errorf("create unique session event sequence index: %w", err)
	}
	return nil
}

func ensureColumn(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition)
	return err
}

func (s *Store) JobEnd(id, status string, spent float64, result any, errMsg string) error {
	switch status {
	case "done", "failed", "cancelled":
	default:
		return fmt.Errorf("finish job %s: unsupported terminal status %q", id, status)
	}
	b, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode job %s result: %w", id, err)
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin finish job %s: %w", id, err)
	}
	defer tx.Rollback()

	updated, err := tx.Exec(`UPDATE jobs SET status=?,spent=?,result=?,error=?,ended_at=?
		WHERE id=? AND status IN ('running','failed')`,
		status, spent, string(b), errMsg, time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("finish job %s: %w", id, err)
	}
	rows, err := updated.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect job %s terminal transition: %w", id, err)
	}
	if rows != 1 {
		return fmt.Errorf("job %s is missing or no longer finishable; terminal transition was not applied", id)
	}

	if status == "done" {
		var running int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM steps WHERE job=? AND status='running'`, id).Scan(&running); err != nil {
			return fmt.Errorf("inspect running steps before completing job %s: %w", id, err)
		}
		if running != 0 {
			return fmt.Errorf("cannot complete job %s while %d steps are still running", id, running)
		}
		var unfinishedDelegations int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM delegation_tasks
			WHERE parent_job=? AND status IN ('planned','running')`, id).Scan(&unfinishedDelegations); err != nil {
			return fmt.Errorf("inspect unfinished delegated tasks before completing job %s: %w", id, err)
		}
		if unfinishedDelegations != 0 {
			return fmt.Errorf("cannot complete job %s while %d delegated tasks are unfinished", id, unfinishedDelegations)
		}
		var activeChildJobs int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM delegation_tasks AS task
			JOIN jobs AS child ON child.id=task.child_job
			WHERE task.parent_job=? AND child.status NOT IN ('done','failed','cancelled')`, id).Scan(&activeChildJobs); err != nil {
			return fmt.Errorf("inspect active child jobs before completing job %s: %w", id, err)
		}
		if activeChildJobs != 0 {
			return fmt.Errorf("cannot complete job %s while %d delegated child jobs are non-terminal", id, activeChildJobs)
		}
	} else if _, err := tx.Exec(`UPDATE steps SET status='pending', updated_at=?
		WHERE job=? AND status='running'`, time.Now().Unix(), id); err != nil {
		return fmt.Errorf("reset running steps while finishing job %s: %w", id, err)
	}
	// Close any verification attempt whose executor result was not committed
	// before the Parent reached a terminal state. Keep this in the same
	// transaction as JobEnd so a crash cannot leave a terminal Job with a
	// misleadingly live verification attempt.
	if _, err := tx.Exec(`UPDATE delegation_verifications
		SET status='unknown', error='parent Job reached terminal state before verification result was committed', finished_at=?
		WHERE parent_job=? AND status='running'`, time.Now().UTC().UnixMilli(), id); err != nil {
		return fmt.Errorf("finalize unfinished verification attempts for Job %s: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit finish job %s: %w", id, err)
	}
	return nil
}

// JobResult returns the durable terminal snapshot needed to reconcile a child
// execution after its process or parent delegation was interrupted.
func (s *Store) JobResult(id string) (status string, result json.RawMessage, errMsg string, err error) {
	var storedResult, storedError sql.NullString
	err = s.DB.QueryRow(`SELECT status,result,error FROM jobs WHERE id=?`, id).
		Scan(&status, &storedResult, &storedError)
	if err != nil {
		return "", nil, "", err
	}
	if storedResult.Valid {
		result = json.RawMessage(storedResult.String)
		if !json.Valid(result) {
			return "", nil, "", fmt.Errorf("job %s has invalid persisted result JSON", id)
		}
	}
	if storedError.Valid {
		errMsg = storedError.String
	}
	return status, result, errMsg, nil
}

func (s *Store) RecordUsage(job, agent, route, model string, in, out int, cost float64, costKnown, estimated bool) error {
	return s.RecordUsageWithCallID("", job, agent, route, model, in, out, cost, costKnown, estimated)
}

// RecordUsageWithCallID writes one provider-call ledger row. A non-empty call ID
// is unique and retries are idempotent, so recovery never double-counts a call.
func (s *Store) RecordUsageWithCallID(callID, job, agent, route, model string, in, out int, cost float64, costKnown, estimated bool) error {
	now := time.Now()
	query := `INSERT INTO usage(ts,day,job,agent,route,model,tok_in,tok_out,cost,cost_known,estimated,call_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`
	if callID != "" {
		query += ` ON CONFLICT(call_id) WHERE call_id <> '' DO NOTHING`
	}
	_, err := s.DB.Exec(query, now.Unix(), now.Format("2006-01-02"), job, agent, route, model, in, out, cost, costKnown, estimated, callID)
	if err != nil {
		return fmt.Errorf("record model usage: %w", err)
	}
	if callID != "" {
		var storedJob, storedAgent, storedRoute, storedModel string
		var storedIn, storedOut int
		var storedCost float64
		var storedKnown, storedEstimated int
		if err := s.DB.QueryRow(`SELECT job,agent,route,model,tok_in,tok_out,cost,cost_known,estimated
			FROM usage WHERE call_id=?`, callID).Scan(&storedJob, &storedAgent, &storedRoute, &storedModel, &storedIn, &storedOut, &storedCost, &storedKnown, &storedEstimated); err != nil {
			return fmt.Errorf("verify model usage call %s: %w", callID, err)
		}
		wantKnown, wantEstimated := 0, 0
		if costKnown {
			wantKnown = 1
		}
		if estimated {
			wantEstimated = 1
		}
		if storedJob != job || storedAgent != agent || storedRoute != route || storedModel != model || storedIn != in || storedOut != out || storedCost != cost || storedKnown != wantKnown || storedEstimated != wantEstimated {
			return fmt.Errorf("conflicting usage payload for provider call %s", callID)
		}
	}
	return nil
}

// ReconcileJobUsageFromEvents repairs missing Usage rows from durable model-call
// events. The call-ID unique index makes repeated and partially completed passes safe.
func (s *Store) ReconcileJobUsageFromEvents(job string) (int, error) {
	rows, err := s.DB.Query(`SELECT session_id, payload FROM session_events
		WHERE (session_id=? OR substr(session_id,1,length(?)+1)=? || ':')
		AND kind=? ORDER BY session_id, seq`,
		job, job, job, string(api.EventModelCall))
	if err != nil {
		return 0, fmt.Errorf("load model-call events for usage reconciliation: %w", err)
	}
	type modelCallEvent struct {
		sessionID string
		payload   string
	}
	var events []modelCallEvent
	for rows.Next() {
		var event modelCallEvent
		if err := rows.Scan(&event.sessionID, &event.payload); err != nil {
			rows.Close()
			return 0, err
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	// Release the EventLog query connection before issuing any other database
	// query. Stores may have a one-connection pool; nesting LoadSteps/JobAgent
	// queries while rows remain open would wait forever for the held connection.
	if len(events) == 0 {
		return 0, nil
	}
	steps, err := s.LoadSteps(job)
	if err != nil {
		return 0, fmt.Errorf("load DAG steps for usage reconciliation Job %s: %w", job, err)
	}
	type modelCallPayload struct {
		Response api.Response `json:"response"`
	}
	type recoveredCall struct {
		usage api.UsageAccounting
		agent string
	}
	var recovered []recoveredCall
	jobAgent := ""
	jobAgentLoaded := false
	for _, stored := range events {
		var event modelCallPayload
		if err := json.Unmarshal([]byte(stored.payload), &event); err != nil {
			return 0, fmt.Errorf("decode model-call event for usage reconciliation: %w", err)
		}
		if event.Response.Accounting == nil || event.Response.Accounting.CallID == "" {
			continue
		}
		agent := ""
		if stored.sessionID == job {
			if !jobAgentLoaded {
				jobAgent, err = s.JobAgent(job)
				if err != nil {
					return 0, fmt.Errorf("resolve Agent for usage reconciliation Job %s: %w", job, err)
				}
				jobAgentLoaded = true
			}
			agent = jobAgent
		} else {
			stepSession := strings.TrimPrefix(stored.sessionID, job+":")
			bestMatch := ""
			for stepID, step := range steps {
				if (stepSession == stepID || strings.HasPrefix(stepSession, stepID+":generation:")) && len(stepID) > len(bestMatch) {
					bestMatch = stepID
					agent = step.Agent
				}
			}
			// A step may have been removed by a later replan while its
			// durable model-call event remains. Preserve its accounting with
			// an explicit unknown Agent label rather than blocking Job completion.
			if bestMatch == "" || strings.TrimSpace(agent) == "" {
				agent = "unknown"
			}
		}
		recovered = append(recovered, recoveredCall{usage: *event.Response.Accounting, agent: agent})
	}
	reconciled := 0
	for _, call := range recovered {
		usage := call.usage
		if err := s.RecordUsageWithCallID(usage.CallID, job, call.agent, usage.Route, usage.Model, usage.InputTokens, usage.OutputTokens, usage.CostUSD, usage.CostKnown, usage.Estimated); err != nil {
			return reconciled, err
		}
		reconciled++
	}
	return reconciled, nil
}

// JobUsageCostForCompletion returns the known-cost subtotal and whether every
// usage row has known pricing. Unknown-priced calls remain visible in the usage
// ledger; they must not prevent an otherwise completed Job from reaching a
// terminal lifecycle state, nor be silently represented as part of the subtotal.
func (s *Store) JobUsageCostForCompletion(job string) (knownCost float64, complete bool, err error) {
	if err := s.DB.QueryRow(`SELECT COALESCE(SUM(CASE WHEN cost_known=1 THEN cost ELSE 0 END), 0),
		NOT EXISTS(SELECT 1 FROM usage WHERE job=? AND cost_known=0)
		FROM usage WHERE job=?`, job, job).Scan(&knownCost, &complete); err != nil {
		return 0, false, fmt.Errorf("summarize model usage for Job %s: %w", job, err)
	}
	return knownCost, complete, nil
}

// JobUsageCost returns the sum of successfully persisted model-call costs for one
// Job. It is an accounting projection, not a durable budget reservation balance.
// It remains strict and rejects incomplete pricing.
func (s *Store) JobUsageCost(job string) (float64, error) {
	cost, complete, err := s.JobUsageCostForCompletion(job)
	if err != nil {
		return 0, err
	}
	if !complete {
		return 0, fmt.Errorf("Job %s has usage record(s) with unknown model pricing", job)
	}
	return cost, nil
}

// ---------------- Steps（dag.StepSaver 实现，用于 resume） ----------------

// SaveStepAtGeneration updates an existing Step only when its generation still matches.
// The row must be created by SavePlan/SaveStep first; this is deliberately not an upsert.
func (s *Store) SaveStepAtGeneration(job, id, agent, input, status, output, errMsg string, dependsOn []string, generation int64) error {
	if generation < 0 {
		return fmt.Errorf("step generation must not be negative")
	}
	dep, err := encodeStepDependencies(dependsOn)
	if err != nil {
		return err
	}
	// This is a compare-and-swap update, not an upsert. In particular, a Step
	// removed by a concurrent replan must not be resurrected by an older
	// execution generation.
	result, err := s.DB.Exec(`UPDATE steps SET agent=?, input=?, status=?, output=?,
		error=?, depends_on=?, depends_on_format=?, updated_at=? WHERE job=? AND id=? AND generation=?`,
		agent, input, status, output, errMsg, dep, stepDependencyFormatJSONArray, time.Now().Unix(), job, id, generation)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect generation-guarded Step write: %w", err)
	}
	if changed != 1 {
		return fmt.Errorf("stale Step generation for job %s step %s: expected %d", job, id, generation)
	}
	return nil
}

// ResetSteps advances all affected generations and clears their current execution state
// in one transaction. EventLog history is deliberately retained for audit.
func (s *Store) ResetStepsWithDefinitions(job string, steps []dag.PlanStep) (map[string]int64, error) {
	if strings.TrimSpace(job) == "" || len(steps) == 0 {
		return nil, fmt.Errorf("job ID and at least one Step definition are required")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin definition-checked Step reset: %w", err)
	}
	defer tx.Rollback()

	generations := make(map[string]int64, len(steps))
	seen := make(map[string]struct{}, len(steps))
	for _, step := range steps {
		if strings.TrimSpace(step.ID) == "" {
			return nil, fmt.Errorf("Step ID must not be empty")
		}
		if _, ok := seen[step.ID]; ok {
			return nil, fmt.Errorf("duplicate Step ID %q", step.ID)
		}
		seen[step.ID] = struct{}{}

		var agent, input, status, dependencyFormat string
		var dependsOn sql.NullString
		if err := tx.QueryRow(`SELECT agent,input,depends_on,depends_on_format,status FROM steps WHERE job=? AND id=?`, job, step.ID).
			Scan(&agent, &input, &dependsOn, &dependencyFormat, &status); err != nil {
			return nil, fmt.Errorf("inspect persisted Step %s before reset: %w", step.ID, err)
		}
		persistedDependencies, err := decodeStepDependencies(step.ID, dependsOn.String, dependencyFormat)
		if err != nil {
			return nil, fmt.Errorf("decode persisted Step %s before reset: %w", step.ID, err)
		}
		if agent != step.Agent || input != step.Input || !equalStepDependencies(persistedDependencies, step.DependsOn) {
			return nil, fmt.Errorf("persisted Step %s definition differs from in-memory DAG", step.ID)
		}
		if status == "running" {
			return nil, fmt.Errorf("cannot reset running Step %s for job %s", step.ID, job)
		}
		result, err := tx.Exec(`UPDATE steps SET generation=generation+1,status='pending',output='',error='',updated_at=?
			WHERE job=? AND id=? AND status!='running'`, time.Now().Unix(), job, step.ID)
		if err != nil {
			return nil, fmt.Errorf("reset Step %s: %w", step.ID, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("inspect reset Step %s: %w", step.ID, err)
		}
		if changed != 1 {
			return nil, fmt.Errorf("cannot reset Step %s for job %s", step.ID, job)
		}
		var generation int64
		if err := tx.QueryRow("SELECT generation FROM steps WHERE job=? AND id=?", job, step.ID).Scan(&generation); err != nil {
			return nil, fmt.Errorf("read reset generation for Step %s: %w", step.ID, err)
		}
		generations[step.ID] = generation
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit definition-checked Step reset: %w", err)
	}
	return generations, nil
}

func (s *Store) ResetSteps(job string, ids []string) (map[string]int64, error) {
	if strings.TrimSpace(job) == "" || len(ids) == 0 {
		return nil, fmt.Errorf("job ID and at least one Step ID are required")
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("Step ID must not be empty")
		}
		if _, ok := seen[id]; ok {
			return nil, fmt.Errorf("duplicate Step ID %q", id)
		}
		seen[id] = struct{}{}
	}

	tx, err := s.DB.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin Step reset: %w", err)
	}
	defer tx.Rollback()

	generations := make(map[string]int64, len(ids))
	for _, id := range ids {
		var status string
		if err := tx.QueryRow("SELECT status FROM steps WHERE job=? AND id=?", job, id).Scan(&status); err != nil {
			return nil, fmt.Errorf("inspect Step %s before reset: %w", id, err)
		}
		if status == "running" {
			return nil, fmt.Errorf("cannot reset running Step %s for job %s", id, job)
		}
		result, err := tx.Exec(`UPDATE steps
			SET generation=generation+1, status='pending', output='', error='', updated_at=?
			WHERE job=? AND id=? AND status!='running'`, time.Now().Unix(), job, id)
		if err != nil {
			return nil, fmt.Errorf("reset Step %s: %w", id, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("inspect reset Step %s: %w", id, err)
		}
		if changed != 1 {
			return nil, fmt.Errorf("cannot reset missing Step %s for job %s", id, job)
		}
		var generation int64
		if err := tx.QueryRow("SELECT generation FROM steps WHERE job=? AND id=?", job, id).Scan(&generation); err != nil {
			return nil, fmt.Errorf("read reset generation for Step %s: %w", id, err)
		}
		generations[id] = generation
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit Step reset: %w", err)
	}
	return generations, nil
}

func (s *Store) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	dep, err := encodeStepDependencies(dependsOn)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(`INSERT INTO steps(job,id,agent,input,status,output,error,depends_on,depends_on_format,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(job,id) DO UPDATE SET agent=excluded.agent, input=excluded.input,
		status=excluded.status, output=excluded.output, error=excluded.error,
		depends_on=excluded.depends_on, depends_on_format=excluded.depends_on_format,
		updated_at=excluded.updated_at`,
		job, id, agent, input, status, output, errMsg, dep, stepDependencyFormatJSONArray, time.Now().Unix())
	return err
}

// SavePlan atomically publishes all DAG step definitions and a completeness marker.
// Existing step states are preserved; only missing rows are inserted.
func (s *Store) SavePlan(job string, plan []dag.PlanStep) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	planByID := make(map[string]dag.PlanStep, len(plan))
	for _, step := range plan {
		if step.ID == "" {
			return fmt.Errorf("DAG plan contains an empty step ID")
		}
		if _, exists := planByID[step.ID]; exists {
			return fmt.Errorf("DAG plan contains duplicate step ID %q", step.ID)
		}
		planByID[step.ID] = step
	}

	rows, err := tx.Query(`SELECT id,agent,input,depends_on,depends_on_format,status,generation FROM steps WHERE job=?`, job)
	if err != nil {
		return fmt.Errorf("inspect existing DAG steps: %w", err)
	}
	type existingStep struct {
		id, input, dependencyFormat, status string
		agent, dependsOn                    sql.NullString
		generation                          int64
	}
	var existing []existingStep
	for rows.Next() {
		var step existingStep
		if err := rows.Scan(&step.id, &step.agent, &step.input, &step.dependsOn, &step.dependencyFormat, &step.status, &step.generation); err != nil {
			rows.Close()
			return fmt.Errorf("read existing DAG step: %w", err)
		}
		existing = append(existing, step)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate existing DAG steps: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close existing DAG steps: %w", err)
	}

	// Seed high-water marks from existing rows before changing the plan. The
	// generation ledger survives row deletion and protects IDs reused by later replans.
	for _, old := range existing {
		if _, err := tx.Exec(`INSERT INTO dag_step_generations(job,step_id,generation) VALUES(?,?,?)
			ON CONFLICT(job,step_id) DO UPDATE SET generation=MAX(generation,excluded.generation)`,
			job, old.id, old.generation); err != nil {
			return fmt.Errorf("seed generation for step %s: %w", old.id, err)
		}
	}

	for _, old := range existing {
		step, retained := planByID[old.id]
		oldDependencies, err := decodeStepDependencies(old.id, old.dependsOn.String, old.dependencyFormat)
		if err != nil {
			return fmt.Errorf("decode existing DAG step %s dependencies: %w", old.id, err)
		}
		changed := retained && (old.agent.String != step.Agent || old.input != step.Input ||
			!equalStepDependencies(oldDependencies, step.DependsOn))
		if !retained || changed {
			if old.status == string(dag.Done) {
				return fmt.Errorf("replan cannot remove or change completed step %s", old.id)
			}
			if _, err := tx.Exec(`UPDATE dag_step_generations SET generation=generation+1 WHERE job=? AND step_id=?`, job, old.id); err != nil {
				return fmt.Errorf("advance generation for superseded step %s: %w", old.id, err)
			}
			if changed {
				dep, err := encodeStepDependencies(step.DependsOn)
				if err != nil {
					return fmt.Errorf("encode replacement step %s dependencies: %w", old.id, err)
				}
				// StepID is the stable logical slot. Keep the row and its Artifact
				// provenance; the generation ledger distinguishes this new execution.
				if _, err := tx.Exec(`UPDATE steps SET agent=?,input=?,status=?,output='',error='',
					depends_on=?,depends_on_format=?,generation=(SELECT generation FROM dag_step_generations WHERE job=? AND step_id=?),updated_at=?
					WHERE job=? AND id=?`,
					step.Agent, step.Input, string(dag.Pending), dep, stepDependencyFormatJSONArray,
					job, old.id, time.Now().Unix(), job, old.id); err != nil {
					return fmt.Errorf("replace superseded DAG step %s: %w", old.id, err)
				}
			} else {
				// A removed logical slot may not be deleted while Artifact refs
				// still point at it. The SQLite guard aborts this transaction.
				if _, err := tx.Exec(`DELETE FROM steps WHERE job=? AND id=?`, job, old.id); err != nil {
					return fmt.Errorf("remove superseded DAG step %s: %w", old.id, err)
				}
			}
		}
	}

	for _, step := range plan {
		dep, err := encodeStepDependencies(step.DependsOn)
		if err != nil {
			return fmt.Errorf("encode plan step %s dependencies: %w", step.ID, err)
		}
		_, err = tx.Exec(`INSERT INTO steps(job,id,agent,input,status,output,error,depends_on,depends_on_format,generation,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,COALESCE((SELECT generation FROM dag_step_generations WHERE job=? AND step_id=?),0),?)
			ON CONFLICT(job,id) DO NOTHING`,
			job, step.ID, step.Agent, step.Input, string(dag.Pending), "", "", dep, stepDependencyFormatJSONArray,
			job, step.ID, time.Now().Unix())
		if err != nil {
			return fmt.Errorf("insert plan step %s: %w", step.ID, err)
		}

		var agent, input, dependencyFormat string
		var dependsOn sql.NullString
		if err := tx.QueryRow(`SELECT agent,input,depends_on,depends_on_format FROM steps WHERE job=? AND id=?`, job, step.ID).
			Scan(&agent, &input, &dependsOn, &dependencyFormat); err != nil {
			return fmt.Errorf("verify plan step %s: %w", step.ID, err)
		}
		persistedDependencies, err := decodeStepDependencies(step.ID, dependsOn.String, dependencyFormat)
		if err != nil {
			return fmt.Errorf("verify plan step %s dependencies: %w", step.ID, err)
		}
		if agent != step.Agent || input != step.Input || !equalStepDependencies(persistedDependencies, step.DependsOn) {
			return fmt.Errorf("persisted step %s conflicts with requested DAG plan", step.ID)
		}
	}

	var persistedCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM steps WHERE job=?`, job).Scan(&persistedCount); err != nil {
		return fmt.Errorf("count persisted DAG steps: %w", err)
	}
	if persistedCount != len(plan) {
		return fmt.Errorf("persisted DAG plan has %d rows, requested plan has %d steps", persistedCount, len(plan))
	}
	if _, err := tx.Exec(`INSERT INTO dag_plans(job,step_count,created_at) VALUES(?,?,?)
		ON CONFLICT(job) DO UPDATE SET step_count=excluded.step_count, created_at=excluded.created_at`,
		job, len(plan), time.Now().Unix()); err != nil {
		return fmt.Errorf("write DAG plan completeness marker: %w", err)
	}
	return tx.Commit()
}

// ValidatePlan rejects incomplete plans created by the atomic persistence path.
// Jobs predating the marker table remain on the legacy compatibility path.
func (s *Store) ValidatePlan(job string, actualSteps int) error {
	var expected int
	err := s.DB.QueryRow(`SELECT step_count FROM dag_plans WHERE job=?`, job).Scan(&expected)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if expected != actualSteps {
		return fmt.Errorf("DAG plan %s is incomplete: expected %d steps, found %d", job, expected, actualSteps)
	}
	return nil
}

func (s *Store) LoadSteps(job string) (map[string]dag.StepRow, error) {
	rows, err := s.DB.Query(`SELECT id, agent, input, status, output, error, depends_on, depends_on_format, generation FROM steps WHERE job=?`, job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]dag.StepRow{}
	for rows.Next() {
		var id, input, status, dependencyFormat string
		var agent, output, errMsg, dep sql.NullString
		var generation int64
		if err := rows.Scan(&id, &agent, &input, &status, &output, &errMsg, &dep, &dependencyFormat, &generation); err != nil {
			return nil, err
		}
		dependencies, err := decodeStepDependencies(id, dep.String, dependencyFormat)
		if err != nil {
			return nil, err
		}
		out[id] = dag.StepRow{Agent: agent.String, Input: input, Status: status, Output: output.String, Error: errMsg.String, DependsOn: dependencies, Generation: generation}
	}
	return out, rows.Err()
}

// IncompleteJobs 返回状态仍是 running 的任务 id（配合 LoadSteps 实现 resume：
// 任务本身在 Recover() 里已经被标记失败，这里是给"显式恢复某个任务"的命令用，
// 比如 `loom resume <job>` 从标记失败的任务里把已完成步骤的结果捞出来重新接着跑）。
// JobExecutionMode reports whether a Job is executable work or immutable history.
func (s *Store) JobExecutionMode(id string) (string, error) {
	var mode string
	err := s.DB.QueryRow(`SELECT execution_mode FROM jobs WHERE id=?`, id).Scan(&mode)
	return mode, err
}

func (s *Store) JobTask(id string) (string, error) {
	var task string
	err := s.DB.QueryRow(`SELECT task FROM jobs WHERE id=?`, id).Scan(&task)
	return task, err
}

// ---------------- FactStore 实现（api.FactStore） ----------------

func (s *Store) Put(job, key string, value json.RawMessage, source, agent string) (int, error) {
	var ver int
	err := s.DB.QueryRow(`SELECT version FROM facts WHERE job=? AND key=?`, job, key).Scan(&ver)
	if errors.Is(err, sql.ErrNoRows) {
		ver = 0
	} else if err != nil {
		return 0, err
	}
	ver++
	_, err = s.DB.Exec(`INSERT INTO facts(job,key,value,source,agent,version,updated_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(job,key) DO UPDATE SET value=excluded.value, source=excluded.source,
		agent=excluded.agent, version=excluded.version, updated_at=excluded.updated_at`,
		job, key, string(value), source, agent, ver, time.Now().Unix())
	return ver, err
}

func (s *Store) Get(job, key string) (json.RawMessage, int, bool, error) {
	var v string
	var ver int
	err := s.DB.QueryRow(`SELECT value, version FROM facts WHERE job=? AND key=?`, job, key).Scan(&v, &ver)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	return json.RawMessage(v), ver, true, nil
}

// ListFacts 按 key 前缀列出共享状态（配合 plugins/facts.Adapter 实现 api.FactStore.List）。
func (s *Store) ListFacts(job, prefix string) ([]facts.Row, error) {
	rows, err := s.DB.Query(`SELECT key, value, source, agent, version FROM facts
		WHERE job=? AND key LIKE ? ORDER BY key`, job, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []facts.Row
	for rows.Next() {
		var r facts.Row
		var v string
		if err := rows.Scan(&r.Key, &v, &r.Source, &r.Agent, &r.Version); err != nil {
			return nil, err
		}
		r.Value = json.RawMessage(v)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------------- 插件学习状态（bandit.StateStore 实现，用于 LinUCB 持久化） ----------------

// SaveState 把 v 序列化成 JSON 存起来；version 用来标记状态的"含义版本"，不是乐观锁。
func (s *Store) SaveState(name string, version int, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(`INSERT INTO policy_state(name,version,data,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET version=excluded.version, data=excluded.data, updated_at=excluded.updated_at`,
		name, version, string(b), time.Now().Unix())
	return err
}

// LoadState 按名字取回状态并反序列化进 v；version 和存的不一致（比如升级后特征维度变了）
// 就当作没有存过，返回 (false, nil)，让调用方从头学习，而不是报错或塞进不兼容的数据。
func (s *Store) LoadState(name string, version int, v any) (bool, error) {
	var ver int
	var data string
	err := s.DB.QueryRow(`SELECT version,data FROM policy_state WHERE name=?`, name).Scan(&ver, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ver != version {
		return false, nil
	}
	return true, json.Unmarshal([]byte(data), v)
}

// ---------------- users（plugins/auth/basic 消费，docs/TEAM_PROFILE.md 第3.2节） ----------------

// UserRow 是 users 表一行的内存表示——不直接用 api.User（那个类型没有密码哈希字段，
// 不应该让密码相关的字段出现在跨插件传递的通用身份类型里；plugins/auth/basic 自己
// 把 UserRow 转成 api.User 再往外传）。
type UserRow struct {
	ID, Name, Role     string
	PasswordHash, Salt string
	Iterations         int
}

// CreateUser 插入一个新用户；ID/Name 冲突时返回 sqlite 的 UNIQUE 约束错误（调用方
// 自己判断要不要把它转成"用户已存在"这种更友好的错误，这里不做额外包装）。
func (s *Store) CreateUser(u UserRow) error {
	_, err := s.DB.Exec(`INSERT INTO users(id,name,role,password_hash,salt,iterations,created_at)
		VALUES(?,?,?,?,?,?,?)`,
		u.ID, u.Name, u.Role, u.PasswordHash, u.Salt, u.Iterations, time.Now().Unix())
	return err
}

// UserByName 按用户名查一行；没找到返回 (UserRow{}, sql.ErrNoRows)，调用方（通常是
// Authenticate）用 errors.Is 判断，不是专门为这个方法定义一个新的 sentinel error——
// sql.ErrNoRows 已经是这个代码库里"没找到就返回这个标准错误"的既有习惯
// （LoadState 的 errors.Is(err, sql.ErrNoRows) 分支是同一个模式）。
func (s *Store) UserByName(name string) (UserRow, error) {
	var u UserRow
	u.Name = name
	err := s.DB.QueryRow(`SELECT id,role,password_hash,salt,iterations FROM users WHERE name=?`, name).
		Scan(&u.ID, &u.Role, &u.PasswordHash, &u.Salt, &u.Iterations)
	return u, err
}
