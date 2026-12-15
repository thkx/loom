package mcp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ServerConfig 描述怎么连接一个 MCP 服务器，stdio 或 http 两种传输二选一：
// 设置了 URL 就走 Streamable HTTP，否则走 stdio（要求 Command 非空）。
// 两种传输不能同时配置——isHTTP() 按这个规则自己判断，调用方不用额外声明走哪条。
type ServerConfig struct {
	Name string

	// stdio 传输
	Command string
	Args    []string
	Env     []string
	Dir     string

	// http 传输（Streamable HTTP：POST 收发 JSON-RPC，响应可能是 JSON 或 SSE）
	URL           string
	Headers       map[string]string // 比如 {"Authorization": "Bearer ..."}
	HeaderTimeout time.Duration     // 等待响应头的超时；<=0 用默认值（见 newHTTP）

	// Elicitor/Sampler 为 nil 时不声明对应能力（见 Options 的说明）。两者一般只有少数
	// 特殊场景的 MCP 服务器才用得到——大多数服务器只提供工具，可以放着不配。
	Elicitor Elicitor
	Sampler  Sampler
}

func (c ServerConfig) isHTTP() bool { return c.URL != "" }

func (c ServerConfig) options() Options { return Options{Elicitor: c.Elicitor, Sampler: c.Sampler} }

// Manager 管理多个已连接的 MCP 服务器，并把它们的工具暴露成统一命名的列表
// （"server__tool" 格式，和 agentflow 的 mcp.ToolName 命名思路一致，避免不同服务器的工具同名冲突）。
type Manager struct {
	mu      sync.Mutex
	clients map[string]*Client
	tools   map[string][]rawTool // server -> 工具列表缓存
}

func NewManager() *Manager {
	return &Manager{clients: map[string]*Client{}, tools: map[string][]rawTool{}}
}

func ToolName(server, tool string) string { return server + "__" + tool }

// Connect 按 cfg 里有没有 URL 选 http 或 stdio 传输，协商协议版本（新版无状态协议
// 或旧版握手，见 client.go 的 negotiate）、连接并握手一个服务器，立刻拉取一次工具列表
// 缓存起来。
func (m *Manager) Connect(ctx context.Context, cfg ServerConfig) error {
	if strings.TrimSpace(cfg.Name) == "" {
		return fmt.Errorf("MCP server name is required")
	}
	var c *Client
	var err error
	if cfg.isHTTP() {
		c, err = ConnectHTTP(ctx, cfg.Name, cfg.URL, cfg.Headers, cfg.HeaderTimeout, cfg.options())
	} else {
		c, err = Connect(ctx, cfg.Name, cfg.Command, cfg.Args, cfg.Env, cfg.Dir, cfg.options())
	}
	if err != nil {
		return fmt.Errorf("连接 MCP 服务器 %s 失败: %w", cfg.Name, err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		c.Close()
		return fmt.Errorf("拉取 %s 的工具列表失败: %w", cfg.Name, err)
	}
	if err := m.register(cfg.Name, c, tools); err != nil {
		return err
	}
	return nil
}

// register publishes a fully initialized connection. A duplicate name must never
// replace a live client: callers may still hold it, and overwriting it would leak
// its transport/process while silently routing new calls to a different server.
func (m *Manager) register(name string, c *Client, tools []rawTool) error {
	m.mu.Lock()
	if _, exists := m.clients[name]; exists {
		m.mu.Unlock()
		if err := c.Close(); err != nil {
			return fmt.Errorf("MCP server %s is already connected; close duplicate connection: %w", name, err)
		}
		return fmt.Errorf("MCP server %s is already connected", name)
	}
	m.clients[name] = c
	m.tools[name] = tools
	m.mu.Unlock()
	return nil
}

// Servers 返回已连接的服务器名字（排序）。
func (m *Manager) Servers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for n := range m.clients {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Exposed 是暴露给 Agent 的一个 MCP 工具的描述（供 pack 包装成 api.Tool 用）。
type Exposed struct {
	Server      string
	Tool        string // 服务器内部的原始工具名
	FullName    string // ToolName(server, tool)，注册进 Slot 的名字
	Description string
	InputSchema []byte // JSON Schema，可能是 nil
}

// Tools 返回当前所有已连接服务器暴露的工具。
func (m *Manager) Tools() []Exposed {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Exposed
	for server, tools := range m.tools {
		for _, t := range tools {
			out = append(out, Exposed{Server: server, Tool: t.Name, FullName: ToolName(server, t.Name),
				Description: t.Description, InputSchema: t.InputSchema})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out
}

// Call 按完整工具名（ToolName 格式）路由到对应服务器调用。
func (m *Manager) Call(ctx context.Context, fullName string, args []byte, outLimit int) (string, error) {
	server, tool, ok := splitToolName(fullName)
	if !ok {
		return "", fmt.Errorf("不是合法的 MCP 工具名: %s", fullName)
	}
	m.mu.Lock()
	c := m.clients[server]
	m.mu.Unlock()
	if c == nil {
		return "", fmt.Errorf("MCP 服务器 %s 没有连接", server)
	}
	return c.CallTool(ctx, tool, args, outLimit)
}

func splitToolName(full string) (server, tool string, ok bool) {
	for i := 0; i+1 < len(full); i++ {
		if full[i] == '_' && full[i+1] == '_' {
			return full[:i], full[i+2:], true
		}
	}
	return "", "", false
}

// Client 返回指定服务器的底层连接，主要用于 Watch 订阅通知——这个方法之外的日常使用
// （列工具、调工具）都应该走 Manager 自己的 Tools()/Call()，不需要拿到 *Client。
func (m *Manager) Client(server string) (*Client, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clients[server]
	return c, ok
}

// Close 关闭所有已连接的服务器。
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.clients {
		c.Close()
	}
	m.clients = map[string]*Client{}
	m.tools = map[string][]rawTool{}
}
