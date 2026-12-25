package eventlog

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	return json.RawMessage(b)
}

func userInputEvent(t *testing.T, seq int, text string) api.SessionEvent {
	return api.SessionEvent{Seq: seq, Kind: api.EventUserInput,
		Payload: mustJSON(t, map[string]string{"text": text, "mode": "queue"})}
}

func modelCallEvent(t *testing.T, seq int, content string, toolCalls []api.ToolCall) api.SessionEvent {
	return api.SessionEvent{Seq: seq, Kind: api.EventModelCall, Payload: mustJSON(t, struct {
		Request  api.Request  `json:"request"`
		Response api.Response `json:"response"`
	}{Response: api.Response{Content: content, ToolCalls: toolCalls}})}
}

func toolCallEvent(t *testing.T, seq int, id, result string) api.SessionEvent {
	payload := map[string]any{"id": id, "action": "allow", "approved": true, "result": result, "executed": result != ""}
	return api.SessionEvent{Seq: seq, Kind: api.EventToolCall, Payload: mustJSON(t, payload)}
}

func toolCall(id, name, args string) api.ToolCall {
	return api.ToolCall{ID: id, Type: "function", Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: name, Arguments: args}}
}

func TestReplayEmptyLogReturnsEmptyIncompleteResult(t *testing.T) {
	r, err := Replay(nil)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(r.Messages) != 0 {
		t.Errorf("expected no messages, got %d", len(r.Messages))
	}
	if r.Complete {
		t.Error("expected Complete=false for an empty log")
	}
}

func TestReplayRejectsUnknownUserInputMode(t *testing.T) {
	events := []api.SessionEvent{{
		Seq: 0, Kind: api.EventUserInput,
		Payload: mustJSON(t, map[string]string{"text": "do work", "mode": "future-mode"}),
	}}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("Replay unknown user input mode error = %v, want unsupported mode", err)
	}
}

func TestReplayIgnoresModelResponseRejectedByCancellation(t *testing.T) {
	accepted := false
	events := []api.SessionEvent{
		userInputEvent(t, 0, "answer this"),
		{Seq: 1, Kind: api.EventModelCall, Payload: mustJSON(t, struct {
			Request  api.Request  `json:"request"`
			Response api.Response `json:"response"`
			Accepted bool         `json:"accepted"`
		}{Response: api.Response{Content: "late answer"}, Accepted: accepted})},
	}
	got, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete {
		t.Fatal("a model response rejected by cancellation must not complete replay")
	}
	if got.FinalAnswer != "" {
		t.Fatalf("replay accepted cancelled response as final answer: %q", got.FinalAnswer)
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" {
		t.Fatalf("expected only accepted input history, got %+v", got.Messages)
	}
}

func TestReplayStopsAtFinalAnswerAndMarksComplete(t *testing.T) {
	events := []api.SessionEvent{
		userInputEvent(t, 0, "what is 2+2?"),
		modelCallEvent(t, 1, "4", nil), // no tool calls -> final answer
	}
	r, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if !r.Complete {
		t.Fatal("expected Complete=true when the last model_call has no ToolCalls")
	}
	if r.FinalAnswer != "4" {
		t.Errorf("expected FinalAnswer=%q, got %q", "4", r.FinalAnswer)
	}
	// The final answer itself must NOT be appended as a message -- the caller
	// shouldn't feed it back to the model as if it were history to continue from.
	if len(r.Messages) != 1 || r.Messages[0].Role != "user" {
		t.Errorf("expected only the user_input message, got %+v", r.Messages)
	}
}

