// Package eventlog 的回放逻辑：把 SessionEvent 日志重放成 []api.Message，供
// kernel/session.Agent.RunHistory 在 resume 时接着跑，而不是从 {system, user} 重新
// 开始（docs/SESSION_LOG.md 第2.5节，这是会话日志这个设计要解决的最优先问题）。
package eventlog

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
)

// ReplayResult 是 Replay 的输出。Messages 可以直接作为 RunHistory 的 msgs 参数
// （调用方负责在最前面补一条 system 消息——system prompt 从来不会被写进日志，
// 见 kernel/session.RunHistory 的说明：日志记的是"循环开始时的最后一条 user 消息"，
// 不是整个 msgs，所以回放不能指望从日志里找到 system 消息）。
type ReplayResult struct {
	Messages []api.Message
	// UnknownToolAttempts lists tool functions whose durable start event has no durable result.
	// Such calls may have produced external side effects and must never be replayed automatically.
	UnknownToolAttempts []UnknownToolAttempt
	// Complete 为 true 表示日志显示这个会话已经跑到了最终答案（最后一条 model_call
	// 事件的 Response 没有 ToolCalls）——调用方应该把这个当成"不需要 resume，这一步
	// 已经做完了"，而不是把 Messages 喂给 RunHistory 再跑一轮（那样会让模型看到自己
	// 已经给出的最终答案又被当成历史的一部分，继续对话，不是预期行为）。
	Complete bool
	// FinalAnswer 在 Complete 为 true 时是那条最终答案的内容。
	FinalAnswer string
}

// UnknownToolAttempt describes a tool invocation that may have completed externally
// but whose result was not durably recorded before interruption.
type UnknownToolAttempt struct {
	ID           string
	Name         string
	Args         string
	Idempotent   bool
	Irreversible bool
	StartedAt    time.Time `json:"-"`
}

