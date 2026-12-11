package ctl

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestSubmissionHandlerAcceptsBrowserFormAndRedirectsToExecution(t *testing.T) {
	queue := &recordingQueue{}
	s := &SubmissionServer{Queue: queue, WorkspaceID: "workspace-1", WorkspacePath: "/tmp/project"}
	form := url.Values{"task": {"  inspect this repository  "}}
	req := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	s.handleSubmit(w, req)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("status=%d want=%d body=%s", w.Code, http.StatusSeeOther, w.Body.String())
	}
	if queue.id == "" || queue.task != "inspect this repository" || queue.agent != "general" {
		t.Fatalf("unexpected queued form task: %#v", queue)
	}
	if got := w.Header().Get("Location"); !strings.HasPrefix(got, "/ui/execution?job=") || !strings.Contains(got, url.QueryEscape(queue.id)) {
		t.Fatalf("redirect location = %q", got)
	}
}

func TestSubmissionHandlerRejectsUnknownBrowserFormFields(t *testing.T) {
	queue := &recordingQueue{}
	s := &SubmissionServer{Queue: queue}
	form := url.Values{"task": {"do work"}, "workspace": {"/other/path"}}
	req := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	s.handleSubmit(w, req)

	if w.Code != http.StatusBadRequest || queue.id != "" {
		t.Fatalf("status=%d queued_id=%q body=%s", w.Code, queue.id, w.Body.String())
	}
}

func TestHomePageShowsGoalEntryAndWorkspaceRecentJobs(t *testing.T) {
	history := &recordingHistory{
		items: []sqlite.JobSummary{
			{ID: "active-job", Task: "review the current project", Agent: "general", Status: "running"},
			{ID: "old-job", Task: "previous task", Agent: "coder", Status: "completed"},
		},
	}
	s := &SubmissionServer{History: history, WorkspaceID: "workspace-1"}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	s.handleHomePage(w, req)

	if w.Code != http.StatusOK || history.workspaceID != "workspace-1" || history.limit != 10 {
		t.Fatalf("status=%d workspace=%q limit=%d body=%s", w.Code, history.workspaceID, history.limit, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache policy = %q", w.Header().Get("Cache-Control"))
	}
	body := w.Body.String()
	for _, want := range []string{
		"What would you like to get done?", `<form method="post" action="/jobs">`,
		`<textarea id="task" name="task"`, "review the current project",
		"/ui/execution?job=active-job", "/ui/jobs", "/ui/settings", "Set up your model provider", "Configure a model to start",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("home page missing %q: %s", want, body)
		}
	}
	if !strings.Contains(body, `<meta http-equiv="refresh" content="10">`) {
		t.Fatal("home page should refresh while a job is active")
	}
}

func TestHomePageRejectsUnknownPathAndMethod(t *testing.T) {
	s := &SubmissionServer{History: &recordingHistory{}}
	for _, tc := range []struct {
		path   string
		method string
		want   int
	}{
		{path: "/unknown", method: http.MethodGet, want: http.StatusNotFound},
		{path: "/", method: http.MethodPost, want: http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		s.handleHomePage(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Fatalf("%s %s status=%d want=%d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}

func TestSubmissionServerServesHomeRoutesAndGuardsBrowserSubmission(t *testing.T) {
	queue := &recordingQueue{}
	history := &recordingHistory{}
	s := &SubmissionServer{Queue: queue, History: history, WorkspaceID: "workspace-1"}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- s.Serve(listener)
	}()
	defer func() {
		_ = listener.Close()
		<-serveDone
	}()

	baseURL := "http://" + listener.Addr().String()
	client := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	for _, path := range []string{"/", "/ui"} {
		resp, err := client.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d want=%d", path, resp.StatusCode, http.StatusOK)
		}
	}

	form := url.Values{"task": {"submit through the actual loopback server"}}
	newRequest := func() *http.Request {
		req, err := http.NewRequest(http.MethodPost, baseURL+"/jobs", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatalf("create form request: %v", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req
	}

	crossSite := newRequest()
	crossSite.Header.Set("Origin", "http://example.com")
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := client.Do(crossSite)
	if err != nil {
		t.Fatalf("cross-site POST: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || queue.id != "" {
		t.Fatalf("cross-site POST status=%d queued_id=%q; want forbidden without queueing", resp.StatusCode, queue.id)
	}

	sameOrigin := newRequest()
	sameOrigin.Header.Set("Origin", baseURL)
	sameOrigin.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err = client.Do(sameOrigin)
	if err != nil {
		t.Fatalf("same-origin POST: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || queue.id == "" || queue.task != "submit through the actual loopback server" {
		t.Fatalf("same-origin POST status=%d queue=%#v", resp.StatusCode, queue)
	}
	if got := resp.Header.Get("Location"); !strings.HasPrefix(got, "/ui/execution?job=") {
		t.Fatalf("same-origin redirect location=%q", got)
	}
}
