package executionview

import (
	"strings"\n\t"encoding/json"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"\n\t"github.com/thkx/loom/plugins/orchestrate/delegation"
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

func TestPublicExecutionViewOmitsManualReconciliationEvidence(t *testing.T) {
	const privateEvidence = "private incident investigation details"
	view := View{Parent: Job{ID: "parent-1", Status: "done"}, Delegations: []Delegation{{
		ToolCallID: "call-1", Children: []Child{{
			Execution: delegation.Execution{ParentJobID: "parent-1", ToolCallID: "call-1", ChildJobID: "child-1", Status: delegation.ExecutionRunning, Task: delegation.Task{ID: "task-1", Agent: "coder"}},
			Verifications: []Verification{{
				ID: "verification-1", Status: "unknown", Command: "go test ./...",
				Reconciliations: []Reconciliation{{
					ID: "reconcile-1", Outcome: "inconclusive", Actor: "private-operator",
					Evidence: privateEvidence, CreatedAt: time.Now(),
				}},
			}},
		}},
	}}}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, secret := range []string{privateEvidence, "private-operator", "reconcile-1"} {
		if strings.Contains(body, secret) {
			t.Fatalf("public execution view leaked private reconciliation field %q: %s", secret, body)
		}
	}
}