// Replay 重建最后一个可信的模型消息边界。调用开始事件存在但没有 completed 结果时，
// 工具可能已经产生外部副作用，必须报告 UnknownToolAttempts；不能把它当成未执行后重试。
// 对于没有开始事件的调用，可以安全地重新考虑；并行轮次中已经完成的调用结果必须保留，
// 避免重新发起整个 assistant 工具轮次而重复执行已完成的副作用。
func Replay(events []api.SessionEvent) (ReplayResult, error) {
	// Load returns the complete append-only session history. Since Logger assigns
	// sequence numbers from zero and advances only after a successful append, a
	// gap means durable history is missing. Replaying across it could mistake a
	// missing tool-attempt event for proof that no side effect occurred.
	for i, event := range events {
		if event.Seq != i {
			return ReplayResult{}, fmt.Errorf("session event sequence is incomplete at index %d: got seq %d", i, event.Seq)
		}
	}
	var msgs []api.Message
	// pending 保存当前工具轮次。完整结果可直接提交；部分结果只在没有未知副作用时
	// 以占位工具消息补齐，避免重放已经成功执行过的并行调用。
	var pending *pendingToolRound
	started := map[string]UnknownToolAttempt{}
	resolved := map[string]bool{}

	for _, ev := range events {
		switch ev.Kind {
		case api.EventUserInput:
			if pending != nil || len(started) > 0 {
				return ReplayResult{}, fmt.Errorf("user input at seq %d interrupts an unfinished tool round", ev.Seq)
			}
			var p struct {
				Text string `json:"text"`
				Mode string `json:"mode"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			switch p.Mode {
			case "", "queue", "steer", "interrupt":
				// Empty mode is retained for compatibility with legacy user_input events.
				// Interrupt still has no distinct replay semantics; see the architecture audit.
			default:
				return ReplayResult{}, fmt.Errorf("user_input at seq %d has unsupported mode %q", ev.Seq, p.Mode)
			}
			// user_input is only valid at a completed tool-round boundary. If it
			// appears while a tool round or attempt is unresolved, the event order
			// cannot be replayed safely: fail closed rather than pairing new input
			// with an incomplete set of tool results. Unknown external outcomes
			// require reconciliation before the session can resume.
			msgs = append(msgs, api.Message{Role: "user", Content: p.Text})

		case api.EventModelCall:
			var p struct {
				Request        api.Request  `json:"request"`
				Response       api.Response `json:"response"`
				Accepted       *bool        `json:"accepted"`
				ToolsAvailable *bool        `json:"tools_available"`
				Purpose        string       `json:"purpose"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			if p.Purpose == "intent_classification" {
				continue
			}
			if len(started) > 0 {
				return ReplayResult{Messages: msgs, UnknownToolAttempts: unknownToolAttempts(started)}, nil
			}
			if pending != nil {
				msgs = appendPartialToolRound(msgs, pending)
				pending = nil
			}
			// A provider response observed after cancellation is diagnostic evidence,
			// not an accepted conversation turn. Legacy events omit Accepted and
			// retain their historical accepted semantics.
			if p.Accepted != nil && !*p.Accepted {
				continue
			}
			// Older logs may contain responses that the Provider previously exposed
			// despite a non-final finish reason. Never promote truncated or filtered
			// text to a completed answer, and never replay tool calls from such a turn.
			switch p.Response.FinishReason {
			case "", "stop": // Empty is retained for legacy events written before this field was persisted.
				if p.Response.FinishReason == "stop" && len(p.Response.ToolCalls) != 0 {
					return ReplayResult{}, fmt.Errorf("model_call at seq %d has tool calls with finish reason stop", ev.Seq)
				}
			case "tool_calls":
				if len(p.Response.ToolCalls) == 0 {
					return ReplayResult{}, fmt.Errorf("model_call at seq %d has finish reason tool_calls without tool calls", ev.Seq)
				}
			case "length", "content_filter":
				if len(p.Response.ToolCalls) != 0 {
					return ReplayResult{}, fmt.Errorf("model_call at seq %d has tool calls with incomplete finish reason %q", ev.Seq, p.Response.FinishReason)
				}
				continue
			default:
				return ReplayResult{}, fmt.Errorf("model_call at seq %d has unsupported finish reason %q", ev.Seq, p.Response.FinishReason)
			}
			// Explicit availability is authoritative for new events. Older logs do not
			// carry this marker, so retain their historical tool-call replay semantics.
			if len(p.Response.ToolCalls) == 0 || (p.ToolsAvailable != nil && !*p.ToolsAvailable) {
				return ReplayResult{Messages: msgs, Complete: true, FinalAnswer: p.Response.Content}, nil
			}
			// Tool-call IDs are the durable correlation key for attempt/result events.
			// Duplicate or empty IDs make the round ambiguous because replay state is keyed by ID.
			seenCallIDs := make(map[string]struct{}, len(p.Response.ToolCalls))
			for _, call := range p.Response.ToolCalls {
				if strings.TrimSpace(call.ID) == "" {
					return ReplayResult{}, fmt.Errorf("model_call at seq %d contains a tool call with an empty ID", ev.Seq)
				}
				if _, exists := seenCallIDs[call.ID]; exists {
					return ReplayResult{}, fmt.Errorf("model_call at seq %d contains duplicate tool call ID %q", ev.Seq, call.ID)
				}
				seenCallIDs[call.ID] = struct{}{}
			}
			pending = &pendingToolRound{
				assistant:   api.Message{Role: "assistant", Content: p.Response.Content, ToolCalls: p.Response.ToolCalls},
				want:        len(p.Response.ToolCalls),
				results:     map[string]string{},
				notExecuted: map[string]string{},
			}

		case api.EventToolAttemptStarted:
			var p UnknownToolAttempt
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			if strings.TrimSpace(p.ID) == "" {
				return ReplayResult{}, fmt.Errorf("tool attempt-start event at seq %d has an empty call ID", ev.Seq)
			}
			// Attempt-start events can outlive or be detached from their model_call
			// in legacy/delegated session histories. Preserve the fail-closed behavior:
			// an unmatched start remains an UnknownToolAttempt and blocks automatic
			// replay; it must not be silently discarded or treated as safe to retry.
			if resolved[p.ID] {
				return ReplayResult{}, fmt.Errorf("tool attempt-start for already completed or reconciled call %q", p.ID)
			}
			if _, exists := started[p.ID]; exists {
				return ReplayResult{}, fmt.Errorf("duplicate tool attempt-start for call %q", p.ID)
			}
			if pending != nil {
				if _, exists := pending.results[p.ID]; exists {
					return ReplayResult{}, fmt.Errorf("tool attempt-start for already completed call %q", p.ID)
				}
				if _, exists := pending.notExecuted[p.ID]; exists {
					return ReplayResult{}, fmt.Errorf("tool attempt-start for already resolved call %q", p.ID)
				}
			}
			p.StartedAt = ev.Time
			started[p.ID] = p

		case api.EventToolAttemptReconciled:
			var p struct {
				ID         string `json:"id"`
				Resolution string `json:"resolution"`
				Detail     string `json:"detail"`
				ResolvedBy string `json:"resolved_by"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			if pending == nil || !pendingHasCall(pending, p.ID) {
				return ReplayResult{}, fmt.Errorf("reconciliation for tool call %q has no matching pending model_call", p.ID)
			}
			if _, ok := started[p.ID]; !ok {
				return ReplayResult{}, fmt.Errorf("tool call %q has no unresolved attempt to reconcile", p.ID)
			}
			if p.ResolvedBy == "delegation_runtime" && started[p.ID].Name != "delegate_tasks" {
				return ReplayResult{}, fmt.Errorf("delegation runtime cannot reconcile non-delegation tool call %q", p.ID)
			}
			if strings.TrimSpace(p.Detail) == "" {
				return ReplayResult{}, fmt.Errorf("tool call %q reconciliation detail is required", p.ID)
			}
			delete(started, p.ID)
			resolved[p.ID] = true
			switch p.Resolution {
			case "completed":
				delete(pending.notExecuted, p.ID)
				if p.ResolvedBy == "delegation_runtime" {
					// The delegation runtime reconstructed this exact tool result from
					// durable child Job outcomes; unlike operator detail, it is safe to
					// replay as the original structured tool output.
					pending.results[p.ID] = p.Detail
				} else {
					pending.results[p.ID] = "operator verified that the external side effect completed; the original tool output is unavailable. Verification detail (not the original tool output): " + p.Detail
				}
			case "not_executed":
				delete(pending.results, p.ID)
				pending.notExecuted[p.ID] = "operator verified that no external side effect occurred: " + p.Detail + "; it is safe to reconsider this tool call"
			default:
				return ReplayResult{}, fmt.Errorf("unsupported tool reconciliation resolution %q", p.Resolution)
			}
			if toolRoundComplete(pending, started) {
				msgs = appendToolRound(msgs, pending)
				pending = nil
			}

		case api.EventToolCall:
			var p struct {
				ID        string `json:"id"`
				Result    string `json:"result"`
				Executed  *bool  `json:"executed"`
				Completed *bool  `json:"completed"`
				Action    string `json:"action"`
				Approved  *bool  `json:"approved"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			if strings.TrimSpace(p.ID) == "" {
				return ReplayResult{}, fmt.Errorf("tool result event at seq %d has an empty call ID", ev.Seq)
			}
			if resolved[p.ID] {
				return ReplayResult{}, fmt.Errorf("duplicate tool result or reconciliation outcome for call %q", p.ID)
			}
			if pending != nil {
				if _, exists := pending.results[p.ID]; exists {
					return ReplayResult{}, fmt.Errorf("duplicate tool result for call %q", p.ID)
				}
				if _, exists := pending.notExecuted[p.ID]; exists {
					return ReplayResult{}, fmt.Errorf("duplicate tool outcome for call %q", p.ID)
				}
			}
			executed := p.Result != ""
			if p.Executed != nil {
				executed = *p.Executed
			}
			completed := executed // legacy event compatibility: old records were emitted only on function return
			if p.Completed != nil {
				completed = *p.Completed
			}
			if !completed && executed {
				if _, ok := started[p.ID]; !ok {
					return ReplayResult{}, fmt.Errorf("incomplete executed tool result %q has no durable attempt-start event", p.ID)
				}
			}
			if completed {
				delete(started, p.ID)
			}
			if pending == nil {
				if completed && executed {
					return ReplayResult{}, fmt.Errorf("executed tool result %q has no matching model_call", p.ID)
				}
				continue
			}
			matched := false
			for _, tc := range pending.assistant.ToolCalls {
				if tc.ID == p.ID {
					matched = true
					break
				}
			}
			if !matched {
				return ReplayResult{}, fmt.Errorf("tool result %q does not match the pending model_call", p.ID)
			}
			if !completed && executed {
				continue
			}
			resolved[p.ID] = true
			if !executed {
				reason := notExecutedReason(p.Action, p.Approved)
				if reason == "" {
					reason = "tool was not executed before interruption; it is safe to reconsider this call"
				}
				pending.notExecuted[p.ID] = reason
			} else {
				pending.results[p.ID] = p.Result
			}
			if toolRoundComplete(pending, started) {
				msgs = appendToolRound(msgs, pending)
				pending = nil
			}

		case api.EventStaleExecutionReconciled:
			// Operator audit record about a prior generation; it is not conversation history.

		case api.EventStepBoundary:
			// 纯粹的标记，不影响回放逻辑（docs/SESSION_LOG.md 2.1节）。

		default:
			// Unknown event kinds may carry execution facts this version does not
			// understand. Ignoring them could turn an incomplete history into a
			// replayable one and repeat external side effects.
			return ReplayResult{}, fmt.Errorf("unsupported session event kind %q at seq %d", ev.Kind, ev.Seq)
		}
	}

	// 日志结束时若仍有未完成的轮次，只保留已知结果；若存在未完成的开始事件，则返回
	// UnknownToolAttempts，让调用方 fail closed。
	unknown := unknownToolAttempts(started)
	if len(unknown) == 0 {
		msgs = appendPartialToolRound(msgs, pending)
	}
	return ReplayResult{Messages: msgs, Complete: false, UnknownToolAttempts: unknown}, nil
}

func notExecutedReason(action string, approved *bool) string {
	if action == "deny" || (action == "confirm" && approved != nil && !*approved) {
		return "tool execution was denied or not approved; do not retry unless the user explicitly authorizes it"
	}
	if action == "allow" && approved != nil && !*approved {
		return "tool function was not invoked because the attempt-start event could not be durably recorded; retry is safe after storage recovers"
	}
	return ""
}

func unknownToolAttempts(started map[string]UnknownToolAttempt) []UnknownToolAttempt {
	unknown := make([]UnknownToolAttempt, 0, len(started))
	for _, attempt := range started {
		unknown = append(unknown, attempt)
	}
	sort.Slice(unknown, func(i, j int) bool { return unknown[i].ID < unknown[j].ID })
	return unknown
}

// appendPartialToolRound keeps known successful calls paired with their original assistant
// message. Replaying the entire round would repeat completed side effects.
func pendingHasCall(pending *pendingToolRound, id string) bool {
	if pending == nil {
		return false
	}
	for _, tc := range pending.assistant.ToolCalls {
		if tc.ID == id {
			return true
		}
	}
	return false
}

func toolRoundComplete(pending *pendingToolRound, started map[string]UnknownToolAttempt) bool {
	if pending == nil || len(pending.results)+len(pending.notExecuted) != pending.want {
		return false
	}
	for _, tc := range pending.assistant.ToolCalls {
		if _, ok := started[tc.ID]; ok {
			return false
		}
	}
	return true
}

func appendToolRound(msgs []api.Message, pending *pendingToolRound) []api.Message {
	if pending == nil {
		return msgs
	}
	msgs = append(msgs, pending.assistant)
	for _, tc := range pending.assistant.ToolCalls {
		result, ok := pending.results[tc.ID]
		if !ok {
			result, ok = pending.notExecuted[tc.ID]
		}
		if !ok {
			result = "tool was not executed before interruption; it is safe to reconsider this call"
		}
		msgs = append(msgs, api.Message{Role: "tool", ToolCallID: tc.ID, Content: result})
	}
	return msgs
}

func appendPartialToolRound(msgs []api.Message, pending *pendingToolRound) []api.Message {
	if pending == nil || (len(pending.results) == 0 && len(pending.notExecuted) == 0) {
		return msgs
	}
	msgs = append(msgs, pending.assistant)
	for _, tc := range pending.assistant.ToolCalls {
		result, ok := pending.results[tc.ID]
		if !ok {
			result, ok = pending.notExecuted[tc.ID]
		}
		if !ok {
			result = "tool was not executed before interruption; it is safe to reconsider this call"
		}
		msgs = append(msgs, api.Message{Role: "tool", ToolCallID: tc.ID, Content: result})
	}
	return msgs
}

type pendingToolRound struct {
	assistant   api.Message
	want        int
	results     map[string]string // tool_call_id -> completed result
	notExecuted map[string]string
}
