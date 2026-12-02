// Package eventlog 的 resume 上下文传递：dag.Executor.runOne 重放出一段历史后，
// 需要把它传给具体的 AgentRunner 实现（kernel/session.Agent，通过
// plugins/orchestrate/loop.dagAgentRunner），但 dag.AgentRunner 接口本身只接受
// 一个 string 输入（docs/SESSION_LOG.md 第2.5节提到的"接口层面改动很小"就是指这个：
// 不改 AgentRunner 接口签名，而是让回放出来的历史通过 ctx 传递，和 api.WithJobID
// 的做法一致）。放在 eventlog 包而不是 dag 包，是因为 dag 包目前故意不 import
// kernel/api（它只通过 AgentRunner/StepSaver 接口和原始类型跟外界打交道），这里要
// 传递的是 []api.Message，不想让这层依赖反过来污染 dag 包。
package eventlog

import (
	"context"

	"github.com/thkx/loom/kernel/api"
)

type resumeHistoryKey struct{}

// WithResumeHistory 把重放出来的历史消息放进 ctx。只有 Replay 返回的、还没跑完的
// 消息序列才应该被放进去——Replay 结果里 Complete==true（这一步已经有最终答案）的
// 情况不应该调这个函数，调用方（dag.Executor.runOne）要先检查 Complete。
func WithResumeHistory(ctx context.Context, msgs []api.Message) context.Context {
	return context.WithValue(ctx, resumeHistoryKey{}, msgs)
}

// ResumeHistoryFrom 取出 ctx 里的重放历史；没有设置过就返回 (nil, false)，
// 调用方应该据此决定是"接着重放出来的历史跑"还是"从 system+user 正常开始"。
func ResumeHistoryFrom(ctx context.Context) ([]api.Message, bool) {
	msgs, ok := ctx.Value(resumeHistoryKey{}).([]api.Message)
	return msgs, ok
}
