// Package session：最小 ReAct Loop（原 agentflow internal/agent.Agent.RunWith），
// 迁进内核后把预算、追踪、审批从硬编码逻辑改成 Hook 调用（文档第 3.3 节）。
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/hook"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/toolcontract"
	"github.com/thkx/loom/kernel/trace"
)

// ErrToolOutcomeUnknown means a tool function may have caused an external side effect,
// but Loom cannot prove its final outcome. Callers must not automatically replan/retry.
var ErrToolOutcomeUnknown = errors.New("tool outcome unknown")

// ModelCaller 是内核认识的唯一模型调用接口；具体实现（Router+KeyPool+Bandit）由
// plugins/llm/router 提供，通过 Agent.Call 字段注入，内核不 import 该插件。
type ModelCaller func(ctx context.Context, req api.Request) (*api.Response, error)

type Agent struct {
	Def      api.AgentDef
	Call     ModelCaller
	Tools    map[string]*api.Tool // 本次任务绑定的工具（已按 ToolNames 过滤）
	Gate     *perm.Gate
	Hooks    *hook.Bus
	Approver api.Approver // 为 nil 时 Confirm 判定会直接拒绝并说明原因，而不是静默放行
	// Log 记录这次 ReAct 循环的会话事件（docs/SESSION_LOG.md）。为 nil 时四个
	// LogXxx 调用全部是零开销跳过（见 eventlog.Logger 的 nil 接收者处理），
	// RunHistory/execTool 不需要先判断 a.Log 是否非 nil 再决定要不要调用。
	Log *eventlog.Logger

	// MaxConcurrentTools bounds parallel tool functions for this Agent. Zero uses the safe default.
	MaxConcurrentTools int
}

func (a *Agent) inputValidator() *toolcontract.Validator {
	// Agent values are copied by wrappers such as plugins/refine. Keep synchronization
	// state out of Agent so those copies remain safe; Validator owns its own cache lock.
	return toolcontract.NewValidator()
}

// Run 执行一次 ReAct 循环，并在每一步开始时检查 Inbox（Steer/Interrupt，文档第 4 节）。
func (a *Agent) Run(ctx context.Context, sess *Session, input string) (string, error) {
	msgs := []api.Message{{Role: "system", Content: a.Def.System}, {Role: "user", Content: input}}
	return a.RunHistory(ctx, sess, msgs)
}

