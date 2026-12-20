package ctl

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/executionview"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestHandleExecutionPageRendersSQLiteExecutionView(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("page-job", "<inspect & verify>", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	usage := api.Usage{
		Prompt: 120, Completion: 30, TokenUsageAvailable: true,
		CacheHit: 80, CacheMiss: 40, CacheUsageAvailable: true,
		Reasoning: 12, ReasoningUsageAvailable: true,
	}
	payload, err := json.Marshal(map[string]any{
		"request":  api.Request{Messages: []api.Message{{Role: "user", Content: "private model prompt"}}},
		"response": api.Response{Content: "private model output", Model: "test-model", Usage: usage},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(eventlog.Row{
		ID: "page-model-call", SessionID: "page-job", Seq: 0,
		Kind: string(api.EventModelCall), Time: time.Now(), Payload: string(payload),
	}); err != nil {
		t.Fatal(err)
	}

	s := &Server{App: &loop.App{WorkspaceID: "workspace-1", Store: store, EventLog: store}}
	req := httptest.NewRequest(http.MethodGet, "/ui/execution?job=page-job", nil)
	w := httptest.NewRecorder()
	s.handleExecutionPage(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("unexpected content type %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("unexpected cache policy %q", got)
	}
	body := w.Body.String()
	if !strings.Contains(body, "<h1>Execution details</h1>") {
		t.Fatalf("generic execution heading missing: %s", body)
	}
	if strings.Contains(body, "inspect") || strings.Contains(body, "private model") {
		t.Fatalf("raw task or model content leaked into execution page: %s", body)
	}
	for _, expected := range []string{"Input", "120", "Output", "30", "Total", "150", "Cache hit 80", "Cache miss 40", "Usage by agent"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected usage detail %q missing from page: %s", expected, body)
		}
	}
	job, found, err := store.ExecutionJob(req.Context(), "page-job")
	if err != nil || !found {
		t.Fatalf("reload job: found=%t err=%v", found, err)
	}
	if job.Status != "running" {
		t.Fatalf("read-only page mutated job status to %q", job.Status)
	}
}

func TestHandleExecutionPageRendersEscapedDurableFinalReport(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("report-job", "write a summary", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	want := "Final answer: <script>alert('x')</script> & verified."
	if err := store.JobEnd("report-job", "done", 0.5, want, ""); err != nil {
		t.Fatal(err)
	}

	s := &Server{App: &loop.App{WorkspaceID: "workspace-1", Store: store, EventLog: store}}
	w := httptest.NewRecorder()
	s.handleExecutionPage(w, httptest.NewRequest(http.MethodGet, "/ui/execution?job=report-job", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Final result") || !strings.Contains(body, "Final answer: &lt;script&gt;") {
		t.Fatalf("escaped final report missing: %s", body)
	}
	if strings.Contains(body, "<script>alert") {
		t.Fatalf("final report was not HTML-escaped: %s", body)
	}
}

func TestExecutionPageRefreshesOnlyActiveJobs(t *testing.T) {
	for _, tc := range []struct {
		status  string
		refresh bool
	}{
		{status: "queued", refresh: true},
		{status: "claimed", refresh: true},
		{status: "running", refresh: true},
		{status: "done", refresh: false},
		{status: "failed", refresh: false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			data := executionPageData{View: executionview.View{
				Parent: executionview.Job{ID: "job", Status: tc.status},
			}}
			var body strings.Builder
			if err := executionPageTemplate.Execute(&body, data); err != nil {
				t.Fatal(err)
			}
			gotRefresh := strings.Contains(body.String(), `<meta http-equiv="refresh" content="15">`)
			if gotRefresh != tc.refresh {
				t.Fatalf("refresh=%t, want %t", gotRefresh, tc.refresh)
			}
		})
	}
}

func TestHandleExecutionPageValidatesMethodAndJob(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		name string
		req  *http.Request
		want int
	}{
		{"method", httptest.NewRequest(http.MethodPost, "/ui/execution?job=x", nil), http.StatusMethodNotAllowed},
		{"missing job", httptest.NewRequest(http.MethodGet, "/ui/execution", nil), http.StatusBadRequest},
		{"missing app", httptest.NewRequest(http.MethodGet, "/ui/execution?job=x", nil), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.handleExecutionPage(w, tc.req)
			if w.Code != tc.want {
				t.Fatalf("expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
		})
	}
}

func TestHandleExecutionPageUsesServerAuthentication(t *testing.T) {
	s := &Server{Identity: &fakeIdentity{authFn: func(_ context.Context, _ string) (api.User, error) {
		t.Fatal("authentication must not run without Basic credentials")
		return api.User{}, nil
	}}}
	w := httptest.NewRecorder()
	s.handleExecutionPage(w, httptest.NewRequest(http.MethodGet, "/ui/execution?job=x", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestServeRegistersExecutionPageRoute(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("page-http", "render through mux", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	s := &Server{App: &loop.App{WorkspaceID: "workspace-1", Store: store, EventLog: store}}
	go func() { _ = s.Serve(listener) }()
	resp, err := http.Get("http://" + listener.Addr().String() + "/ui/execution?job=page-http")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("unexpected content type %q", got)
	}
}

func TestBuildExecutionTimelineCombinesAndSortsAgents(t *testing.T) {
	parentTime := time.Date(2026, 12, 10, 10, 0, 2, 0, time.UTC)
	childTime := parentTime.Add(-time.Second)
	view := executionview.View{
		Parent: executionview.Job{ID: "parent-job", Agent: "planner"},
		Events: []executionview.Event{{SessionID: "parent-job", Seq: 2, Time: parentTime, Summary: "parent event"}},
		Delegations: []executionview.Delegation{{
			Children: []executionview.Child{{
				Execution: delegation.Execution{
					ChildJobID: "child-job",
					Task:       delegation.Task{Agent: "researcher"},
				},
				Events: []executionview.Event{{SessionID: "child-job", Seq: 1, Time: childTime, Summary: "child event"}},
			}},
		}},
	}
	got := buildExecutionTimeline(view)
	if len(got) != 2 {
		t.Fatalf("expected 2 combined events, got %d", len(got))
	}
	if got[0].Agent != "researcher" || got[0].Summary != "child event" {
		t.Fatalf("child event should sort first: %#v", got[0])
	}
	if got[1].Agent != "planner" || got[1].Summary != "parent event" {
		t.Fatalf("parent event should sort second: %#v", got[1])
	}
}

func TestAggregateUsageCountsParentAndChildModelCallsOnce(t *testing.T) {
	view := executionview.View{
		Parent: executionview.Job{Agent: "planner"},
		Events: []executionview.Event{
			{Kind: api.EventModelCall, Usage: api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true, CacheHit: 70, CacheMiss: 30, CacheUsageAvailable: true}},
		},
		Delegations: []executionview.Delegation{
			{Children: []executionview.Child{
				{
					Execution: delegation.Execution{Task: delegation.Task{Agent: "researcher"}},
					Events: []executionview.Event{
						{Kind: api.EventModelCall, Usage: api.Usage{Prompt: 50, Completion: 10, TokenUsageAvailable: true, CacheHit: 20, CacheMiss: 30, CacheUsageAvailable: true}},
					},
				},
			}},
		},
	}
	total, agents := aggregateUsage(view)
	if total.Calls != 2 || total.Prompt != 150 || total.Completion != 30 || total.CacheHit != 90 || total.CacheMiss != 60 {
		t.Fatalf("unexpected total usage: %+v", total)
	}
	if len(agents) != 2 || agents[0].Agent != "planner" || agents[1].Agent != "researcher" {
		t.Fatalf("unexpected agent usage: %+v", agents)
	}
	if agents[0].Prompt != 100 || agents[1].Prompt != 50 {
		t.Fatalf("usage attribution mismatch: %+v", agents)
	}
}

func TestAggregateUsageMarksMissingMetricsUnavailable(t *testing.T) {
	view := executionview.View{
		Parent: executionview.Job{Agent: "planner"},
		Events: []executionview.Event{
			{Kind: api.EventModelCall, Usage: api.Usage{Prompt: 100, Completion: 20, TokenUsageAvailable: true, CacheHit: 100, CacheMiss: 0, CacheUsageAvailable: true}},
			{Kind: api.EventModelCall, Usage: api.Usage{Prompt: 50, Completion: 10}},
		},
	}
	total, _ := aggregateUsage(view)
	if total.TokensAvailable {
		t.Fatal("partial token data must not be presented as complete")
	}
	if total.CacheAvailable {
		t.Fatal("partial cache data must not be presented as complete")
	}
}

func TestPublicExecutionViewOmitsTaskAndReportContent(t *testing.T) {
	secretTask := "private parent objective"
	secretChild := "private child objective"
	secretSummary := "private child report summary"
	secretError := "private execution error"
	secretParentReport := "private parent final report"
	report := &delegation.Report{
		Version:      delegation.ContractVersion,
		TaskID:       "task-1",
		Agent:        "researcher",
		Status:       delegation.ReportCompleted,
		Summary:      secretSummary,
		Verification: []delegation.Evidence{{Check: "private check", Result: "private evidence result"}},
	}
	view := executionview.View{
		Parent: executionview.Job{ID: "parent-1", Task: secretTask, Error: secretError, Report: secretParentReport, Status: "done"},
		Delegations: []executionview.Delegation{{
			ToolCallID: "call-1",
			Children: []executionview.Child{{
				Execution: delegation.Execution{
					ParentJobID: "parent-1",
					ToolCallID:  "call-1",
					Task: delegation.Task{
						ID: "task-1", Agent: "researcher", Objective: secretChild,
						AcceptanceCriteria: []string{"private acceptance criteria"},
						DependsOn:          []string{"task-0"},
					},
					ChildJobID: "child-1",
					Status:     delegation.ExecutionCompleted,
					Report:     report,
				},
				Job: &executionview.Job{ID: "child-1", Task: secretChild, Error: secretError, Status: "done"},
			}},
		}},
	}
	encoded, err := json.Marshal(toExecutionViewResponse(view))
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, secret := range []string{secretTask, secretChild, secretSummary, secretError, secretParentReport, "private evidence result", "private acceptance criteria"} {
		if strings.Contains(body, secret) {
			t.Fatalf("public execution view leaked %q: %s", secret, body)
		}
	}
	for _, expected := range []string{"\"task_id\":\"task-1\"", "\"agent\":\"researcher\"", "\"depends_on\":[\"task-0\"]", "\"report_status\":\"completed\"", "\"status\":\"done\""} {
		if !strings.Contains(body, expected) {
			t.Fatalf("public execution view missing safe field %q: %s", expected, body)
		}
	}
}

func TestExecutionPageDoesNotRenderPrivateChildContent(t *testing.T) {
	secrets := []string{
		"private child objective",
		"private child report",
		"private child error",
		"private acceptance criteria",
	}
	view := executionview.View{
		Parent: executionview.Job{ID: "parent-1", Status: "running"},
		Delegations: []executionview.Delegation{{
			ToolCallID: "call-1",
			Children: []executionview.Child{{
				Execution: delegation.Execution{
					Task: delegation.Task{
						ID: "task-1", Agent: "researcher", Objective: secrets[0],
						AcceptanceCriteria: []string{secrets[3]},
						DependsOn:          []string{"prerequisite-task"},
					},
					ChildJobID: "child-1",
					Status:     delegation.ExecutionCompleted,
					Report: &delegation.Report{
						Version: delegation.ContractVersion, TaskID: "task-1",
						Agent: "researcher", Status: delegation.ReportCompleted, Summary: secrets[1],
					},
				},
				Job: &executionview.Job{ID: "child-1", Task: secrets[0], Error: secrets[2], Status: "done"},
			}},
		}},
	}
	var body strings.Builder
	if err := executionPageTemplate.Execute(&body, executionPageData{View: view}); err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(body.String(), secret) {
			t.Fatalf("execution page leaked private child content %q: %s", secret, body.String())
		}
	}
	if !strings.Contains(body.String(), "researcher") || !strings.Contains(body.String(), "task-1") ||
		!strings.Contains(body.String(), "Depends on: prerequisite-task") {
		t.Fatalf("safe child identity/status metadata missing: %s", body.String())
	}
}

func TestExecutionHandlersDoNotExposeInternalReadErrors(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := &Server{App: &loop.App{Store: store, EventLog: store}}

	for _, path := range []string{
		"/ui/execution?job=private-missing-job",
		"/execution?job=private-missing-job",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			if strings.HasPrefix(path, "/ui/") {
				s.handleExecutionPage(w, req)
			} else {
				s.handleExecutionView(w, req)
			}
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "private-missing-job") ||
				strings.Contains(w.Body.String(), "not found") {
				t.Fatalf("internal execution read error leaked: %s", w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "execution view could not be loaded") {
				t.Fatalf("generic error response missing: %s", w.Body.String())
			}
		})
	}
}

func TestExecutionPageRendersIndependentVerificationSummary(t *testing.T) {
	verification := executionview.Verification{
		ID: "verification-1", ParentJobID: "parent", ToolCallID: "call-1",
		TaskID: "task-1", ChildJobID: "child-1", ArtifactRef: "artifact-1",
		ArtifactSHA256: strings.Repeat("a", 64), ArtifactSetSHA256: strings.Repeat("e", 64), ArtifactCount: 2,
		Criterion: "tests pass", Command: "go", Executor: "*local.Executor", Isolated: false,
		Status: "passed", ExitCode: 0,
		StdoutSHA256: strings.Repeat("b", 64), StderrSHA256: strings.Repeat("c", 64),
		StartedAt: time.Unix(10, 0), FinishedAt: time.Unix(11, 0),
	}
	data := executionPageData{View: executionview.View{
		Parent: executionview.Job{ID: "parent", Status: "done"},
		Delegations: []executionview.Delegation{{
			ToolCallID: "call-1",
			Children: []executionview.Child{{
				Execution: delegation.Execution{
					ParentJobID: "parent", ToolCallID: "call-1",
					Task:       delegation.Task{ID: "task-1", Agent: "coder", Objective: "private objective"},
					ChildJobID: "child-1", Status: delegation.ExecutionCompleted,
				},
				Verifications: []executionview.Verification{
					verification,
					{
						ID: "verification-interrupted", ParentJobID: "parent", ToolCallID: "call-1",
						TaskID: "task-1", ChildJobID: "child-1", ArtifactRef: "artifact-2",
						ArtifactSHA256: strings.Repeat("d", 64), Criterion: "tests pass",
						Command: "go test", Executor: "*local.Executor", Status: "unknown", ExitCode: -1,
						StartedAt: time.Unix(20, 0), FinishedAt: time.Unix(21, 0),
					},
				},
				Reviews: []executionview.Review{{
					ID: "review-1", ArtifactSHA256: strings.Repeat("a", 64),
					VerificationID: "verification-1", ArtifactSetSHA256: strings.Repeat("e", 64),
					Criterion: "tests pass", Outcome: "accepted", Evidence: "Parent confirmed the test evidence.",
					CreatedAt: time.Unix(12, 0),
				}},
			}},
		}},
	}}
	var body strings.Builder
	if err := executionPageTemplate.Execute(&body, data); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"Snapshot-based executor verification", "selected artifact overlaid", "passed", "unknown", "reconcile external side effects", "*local.Executor", "Artifact SHA-256", verification.ArtifactSHA256, verification.StdoutSHA256,
		"Artifact set:", strings.Repeat("e", 64), "Parent review ledger", "accepted",
		"verification-1", "Parent confirmed the test evidence."} {
		if !strings.Contains(body.String(), expected) {
			t.Fatalf("verification detail %q missing from execution page: %s", expected, body.String())
		}
	}
	if strings.Contains(body.String(), "private objective") {
		t.Fatal("execution page leaked private child objective")
	}
}

