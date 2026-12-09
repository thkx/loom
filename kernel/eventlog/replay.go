// Package eventlog 的回放逻辑：把 SessionEvent 日志重放成 []api.Message，供
// kernel/session.Agent.RunHistory 在 resume 时接着跑，而不是从 {system, user} 重新
// 开始（docs/SESSION_LOG.md 第2.5节，这是会话日志这个设计要解决的最优先问题）。
package eventlog

import (
	"encoding/json"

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
}

// Replay 把一个会话的事件日志重放成消息历史。核心的边界判断（docs/SESSION_LOG.md
// 2.5节）：一个 model_call 事件如果带了 ToolCalls，它对应的 assistant 消息只有在
// 它的每一个 tool_call 都有 Result（已经执行完）时才能被纳入回放结果——如果中断
// 发生在"模型决定调用工具，但工具还没跑完"的中间状态，这条 assistant 消息连同它
// 残缺的工具调用一起丢弃，让调用方从上一个完整状态重新发起这次模型调用（工具没有
// 真的执行过，重新调一次不会产生第二次副作用）。
func Replay(events []api.SessionEvent) (ReplayResult, error) {
	var msgs []api.Message
	// pending 是"看到了一个带 ToolCalls 的 model_call，正在等它的 tool_call 事件
	// 全部到齐"的临时状态；complete 记录已经凑齐的 tool_call 数量是否达到了
	// pending 期望的数量。只有凑齐之后，pending 里的 assistant 消息和这些 tool
	// 消息才会一起被提交进 msgs——提交是原子的，不会出现"assistant 消息进了 msgs，
	// 但对应的 tool 消息没凑齐"这种半成品状态。
	var pending *pendingToolRound
	started := map[string]UnknownToolAttempt{}

	for _, ev := range events {
		switch ev.Kind {
		case api.EventUserInput:
			var p struct {
				Text string `json:"text"`
				Mode string `json:"mode"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			// user_input 事件只会在没有待定工具轮次时出现（Steer/Queue 发生在
			// RunHistory 每一步开始时检查 Inbox 的时机，不会插在"模型调用"和
			// "工具调用"之间），如果真的出现这种情况说明日志本身有问题，但不在这里
			// 报错中断整个回放——把已经确认完整的部分照常返回，让调用方（resume）
			// 至少能从一个不完整但不是错的起点继续，比直接失败更有用。
			msgs = append(msgs, api.Message{Role: "user", Content: p.Text})

		case api.EventModelCall:
			var p struct {
				Request  api.Request  `json:"request"`
				Response api.Response `json:"response"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			if pending != nil {
				if len(started) > 0 {
					return ReplayResult{Messages: msgs, UnknownToolAttempts: unknownToolAttempts(started)}, nil
				}
				msgs = appendPartialToolRound(msgs, pending)
				pending = nil
			}
			if len(p.Response.ToolCalls) == 0 {
				return ReplayResult{Messages: msgs, Complete: true, FinalAnswer: p.Response.Content}, nil
			}
			pending = &pendingToolRound{
				assistant: api.Message{Role: "assistant", Content: p.Response.Content, ToolCalls: p.Response.ToolCalls},
				want:        len(p.Response.ToolCalls),
				results:     map[string]string{},
				notExecuted: map[string]bool{},
			}

		case api.EventToolAttemptStarted:
			var p UnknownToolAttempt
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			started[p.ID] = p

		case api.EventToolCall:
			var p struct {
				ID        string `json:"id"`
				Result    string `json:"result"`
				Executed  *bool  `json:"executed"`
				Completed *bool  `json:"completed"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return ReplayResult{}, err
			}
			executed := p.Result != ""
			if p.Executed != nil {
				executed = *p.Executed
			}
			completed := executed // legacy event compatibility: old records were emitted only on function return
			if p.Completed != nil {
				completed = *p.Completed
			}
			if completed {
				delete(started, p.ID)
			}
			if pending == nil {
				// 没有对应的 model_call 在等——日志顺序不对，忽略这条，不中断整个回放
				// （理由同上：优先返回一个可用的部分结果）。
				continue
			}
			if !completed {
				pending.incomplete = true
				if !executed {
					pending.notExecuted[p.ID] = true
				}
				continue
			}
			if !executed {
				pending.incomplete = true
				pending.notExecuted[p.ID] = true
				continue
			}
			pending.results[p.ID] = p.Result
			if len(pending.results)+len(pending.notExecuted) == pending.want && !pending.incomplete {
				// 这一轮的工具调用全部有结果，提交：assistant 消息 + 每个工具调用
				// 对应的 tool 消息（顺序按 assistant.ToolCalls 原始顺序，不是
				// map 遍历顺序——tool 消息的顺序理论上不影响模型理解，但保持和
				// 原始调用顺序一致更利于回放结果可读、可测试）。
				msgs = append(msgs, pending.assistant)
				for _, tc := range pending.assistant.ToolCalls {
					msgs = append(msgs, api.Message{Role: "tool", ToolCallID: tc.ID, Content: pending.results[tc.ID]})
				}
				pending = nil
			}

		case api.EventStepBoundary:
			// 纯粹的标记，不影响回放逻辑（docs/SESSION_LOG.md 2.1节）。
		}
	}

	// 走到这里，要么日志正常结束时没有未凑齐的工具轮次，要么有（最常见的情况：
	// 进程在等工具执行结果时被中断）——两种情况都一样：按设计丢弃任何不完整的轮次，
	// 回放到最后一个完整状态为止，pending 本身（如果非 nil）不需要再特殊处理。
	unknown := unknownToolAttempts(started)
	if len(unknown) == 0 {
		msgs = appendPartialToolRound(msgs, pending)
	}
	return ReplayResult{Messages: msgs, Complete: false, UnknownToolAttempts: unknown}, nil
}

func unknownToolAttempts(started map[string]UnknownToolAttempt) []UnknownToolAttempt {
	unknown := make([]UnknownToolAttempt, 0, len(started))
	for _, attempt := range started {
		unknown = append(unknown, attempt)
	}
	return unknown
}

// appendPartialToolRound keeps known successful calls paired with their original assistant
// message. Replaying the entire round would repeat completed side effects.
func appendPartialToolRound(msgs []api.Message, pending *pendingToolRound) []api.Message {
	if pending == nil || (len(pending.results) == 0 && len(pending.notExecuted) == 0) {
		return msgs
	}
	msgs = append(msgs, pending.assistant)
	for _, tc := range pending.assistant.ToolCalls {
		result, ok := pending.results[tc.ID]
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
	notExecuted map[string]bool
	incomplete  bool
}
