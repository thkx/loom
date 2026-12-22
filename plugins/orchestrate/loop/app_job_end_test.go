package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/session"
)

type jobEndErrorStore struct {
	*fakeJobStore
	endErr     error
	lastJobID  string
	lastStatus string
	lastErrMsg string
}

func (s *jobEndErrorStore) JobEnd(id, status string, _ float64, _ any, errMsg string) error {
	s.lastJobID = id
	s.lastStatus = status
	s.lastErrMsg = errMsg
	s.ended = append(s.ended, id+":"+status)
	return s.endErr
}

func TestTerminalJobStatusDistinguishesCancellationFromFailure(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "context cancellation", err: context.Canceled, want: "cancelled"},
		{name: "wrapped context cancellation", err: fmt.Errorf("worker stopped: %w", context.Canceled), want: "cancelled"},
		{name: "user cancellation", err: session.ErrCanceledByUser, want: "cancelled"},
		{name: "interruption", err: session.ErrInterrupted, want: "cancelled"},
		{name: "deadline remains failure", err: context.DeadlineExceeded, want: "failed"},
		{name: "ordinary error", err: errors.New("provider unavailable"), want: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := terminalJobStatus(tt.err); got != tt.want {
				t.Fatalf("terminalJobStatus(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

func TestFinishJobReturnsTerminalPersistenceError(t *testing.T) {
	persistErr := errors.New("database unavailable")
	store := &jobEndErrorStore{fakeJobStore: newFakeJobStore(), endErr: persistErr}
	app := &App{Store: store}

	err := app.finishJob("job-1", "done", 1.25, "result", nil)
	if !errors.Is(err, persistErr) {
		t.Fatalf("expected terminal persistence error to reach caller, got %v", err)
	}
	if store.lastJobID != "job-1" || store.lastStatus != "done" {
		t.Fatalf("unexpected JobEnd call: job=%q status=%q", store.lastJobID, store.lastStatus)
	}
}

func TestFinishJobPreservesExecutionAndPersistenceErrors(t *testing.T) {
	executionErr := errors.New("agent failed: provider-body-secret-marker")
	persistErr := errors.New("database unavailable")
	store := &jobEndErrorStore{fakeJobStore: newFakeJobStore(), endErr: persistErr}
	app := &App{Store: store}

	err := app.finishJob("job-2", "failed", 2, nil, executionErr)
	if !errors.Is(err, executionErr) {
		t.Errorf("expected original execution error to remain discoverable, got %v", err)
	}
	if !errors.Is(err, persistErr) {
		t.Errorf("expected terminal persistence error to remain discoverable, got %v", err)
	}
	if store.lastErrMsg == executionErr.Error() || strings.Contains(store.lastErrMsg, "agent failed") {
		t.Errorf("JobEnd persisted raw execution error text: %q", store.lastErrMsg)
	}
	if store.lastErrMsg == "" {
		t.Fatal("expected a safe error category to be persisted")
	}
}

func TestFinishJobReturnsExecutionErrorWhenPersistenceSucceeds(t *testing.T) {
	executionErr := errors.New("agent failed: provider-body-secret-marker")
	store := &jobEndErrorStore{fakeJobStore: newFakeJobStore()}
	app := &App{Store: store}

	err := app.finishJob("job-3", "failed", 0, nil, executionErr)
	if !errors.Is(err, executionErr) {
		t.Fatalf("expected original execution error, got %v", err)
	}
	const secretMarker = "provider-body-secret-marker"
	if strings.Contains(store.lastErrMsg, secretMarker) || strings.Contains(store.lastErrMsg, executionErr.Error()) {
		t.Fatalf("raw execution error was persisted: %q", store.lastErrMsg)
	}
	if store.lastErrMsg == "" {
		t.Fatal("expected a safe error category to be persisted")
	}
}
