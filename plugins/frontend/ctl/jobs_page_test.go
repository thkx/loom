package ctl

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestJobsPageListsQueuedJobAndLinksToExecutionView(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "jobs-ui.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReserveJobWithAgent("queued-job", "review the repository", "researcher", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveJobWithAgent("foreign-job", "private task from another workspace", "builder", "workspace-2", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveJobWithAgent("claimed-job", "claimed task", "researcher", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimQueuedJobForWorkspace("claimed-job", "workspace-1"); err != nil || !claimed {
		t.Fatalf("claim job for UI state: claimed=%v err=%v", claimed, err)
	}
	app := &loop.App{WorkspaceID: "workspace-1", Store: store, EventLog: store}
	s := &Server{App: app}
	req := httptest.NewRequest(http.MethodGet, "/ui/jobs", nil)
	w := httptest.NewRecorder()

	s.handleJobsPage(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache policy = %q", w.Header().Get("Cache-Control"))
	}
	body := w.Body.String()
	if strings.Contains(body, "private task from another workspace") || strings.Contains(body, "foreign-job") {
		t.Fatalf("job history leaked another workspace: %s", body)
	}
	for _, want := range []string{"Job history", "review the repository", "researcher", "queued", "claimed", "/ui/execution?job=queued-job"} {
		if !strings.Contains(body, want) {
			t.Fatalf("job history page missing %q: %s", want, body)
		}
	}
	if !strings.Contains(body, `<meta http-equiv="refresh" content="10">`) {
		t.Fatal("queued jobs should refresh the history page")
	}

	detail := httptest.NewRecorder()
	s.handleExecutionPage(detail, httptest.NewRequest(http.MethodGet, "/ui/execution?job=queued-job", nil))
	if detail.Code != http.StatusOK {
		t.Fatalf("queued execution detail status=%d body=%s", detail.Code, detail.Body.String())
	}
	if !strings.Contains(detail.Body.String(), "Execution details") {
		t.Fatalf("execution detail page did not render: %s", detail.Body.String())
	}
}

func TestJobsPageValidatesMethodAndLimit(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "jobs-ui-validation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Server{App: &loop.App{Store: store, EventLog: store}}
	for _, tc := range []struct {
		name string
		req  *http.Request
		want int
	}{
		{"method", httptest.NewRequest(http.MethodPost, "/ui/jobs", nil), http.StatusMethodNotAllowed},
		{"limit", httptest.NewRequest(http.MethodGet, "/ui/jobs?limit=101", nil), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.handleJobsPage(w, tc.req)
			if w.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}
