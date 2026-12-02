// Package mcptools 的 Elicitor/Sampler 适配器：把 MCP 服务器反过来向客户端提问/采样的
// 请求接到已有的审批基础设施（approval.Asker）和模型路由（router.Router）上，而不是
// 为这两个场景单独造一套交互机制。这是一个合理但朴素的实现——mcp.Elicitor 支持结构化
// 表单（带字段类型、枚举、必填校验），这里全部压扁成一段文本问题，让用户用自然语言回答，
// 不做字段级的类型校验或枚举约束；真的需要更精细的表单体验（比如 Web UI 渲染输入框），
// 需要在 approval 包之上单独加一层，这个适配器不是那一层。
package mcptools

import (
	"context"
	"fmt"
	"strings"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/mcp"
)

// AskElicitor 用已有的 api.Asker（approval.Asker 实现了它）把 MCP elicitation 请求
// 转成一个文本问题，阻塞等用户用自然语言回答。job/agent 字段在这个场景下没有真正的任务
// 上下文（elicitation 可能发生在任何一次工具调用期间，和具体的 job/agent 关联不大），
// 固定传 "mcp" 和服务器名，方便在待回答列表里认出这是哪个服务器发起的。
type AskElicitor struct {
	Asker api.Asker
}

func (e AskElicitor) Elicit(ctx context.Context, server string, req mcp.ElicitRequest) (mcp.ElicitResult, error) {
	if e.Asker == nil {
		return mcp.ElicitResult{Action: "cancel"}, nil
	}
	switch req.Mode {
	case "url":
		text := fmt.Sprintf("MCP 服务器 %s 请你打开这个链接完成操作：%s\n完成后回复 ok，不想继续回复 cancel",
			server, req.URL)
		ans, err := e.Asker.Ask(ctx, "mcp", server, text, []string{"ok", "cancel"})
		if err != nil {
			return mcp.ElicitResult{Action: "cancel"}, nil
		}
		if strings.TrimSpace(strings.ToLower(ans)) == "ok" {
			return mcp.ElicitResult{Action: "accept"}, nil
		}
		return mcp.ElicitResult{Action: "decline"}, nil
	case "form":
		var b strings.Builder
		if req.Message != "" {
			b.WriteString(req.Message)
			b.WriteString("\n")
		}
		b.WriteString(fmt.Sprintf("MCP 服务器 %s 需要以下信息（按 字段名=值 的格式逐行回答，不填的留空；" +
			"整个请求回复 decline 可以拒绝）：\n", server))
		for _, f := range req.Fields {
			requiredNote := ""
			if f.Required {
				requiredNote = "，必填"
			}
			title := f.Title
			if title == "" {
				title = f.Name
			}
			b.WriteString(fmt.Sprintf("- %s（%s%s）", f.Name, title, requiredNote))
			if len(f.Enum) > 0 {
				b.WriteString("：可选 " + strings.Join(f.Enum, "/"))
			}
			b.WriteString("\n")
		}
		ans, err := e.Asker.Ask(ctx, "mcp", server, b.String(), nil)
		if err != nil {
			return mcp.ElicitResult{Action: "cancel"}, nil
		}
		if strings.TrimSpace(strings.ToLower(ans)) == "decline" {
			return mcp.ElicitResult{Action: "decline"}, nil
		}
		content := parseFieldAnswers(ans)
		return mcp.ElicitResult{Action: "accept", Content: content}, nil
	}
	return mcp.ElicitResult{Action: "cancel"}, nil
}

// parseFieldAnswers 解析"字段名=值"逐行格式的回答，不做类型转换（MCP 服务器收到的
// content 值都是字符串）——真正需要 number/boolean 类型的字段，由服务器自己校验和转换。
func parseFieldAnswers(ans string) map[string]any {
	out := map[string]any{}
	for _, line := range strings.Split(ans, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// RouterSampler 把 MCP 服务器的 sampling/createMessage 请求接到 router.Router.Do。
// 只支持纯文本（mcp.sample 已经在协议层拒绝了带工具的请求），用配置好的路由调用模型，
// 不单独为采样请求做预算/审批——它和 agent 自己的模型调用走同一个 Router，同样受预算限制。
type RouterSampler struct {
	Call  func(ctx context.Context, req api.Request) (*api.Response, error)
	Route string // 用哪条路由；为空用 "default"
}

func (s RouterSampler) Sample(ctx context.Context, server string, req mcp.SampleRequest) (mcp.SampleResult, error) {
	route := s.Route
	if route == "" {
		route = "default"
	}
	msgs := make([]api.Message, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, api.Message{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		msgs = append(msgs, api.Message{Role: m.Role, Content: m.Text})
	}
	resp, err := s.Call(ctx, api.Request{Route: route, Messages: msgs})
	if err != nil {
		return mcp.SampleResult{}, fmt.Errorf("MCP 服务器 %s 的采样请求失败：%w", server, err)
	}
	return mcp.SampleResult{Text: resp.Content, Model: resp.Model, StopReason: "endTurn"}, nil
}