func TestReplayTreatsToolCallsWithoutAdvertisedToolsAsFinal(t *testing.T) {
	tool := toolCall("ignored-call", "unavailable_tool", `{}`)
	events := []api.SessionEvent{
		{Seq: 0, Kind: api.EventUserInput, Payload: mustJSON(t, map[string]string{"text": "answer this", "mode": "queue"})},
		{Seq: 1, Kind: api.EventModelCall, Payload: mustJSON(t, struct {
			Request        api.Request  `json:"request"`
			Response       api.Response `json:"response"`
			ToolsAvailable bool         `json:"tools_available"`
		}{
			Request:        api.Request{Tools: nil},
			Response:       api.Response{Content: "completed without tools", ToolCalls: []api.ToolCall{tool}},
			ToolsAvailable: false,
		})},
	}
	got, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || got.FinalAnswer != "completed without tools" {
		t.Fatalf("Replay = complete:%t answer:%q; want completed final response", got.Complete, got.FinalAnswer)
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" {
		t.Fatalf("unexpected replay history: %+v", got.Messages)
	}
}

func TestReplayCompletesAFullToolRoundIntoAssistantAndToolMessages(t *testing.T) {
	tc := toolCall("call-1", "read_file", `{"path":"a.txt"}`)
	events := []api.SessionEvent{
		userInputEvent(t, 0, "read a.txt"),
		modelCallEvent(t, 1, "", []api.ToolCall{tc}),
		toolCallEvent(t, 2, "call-1", "file contents here"),
	}
	r, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if r.Complete {
		t.Fatal("expected Complete=false -- the log doesn't end with a final answer")
	}
	if len(r.Messages) != 3 {
		t.Fatalf("expected 3 messages (user, assistant, tool), got %d: %+v", len(r.Messages), r.Messages)
	}
	if r.Messages[1].Role != "assistant" || len(r.Messages[1].ToolCalls) != 1 {
		t.Errorf("expected message 1 to be the assistant's tool-calling message, got %+v", r.Messages[1])
	}
	if r.Messages[2].Role != "tool" || r.Messages[2].ToolCallID != "call-1" || r.Messages[2].Content != "file contents here" {
		t.Errorf("expected message 2 to be the matching tool result, got %+v", r.Messages[2])
	}
}

func TestReplayPreservesDeniedToolRoundWithoutReexecutingIt(t *testing.T) {
	// A durable executed=false result proves the tool function did not run. Keep the
	// assistant/tool pair so a resumed model sees the denial instead of reissuing blindly.
	tc := toolCall("call-1", "run_command", `{"cmd":"echo hi"}`)
	events := []api.SessionEvent{
		userInputEvent(t, 0, "run echo hi"),
		modelCallEvent(t, 1, "", []api.ToolCall{tc}),
		{Seq: 2, Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
			"id": "call-1", "result": "", "executed": false, "completed": false,
			"action": "deny", "approved": false,
		})},
	}
	r, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(r.Messages) != 3 || r.Messages[1].Role != "assistant" ||
		r.Messages[2].Role != "tool" || r.Messages[2].ToolCallID != "call-1" {
		t.Fatalf("expected the denied tool round to remain paired in history, got %+v", r.Messages)
	}
	if !strings.Contains(r.Messages[2].Content, "do not retry") {
		t.Fatalf("denial must not be presented as safe to retry: %q", r.Messages[2].Content)
	}
}

func TestReplayHandlesMultipleToolCallsInOneRound(t *testing.T) {
	tc1 := toolCall("call-1", "read_file", `{"path":"a"}`)
	tc2 := toolCall("call-2", "read_file", `{"path":"b"}`)
	events := []api.SessionEvent{
		userInputEvent(t, 0, "read both files"),
		modelCallEvent(t, 1, "", []api.ToolCall{tc1, tc2}),
		toolCallEvent(t, 2, "call-2", "contents of b"), // out of order on purpose
		toolCallEvent(t, 3, "call-1", "contents of a"),
	}
	r, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	// user + assistant + 2 tool result messages (one per tool call) = 4.
	if len(r.Messages) != 4 {
		t.Fatalf("expected 4 messages (user, assistant, tool, tool), got %d: %+v", len(r.Messages), r.Messages)
	}
}

