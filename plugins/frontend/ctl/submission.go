package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/thkx/loom/plugins/modelconfig"
	"github.com/thkx/loom/plugins/store/sqlite"

	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/loop"
)

// JobQueue is the narrow durable capability required by the task submission API.
type JobQueue interface {
	ReserveJobWithAgent(id, task, agentName, workspaceID, workspacePath string) error
}

// TokenBudgetReader is the narrow read-only capability exposed to the local budget page.
type TokenBudgetReader interface {
	TokenBudget(ctx context.Context, account string) (sqlite.TokenBudgetSnapshot, error)
	ActiveTokenBudgetReservations(ctx context.Context, account string) ([]sqlite.TokenBudgetReservation, error)
}

// SubmissionServer accepts tasks and durably queues them before acknowledging.
// It intentionally exposes no execution or filesystem capabilities.
type JobHistory interface {
	ListJobSummariesForWorkspace(workspaceID string, limit int) ([]sqlite.JobSummary, error)
}

type SubmissionServer struct {
	App           *loop.App
	Queue         JobQueue
	History       JobHistory
	WorkspaceID   string
	WorkspacePath string
	Addr          string
	Settings      *modelconfig.Manager
	TokenBudget   TokenBudgetReader
}

type submitJobRequest struct {
	Task  string `json:"task"`
	Agent string `json:"agent"`
}

type submitJobResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (s *SubmissionServer) Listen() (net.Listener, error) {
	return listenLoopback(s.Addr)
}

func (s *SubmissionServer) Serve(listener net.Listener) error {
	if listener == nil {
		return fmt.Errorf("submission server requires a pre-bound loopback listener")
	}
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		return fmt.Errorf("submission server refuses a non-loopback listener: %s", listener.Addr())
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/jobs", s.handleJobs)
	mux.HandleFunc("/", s.handleHomePage)
	mux.HandleFunc("/ui", s.handleHomePage)
	mux.HandleFunc("/ui/settings", s.handleSettingsPage)
	mux.HandleFunc("/ui/budget", s.handleTokenBudgetPage)
	mux.HandleFunc("/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			s.handleSettingsUpdate(w, r)
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("/settings/test", s.handleSettingsTest)
	ui := &Server{App: s.App}
	mux.HandleFunc("/ui/jobs", ui.handleJobsPage)
	mux.HandleFunc("/ui/execution", ui.handleExecutionPage)
	mux.HandleFunc("/artifact/download", ui.handleAcceptedArtifactDownload)
	return http.Serve(listener, localRequestGuard(mux))
}

func (s *SubmissionServer) handleJobs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.handleSubmit(w, r)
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
	limit := 25
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			http.Error(w, "limit must be between 1 and 100", http.StatusBadRequest)
			return
		}
		limit = parsed
	}
	items, err := s.History.ListJobSummariesForWorkspace(s.WorkspaceID, limit)
	if err != nil {
		http.Error(w, "job history could not be loaded", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Jobs []sqlite.JobSummary `json:"jobs"`
	}{Jobs: items})
}

func (s *SubmissionServer) handleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.Queue == nil {
		http.Error(w, "task submission is unavailable", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req submitJobRequest
	isForm := false
	contentType := strings.TrimSpace(r.Header.Get("Content-Type"))
	if contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			http.Error(w, "invalid task request", http.StatusBadRequest)
			return
		}
		switch mediaType {
		case "application/x-www-form-urlencoded":
			isForm = true
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid task request", http.StatusBadRequest)
				return
			}
			for key, values := range r.PostForm {
				if (key != "task" && key != "agent") || len(values) != 1 {
					http.Error(w, "invalid task request", http.StatusBadRequest)
					return
				}
			}
			req.Task = r.PostForm.Get("task")
			req.Agent = r.PostForm.Get("agent")
		case "application/json":
			// Decode below.
		default:
			http.Error(w, "unsupported task request content type", http.StatusUnsupportedMediaType)
			return
		}
	}
	if !isForm {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			http.Error(w, "invalid task request", http.StatusBadRequest)
			return
		}
		var trailing any
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			http.Error(w, "invalid task request", http.StatusBadRequest)
			return
		}
	}
	task := strings.TrimSpace(req.Task)
	if task == "" || len(task) > 32768 {
		http.Error(w, "task must contain 1 to 32768 characters", http.StatusBadRequest)
		return
	}
	agent := strings.TrimSpace(req.Agent)
	if agent == "" {
		agent = "general"
	}
	if len(agent) > 128 {
		http.Error(w, "agent name is too long", http.StatusBadRequest)
		return
	}

	id := session.NewID()
	if err := s.Queue.ReserveJobWithAgent(id, task, agent, s.WorkspaceID, s.WorkspacePath); err != nil {
		http.Error(w, "task could not be queued", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if isForm {
		http.Redirect(w, r, "/ui/execution?job="+url.QueryEscape(id), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(submitJobResponse{ID: id, Status: "queued"})
}
