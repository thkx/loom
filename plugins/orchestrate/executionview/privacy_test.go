package executionview

import (
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
)

func TestSummarizeReconciliationDoesNotExposeOperatorNote(t *testing.T) {
	const privateNote = "private operator note with sensitive incident details"
	event := api.SessionEvent{
		SessionID: "job-1",
		Seq:       4,
		Kind:      api.EventToolAttemptReconciled,
		Time:      time.Now(),
		Payload:   []byte(`{"id":"tool-call-1","resolution":"` + privateNote + `"}`),
	}
	got, err := summarizeEvent(event)
	if err != nil {
		t.Fatalf("summarizeEvent: %v", err)
	}
	if strings.Contains(got.Summary, privateNote) {
		t.Fatalf("operator note leaked into summary: %q", got.Summary)
	}
	if got.Summary != "tool attempt reconciled" {
		t.Fatalf("unexpected safe summary %q", got.Summary)
	}
}
