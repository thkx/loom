// Package sqlite 的决策日志存取：实现 bandit.DecisionSink（WriteDecision），
// 加上供离线评估 CLI 用的 ReadDecisions/DecisionRoutes。原样迁移 agentflow
// internal/store/decisions.go 的 SQL 和字段映射。
package sqlite

import (
	"encoding/json"
	"log"
	"time"

	"github.com/thkx/loom/plugins/llm/bandit"
)

// WriteDecision 实现 bandit.DecisionSink。INSERT OR REPLACE：router.Router 会对同一个 ID
// 写两次——Do 时写一次只有 X/Cands/Probs/Action 的"待回填"版本，Feedback 时再写一次补上
// Executed/Quality/Cost/Reward，两次都是整行覆盖（调用方已经处理了"整行覆盖不能漏字段"的问题，
// 见 router.Router.Feedback 的注释，这里只管存）。
func (s *Store) WriteDecision(d *bandit.DecisionLog) error {
	x, _ := json.Marshal(d.X)
	c, _ := json.Marshal(d.Cands)
	p, _ := json.Marshal(d.Probs)
	ts := d.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	_, err := s.DB.Exec(`INSERT OR REPLACE INTO decisions
		(id,ts,feat_version,job,route,action,executed,x,cands,probs,quality,cost,reward)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, ts.UnixMilli(), bandit.FeatVersion, d.Job, d.Route, d.Action, d.Executed,
		string(x), string(c), string(p), d.Quality, d.Cost, d.Reward)
	return err
}

// ReadDecisions 按路由（为空表示全部）、当前特征版本、起始时间读取，按时间排序。
// 只读当前 bandit.FeatVersion 的记录——旧版本的特征维度/含义可能已经变了，混进来会让
// 离线评估的协变量对不上（见 schema.go 里 decisions 表注释）。
func (s *Store) ReadDecisions(route string, since time.Time) ([]bandit.DecisionLog, error) {
	q := `SELECT id,ts,COALESCE(job,''),route,action,COALESCE(executed,''),x,cands,probs,
		COALESCE(quality,0),COALESCE(cost,0),COALESCE(reward,0)
		FROM decisions WHERE feat_version=? AND ts>=?`
	args := []any{bandit.FeatVersion, since.UnixMilli()}
	if route != "" {
		q += ` AND route=?`
		args = append(args, route)
	}
	rows, err := s.DB.Query(q+` ORDER BY ts`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bandit.DecisionLog
	for rows.Next() {
		var d bandit.DecisionLog
		var ts int64
		var x, c, p string
		if err := rows.Scan(&d.ID, &ts, &d.Job, &d.Route, &d.Action, &d.Executed, &x, &c, &p,
			&d.Quality, &d.Cost, &d.Reward); err != nil {
			return nil, err
		}
		d.Time = time.UnixMilli(ts)
		json.Unmarshal([]byte(x), &d.X)
		json.Unmarshal([]byte(c), &d.Cands)
		json.Unmarshal([]byte(p), &d.Probs)
		out = append(out, d)
	}
	return out, rows.Err()
}

// DecisionRoutes 统计每条路由当前特征版本下有多少条决策日志，供 CLI 判断"够不够跑一次
// 离线评估"（agentflow 的经验值是至少 20 条）而不用先读一遍全部数据。
func (s *Store) DecisionRoutes() map[string]int {
	out := map[string]int{}
	rows, err := s.DB.Query(`SELECT route, COUNT(*) FROM decisions WHERE feat_version=? GROUP BY route`, bandit.FeatVersion)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r string
		var n int
		if rows.Scan(&r, &n) == nil {
			out[r] = n
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("[sqlite] DecisionRoutes: %v", err) // 只用于展示统计，返回已读到的部分
	}
	return out
}
