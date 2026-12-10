package loop

import (
	"context"
	"fmt"
	"testing"

	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestChildFailureStatus(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want delegation.ReportStatus
	}{
		{name: "context cancellation", err: context.Canceled, want: delegation.ReportCancelled},
		{name: "wrapped context cancellation", err: fmt.Errorf("worker stopped: %w", context.Canceled), want: delegation.ReportCancelled},
		{name: "user cancellation", err: session.ErrCanceledByUser, want: delegation.ReportCancelled},
		{name: "interruption", err: session.ErrInterrupted, want: delegation.ReportCancelled},
		{name: "deadline exceeded remains failure", err: context.DeadlineExceeded, want: delegation.ReportFailed},
		{name: "ordinary error", err: fmt.Errorf("model unavailable"), want: delegation.ReportFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := childFailureStatus(tt.err); got != tt.want {
				t.Fatalf("childFailureStatus(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}