func TestReplayPreservesToolMessageOrderMatchingOriginalToolCalls(t *testing.T) {
	tc1 := toolCall("call-1", "read_file", `{"path":"a"}`)
	tc2 := toolCall("call-2", "read_file", `{"path":"b"}`)
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{tc1, tc2}),
		// Results arrive out of order relative to the original ToolCalls slice.
		toolCallEvent(t, 1, "call-2", "contents of b"),
		toolCallEvent(t, 2, "call-1", "contents of a"),
	}
	r, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	// No user_input event in this test -- just assistant + 2 tool result messages = 3.
	if len(r.Messages) != 3 {
		t.Fatalf("expected 3 messages (assistant, tool, tool), got %d: %+v", len(r.Messages), r.Messages)
	}
	// Tool messages must come back in the original ToolCalls order (call-1, call-2),
	// not the order their results were logged in (call-2, call-1).
	if r.Messages[1].ToolCallID != "call-1" {
		t.Errorf("expected first tool message to be call-1, got %q", r.Messages[1].ToolCallID)
	}
	if r.Messages[2].ToolCallID != "call-2" {
		t.Errorf("expected second tool message to be call-2, got %q", r.Messages[2].ToolCallID)
	}
}

func TestReplayRejectsOrphanExecutedToolCallWithoutModelCall(t *testing.T) {
	events := []api.SessionEvent{
		toolCallEvent(t, 0, "orphan", "some result"),
		userInputEvent(t, 1, "hello"),
	}
	if _, err := Replay(events); err == nil {
		t.Fatal("expected an orphan executed tool result to block replay")
	}
}

func TestReplayRejectsGappedEventSequence(t *testing.T) {
	events := []api.SessionEvent{
		userInputEvent(t, 0, "perform the task"),
		modelCallEvent(t, 2, "apparently complete", nil),
	}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "sequence is incomplete") {
		t.Fatalf("Replay should reject a missing event sequence, got %v", err)
	}
}

func TestReplayMalformedPayloadReturnsError(t *testing.T) {
	events := []api.SessionEvent{
		{Seq: 0, Kind: api.EventUserInput, Payload: json.RawMessage(`not valid json`)},
	}
	if _, err := Replay(events); err == nil {
		t.Fatal("expected an error for a malformed payload, got nil")
	}
}

func TestLoggerLoadEventsDelegatesToUnderlyingLog(t *testing.T) {
	m := &memLog{}
	l := New(m, "job-x")
	l.LogUserInput(context.Background(), "hi", "queue")
	events, err := l.LoadEvents(context.Background())
	if err != nil {
		t.Fatalf("LoadEvents failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
}

func TestLoggerLoadEventsOnNilLoggerReturnsEmptyNotError(t *testing.T) {
	var l *Logger
	events, err := l.LoadEvents(context.Background())
	if err != nil {
		t.Fatalf("expected no error for a nil Logger, got %v", err)
	}
	if events != nil {
		t.Errorf("expected nil events for a nil Logger, got %v", events)
	}
}

func TestReplayExplainsToolNotExecutedBeforeAttemptStart(t *testing.T) {
	tc := toolCall("cancelled-call", "write_file", "{}")
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{tc}),
		{Seq: 1, Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
			"id": "cancelled-call", "result": "", "executed": false, "completed": false,
			"action": "allow", "approved": true,
		})},
	}
	got, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 || got.Messages[1].Role != "tool" {
		t.Fatalf("expected assistant and tool messages, got %+v", got.Messages)
	}
	if !strings.Contains(got.Messages[1].Content, "safe to reconsider") {
		t.Fatalf("unexecuted tool call must be explicitly safe to reconsider, got %q", got.Messages[1].Content)
	}
}

