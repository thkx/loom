package ctl

import (
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/thkx/loom/plugins/store/sqlite"
)

type jobsPageData struct {
	Jobs    []sqlite.JobSummary
	Refresh bool
}

var jobsPageTemplate = template.Must(template.New("jobs").Funcs(template.FuncMap{
	"jobURL": func(id string) string { return "/ui/execution?job=" + url.QueryEscape(id) },
}).Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="10">{{end}}
<title>Loom · Jobs</title>
<style>
:root{color-scheme:dark;--bg:#101318;--panel:#191f28;--line:#2b3441;--muted:#9aa7b7;--text:#edf2f8;--accent:#8eb8ff}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:1050px;margin:0 auto;padding:32px 20px 64px}.eyebrow{color:var(--accent);font-size:12px;letter-spacing:.12em;text-transform:uppercase}
h1{font-size:clamp(25px,4vw,36px);line-height:1.2;margin:8px 0 8px}.muted{color:var(--muted)}.panel{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:18px;margin-top:18px}
.job{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:12px;padding:14px 0;border-bottom:1px solid var(--line)}.job:last-child{border:0}
.task{font-weight:600;overflow-wrap:anywhere}.meta{font-size:13px;color:var(--muted);display:flex;gap:12px;flex-wrap:wrap;margin-top:5px}
.status{display:inline-block;border:1px solid var(--line);border-radius:99px;padding:3px 10px;font-size:12px;height:max-content}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
@media(max-width:560px){main{padding:22px 14px 48px}.panel{padding:14px}.job{grid-template-columns:1fr}.status{justify-self:start}}
</style>
</head>
<body><main>
<div class="eyebrow">Loom / Workspace</div>
<h1>Job history</h1>
<nav><a href="/">New goal</a></nav>
<p class="muted">任务提交、执行状态与详细执行记录。选择任务可查看 Agent 活动、委派关系和 Token 用量。</p>
<section class="panel">
{{if .Jobs}}
{{range .Jobs}}<article class="job">
<div><div class="task">{{if .Task}}{{.Task}}{{else}}(empty task preview){{end}}</div>
<div class="meta"><span>Job {{.ID}}</span><span>Agent {{if .Agent}}{{.Agent}}{{else}}—{{end}}</span><span>Created {{.CreatedAt.Format "2006-01-02 15:04:05"}}</span>{{if .EndedAt}}<span>Ended {{.EndedAt.Format "2006-01-02 15:04:05"}}</span>{{end}}</div>
</div>
<div><span class="status">{{.Status}}</span><p><a href="{{jobURL .ID}}">View execution →</a></p></div>
</article>{{end}}
{{else}}<p class="muted">No jobs yet. Submit a task through the local POST /jobs endpoint.</p>{{end}}
</section>
<p class="muted">Read-only view · {{if .Refresh}}Refreshes every 10 seconds while jobs are queued, claimed, or running{{else}}Refresh the page to check for new jobs{{end}}.</p>
</main></body></html>`))

func (s *Server) handleJobsPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.App == nil {
		http.Error(w, "job history is unavailable", http.StatusServiceUnavailable)
		return
	}
	history, ok := s.App.Store.(interface {
		ListJobSummariesForWorkspace(string, int) ([]sqlite.JobSummary, error)
	})
	if !ok {
		http.Error(w, "job history is unavailable", http.StatusServiceUnavailable)
		return
	}
	limit := 25
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			http.Error(w, "limit must be between 1 and 100", http.StatusBadRequest)
			return
		}
		limit = parsed
	}
	jobs, err := history.ListJobSummariesForWorkspace(s.App.WorkspaceID, limit)
	if err != nil {
		http.Error(w, "job history could not be loaded", http.StatusInternalServerError)
		return
	}
	refresh := false
	for _, job := range jobs {
		if job.Status == "queued" || job.Status == "claimed" || job.Status == "running" {
			refresh = true
			break
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := jobsPageTemplate.Execute(w, jobsPageData{Jobs: jobs, Refresh: refresh}); err != nil {
		return
	}
}
