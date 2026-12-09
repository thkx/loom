package eventlog

import (
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestReplayReportsStartedToolAttemptWithoutResultAsUnknown(t *testing.T) {
	tc := toolCall("call-unknown", "charge_card", `{"amount":25}`)
	started := api.SessionEvent{Seq: 2, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
		"id": "call-unknown", "name": "charge_card", "args": `{"amount":25}`,
		"idempotent": false, "irreversible": true,
	})}
	got, err := Replay([]api.SessionEvent{
		userInputEvent(t, 0, "make a payment"),
		modelCallEvent(t, 1, "", []api.ToolCall{tc}),
		started,
	})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 1 {
		t.Fatalf("expected one unknown attempt, got %+v", got.UnknownToolAttempts)
	}
	attempt := got.UnknownToolAttempts[0]
	if attempt.ID != "call-unknown" || attempt.Name != "charge_card" || !attempt.Irreversible || attempt.Idempotent {
		t.Fatalf("unexpected unknown attempt metadata: %+v", attempt)
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" {
		t.Fatalf("incomplete tool round must not enter replay history: %+v", got.Messages)
	}
}

func TestReplayClearsUnknownAttemptWhenDurableResultExists(t *testing.T) {
	tc := toolCall("call-known", "write_file", `{"path":"x"}`)
	started := api.SessionEvent{Seq: 2, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
		"id": "call-known", "name": "write_file", "args": `{"path":"x"}`, "idempotent": true,
	})}
	result := toolCallEvent(t, 3, "call-known", "written")
	got, err := Replay([]api.SessionEvent{modelCallEvent(t, 0, "", []api.ToolCall{tc}), started, result})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 0 {
		t.Fatalf("durable result should resolve the attempt: %+v", got.UnknownToolAttempts)
	}
	if len(got.Messages) != 2 || got.Messages[1].Content != "written" {
		t.Fatalf("expected complete tool round in history, got %+v", got.Messages)
	}
}

func TestReplayPreservesCompletedCallWhenParallelRoundIsPartial(t *testing.T) {
	first := toolCall("done-1", "write_file", `{"path":"a"}`)
	second := toolCall("not-started-2", "write_file", `{"path":"b"}`)
	got, err := Replay([]api.SessionEvent{
		userInputEvent(t, 0, "write both files"),
		modelCallEvent(t, 1, "", []api.ToolCall{first, second}),
		toolCallEvent(t, 2, "done-1", "file a written"),
	})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 0 {
		t.Fatalf("unstarted second call is safe to reconsider: %+v", got.UnknownToolAttempts)
	}
	if len(got.Messages) != 4 || got.Messages[1].Role != "assistant" ||
		got.Messages[2].ToolCallID != "done-1" || got.Messages[3].ToolCallID != "not-started-2" {
		t.Fatalf("expected assistant round and both paired tool messages, got %+v", got.Messages)
	}
	if got.Messages[1].ToolCalls[0].ID != "done-1" || got.Messages[3].Content == "" {
		t.Fatalf("completed result or synthetic not-executed result missing: %+v", got.Messages)
	}
}

func TestReplayKeepsPartialToolRoundBeforeFollowingModelCall(t *testing.T) {
	first := toolCall("completed", "write_file", `{"path":"a"}`)
	second := toolCall("denied", "write_file", `{"path":"b"}`)
	got, err := Replay([]api.SessionEvent{
		userInputEvent(t, 0, "write both files"),
		modelCallEvent(t, 1, "", []api.ToolCall{first, second}),
		toolCallEvent(t, 2, "completed", "file a written"),
		toolCallEvent(t, 3, "denied", ""),
		modelCallEvent(t, 4, "done", nil),
	})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if !got.Complete || got.FinalAnswer != "done" {
		t.Fatalf("expected final answer after partial tool round, got %+v", got)
	}
	if len(got.Messages) != 4 || got.Messages[1].Role != "assistant" ||
		got.Messages[2].ToolCallID != "completed" || got.Messages[2].Content != "file a written" ||
		got.Messages[3].ToolCallID != "denied" {
		t.Fatalf("partial round must remain paired before next model call: %+v", got.Messages)
	}
}

func TestReplayDoesNotLetLaterFinalAnswerHideOrphanAttemptStart(t *testing.T) {
	started := api.SessionEvent{
		Seq: 0, Kind: api.EventToolAttemptStarted,
		Payload: mustJSON(t, map[string]any{
			"id": "orphan-start", "name": "publish_release", "args": "{}",
			"irreversible": true,
		}),
	}
	got, err := Replay([]api.SessionEvent{started, modelCallEvent(t, 1, "finished", nil)})
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if got.Complete || len(got.UnknownToolAttempts) != 1 || got.UnknownToolAttempts[0].ID != "orphan-start" {
		t.Fatalf("later final answer must not hide unresolved attempt: %+v", got)
	}
}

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
	if len(got.UnknownToolAttempts) != 0 || len(got.Messages) != 2 || got.Messages[1].Content != "release v1.2.3 is visible" {
		t.Fatalf("operator-confirmed completion should resolve the unknown attempt: %+v", got)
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
