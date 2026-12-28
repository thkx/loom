package ctl

import (
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

type executionTimelineEntry struct {
	Agent     string
	SessionID string
	Seq       int
	Time      time.Time
	Summary   string
}

type executionUsage struct {
	Calls              int
	Prompt             int
	Completion         int
	CacheHit           int
	CacheMiss          int
	Reasoning          int
	TokensAvailable    bool
	CacheAvailable     bool
	ReasoningAvailable bool
}

type executionAgentUsage struct {
	Agent string
	executionUsage
}

type executionPageData struct {
	executionview.View
	Timeline   []executionTimelineEntry
	Usage      executionUsage
	AgentUsage []executionAgentUsage
}

func buildExecutionTimeline(view executionview.View) []executionTimelineEntry {
	entries := make([]executionTimelineEntry, 0, len(view.Events))
	appendEvents := func(agent, sessionID string, events []executionview.Event) {
		for _, event := range events {
			entries = append(entries, executionTimelineEntry{
				Agent: agent, SessionID: sessionID, Seq: event.Seq,
				Time: event.Time, Summary: event.Summary,
			})
		}
	}
	parentAgent := view.Parent.Agent
	if parentAgent == "" {
		parentAgent = "Parent Agent"
	}
	appendEvents(parentAgent, view.Parent.ID, view.Events)
	for _, delegation := range view.Delegations {
		for _, child := range delegation.Children {
			agent := child.Execution.Task.Agent
			if agent == "" {
				agent = "Child Agent"
			}
			appendEvents(agent, child.Execution.ChildJobID, child.Events)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].Time.Equal(entries[j].Time) {
			return entries[i].Time.Before(entries[j].Time)
		}
		if entries[i].SessionID != entries[j].SessionID {
			return entries[i].SessionID < entries[j].SessionID
		}
		return entries[i].Seq < entries[j].Seq
	})
	return entries
}

func aggregateUsage(view executionview.View) (executionUsage, []executionAgentUsage) {
	byAgent := make(map[string]*executionUsage)
	total := executionUsage{TokensAvailable: true, CacheAvailable: true, ReasoningAvailable: true}
	add := func(agent string, events []executionview.Event) {
		for _, event := range events {
			if event.Kind != "model_call" {
				continue
			}
			u := event.Usage
			total.Calls++
			if u.TokenUsageAvailable {
				total.Prompt += u.Prompt
				total.Completion += u.Completion
			} else {
				total.TokensAvailable = false
			}
			if u.CacheUsageAvailable {
				total.CacheHit += u.CacheHit
				total.CacheMiss += u.CacheMiss
			} else {
				total.CacheAvailable = false
			}
			if u.ReasoningUsageAvailable {
				total.Reasoning += u.Reasoning
			} else {
				total.ReasoningAvailable = false
			}
			entry := byAgent[agent]
			if entry == nil {
				entry = &executionUsage{TokensAvailable: true, CacheAvailable: true, ReasoningAvailable: true}
				byAgent[agent] = entry
			}
			entry.Calls++
			if u.TokenUsageAvailable {
				entry.Prompt += u.Prompt
				entry.Completion += u.Completion
			} else {
				entry.TokensAvailable = false
			}
			if u.CacheUsageAvailable {
				entry.CacheHit += u.CacheHit
				entry.CacheMiss += u.CacheMiss
			} else {
				entry.CacheAvailable = false
			}
			if u.ReasoningUsageAvailable {
				entry.Reasoning += u.Reasoning
			} else {
				entry.ReasoningAvailable = false
			}
		}
	}
	parentAgent := view.Parent.Agent
	if parentAgent == "" {
		parentAgent = "Parent Agent"
	}
	add(parentAgent, view.Events)
	for _, delegation := range view.Delegations {
		for _, child := range delegation.Children {
			agent := child.Execution.Task.Agent
			if agent == "" {
				agent = "Child Agent"
			}
			add(agent, child.Events)
		}
	}
	if total.Calls == 0 {
		total.TokensAvailable = false
		total.CacheAvailable = false
		total.ReasoningAvailable = false
	}
	agents := make([]executionAgentUsage, 0, len(byAgent))
	for name, stats := range byAgent {
		agents = append(agents, executionAgentUsage{Agent: name, executionUsage: *stats})
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Agent < agents[j].Agent })
	return total, agents
}

