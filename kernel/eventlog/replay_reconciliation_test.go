package eventlog

import (
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestReplayAcceptsOperatorReconciliationForCompletedTool(t *testing.T) {
	tc := toolCall("publish-1", "publish_release", "{}")
	got, err := Replay([]api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{tc}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "publish-1", "name": "publish_release", "args": "{}", "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": "publish-1", "resolution": "completed", "detail": "release v1.2.3 is visible",
		})},
	})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 0 || len(got.Messages) != 2 ||
		!strings.Contains(got.Messages[1].Content, "external side effect completed") ||
		!strings.Contains(got.Messages[1].Content, "original tool output is unavailable") ||
		!strings.Contains(got.Messages[1].Content, "release v1.2.3 is visible") {
		t.Fatalf("operator-confirmed completion should resolve the unknown attempt without impersonating tool output: %+v", got)
	}
}

func TestReplayAcceptsOperatorReconciliationForNotExecutedTool(t *testing.T) {
	tc := toolCall("publish-2", "publish_release", "{}")
	got, err := Replay([]api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{tc}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "publish-2", "name": "publish_release", "args": "{}", "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": "publish-2", "resolution": "not_executed", "detail": "provider dashboard confirms no release was created",
		})},
	})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 0 || len(got.Messages) != 2 ||
		!strings.Contains(got.Messages[1].Content, "operator verified") {
		t.Fatalf("operator-confirmed non-execution should be safe to reconsider: %+v", got)
	}
}

func TestReplayRejectsReconciliationWithoutUnknownAttempt(t *testing.T) {
	tc := toolCall("publish-3", "publish_release", "{}")
	_, err := Replay([]api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{tc}),
		{Seq: 1, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": "publish-3", "resolution": "completed", "detail": "confirmed",
		})},
	})
	if err == nil {
		t.Fatal("expected reconciliation without a durable attempt-start event to be rejected")
	}
}