func TestPublicExecutionViewLimitsVerificationDetails(t *testing.T) {
	view := executionview.View{
		Parent: executionview.Job{ID: "parent", Status: "done"},
		Delegations: []executionview.Delegation{{
			ToolCallID: "call-1",
			Children: []executionview.Child{{
				Execution: delegation.Execution{
					ParentJobID: "parent", ToolCallID: "call-1",
					Task:       delegation.Task{ID: "task-1", Agent: "coder", Objective: "private objective"},
					ChildJobID: "child-1", Status: delegation.ExecutionCompleted,
				},
				Verifications: []executionview.Verification{{
					ID: "verification-1", ParentJobID: "parent", ToolCallID: "call-1",
					TaskID: "task-1", ChildJobID: "child-1", ArtifactRef: "private-artifact-ref",
					ArtifactSHA256: strings.Repeat("a", 64), Criterion: "private acceptance criterion",
					Command: "go", Executor: "*local.Executor", Status: "passed", ExitCode: 0,
					StdoutSHA256: strings.Repeat("b", 64), StderrSHA256: strings.Repeat("c", 64),
					ArtifactSetSHA256: strings.Repeat("e", 64), ArtifactCount: 2,
					StartedAt: time.Unix(10, 0), FinishedAt: time.Unix(11, 0),
				}},
				Reviews: []executionview.Review{{
					ID: "review-public", ArtifactSHA256: strings.Repeat("a", 64),
					VerificationID: "verification-1", ArtifactSetSHA256: strings.Repeat("e", 64),
					Criterion: "private criterion", Outcome: "accepted", Evidence: "private review evidence",
				}},
			}},
		}},
	}
	encoded, err := json.Marshal(toExecutionViewResponse(view))
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, secret := range []string{"private objective", "private-artifact-ref", "private acceptance criterion", "private review evidence", "private criterion"} {
		if strings.Contains(body, secret) {
			t.Fatalf("public verification projection leaked %q: %s", secret, body)
		}
	}
	for _, safe := range []string{"verification-1", "*local.Executor", "artifact_sha256", "artifact_set_sha256", "artifact_count", "stdout_sha256", "review-public", "verification_id", "accepted"} {
		if !strings.Contains(body, safe) {
			t.Fatalf("safe verification metadata %q missing: %s", safe, body)
		}
	}
}

