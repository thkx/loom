package ctl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestHandleExecutionViewReturnsReadOnlySQLiteProjection(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("parent-1", "inspect project", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}

	s := &Server{App: &loop.App{Store: store, EventLog: store}}
	req := httptest.NewRequest(http.MethodGet, "/execution?job=parent-1", nil)
	w := httptest.NewRecorder()
	s.handleExecutionView(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("unexpected content type %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected no-store cache policy, got %q", got)
	}
	var view executionview.View
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode execution view: %v", err)
	}
	if view.Parent.ID != "parent-1" || view.Parent.Status != "running" {
		t.Fatalf("unexpected parent snapshot: %+v", view.Parent)
	}

	// Reading the projection must not mutate the underlying Job.
	job, found, err := store.ExecutionJob(req.Context(), "parent-1")
	if err != nil || !found {
		t.Fatalf("reload parent job: found=%t err=%v", found, err)
	}
	if job.Status != "running" {
		t.Fatalf("execution view changed Job status to %q", job.Status)
	}
}

func TestHandleExecutionViewRequiresGETAndJobID(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		name string
		req  *http.Request
		want int
	}{
		{name: "method", req: httptest.NewRequest(http.MethodPost, "/execution?job=x", nil), want: http.StatusMethodNotAllowed},
		{name: "missing job", req: httptest.NewRequest(http.MethodGet, "/execution", nil), want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.handleExecutionView(w, tc.req)
			if w.Code != tc.want {
				t.Fatalf("expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
		})
	}
}

func TestHandleExecutionViewUsesServerAuthentication(t *testing.T) {
	s := &Server{Identity: &fakeIdentity{
		authFn: func(_ context.Context, _ string) (api.User, error) {
			t.Fatal("authentication must not run without Basic credentials")
			return api.User{}, nil
		},
	}}
	req := httptest.NewRequest(http.MethodGet, "/execution?job=parent-1", nil)
	w := httptest.NewRecorder()
	s.handleExecutionView(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", w.Code, w.Body.String())
	}
}
