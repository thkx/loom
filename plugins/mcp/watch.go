// Package mcp 的订阅通知支持：服务器主动推送"工具/资源/提示词列表变了"或
// "某个订阅的资源更新了"，不用客户端自己定时重新拉取列表。原样迁移 agentflow
// internal/mcp/client.go 的 Watch 方法思路，简化成只支持这一版客户端已有的能力
// （tools 的 list_changed；没有迁移 resources/prompts 的完整支持，因为 Loom 的
// mcptools 包目前只暴露工具，没有资源/提示词相关的 pack）。
//
// stdio 上：通知本来就会出现在主读循环里，Watch 只是设置一个回调（setNotify）然后等
// ctx 结束或连接断开。HTTP 上：没有 initialize 返回的持续连接，需要单独 GET 打开一条
// SSE 通知流（httpTransport.getStream）；服务器不提供的话（404/405）调用方应该退回
// 定时轮询，不是报错重试。
package mcp

import (
	"context"
	"encoding/json"
)

// Watch 阻塞订阅服务器的列表变化通知，直到 ctx 结束或连接断开。onChange 的 kind 是
// "tools" / "resources" / "prompts"（列表整体变化）或 "resource"（单个资源更新，
// uri 是哪个资源；这一版客户端没有实现 resources/subscribe，uri 总是空字符串）。
//
// 返回 ErrStreamUnsupported（用 IsStreamUnsupported 判断）表示服务器根本不提供这个功能，
// 调用方应该退回定时刷新，而不是当成需要重试的错误。
func (c *Client) Watch(ctx context.Context, onChange func(kind, uri string)) error {
	handle := func(m *rpcMessage) {
		switch m.Method {
		case "notifications/tools/list_changed":
			onChange("tools", "")
		case "notifications/resources/list_changed":
			onChange("resources", "")
		case "notifications/prompts/list_changed":
			onChange("prompts", "")
		case "notifications/resources/updated":
			var p struct {
				URI string `json:"uri"`
			}
			json.Unmarshal(m.Params, &p)
			onChange("resource", p.URI)
		}
	}
	switch t := c.t.(type) {
	case *httpTransport:
		return t.getStream(ctx, handle)
	case *stdioTransport:
		t.setNotify(handle)
		select {
		case <-ctx.Done():
			t.setNotify(nil)
			return ctx.Err()
		case <-t.done:
			return t.err
		}
	}
	return errStreamUnsupported
}

// HasListChanged 返回服务器是否声明了会主动通知工具列表变化；没声明不代表服务器不会发
// （有些实现不严格按能力声明来，Watch 本身不检查这个），只是给调用方一个"值不值得订阅"
// 的提示——没声明的话调用方可能更适合退回定时刷新。
func (c *Client) HasListChanged() bool {
	return c.caps.Tools != nil && c.caps.Tools.ListChanged
}