func TestExecutionPageRendersReconciliationSeparatelyFromUnknownResult(t *testing.T) {
	const privateEvidence = "confirmed no side effects after inspecting external system"
	data := executionPageData{View: executionview.View{
		Parent: executionview.Job{ID: "parent", Status: "done"},
		Delegations: []executionview.Delegation{{ToolCallID: "call-1", Children: []executionview.Child{{
			Execution: delegation.Execution{Task: delegation.Task{ID: "task"}, ChildJobID: "child"},
			Verifications: []executionview.Verification{{
				ID: "verification-unknown", Status: "unknown", Command: "go test ./...",
				Reconciliations: []executionview.Reconciliation{{
					ID: "reconcile-1", Outcome: "side_effects_absent", Actor: "operator",
					Evidence: privateEvidence, CreatedAt: time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC),
				}},
			}},
		}}}},
	}}
	var body strings.Builder
	if err := executionPageTemplate.Execute(&body, data); err != nil {
		t.Fatal(err)
	}
	got := body.String()
	for _, expected := range []string{"unknown", "Manual side-effect reconciliation", "side_effects_absent", "operator", privateEvidence, "do not authorize an automatic retry", `action="/reconcile"`, `name="parent_job_id" value="parent"`, `name="tool_call_id" value="call-1"`, `name="task_id" value="task"`, `name="verification_id" value="verification-unknown"`, `name="evidence"`, `name="outcome"`} {
		if !strings.Contains(got, expected) {
			t.Fatalf("expected reconciliation detail %q missing: %s", expected, got)
		}
	}
	if strings.Contains(got, "passed") {
		t.Fatalf("manual reconciliation must not make executor result appear passed: %s", got)
	}
}