func TestReplayPreservesCompletedParallelToolResultAfterReconciliation(t *testing.T) {
	first := toolCall("call-1", "publish", `{"item":"first"}`)
	second := toolCall("call-2", "publish", `{"item":"second"}`)
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{first, second}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "call-1", "name": "publish", "args": first.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "call-2", "name": "publish", "args": second.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 3, Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
			"id": "call-2", "result": "second published", "executed": true, "completed": true,
			"action": "allow", "approved": true,
		})},
	}

	before, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.UnknownToolAttempts) != 1 || before.UnknownToolAttempts[0].ID != "call-1" {
		t.Fatalf("expected only call-1 to remain unknown, got %+v", before.UnknownToolAttempts)
	}
	if len(before.Messages) != 0 {
		t.Fatalf("must not expose a partial tool round before unknown outcome is reconciled: %+v", before.Messages)
	}

	events = append(events, api.SessionEvent{
		Seq: 4, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": "call-1", "resolution": "not_executed",
			"detail": "operator verified the publish request was never sent",
		}),
	})
	after, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.UnknownToolAttempts) != 0 {
		t.Fatalf("expected reconciliation to resolve all unknown attempts, got %+v", after.UnknownToolAttempts)
	}
	if len(after.Messages) != 3 || after.Messages[0].Role != "assistant" {
		t.Fatalf("expected the original assistant message and both tool results, got %+v", after.Messages)
	}
	if after.Messages[1].ToolCallID != "call-1" || !strings.Contains(after.Messages[1].Content, "safe to reconsider") {
		t.Fatalf("reconciled call must be safe to reconsider, got %+v", after.Messages[1])
	}
	if after.Messages[2].ToolCallID != "call-2" || after.Messages[2].Content != "second published" {
		t.Fatalf("completed parallel result must remain intact, got %+v", after.Messages[2])
	}
}

func TestReplayPreservesSuccessfullyExecutedEmptyResult(t *testing.T) {
	tc := toolCall("empty-call", "write_file", "{}")
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{tc}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "empty-call", "name": "write_file", "args": "{}",
			"idempotent": true, "irreversible": false,
		})},
		{Seq: 2, Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
			"id": "empty-call", "result": "", "executed": true, "completed": true,
		})},
	}
	got, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("expected assistant and tool messages, got %+v", got.Messages)
	}
	if got.Messages[1].Role != "tool" || got.Messages[1].ToolCallID != "empty-call" || got.Messages[1].Content != "" {
		t.Fatalf("empty result not replayed: %+v", got.Messages[1])
	}
}

func TestReplayReconcilesUnknownAttemptWithoutLosingNeverStartedParallelCall(t *testing.T) {
	first := toolCall("call-1", "publish", `{"item":"first"}`)
	second := toolCall("call-2", "publish", `{"item":"second"}`)
	third := toolCall("call-3", "publish", `{"item":"third"}`)
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{first, second, third}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "call-1", "name": "publish", "args": first.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": "call-2", "name": "publish", "args": second.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 3, Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
			"id": "call-2", "result": "second published", "executed": true, "completed": true,
			"action": "allow", "approved": true,
		})},
	}

	before, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.UnknownToolAttempts) != 1 || before.UnknownToolAttempts[0].ID != "call-1" {
		t.Fatalf("only the started-but-unfinished call should be unknown; got %+v", before.UnknownToolAttempts)
	}
	if len(before.Messages) != 0 {
		t.Fatalf("must not expose a partial round while call-1 is unknown: %+v", before.Messages)
	}

	events = append(events, api.SessionEvent{
		Seq: 4, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": "call-1", "resolution": "not_executed",
			"detail": "operator verified no request was sent",
		}),
	})
	after, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.UnknownToolAttempts) != 0 {
		t.Fatalf("expected no unresolved attempts after reconciliation: %+v", after.UnknownToolAttempts)
	}
	if len(after.Messages) != 4 || after.Messages[0].Role != "assistant" {
		t.Fatalf("expected assistant plus all three tool messages, got %+v", after.Messages)
	}
	if after.Messages[1].ToolCallID != "call-1" || !strings.Contains(after.Messages[1].Content, "safe to reconsider") {
		t.Fatalf("reconciled call should be safe to reconsider: %+v", after.Messages[1])
	}
	if after.Messages[2].ToolCallID != "call-2" || after.Messages[2].Content != "second published" {
		t.Fatalf("completed sibling result was lost: %+v", after.Messages[2])
	}
	if after.Messages[3].ToolCallID != "call-3" || !strings.Contains(after.Messages[3].Content, "safe to reconsider") {
		t.Fatalf("never-started call should be safe to reconsider: %+v", after.Messages[3])
	}
}

