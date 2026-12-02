// Package mcp 是一个精简但真实可用的 Model Context Protocol 客户端，支持两代协议：
//   - 旧版（initialize → initialized 握手，2025-03-26 及更早）：最广泛部署的版本，
//     本包默认优先假设服务器是旧版，连接失败或服务器明确要求新版时再升级协商。
//   - 新版无状态协议（server/discover，不需要握手）：每个请求带客户端信息和能力声明。
//     本包的 negotiate 会先试 initialize；如果服务器返回"方法不存在"类错误，再试
//     server/discover——这是实用主义的顺序（旧版服务器数量远多于新版），和 agentflow
//     "先试新版再退旧版"的顺序相反，但效果一致：两种服务器都能连上。
//
// 在旧版握手完成之后，额外支持三个高级能力：
//   - sampling（见 sampling.go）：服务器请客户端代为调用模型，只支持纯文本、不带工具；
//   - elicitation（见 elicit.go）：服务器向用户提问（表单或链接），由 Elicitor 接口实现；
//   - 订阅通知（见 watch.go）：工具/资源/提示词列表变化的主动推送。
// 这三者都要求服务器能在连接上主动发消息给客户端：stdio 上任何时候都可以，HTTP 上利用
// Streamable HTTP 的 SSE 响应体（服务器在流里插入请求，客户端单独 POST 回复）。
//
// 传输：stdio（启动本地进程，按行收发 JSON）和 Streamable HTTP（每条消息一个 POST，
// 响应是一次性 JSON 或单个 SSE 事件）。
package mcp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	LegacyVersion = "2025-03-26" // 旧版握手时请求的协议版本
	ModernVersion = "2026-03-18" // 新版无状态协议版本（server/discover）

	CodeMethodNotFound = -32601
)

var ClientInfo = map[string]string{"name": "loom", "version": "0.1.0"}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// rpcReply 是客户端应答服务器主动发来的请求时用的消息形状（和 rpcMessage 字段基本一样，
// 但 ID 要原样回传服务器给的那个值——可能是数字也可能是字符串，所以用 json.RawMessage）。
type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func (m *rpcMessage) isResponse() bool { return len(m.ID) > 0 && m.Method == "" }

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("MCP 错误 %d：%s", e.Code, e.Message) }

// isMethodNotFound：用来判断"旧版 initialize 被拒绝是不是因为服务器根本没有这个方法"，
// 从而决定要不要改试 server/discover。
func isMethodNotFound(e *RPCError) bool { return e != nil && e.Code == CodeMethodNotFound }

// ---- initialize（旧版握手） ----

type initializeParams struct {
	ProtocolVersion string            `json:"protocolVersion"`
	Capabilities    map[string]any    `json:"capabilities"`
	ClientInfo      map[string]string `json:"clientInfo"`
}

type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	ServerInfo      map[string]any `json:"serverInfo"`
	Capabilities    serverCaps     `json:"capabilities"`
}

// serverCaps 服务器声明的能力：用来判断要不要去拉订阅通知、是不是支持 listChanged。
type serverCaps struct {
	Tools *struct {
		ListChanged bool `json:"listChanged"`
	} `json:"tools,omitempty"`
	Resources *struct {
		Subscribe   bool `json:"subscribe"`
		ListChanged bool `json:"listChanged"`
	} `json:"resources,omitempty"`
	Prompts *struct {
		ListChanged bool `json:"listChanged"`
	} `json:"prompts,omitempty"`
}

// ---- server/discover（新版无状态协议） ----

type discoverParams struct {
	ClientInfo       map[string]string `json:"clientInfo"`
	ClientCapability map[string]any    `json:"clientCapabilities"`
}

type discoverResult struct {
	SupportedVersions []string       `json:"supportedVersions"`
	ServerInfo        map[string]any `json:"serverInfo"`
	Capabilities      serverCaps     `json:"capabilities"`
}

// ---- tools ----

type rawTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type listToolsResult struct {
	Tools      []rawTool `json:"tools"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
	Resource *struct {
		URI      string `json:"uri"`
		MimeType string `json:"mimeType,omitempty"`
		Text     string `json:"text,omitempty"`
	} `json:"resource,omitempty"`
}

type callResult struct {
	Content []contentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// formatResult 把工具结果转成给模型看的文本；图片等二进制内容只给出说明，不把 base64 塞进上下文。
func formatResult(r callResult, limit int) string {
	var b strings.Builder
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			b.WriteString(c.Text)
			b.WriteString("\n")
		case "image", "audio":
			fmt.Fprintf(&b, "[%s：%s，约 %d 字节，未展示]\n", c.Type, c.MimeType, len(c.Data)*3/4)
		case "resource":
			if c.Resource != nil {
				if c.Resource.Text != "" {
					fmt.Fprintf(&b, "[资源 %s]\n%s\n", c.Resource.URI, c.Resource.Text)
				} else {
					fmt.Fprintf(&b, "[资源 %s：%s，二进制，未展示]\n", c.Resource.URI, c.Resource.MimeType)
				}
			}
		default:
			fmt.Fprintf(&b, "[未知内容类型 %s]\n", c.Type)
		}
	}
	s := strings.TrimSpace(b.String())
	if rs := []rune(s); limit > 0 && len(rs) > limit {
		s = string(rs[:limit]) + "\n...[truncated]"
	}
	if s == "" {
		s = "（工具没有返回内容）"
	}
	return s
}

func parseID(raw json.RawMessage) (int64, bool) {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			return v, true
		}
	}
	return 0, false
}
