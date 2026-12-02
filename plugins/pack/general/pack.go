// Package general 迁移 agentflow internal/packs/general：与领域无关的默认 agent。
// 在 Loom 里，一个"场景包"就是一个同时往 agent_def / tool Slot 注册内容的插件（文档第 3.2 节）。
package general

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/thkx/loom/kernel/api"
)

type Pack struct{}

func (Pack) Manifest() api.Manifest {
	return api.Manifest{Name: "pack.general", Version: "0.1.0", API: ">=1.0 <2.0", Kind: "inprocess"}
}

func (Pack) Setup(ctx api.Context) error {
	echo := &api.Tool{
		Name:        "ask_user",
		Description: "向用户提一个问题并等待回答；缺信息时一次只问一件事。",
		Schema:        `{"type":"object","properties":{"question":{"type":"string"}},"required":["question"]}`,
		Idempotent:    true,
		DefaultAction: api.Allow,
		Declared:      true, // 只是提问，不产生副作用，默认放行
		ReadOnly:      true, // 同样的理由：Plan Mode 下也应该能继续问用户问题
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct{ Question string }
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			// 骨架版本：没有接交互式 Asker，先原样把问题打印到事件总线，由前端插件后续处理。
			return fmt.Sprintf("（已记录问题，等待用户回答）：%s", a.Question), nil
		},
	}
	if err := ctx.Provide(api.SlotTool, echo.Name, echo); err != nil {
		return err
	}
	def := api.AgentDef{
		Name: "general", Description: "通用问答、写作、总结；缺信息时会向用户提问",
		Route: "auto", MaxSteps: 10, Approval: true, Tools: []string{"ask_user"},
		System: "你是全能助手，回答准确、简洁。缺少关键信息时用 ask_user 一次问一件事。",
	}
	return ctx.Provide(api.SlotAgentDef, def.Name, def)
}

func (Pack) Teardown() error { return nil }