func TestReplayRejectsUnknownEventKind(t *testing.T) {
	events := []api.SessionEvent{
		userInputEvent(t, 0, "perform an operation"),
		{Seq: 1, Kind: api.SessionEventKind("future_execution_event"), Payload: mustJSON(t, map[string]string{"state": "started"})},
	}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "unsupported session event kind") {
		t.Fatalf("expected unknown event kind to fail closed, got %v", err)
	}
}

func TestReplayRejectsUserInputInsideUnfinishedToolRound(t *testing.T) {
	tc := toolCall("call-1", "write_file", `{"path":"result.txt"}`)
	events := []api.SessionEvent{
		userInputEvent(t, 0, "write a file"),
		modelCallEvent(t, 1, "", []api.ToolCall{tc}),
		userInputEvent(t, 2, "actually change the filename"),
	}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "interrupts an unfinished tool round") {
		t.Fatalf("expected interrupted tool round to fail closed, got %v", err)
	}
}

func TestReplayRejectsDuplicateToolAttemptStart(t *testing.T) {
	call := toolCall("call-duplicate", "publish", `{}`)
	started := api.SessionEvent{Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
		"id": call.ID, "name": "publish", "args": "{}",
	})}
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{call}),
		started,
		{Kind: api.EventToolAttemptStarted, Payload: started.Payload},
	}
	events[2].Seq = 2
	events[1].Seq = 1
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "duplicate tool attempt-start") {
		t.Fatalf("expected duplicate attempt-start to fail closed, got %v", err)
	}
}

func TestReplayRejectsDuplicateCompletedToolResult(t *testing.T) {
	call := toolCall("call-duplicate-result", "publish", `{}`)
	start := api.SessionEvent{Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
		"id": call.ID, "name": "publish", "args": "{}",
	})}
	result := api.SessionEvent{Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
		"id": call.ID, "result": "published", "executed": true, "completed": true,
	})}
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{call}),
		start,
		result,
		result,
	}
	events[1].Seq, events[2].Seq, events[3].Seq = 1, 2, 3
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "duplicate tool result") {
		t.Fatalf("expected duplicate completed result to fail closed, got %v", err)
	}
}

func TestReplayRejectsAttemptStartAfterCompletedResult(t *testing.T) {
	call := toolCall("call-start-after-result", "publish", `{}`)
	result := api.SessionEvent{Kind: api.EventToolCall, Payload: mustJSON(t, map[string]any{
		"id": call.ID, "result": "published", "executed": true, "completed": true,
	})}
	start := api.SessionEvent{Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
		"id": call.ID, "name": "publish", "args": "{}",
	})}
	events := []api.SessionEvent{modelCallEvent(t, 0, "", []api.ToolCall{call}), result, start}
	events[1].Seq, events[2].Seq = 1, 2
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "already completed") {
		t.Fatalf("expected attempt after completion to fail closed, got %v", err)
	}
}

func TestReplayRejectsDuplicateToolCallIDsInModelResponse(t *testing.T) {
	first := toolCall("duplicate-id", "publish", `{"item":"first"}`)
	second := toolCall("duplicate-id", "publish", `{"item":"second"}`)
	events := []api.SessionEvent{modelCallEvent(t, 0, "", []api.ToolCall{first, second})}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "duplicate tool call ID") {
		t.Fatalf("expected duplicate tool-call IDs to fail closed, got %v", err)
	}
}

func TestReplayRejectsEmptyToolCallIDInModelResponse(t *testing.T) {
	call := toolCall(" ", "publish", `{}`)
	events := []api.SessionEvent{modelCallEvent(t, 0, "", []api.ToolCall{call})}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "empty ID") {
		t.Fatalf("expected empty tool-call ID to fail closed, got %v", err)
	}
}

