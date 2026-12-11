package ctl

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/thkx/loom/plugins/modelconfig"
)

type settingsPageData struct {
	Settings    modelconfig.PublicConfig
	FormBaseURL string
	FormModel   string
	Saved       bool
	Tested      bool
	TestFailed  bool
	Error       string
}

var settingsPageTemplate = template.Must(template.New("settings").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Loom · Provider settings</title>
<style>
:root{color-scheme:dark;--bg:#101318;--panel:#191f28;--line:#2b3441;--muted:#9aa7b7;--text:#edf2f8;--accent:#8eb8ff;--green:#7ed6a5;--red:#ff9c9c}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:760px;margin:0 auto;padding:42px 22px 72px}a{color:var(--accent);text-decoration:none}.eyebrow{color:var(--accent);font-size:12px;letter-spacing:.12em;text-transform:uppercase}
h1{font-size:34px;margin:10px 0}.lead,.hint{color:var(--muted)}.panel{background:var(--panel);border:1px solid var(--line);border-radius:16px;padding:22px;margin-top:24px}
label{display:block;font-weight:650;margin:16px 0 7px}input,select{width:100%;border:1px solid var(--line);border-radius:9px;background:#0f141b;color:var(--text);padding:11px 12px;font:inherit}
button{border:0;border-radius:9px;background:var(--accent);color:#101318;font:inherit;font-weight:700;padding:11px 16px;cursor:pointer;margin:18px 10px 0 0}
.secondary{background:transparent;color:var(--accent);border:1px solid var(--line)}.notice{border:1px solid var(--line);border-radius:10px;padding:12px;margin:14px 0}.ok{color:var(--green)}.bad{color:var(--red)}
nav{margin-top:18px;display:flex;gap:16px;flex-wrap:wrap}.meta{font-size:13px;color:var(--muted)}
</style></head><body><main>
<div class="eyebrow">Loom / Settings</div><h1>Model provider</h1>
<p class="lead">Configure the model Loom uses to plan and execute your goals. The API key is stored in your local user configuration file and is never shown again after saving.</p>
{{if .Saved}}<p class="notice ok">Settings saved and applied to the running Worker.</p>{{end}}
{{if .Tested}}{{if .TestFailed}}<p class="notice bad">Connection test failed. Check the Base URL, API key, model ID, and provider availability.</p>{{else}}<p class="notice ok">Connection test succeeded.</p>{{end}}{{end}}
{{if .Error}}<p class="notice bad">{{.Error}}</p>{{end}}
<section class="panel">
<div class="meta">Configuration source: {{.Settings.Source}} · {{if .Settings.Configured}}API key configured{{else}}API key not configured{{end}}</div>
{{if eq .Settings.Source "environment"}}
<p class="notice">These settings are controlled by LOOM_API_* environment variables. Edit the environment configuration and restart Loom to change them.</p>
{{else}}
<form method="post" action="/settings">
<label for="provider">Provider</label><select id="provider" name="provider"><option value="openai-compatible" selected>OpenAI-compatible</option></select>
<label for="base_url">Base URL</label><input id="base_url" name="base_url" type="url" maxlength="2048" required value="{{.FormBaseURL}}" placeholder="https://api.openai.com/v1">
<label for="api_key">API key</label><input id="api_key" name="api_key" type="password" maxlength="4096" autocomplete="new-password" placeholder="{{if .Settings.Configured}}Leave blank to keep the current key{{else}}Paste your API key{{end}}">
<p class="hint">The key is not echoed into this page, task history, or the settings response. Local settings file permissions are restricted to the current user on Unix-like systems.</p>
<label for="model">Model ID</label><input id="model" name="model" maxlength="256" required value="{{.FormModel}}" placeholder="gpt-4o-mini">
<button type="submit">Save and apply</button>
<button class="secondary" type="submit" formaction="/settings/test">Test connection</button>
</form>
{{end}}
</section><nav><a href="/">← Workspace Home</a></nav></main></body></html>`))

func (s *SubmissionServer) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/ui/settings" || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	if s.Settings == nil {
		http.Error(w, "settings are unavailable", http.StatusServiceUnavailable)
		return
	}
	query := r.URL.Query()
	data := settingsPageData{
		Settings:    s.Settings.Public(),
		FormBaseURL: s.Settings.Public().BaseURL,
		FormModel:   s.Settings.Public().Model,
		Saved:       query.Get("saved") == "1",
		Tested:      query.Get("tested") == "1",
		TestFailed:  query.Get("failed") == "1",
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = settingsPageTemplate.Execute(w, data)
}

func (s *SubmissionServer) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.Settings == nil {
		http.Error(w, "settings are unavailable", http.StatusServiceUnavailable)
		return
	}
	candidate, err := parseSettingsForm(w, r)
	if err != nil {
		http.Error(w, "invalid provider settings", http.StatusBadRequest)
		return
	}
	if err := s.Settings.Update(candidate); err != nil {
		if err == modelconfig.ErrEnvironmentOverride {
			http.Error(w, "provider settings are controlled by the environment", http.StatusConflict)
			return
		}
		http.Error(w, "provider settings could not be saved", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/ui/settings?saved=1", http.StatusSeeOther)
}

func (s *SubmissionServer) handleSettingsTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || s.Settings == nil {
		http.Error(w, "settings are unavailable", http.StatusServiceUnavailable)
		return
	}
	candidate, err := parseSettingsForm(w, r)
	if err != nil {
		http.Error(w, "invalid provider settings", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	err = s.Settings.TestConnection(ctx, candidate)
	data := settingsPageData{
		Settings:    s.Settings.Public(),
		FormBaseURL: candidate.BaseURL,
		FormModel:   candidate.Model,
		Tested:      true,
		TestFailed:  err != nil,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = settingsPageTemplate.Execute(w, data)
}

func parseSettingsForm(w http.ResponseWriter, r *http.Request) (modelconfig.Config, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return modelconfig.Config{}, err
	}
	for key, values := range r.PostForm {
		if key != "provider" && key != "base_url" && key != "api_key" && key != "model" {
			return modelconfig.Config{}, errors.New("unknown field")
		}
		if len(values) != 1 {
			return modelconfig.Config{}, errors.New("duplicate field")
		}
	}
	return modelconfig.Config{
		Provider: strings.TrimSpace(r.PostForm.Get("provider")),
		BaseURL:  strings.TrimSpace(r.PostForm.Get("base_url")),
		APIKey:   r.PostForm.Get("api_key"),
		Model:    strings.TrimSpace(r.PostForm.Get("model")),
	}, nil
}