// RunHistory 和 Run 一样，但调用方直接提供完整的消息历史（而不是单条 user 输入），
// 供 plugins/refine 这类需要在多轮之间维护对话历史的调用方使用——系统消息必须已经
// 包含在 msgs 里（调用方负责），这里不会再额外插入一条 a.Def.System。span 覆盖整个
// ReAct 循环（可能好几轮模型调用+工具调用），router.Router.Do 的 span 会自然地挂在
// 这个 span 下面（同一个 ctx 往下传）。
func (a *Agent) RunHistory(ctx context.Context, sess *Session, msgs []api.Message) (out string, err error) {
	ctx, span := trace.Start(ctx, "session.Agent.RunHistory", trace.Attr("agent", a.Def.Name))
	defer func() { span.End(err) }()

	route := a.Def.Route
	if route == "" {
		route = "default"
	}
	max := a.Def.MaxSteps
	if max <= 0 {
		max = 10
	}

	var toolDefs []api.ToolDef
	validator := a.inputValidator()
	for _, name := range a.Def.Tools {
		if t, ok := a.Tools[name]; ok {
			schema := strings.TrimSpace(t.Schema)
			if schema == "" {
				schema = "{}"
			}
			if err := validator.Compile(schema); err != nil {
				return "", fmt.Errorf("agent %s tool %s has invalid input schema: %w", a.Def.Name, t.Name, err)
			}
			toolDefs = append(toolDefs, api.ToolDef{Type: "function", Function: api.FunctionDef{
				Name: t.Name, Description: t.Description, Parameters: json.RawMessage(schema)}})
		}
	}

	// 记一条初始输入事件——docs/SESSION_LOG.md 第2.4节"循环开始时记一条 user_input"。
	// 只记最后一条 user 消息（通常是 Run 拼的那条任务描述；refine 这类直接传完整历史
	// 进来的调用方，msgs 的最后一条也应该是 user 角色的任务/修改意见），不是把整个
	// msgs 都当成"初始输入"记一遍——系统消息和之前轮次的消息不是"这次调用的输入"。
	_, resumedHistory := eventlog.ResumeHistoryFrom(ctx)
	if !resumedHistory && len(msgs) > 0 && msgs[len(msgs)-1].Role == "user" {
		if err := a.Log.LogUserInput(ctx, msgs[len(msgs)-1].Content, "queue"); err != nil {
			return "", fmt.Errorf("log user input: %w", err)
		}
	}

	for step := 0; step < max; step++ {
		if err := Checkpoint(ctx); err != nil {
			return "", err
		}
		// Inbox：排队/转向/中断（Interrupt 已经在 Registry.Send 里取消了 ctx，这里补一条标记）
		if sess != nil {
			if in, ok := sess.Poll(); ok {
				switch in.Mode {
				case Steer, Queue:
					msgs = append(msgs, api.Message{Role: "user", Content: in.Text})
					a.emitHook(ctx, sess, api.HookSteerReceived, map[string]any{"text": in.Text, "mode": int(in.Mode)})
					if err := a.Log.LogUserInput(ctx, in.Text, inputModeString(in.Mode)); err != nil {
						return "", fmt.Errorf("log queued input: %w", err)
					}
				case Interrupt:
					return "", fmt.Errorf("%w: %s", ErrInterrupted, in.Text)
				default:
					return "", fmt.Errorf("%w: %d", ErrInvalidInputMode, in.Mode)
				}
			}
		}

		hc := &api.HookCtx{Event: api.HookModelBefore, Session: sessID(sess), Agent: a.Def.Name,
			Data: map[string]any{"route": route, "step": step}}
		if blocked, reason, err := a.emit(ctx, hc); err != nil {
			return "", err
		} else if blocked {
			return "", fmt.Errorf("model.before 被 Hook 阻止：%s", reason)
		}

		req := api.Request{Route: route, Messages: msgs, Tools: toolDefs, Temperature: a.Def.Temp}
		resp, err := a.Call(ctx, req)
		if err != nil {
			checkpointErr := Checkpoint(ctx)
			if resp != nil {
				// A provider may return a billable response that Loom rejects
				// (for example, an incomplete finish reason). Persist it as
				// unaccepted so usage recovery can account for the provider call
				// without ever replaying it as conversation state.
				if logErr := a.Log.LogModelCallWithAcceptance(ctx, req, *resp, false); logErr != nil {
					return "", errors.Join(err, fmt.Errorf("log rejected model call: %w", logErr))
				}
			}
			if checkpointErr != nil {
				return "", checkpointErr
			}
			return "", err
		}
		if resp == nil {
			return "", fmt.Errorf("agent %s model call returned an empty response", a.Def.Name)
		}
		a.emitHook(ctx, sess, api.HookModelAfter, map[string]any{"route": route, "model": resp.Model})
		// Preserve a provider response for diagnostics, but mark it unaccepted if
		// cancellation won the race. Replay must never promote it to a final answer.
		checkpointErr := Checkpoint(ctx)
		if err := a.Log.LogModelCallWithAcceptance(ctx, req, *resp, checkpointErr == nil); err != nil {
			return "", fmt.Errorf("log model call: %w", err)
		}
		if checkpointErr != nil {
			return "", checkpointErr
		}

		if len(resp.ToolCalls) == 0 || len(toolDefs) == 0 {
			return resp.Content, nil
		}
		msgs = append(msgs, api.Message{Role: "assistant", Content: resp.Content, ToolCalls: resp.ToolCalls})
		toolMessages, err := a.execAllWithValidator(ctx, sess, resp.ToolCalls, validator)
		if err != nil {
			return "", err
		}
		msgs = append(msgs, toolMessages...)
		a.emitHook(ctx, sess, api.HookStepAfter, map[string]any{"step": step})
		if err := a.Log.LogStepBoundary(ctx, step); err != nil {
			return "", fmt.Errorf("log step boundary: %w", err)
		}
	}

	// 步数用完：不直接失败，让模型总结进度（原 agentflow 行为保留）。
	// 这仍然是一次真实模型调用，必须走同样的 Hook 和持久化路径，否则执行页的
	// Token/缓存统计会漏掉最后一次总结调用。
	toolDefs = nil
	msgs = append(msgs, api.Message{Role: "user", Content: fmt.Sprintf(
		"工具调用次数已达上限（%d 步），不能再调用工具。请直接总结：已经做了什么、还有哪些没完成。", max)})
	finalReq := api.Request{Route: route, Messages: msgs}
	finalHook := &api.HookCtx{Event: api.HookModelBefore, Session: sessID(sess), Agent: a.Def.Name,
		Data: map[string]any{"route": route, "step": max, "final_summary": true}}
	if blocked, reason, err := a.emit(ctx, finalHook); err != nil {
		return "", err
	} else if blocked {
		return "", fmt.Errorf("final summary model call blocked by hook: %s", reason)
	}
	resp, err := a.Call(ctx, finalReq)
	if err != nil {
		checkpointErr := Checkpoint(ctx)
		if resp != nil {
			// Preserve billable but rejected final-summary responses for usage
			// reconciliation, while marking them unaccepted for replay.
			if logErr := a.Log.LogModelCallWithAcceptance(ctx, finalReq, *resp, false); logErr != nil {
				return "", errors.Join(fmt.Errorf("agent %s final summary call: %w", a.Def.Name, err),
					fmt.Errorf("log rejected final summary call: %w", logErr))
			}
		}
		if checkpointErr != nil {
			return "", checkpointErr
		}
		return "", fmt.Errorf("agent %s final summary call: %w", a.Def.Name, err)
	}
	if resp == nil {
		return "", fmt.Errorf("agent %s final summary call returned an empty response", a.Def.Name)
	}
	a.emitHook(ctx, sess, api.HookModelAfter, map[string]any{"route": route, "model": resp.Model})
	checkpointErr := Checkpoint(ctx)
	if err := a.Log.LogModelCallWithAcceptance(ctx, finalReq, *resp, checkpointErr == nil); err != nil {
		return "", fmt.Errorf("log final summary model call: %w", err)
	}
	// The final summary is still a model result, not proof that the Job completed.
	// A response arriving after cancellation is diagnostic only and must not be replayed as accepted.
	if checkpointErr != nil {
		return "", checkpointErr
	}
	if strings.TrimSpace(resp.Content) == "" {
		return "", fmt.Errorf("agent %s exceeded %d tool steps", a.Def.Name, max)
	}
	return fmt.Sprintf("（注意：已用完 %d 步工具调用，以下是当前进度，任务可能没有完成）\n\n%s", max, resp.Content), nil
}

