package ctl

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestHandleExecutionPageKeepsFailureDetailsPrivate(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "failed-execution.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("failed-job", "run a task", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	const privateError = "provider credential rejected: private diagnostic"
	if err := store.JobEnd("failed-job", "failed", 0.5, nil, privateError); err != nil {
		t.Fatal(err)
	}

	server := &Server{App: &loop.App{WorkspaceID: "workspace-1", Store: store, EventLog: store}}
	recorder := httptest.NewRecorder()
	server.handleExecutionPage(recorder, httptest.NewRequest(http.MethodGet, "/ui/execution?job=failed-job", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "failed") {
		t.Fatalf("terminal failure status missing: %s", body)
	}
	if strings.Contains(body, privateError) {
		t.Fatalf("private failure details leaked into execution page: %s", body)
	}
	if strings.Contains(body, "<h2>Final result</h2>") {
		t.Fatalf("failed Job without a result rendered an empty final-result section: %s", body)
	}
}

func TestHandleExecutionPageRendersBoundedFinalReport(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "large-report.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.JobStart("large-report-job", "write a report", "workspace-1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	report := strings.Repeat("x", (64<<10)+128) + "TRAILING-SENTINEL"
	if err := store.JobEnd("large-report-job", "done", 0.5, report, ""); err != nil {
		t.Fatal(err)
	}

	server := &Server{App: &loop.App{WorkspaceID: "workspace-1", Store: store, EventLog: store}}
	recorder := httptest.NewRecorder()
	server.handleExecutionPage(recorder, httptest.NewRequest(http.MethodGet, "/ui/execution?job=large-report-job", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "<h2>Final result</h2>") || !strings.Contains(body, "[report truncated]") {
		t.Fatalf("bounded final report or truncation marker missing")
	}
	if strings.Contains(body, "TRAILING-SENTINEL") {
		t.Fatal("execution page rendered content beyond the report byte limit")
	}
}

func TestExecutionPageShowsBlockedChildStatusWithoutPrivateReport(t *testing.T) {
	const privateSummary = "private blocked-child report details"
	view := executionview.View{
		Parent: executionview.Job{ID: "parent-job", Status: "running"},
		Delegations: []executionview.Delegation{{
			ToolCallID: "delegate-call",
			Children: []executionview.Child{{
				Execution: delegation.Execution{
					Task:       delegation.Task{ID: "blocked-task", Agent: "reviewer"},
					ChildJobID: "blocked-child-job",
					Status:     delegation.ExecutionBlocked,
					Report: &delegation.Report{
						Version: delegation.ContractVersion,
						TaskID:  "blocked-task",
						Agent:   "reviewer",
						Status:  delegation.ReportBlocked,
						Summary: privateSummary,
					},
				},
			}},
		}},
	}

	var body strings.Builder
	if err := executionPageTemplate.Execute(&body, executionPageData{View: view}); err != nil {
		t.Fatal(err)
	}
	rendered := body.String()
	if !strings.Contains(rendered, "blocked") || !strings.Contains(rendered, "blocked-task") {
		t.Fatalf("blocked child identity/status missing: %s", rendered)
	}
	if strings.Contains(rendered, privateSummary) {
		t.Fatalf("private blocked-child report leaked into execution page: %s", rendered)
	}
}