var executionPageTemplate = template.Must(template.New("execution").Funcs(template.FuncMap{
	"add":  func(a, b int) int { return a + b },
	"join": strings.Join,
}).Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if or (eq .Parent.Status "queued") (eq .Parent.Status "claimed") (eq .Parent.Status "running")}}<meta http-equiv="refresh" content="15">{{end}}
<title>Loom · Execution</title>
<style>
:root{color-scheme:dark;--bg:#101318;--panel:#191f28;--line:#2b3441;--muted:#9aa7b7;--text:#edf2f8;--accent:#8eb8ff;--green:#7ed6a5;--red:#ff9292}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:1100px;margin:0 auto;padding:32px 20px 64px}.eyebrow{color:var(--accent);font-size:12px;letter-spacing:.12em;text-transform:uppercase}
h1{font-size:clamp(25px,4vw,36px);line-height:1.2;margin:8px 0 14px}.muted,.meta{color:var(--muted)}.meta{font-size:13px;display:flex;gap:16px;flex-wrap:wrap}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:20px;margin-top:18px}
h2{font-size:17px;margin:0 0 14px}.status{display:inline-block;border:1px solid var(--line);border-radius:99px;padding:3px 10px;font-size:12px}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:12px}.task{border:1px solid var(--line);border-radius:10px;padding:14px;margin-top:10px}
.task h3{font-size:15px;margin:0 0 6px}.task p{margin:5px 0}.event{display:grid;grid-template-columns:145px 1fr;gap:12px;padding:10px 0;border-bottom:1px solid var(--line)}.event:last-child{border:0}
ul{padding-left:20px}.issue{color:var(--red)}a{color:var(--accent)}form label{display:block;margin:8px 0 4px;color:var(--muted)}form select,form textarea,form button{font:inherit;color:var(--text);background:#101720;border:1px solid var(--line);border-radius:8px;padding:9px;max-width:100%}form textarea{width:100%;min-height:90px}form button{cursor:pointer;background:#263b58}form button:hover{border-color:var(--accent)}.report{white-space:pre-wrap;overflow-wrap:anywhere;font:inherit;margin:0}footer{margin-top:24px;color:var(--muted);font-size:12px}
@media(max-width:560px){main{padding:22px 14px 48px}.panel{padding:15px}.event{grid-template-columns:1fr;gap:2px}}
</style>
</head>
<body><main>
<div class="eyebrow">Loom / Execution</div>
<h1>Execution details</h1>
<nav><a href="/">Home</a> · <a href="/ui/jobs">All jobs</a></nav>
<div class="meta"><span class="status">{{.Parent.Status}}</span><span>Job {{.Parent.ID}}</span><span>Started {{.Parent.StartedAt.Format "2006-01-02 15:04:05"}}</span></div>
{{if .Parent.Report}}<section class="panel"><h2>Final result</h2><pre class="report">{{.Parent.Report}}</pre></section>{{end}}
<section class="panel"><h2>Artifact publication records</h2>
{{if .AcceptedArtifacts}}{{range .AcceptedArtifacts}}<div class="task"><h3>{{.TargetName}} <span class="status">{{.Status}}</span></h3>
<p class="muted">Child {{.ChildJobID}} · task {{.TaskID}} · {{.Size}} bytes · {{.CreatedAt.Format "2006-01-02 15:04:05"}}</p>
<p class="muted">SHA-256: {{.SHA256}}</p>{{if eq .Status "accepted"}}<p><a href="/artifact/download?job={{urlquery $.Parent.ID}}&amp;tool_call={{urlquery .ToolCallID}}&amp;task={{urlquery .TaskID}}&amp;child={{urlquery .ChildJobID}}&amp;ref={{urlquery .ArtifactRef}}&amp;target={{urlquery .TargetName}}">Download captured artifact</a></p>{{end}}</div>{{end}}
<p class="muted">These records track publication attempts. An accepted record means publication succeeded at the recorded time; it does not guarantee the destination file is still present or unchanged.</p>
{{else}}<p class="muted">No accepted artifacts have been recorded for this execution yet.</p>{{end}}
</section>
<section class="panel"><h2>Execution overview</h2><div class="grid">
<div><div class="muted">Parent Agent</div><strong>{{if .Parent.Agent}}{{.Parent.Agent}}{{else}}—{{end}}</strong></div>
<div><div class="muted">Delegations</div><strong>{{len .Delegations}}</strong></div>
<div><div class="muted">Activity events</div><strong>{{len .Timeline}}</strong></div>
<div><div class="muted">Unresolved tool attempts</div><strong>{{len .UnresolvedAttempts}}</strong></div>
</div></section>
<section class="panel"><h2>Agents & tasks</h2>
{{if .Delegations}}{{range .Delegations}}{{$delegation := .}}<div class="task"><h3>Delegation · {{.ToolCallID}}</h3><div class="muted">{{.CreatedAt.Format "2006-01-02 15:04:05"}} · {{len .Children}} task(s)</div>
{{range .Children}}<div class="task"><h3>{{.Execution.Task.Agent}} · {{.Execution.Task.ID}} <span class="status">{{.Execution.Status}}</span></h3>
<p class="muted">Job: {{.Execution.ChildJobID}}</p>
{{if .Job}}<p class="muted">Job status: {{.Job.Status}}</p>{{end}}
{{if .Execution.Task.DependsOn}}<p class="muted">Depends on: {{join .Execution.Task.DependsOn ", "}}</p>{{end}}
{{if .Execution.Report}}<p class="muted">Report: {{.Execution.Report.Status}}</p>{{end}}
{{if .Verifications}}{{$taskID := .Execution.Task.ID}}<div class="task"><h4>Snapshot-based executor verification</h4><p class="muted">Runs against the Child's immutable source snapshot with the selected artifact overlaid at its captured path. Other mutable Child workspace changes are excluded.</p>{{range .Verifications}}
<p><strong>{{.Status}}</strong> · {{.Command}}{{if and (ne .Status "running") (ne .Status "unknown")}} · exit {{.ExitCode}}{{end}}</p>
{{if eq .Status "running"}}<p class="issue">Execution started, but no terminal result was committed. It may still be running; do not retry automatically.</p>{{end}}
{{if eq .Status "unknown"}}<p class="issue">The parent Job was recovered after a process restart. The command outcome is unknown; reconcile external side effects before any retry.</p>{{end}}
<p class="muted">Executor: {{.Executor}} · isolated: {{.Isolated}} · {{.StartedAt.Format "2006-01-02 15:04:05"}}</p>
<p class="muted">Artifact SHA-256: {{.ArtifactSHA256}}</p>
{{if .ArtifactSetSHA256}}<p class="muted">Artifact set: {{.ArtifactCount}} item(s) · SHA-256 {{.ArtifactSetSHA256}}</p>{{end}}
<p class="muted">stdout SHA-256: {{.StdoutSHA256}} · stderr SHA-256: {{.StderrSHA256}}</p>
{{if .StdoutTruncated}}<p class="muted">stdout was truncated before persistence</p>{{end}}{{if .StderrTruncated}}<p class="muted">stderr was truncated before persistence</p>{{end}}
{{if eq .Status "unknown"}}<div class="task"><h4>Manual side-effect reconciliation · separate audit record</h4>
{{if .Reconciliations}}{{range .Reconciliations}}
<p><strong>{{.Outcome}}</strong> · {{.CreatedAt.Format "2006-01-02 15:04:05"}}</p>
<p class="muted">Operator: {{.Actor}}</p><p>{{.Evidence}}</p>
{{end}}{{else}}<p class="issue">No manual reconciliation recorded. The execution result remains unknown.</p>{{end}}
<p class="muted">These assessments do not change the executor status and do not authorize an automatic retry.</p>
<form method="post" action="/reconcile" class="task">
<input type="hidden" name="parent_job_id" value="{{$.Parent.ID}}">
<input type="hidden" name="tool_call_id" value="{{$delegation.ToolCallID}}">
<input type="hidden" name="task_id" value="{{$taskID}}">
<input type="hidden" name="verification_id" value="{{.ID}}">
<label for="reconcile-outcome-{{.ID}}">Manual assessment</label>
<select id="reconcile-outcome-{{.ID}}" name="outcome" required>
<option value="inconclusive">Inconclusive</option>
<option value="side_effects_absent">No external side effects found</option>
<option value="side_effects_present">External side effects found</option>
</select>
<label for="reconcile-evidence-{{.ID}}">Evidence / checks performed</label>
<textarea id="reconcile-evidence-{{.ID}}" name="evidence" maxlength="8192" required></textarea>
<button type="submit">Append reconciliation record</button>
</form></div>{{end}}
{{end}}</div>{{end}}
{{if .Reviews}}<div class="task"><h4>Parent review ledger</h4>{{range .Reviews}}
<p><strong>{{.Outcome}}</strong> · {{.Criterion}}</p>
{{if .VerificationID}}<p class="muted">Bound verification: {{.VerificationID}} · artifact-set SHA-256: {{.ArtifactSetSHA256}}</p>{{else}}<p class="muted">Artifact-only review · not bound to an executor verification</p>{{end}}
<p class="muted">Reviewed artifact SHA-256: {{.ArtifactSHA256}} · {{.CreatedAt.Format "2006-01-02 15:04:05"}}</p>
<p>{{.Evidence}}</p>
{{end}}</div>{{end}}
</div>{{end}}</div>{{end}}{{else}}<p class="muted">No delegated tasks recorded for this execution.</p>{{end}}
</section>
<section class="panel"><h2>Token usage</h2>
{{if .Usage.TokensAvailable}}<div class="grid">
<div><div class="muted">Input</div><strong>{{.Usage.Prompt}}</strong></div>
<div><div class="muted">Output</div><strong>{{.Usage.Completion}}</strong></div>
<div><div class="muted">Total</div><strong>{{add .Usage.Prompt .Usage.Completion}}</strong></div>
<div><div class="muted">Model calls</div><strong>{{.Usage.Calls}}</strong></div>
</div>{{else}}<p class="muted">Token usage unavailable or incomplete for this execution.</p>{{end}}
{{if .Usage.CacheAvailable}}<p>Cache hit {{.Usage.CacheHit}} · Cache miss {{.Usage.CacheMiss}}</p>{{else}}<p class="muted">Cache metrics not reported for every model call.</p>{{end}}
{{if .Usage.ReasoningAvailable}}<p>Reasoning tokens {{.Usage.Reasoning}}</p>{{end}}
{{if .AgentUsage}}<h3>Usage by agent</h3>{{range .AgentUsage}}<div class="event"><strong>{{.Agent}}</strong><span>{{if .TokensAvailable}}Input {{.Prompt}} · Output {{.Completion}} · Total {{add .Prompt .Completion}}{{else}}Token usage unavailable{{end}} · {{.Calls}} model call(s){{if .CacheAvailable}} · Cache hit {{.CacheHit}} / miss {{.CacheMiss}}{{else}} · Cache unavailable{{end}}</span></div>{{end}}{{end}}
</section>
<section class="panel"><h2>Activity · all agents</h2>{{if .Timeline}}{{range .Timeline}}<div class="event"><span class="muted">{{.Time.Format "15:04:05"}} · {{.Agent}} · #{{.Seq}}</span><span>{{.Summary}}</span></div>{{end}}{{else}}<p class="muted">No activity recorded.</p>{{end}}</section>
{{if .IntegrityIssues}}<section class="panel"><h2 class="issue">Integrity issues</h2><ul>{{range .IntegrityIssues}}<li class="issue">{{.}}</li>{{end}}</ul></section>{{end}}
{{if .UnresolvedAttempts}}<section class="panel"><h2 class="issue">Unresolved tool attempts</h2><ul>{{range .UnresolvedAttempts}}<li>{{.ToolName}} · {{.ToolCallID}} (idempotent={{.Idempotent}}, irreversible={{.Irreversible}})</li>{{end}}</ul></section>{{end}}
<footer>Read-only execution view · {{if or (eq .Parent.Status "queued") (eq .Parent.Status "claimed") (eq .Parent.Status "running")}}Refreshes every 15 seconds while queued, claimed, or running{{else}}Execution is not running; refresh the page to check again{{end}} · Usage metrics appear only when reliable provider data is available.</footer>
</main></body></html>`))

func (s *Server) handleExecutionPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	jobID := strings.TrimSpace(r.URL.Query().Get("job"))
	if jobID == "" {
		http.Error(w, "query parameter job is required", http.StatusBadRequest)
		return
	}
	if s.App == nil {
		http.Error(w, "execution view is unavailable", http.StatusServiceUnavailable)
		return
	}
	view, err := s.App.ExecutionView(r.Context(), jobID)
	if err != nil {
		http.Error(w, "execution view could not be loaded", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	timeline := buildExecutionTimeline(view)
	usage, agentUsage := aggregateUsage(view)
	data := executionPageData{View: view, Timeline: timeline, Usage: usage, AgentUsage: agentUsage}
	if err := executionPageTemplate.Execute(w, data); err != nil {
		return
	}
}