func (a *Agent) execAll(ctx context.Context, sess *Session, calls []api.ToolCall) ([]api.Message, error) {
	return a.execAllWithValidator(ctx, sess, calls, a.inputValidator())
}

func (a *Agent) execAllWithValidator(ctx context.Context, sess *Session, calls []api.ToolCall, validator *toolcontract.Validator) ([]api.Message, error) {
	results := make([]api.Message, len(calls))
	serial := false
	for _, tc := range calls {
		if act, _ := a.Gate.Decide(tc.Function.Name, json.RawMessage(tc.Function.Arguments)); act == api.Confirm {
			serial = true
		}
		tool := a.Tools[tc.Function.Name]
		// Only explicitly read-only tools may share a concurrent model tool round.
		// Allow is an approval policy, not a guarantee that a tool has no side effects.
		// Unknown and non-read-only tools therefore serialize conservatively.
		if tool == nil || !tool.ReadOnly || tool.Irreversible {
			serial = true
		}
	}
	var firstErr error
	run := func(i int, tc api.ToolCall) error {
		var content string
		var err error
		func() {
			// execTool persists the incomplete attempt in its defer before a panic
			// reaches this worker boundary. Recover here so one plugin cannot crash
			// the process or strand sibling tool workers.
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("%w: tool %s panicked after invocation: %v", ErrToolOutcomeUnknown, tc.Function.Name, recovered)
					content = "error: tool outcome unknown after panic"
				}
			}()
			content, err = a.execToolWithValidator(ctx, sess, tc, validator)
		}()
		results[i] = api.Message{Role: "tool", ToolCallID: tc.ID, Content: content}
		return err
	}
	if serial {
		for i, tc := range calls {
			if err := run(i, tc); err != nil {
				return results, fmt.Errorf("tool call %s failed or has an unknown outcome: %w", tc.ID, err)
			}
		}
		return results, nil
	}
	if len(calls) == 0 {
		return results, nil
	}
	limit := a.MaxConcurrentTools
	if limit <= 0 {
		limit = 4
	}
	if limit > len(calls) {
		limit = len(calls)
	}

	// Dispatch calls in bounded batches of at most limit. Every call in a batch
	// is considered in-flight before outcomes are inspected; the next batch is
	// launched only after all current siblings finish successfully. If any sibling
	// fails or has an unknown outcome, later batches are never started.
	type queuedCall struct {
		index int
		call  api.ToolCall
	}
	type taskResult struct {
		callID string
		err    error
	}
	queue := make(chan queuedCall)
	completed := make(chan taskResult)
	var wg sync.WaitGroup
	for worker := 0; worker < limit; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range queue {
				err := run(item.index, item.call)
				completed <- taskResult{callID: item.call.ID, err: err}
			}
		}()
	}

	for next := 0; next < len(calls) && firstErr == nil; {
		batchEnd := next + limit
		if batchEnd > len(calls) {
			batchEnd = len(calls)
		}
		active := 0
		for ; next < batchEnd; next++ {
			queue <- queuedCall{index: next, call: calls[next]}
			active++
		}
		// Drain the whole in-flight batch before considering another one. This
		// makes the stop boundary deterministic: a fast sibling cannot cause a
		// later queued call to launch while another call in the same batch is
		// still resolving to an unknown outcome.
		for active > 0 {
			result := <-completed
			active--
			if result.err != nil && firstErr == nil {
				firstErr = fmt.Errorf("tool call %s failed or has an unknown outcome: %w", result.callID, result.err)
			}
		}
	}
	close(queue)
	wg.Wait()
	return results, firstErr
}

