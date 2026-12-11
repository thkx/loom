package ctl

import (
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/thkx/loom/plugins/modelconfig"
	"github.com/thkx/loom/plugins/store/sqlite"
)

type homePageData struct {
	Jobs            []sqlite.JobSummary
	Refresh         bool
	ModelConfigured bool
}

var homePageTemplate = template.Must(template.New("home").Funcs(template.FuncMap{
	"jobURL":     func(id string) string { return "/ui/execution?job=" + url.QueryEscape(id) },
	"formatTime": func(value time.Time) string { return value.Format("2006-01-02 15:04:05") },
}).Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="10">{{end}}
<title>Loom · Autonomous Workspace</title>
<style>
:root{color-scheme:dark;--bg:#101318;--panel:#191f28;--line:#2b3441;--muted:#9aa7b7;--text:#edf2f8;--accent:#8eb8ff;--green:#7ed6a5}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:920px;margin:0 auto;padding:48px 22px 72px}.eyebrow{color:var(--accent);font-size:12px;letter-spacing:.12em;text-transform:uppercase}
h1{font-size:clamp(30px,5vw,46px);line-height:1.15;margin:12px 0}.lead{font-size:17px;color:var(--muted);max-width:680px}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:16px;padding:22px;margin-top:26px}
label{display:block;font-weight:650;margin-bottom:9px}textarea{display:block;width:100%;min-height:150px;resize:vertical;border:1px solid var(--line);border-radius:10px;background:#0f141b;color:var(--text);padding:14px;font:inherit}
textarea:focus{outline:2px solid var(--accent);outline-offset:2px}.hint{color:var(--muted);font-size:13px;margin:8px 0 16px}
button{border:0;border-radius:9px;background:var(--accent);color:#101318;font:inherit;font-weight:700;padding:11px 18px;cursor:pointer}button:disabled{opacity:.55;cursor:not-allowed}
nav{display:flex;gap:16px;flex-wrap:wrap;margin-top:16px}a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
h2{font-size:18px;margin:0 0 10px}.job{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:12px;padding:13px 0;border-bottom:1px solid var(--line)}.job:last-child{border:0}
.task{font-weight:600;overflow-wrap:anywhere}.meta{font-size:13px;color:var(--muted);display:flex;gap:12px;flex-wrap:wrap;margin-top:5px}.status{display:inline-block;border:1px solid var(--line);border-radius:99px;padding:3px 10px;font-size:12px;height:max-content}
@media(max-width:560px){main{padding:28px 14px 48px}.panel{padding:16px}.job{grid-template-columns:1fr}.status{justify-self:start}}
</style>
</head>
<body><main>
<div class="eyebrow">Loom / Autonomous Workspace</div>
<h1>What would you like to get done?</h1>
<p class="lead">Describe the outcome you want. Loom will interpret the goal, choose how to work, and organize any agents and tasks it needs. You do not need to design a workflow or choose an agent first.</p>
{{if not .ModelConfigured}}<section class="panel"><h2>Set up your model provider</h2><p class="hint">Add an API key and model ID before submitting your first goal.</p><a href="/ui/settings">Configure model →</a></section>{{end}}
<section class="panel">
<form method="post" action="/jobs">
<label for="task">Your goal</label>
<textarea id="task" name="task" maxlength="32768" required placeholder="For example: Review this repository, identify the highest-risk issues, fix the most important one, and run the relevant tests."></textarea>
<p class="hint">Tasks are queued for the Worker attached to this workspace. Keep the Worker running to start execution. You can follow progress and inspect results below.</p>
{{if .ModelConfigured}}<button type="submit">Submit goal</button>{{else}}<button type="submit" disabled>Configure a model to start</button>{{end}}
</form>
</section>
<section class="panel">
<h2>Recent work</h2>
{{if .Jobs}}
{{range .Jobs}}<article class="job">
<div><div class="task">{{if .Task}}{{.Task}}{{else}}(empty task preview){{end}}</div>
<div class="meta"><span>Job {{.ID}}</span><span>Agent {{if .Agent}}{{.Agent}}{{else}}—{{end}}</span><span>{{formatTime .CreatedAt}}</span></div></div>
<div><span class="status">{{.Status}}</span><p><a href="{{jobURL .ID}}">View execution →</a></p></div>
</article>{{end}}
{{else}}<p class="hint">No work submitted yet. Your first goal will appear here.</p>{{end}}
<nav><a href="/ui/jobs">View all jobs</a><a href="/ui/settings">Model settings</a></nav>
</section>
<p class="hint">Local workspace · Tasks and execution history stay scoped to this workspace.</p>
</main></body></html>`))

func (s *SubmissionServer) handleHomePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/ui" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.History == nil {
		http.Error(w, "job history is unavailable", http.StatusServiceUnavailable)
		return
	}
	jobs, err := s.History.ListJobSummariesForWorkspace(s.WorkspaceID, 10)
	if err != nil {
		http.Error(w, "job history could not be loaded", http.StatusInternalServerError)
		return
	}
	refresh := false
	modelConfigured := s.Settings != nil && s.Settings.Public().Configured
	for _, job := range jobs {
		if job.Status == "queued" || job.Status == "claimed" || job.Status == "running" {
			refresh = true
			break
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := homePageTemplate.Execute(w, homePageData{Jobs: jobs, Refresh: refresh, ModelConfigured: modelConfigured}); err != nil {
		return
	}
}
