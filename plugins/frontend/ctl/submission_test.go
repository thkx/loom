package ctl

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type recordingQueue struct {
	id            string
	task          string
	agent         string
	workspaceID   string
	workspacePath string
	err           error
}

func (q *recordingQueue) ReserveJobWithAgent(id, task, agent, workspaceID, workspacePath string) error {
	q.id, q.task, q.agent = id, task, agent
	q.workspaceID, q.workspacePath = workspaceID, workspacePath
	return q.err
}

func TestSubmissionHandlerDurablyReservesBeforeAccepted(t *testing.T) {
	queue := &recordingQueue{}
	s := &SubmissionServer{Queue: queue, WorkspaceID: "workspace-1", WorkspacePath: "/tmp/project"}
	req := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(`{"task":"  inspect this project  "}`))
	w := httptest.NewRecorder()

	s.handleSubmit(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", w.Code, w.Body.String())
	}
	if queue.id == "" || queue.task != "inspect this project" || queue.agent != "general" {
		t.Fatalf("unexpected durable reservation: %#v", queue)
	}
	if queue.workspaceID != "workspace-1" || queue.workspacePath != "/tmp/project" {
		t.Fatalf("workspace binding not persisted: %#v", queue)
	}
	var response submitJobResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.ID != queue.id || response.Status != "queued" {
		t.Fatalf("response does not identify queued Job: %#v", response)
	}
}

func TestSubmissionHandlerValidatesMethodAndPayload(t *testing.T) {
	s := &SubmissionServer{Queue: &recordingQueue{}}
	tests := []struct {
		name, method, body string
	}{
		{name: "method", method: http.MethodGet, body: `{}`},
		{name: "empty task", method: http.MethodPost, body: `{"task":"  "}`},
		{name: "unknown field", method: http.MethodPost, body: `{"task":"do work","workspace":"/tmp"}`},
		{name: "trailing JSON", method: http.MethodPost, body: `{"task":"do work"} {}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/jobs", strings.NewReader(tt.body))
			w := httptest.NewRecorder()
			s.handleSubmit(w, req)
			if tt.name == "method" && w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("expected 405, got %d", w.Code)
			}
			if tt.name != "method" && w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d", w.Code)
			}
		})
	}
}

func TestSubmissionHandlerDoesNotAcknowledgeQueueFailure(t *testing.T) {
	queue := &recordingQueue{err: errors.New("database details must not leak")}
	s := &SubmissionServer{Queue: queue}
	req := httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(`{"task":"do work"}`))
	w := httptest.NewRecorder()

	s.handleSubmit(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "database details") {
		t.Fatalf("internal error leaked: %s", w.Body.String())
	}
}