func TestReplayCompletedReconciliationLabelsVerificationDetail(t *testing.T) {
	call := toolCall("completed-call", "publish", `{"item":"release"}`)
	const detail = "provider dashboard confirms release ID rel-123"
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{call}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": call.ID, "name": "publish", "args": call.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": call.ID, "resolution": "completed", "detail": detail,
		})},
	}

	got, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 0 {
		t.Fatalf("completed reconciliation left unknown attempts: %+v", got.UnknownToolAttempts)
	}
	if len(got.Messages) != 2 || got.Messages[1].Role != "tool" || got.Messages[1].ToolCallID != call.ID {
		t.Fatalf("expected assistant and reconciled tool messages, got %+v", got.Messages)
	}
	content := got.Messages[1].Content
	if !strings.Contains(content, "external side effect completed") ||
		!strings.Contains(content, "original tool output is unavailable") ||
		!strings.Contains(content, detail) {
		t.Fatalf("reconciliation must distinguish verification detail from original tool output, got %q", content)
	}
}

func TestReplayRejectsDelegationRuntimeReconciliationForOtherTool(t *testing.T) {
	call := toolCall("runtime-wrong-tool-call", "publish", `{"item":"release"}`)
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{call}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": call.ID, "name": "publish", "args": call.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": call.ID, "resolution": "completed", "detail": `{"status":"completed"}`,
			"resolved_by": "delegation_runtime",
		})},
	}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "cannot reconcile non-delegation tool call") {
		t.Fatalf("delegation runtime marker must not authorize a non-delegation tool result, got %v", err)
	}
}

func TestReplayDelegationRuntimeReconciliationPreservesExactToolResult(t *testing.T) {
	call := toolCall("runtime-completed-call", "delegate_tasks", `{"job":"child"}`)
	const detail = `{"status":"completed","child_job":"child-123","summary":"published"}`
	events := []api.SessionEvent{
		modelCallEvent(t, 0, "", []api.ToolCall{call}),
		{Seq: 1, Kind: api.EventToolAttemptStarted, Payload: mustJSON(t, map[string]any{
			"id": call.ID, "name": "delegate_tasks", "args": call.Function.Arguments,
			"idempotent": false, "irreversible": true,
		})},
		{Seq: 2, Kind: api.EventToolAttemptReconciled, Payload: mustJSON(t, map[string]any{
			"id": call.ID, "resolution": "completed", "detail": detail,
			"resolved_by": "delegation_runtime",
		})},
	}

	got, err := Replay(events)
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(got.UnknownToolAttempts) != 0 {
		t.Fatalf("runtime-reconstructed completion left unknown attempts: %+v", got.UnknownToolAttempts)
	}
	if len(got.Messages) != 2 || got.Messages[1].Role != "tool" ||
		got.Messages[1].ToolCallID != call.ID || got.Messages[1].Content != detail {
		t.Fatalf("delegation runtime must replay the exact reconstructed result, got %+v", got.Messages)
	}
}

func TestReplayDoesNotCompleteTruncatedModelResponse(t *testing.T) {
	events := []api.SessionEvent{
		userInputEvent(t, 0, "write a careful implementation"),
		{Seq: 1, Kind: api.EventModelCall, Payload: mustJSON(t, struct {
			Request  api.Request  `json:"request"`
			Response api.Response `json:"response"`
		}{Response: api.Response{Content: "partial output", FinishReason: "length"}})},
	}
	got, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.FinalAnswer != "" {
		t.Fatalf("truncated response was accepted as complete: %+v", got)
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" {
		t.Fatalf("truncated assistant content must not enter resumed history: %+v", got.Messages)
	}
}

func TestReplayRejectsToolCallsFromIncompleteModelResponse(t *testing.T) {
	call := toolCall("partial-call", "write_file", `{"path":"result.txt"}`)
	events := []api.SessionEvent{
		userInputEvent(t, 0, "write a file"),
		{Seq: 1, Kind: api.EventModelCall, Payload: mustJSON(t, struct {
			Request  api.Request  `json:"request"`
			Response api.Response `json:"response"`
		}{Response: api.Response{ToolCalls: []api.ToolCall{call}, FinishReason: "length"}})},
	}
	if _, err := Replay(events); err == nil || !strings.Contains(err.Error(), "incomplete finish reason") {
		t.Fatalf("partial tool call must block replay, got %v", err)
	}
}