// execTool 的返回值是给模型看的文本，不是 (string, error)——拒绝/denied 不是
// Go 意义上的错误，是工具执行的正常结果之一，模型应该看到这段话去调整下一步。
// span 单独跟踪"这次调用是不是真的跑成功了"（底层 t.Fn 出错，或者被 Hook/权限
// 网关/审批拒绝），拒绝不算 span 的 error——拒绝是设计上的预期路径，不是异常。
func (a *Agent) execTool(ctx context.Context, sess *Session, tc api.ToolCall) (string, error) {
	return a.execToolWithValidator(ctx, sess, tc, a.inputValidator())
}

func (a *Agent) execToolWithValidator(ctx context.Context, sess *Session, tc api.ToolCall, validator *toolcontract.Validator) (result string, logErr error) {
	name := tc.Function.Name
	ctx, span := trace.Start(ctx, "session.Agent.execTool", trace.Attr("tool", name))
	var toolErr error
	defer func() { span.End(toolErr) }()

	// 记一条 tool_call 事件（docs/SESSION_LOG.md 第2.4节），不管最终走哪条分支返回——
	// approved/action 在各个分支里单独赋值，这里用命名返回值 + defer 统一记一次，
	// 而不是在每个 return 前面重复写一遍 LogToolCall（这个函数有六个 return 点）。
	// action 默认值 "allow"：如果走到真的调用 t.Fn 那条路径，说明没有被 Gate 拦下来，
	// 也没有触发 Confirm 审批（或审批通过了），对应的就是 allow 语义。
	//
	// 真实的 go test 失败在这里：result（命名返回值）既是"给模型看的文本"又直接被
	// defer 拿去记日志，但被拒绝/被挡的分支返回的是"denied by policy: ..."这类人类
	// 可读的说明，不是空字符串——LogToolCall 的文档注释要求的是"result=="" 且
	// action!="allow" 表示工具没有真正跑过"，混用同一个值违反了这条契约。改成单独
	// 用 ranFn 标记 t.Fn 是否真的被调用过，defer 记日志时按这个标记决定传 result 还是
	// 空字符串，不影响 result 本身继续原样返回给模型（模型需要看到可读的拒绝原因，
	// 这个变量的"双重职责"问题不是靠改模型看到的内容解决的）。
	action, approved := "allow", true
	var ranFn, fnReturned, fnReturnedWithError bool
	var diagnosticOutput string
	defer func() {
		logResult := result
		if fnReturnedWithError {
			logResult = diagnosticOutput
		} else if !fnReturned {
			logResult = ""
		}
		writeErr := a.Log.LogToolCallOutcome(ctx, tc.ID, name, tc.Function.Arguments, logResult, ranFn, fnReturned, action, approved)
		if logErr != nil && writeErr != nil {
			logErr = errors.Join(logErr, writeErr)
		} else if writeErr != nil {
			logErr = writeErr
		}
		if ranFn && logErr != nil {
			logErr = fmt.Errorf("%w: tool %s result could not be durably recorded: %v", ErrToolOutcomeUnknown, name, logErr)
		}
		// The tool span must not report success when its durable outcome could not
		// be recorded. This is especially important after Fn returned successfully:
		// the external action may have happened, but Loom cannot confirm it durably.
		if logErr != nil {
			toolErr = errors.Join(toolErr, logErr)
		}
	}()

	if err := Checkpoint(ctx); err != nil {
		toolErr = err
		return "error: " + err.Error(), nil
	}
	args := tc.Function.Arguments
	if args == "" {
		args = "{}"
	}
	t, ok := a.Tools[name]
	if !ok {
		action, approved = "deny", false
		return "unknown tool " + name, nil
	}
	if err := validator.Validate(t.Schema, args); err != nil {
		action, approved = "deny", false
		return "invalid arguments for tool " + name + ": " + err.Error(), nil
	}
	hc := &api.HookCtx{Event: api.HookToolBefore, Session: sessID(sess), Agent: a.Def.Name,
		Data: map[string]any{"tool": name, "args": args}}
	if blocked, reason, err := a.emit(ctx, hc); err != nil {
		toolErr = err
		return "error: " + err.Error(), nil
	} else if blocked {
		action, approved = "deny", false
		return "denied by hook: " + reason, nil
	}

	gateAct, reason := a.Gate.Decide(name, json.RawMessage(args))
	switch gateAct {
	case api.Deny:
		action, approved = "deny", false
		return "denied by policy: " + reason, nil
	case api.Confirm:
		action = "confirm"
		// personal profile 下，审批人就是本机唯一用户（文档第 12.1.1 节）：真正阻塞等待确认，
		// 而不是把"需要确认"的提示直接丢回给模型（那样模型会以为调用失败，开始瞎猜或重试）。
		if a.Approver == nil {
			approved = false
			return "denied: 需要人工审批，但没有配置审批器（" + reason + "）", nil
		}
		ok, note, err := a.Approver.Request(ctx, sessID(sess), a.Def.Name, name, args, reason)
		if err != nil {
			toolErr = err
			approved = false
			return "denied: 审批未完成（" + err.Error() + "）", nil
		}
		approved = ok
		if !ok {
			msg := "denied by user"
			if note != "" {
				msg += ": " + note
			}
			return msg, nil
		}
		// 批准后继续往下走，正常执行工具
	}

	// 如果调用方（loop.App）已经在 ctx 里放了顶层任务 ID（见 kernel/api.WithJobID），
	// 原样往下传；没有放过就退回这个子会话自己的 ID。这里不能自己用 sessID(sess) 兜底
	// 覆盖掉已经设置的值：DAG 的每个步骤都跑在一个 "job:step" 的子会话里，如果每次都用
	// sessID(sess) 当作 job id，facts 会按步骤隔离而不是按任务隔离，
	// put_fact/get_fact 这种"研究步骤写、后续步骤读"的用法就会彼此看不见对方的数据。
	toolCtx := ctx
	if api.JobIDFrom(ctx) == "" {
		toolCtx = api.WithJobID(ctx, sessID(sess))
	}
	toolCtx = api.WithSessionID(toolCtx, sessID(sess))
	toolCtx = api.WithToolCallID(toolCtx, tc.ID)
	// Hooks and approval may block after the initial checkpoint. Re-check immediately
	// before recording the attempt so cancellation during those steps cannot launch
	// a tool after the caller has already cancelled the execution.
	if err := Checkpoint(ctx); err != nil {
		toolErr = err
		return "error: " + err.Error(), err
	}
	// 在进入可能产生外部副作用的函数前，先持久化执行意图。写入失败时绝不调用工具；
	// 若进程在此事件之后、结果事件之前退出，Replay 会将这次调用判定为 outcome-unknown。
	if err := a.Log.LogToolAttemptStarted(ctx, tc.ID, name, args, t.Idempotent, t.Irreversible); err != nil {
		toolErr = err
		action, approved = "allow", false
		logErr = fmt.Errorf("unable to durably record tool attempt; tool was not invoked: %w", err)
		return "error: unable to durably record tool attempt: " + err.Error(), logErr
	}
	// 从调用边界开始就视为已进入外部函数；即使函数 panic，恢复也不能假设它没有副作用。
	ranFn = true
	out, err := t.Fn(toolCtx, json.RawMessage(args))
	if err != nil {
		fnReturnedWithError = true
		toolErr = err
		action, approved = "allow", false
		a.emitHook(ctx, sess, api.HookToolAfter, map[string]any{"tool": name, "ok": false})
		if t.ReadOnly {
			// A declared read-only tool cannot have produced an external side effect.
			// Its returned error is therefore a completed, replayable tool result,
			// not an ambiguous execution outcome. Preserve the diagnostic for the model.
			fnReturned = true
			diagnosticOutput = "error: " + err.Error()
			if strings.TrimSpace(out) != "" {
				diagnosticOutput = out + "\n\n" + diagnosticOutput
			}
			return diagnosticOutput, nil
		}
		diagnosticOutput = out
		logErr = fmt.Errorf("%w: tool %s returned an error after invocation: %v", ErrToolOutcomeUnknown, name, err)
		if strings.TrimSpace(out) != "" {
			return out + "\n\nerror: " + err.Error(), logErr
		}
		return "error: " + err.Error(), logErr
	}
	fnReturned = true
	a.emitHook(ctx, sess, api.HookToolAfter, map[string]any{"tool": name, "ok": true})
	return out, nil
}

func (a *Agent) emit(ctx context.Context, hc *api.HookCtx) (bool, string, error) {
	if a.Hooks == nil {
		return false, "", nil
	}
	return a.Hooks.Emit(ctx, hc)
}

func (a *Agent) emitHook(ctx context.Context, sess *Session, ev api.HookEvent, data map[string]any) {
	if a.Hooks == nil {
		return
	}
	a.Hooks.Emit(ctx, &api.HookCtx{Event: ev, Session: sessID(sess), Agent: a.Def.Name, Data: data})
}

func sessID(s *Session) string {
	if s == nil {
		return ""
	}
	return s.ID
}

var ErrBudgetExceeded = errors.New("budget exceeded")
