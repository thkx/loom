package ctl

import (
	"html/template"
	"net/http"
	"time"

	"github.com/thkx/loom/plugins/store/sqlite"
)

const tokenBudgetAccount = "provider:default"

type tokenBudgetPageData struct {
	Snapshot     sqlite.TokenBudgetSnapshot
	Reservations []tokenBudgetReservationView
	Error        string
}

type tokenBudgetReservationView struct {
	ID        string
	Reserved  int64
	Status    string
	CreatedAt string
	UpdatedAt string
}

var tokenBudgetPageTemplate = template.Must(template.New("token-budget").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Loom · Token budget</title>
<style>
:root{color-scheme:dark;--bg:#101318;--panel:#191f28;--line:#2b3441;--muted:#9aa7b7;--text:#edf2f8;--accent:#8eb8ff;--warn:#ffca78}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:900px;margin:0 auto;padding:42px 22px 72px}a{color:var(--accent);text-decoration:none}.eyebrow{color:var(--accent);font-size:12px;letter-spacing:.12em;text-transform:uppercase}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:12px;padding:20px;margin:18px 0}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px}.metric{padding:12px;border:1px solid var(--line);border-radius:9px}.metric strong{display:block;font-size:22px;font-variant-numeric:tabular-nums}.muted{color:var(--muted);font-size:13px}.warn{color:var(--warn)}table{width:100%;border-collapse:collapse}th,td{text-align:left;padding:10px 8px;border-bottom:1px solid var(--line);overflow-wrap:anywhere}th{color:var(--muted);font-size:12px;font-weight:600}.empty{color:var(--muted);padding:16px 0}
</style></head><body><main>
<div class="eyebrow">Loom / Operations</div><h1>Durable token budget</h1>
<p class="muted">Account: {{.Snapshot.Name}} · Cumulative provider-token accounting. This is not a provider-side per-request hard limit.</p>
{{if .Error}}<section class="panel">{{.Error}}</section>{{else}}
<section class="panel"><div class="grid">
<div class="metric"><span class="muted">Limit</span><strong>{{.Snapshot.Limit}}</strong><span class="muted">tokens</span></div>
<div class="metric"><span class="muted">Spent</span><strong>{{.Snapshot.Spent}}</strong><span class="muted">tokens</span></div>
<div class="metric"><span class="muted">Held</span><strong>{{.Snapshot.Reserved}}</strong><span class="muted">tokens</span></div>
<div class="metric"><span class="muted">Unknown</span><strong class="{{if gt .Snapshot.Unknown 0}}warn{{end}}">{{.Snapshot.Unknown}}</strong><span class="muted">tokens requiring reconciliation</span></div>
<div class="metric"><span class="muted">Remaining</span><strong>{{.Snapshot.Remaining}}</strong><span class="muted">tokens</span></div>
</div></section>
<section class="panel"><h2>Active reservations</h2>
<p class="muted">Unknown reservations continue holding capacity. They are intentionally not released automatically because the provider may already have processed the request. A reserved entry may still be in flight or may have been left by a process crash. Only after confirming all relevant Loom execution processes have stopped, reconcile it offline with <code>loom budget reconcile -reservation ID -actual-tokens N -confirm-stopped</code>.</p>
{{if .Reservations}}<table><thead><tr><th>Reservation</th><th>Reserved</th><th>Status</th><th>Created</th><th>Updated</th></tr></thead><tbody>
{{range .Reservations}}<tr><td><code>{{.ID}}</code></td><td>{{.Reserved}}</td><td>{{.Status}}</td><td>{{.CreatedAt}}</td><td>{{.UpdatedAt}}</td></tr>{{end}}
</tbody></table>{{else}}<p class="empty">No active reservations.</p>{{end}}
</section>{{end}}
<nav><a href="/ui">Workspace Home</a> · <a href="/ui/settings">Model Settings</a></nav>
</main></body></html>`))

func (s *SubmissionServer) handleTokenBudgetPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.TokenBudget == nil {
		http.Error(w, "token budget is unavailable", http.StatusServiceUnavailable)
		return
	}
	snapshot, err := s.TokenBudget.TokenBudget(r.Context(), tokenBudgetAccount)
	if err != nil {
		http.Error(w, "token budget could not be loaded", http.StatusInternalServerError)
		return
	}
	reservations, err := s.TokenBudget.ActiveTokenBudgetReservations(r.Context(), tokenBudgetAccount)
	if err != nil {
		http.Error(w, "token budget reservations could not be loaded", http.StatusInternalServerError)
		return
	}
	data := tokenBudgetPageData{Snapshot: snapshot}
	for _, item := range reservations {
		data.Reservations = append(data.Reservations, tokenBudgetReservationView{
			ID: item.ID, Reserved: item.Reserved, Status: item.Status,
			CreatedAt: time.Unix(item.CreatedAt, 0).UTC().Format(time.RFC3339),
			UpdatedAt: time.Unix(item.UpdatedAt, 0).UTC().Format(time.RFC3339),
		})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = tokenBudgetPageTemplate.Execute(w, data)
}
