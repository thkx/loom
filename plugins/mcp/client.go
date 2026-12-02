package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Options 配置一次连接的高级能力：Elicitor/Sampler 为 nil 时客户端不声明对应能力，
// 服务器发来的请求会被自动拒绝（见 elicit.go/sampling.go）。两者都是可选的——大多数
// MCP 服务器只提供工具，完全不会用到这两个机制。
type Options struct {
	Elicitor Elicitor
	Sampler  Sampler
}

// Client 是一个已连接的 MCP 服务器会话：握手 → 可以 ListTools / CallTool，
// 还可能支持 sampling/elicit（服务器主动发请求）和 Watch（订阅通知）。
// t 是 stdioTransport 或 httpTransport，Client 的逻辑（握手、分页、调用）两种传输基本一样。
type Client struct {
	t        transport
	name     string // 本地给这个服务器起的名字，用于工具名前缀和日志
	elicitor Elicitor
	sampler  Sampler

	modern  bool       // 协商结果：是不是新版无状态协议（server/discover）
	version string     // 协商到的协议版本
	caps    serverCaps // 服务器声明的能力（旧版来自 initialize 结果，新版来自 server/discover）
}

// Connect 启动指定命令作为 MCP 服务器子进程并完成握手（stdio 传输）。
func Connect(ctx context.Context, name, command string, args, env []string, dir string, opt Options) (*Client, error) {
	c := &Client{name: name, elicitor: opt.Elicitor, sampler: opt.Sampler}
	t, err := startStdio(command, args, env, dir, c.serveRequest)
	if err != nil {
		return nil, err
	}
	return c.finishConnect(ctx, t)
}

// ConnectHTTP 用 Streamable HTTP 传输连接一个 MCP 服务器并完成握手。
// headers 可以放 Authorization 之类的鉴权头；headerTimeout<=0 时用默认值（见 newHTTP）。
func ConnectHTTP(ctx context.Context, name, url string, headers map[string]string, headerTimeout time.Duration, opt Options) (*Client, error) {
	if headerTimeout <= 0 {
		headerTimeout = 60 * time.Second
	}
	c := &Client{name: name, elicitor: opt.Elicitor, sampler: opt.Sampler}
	t := newHTTP(url, headers, headerTimeout)
	t.onRequest = c.serveRequest
	return c.finishConnect(ctx, t)
}

func (c *Client) finishConnect(ctx context.Context, t transport) (*Client, error) {
	c.t = t
	if err := c.negotiate(ctx); err != nil {
		t.close()
		return nil, err
	}
	return c, nil
}

// clientCaps 本客户端声明的能力：只有真正配置了 Elicitor/Sampler 才声明对应能力——
// 声明了但其实没实现，服务器用起来会得到一堆"不支持"的错误，还不如不声明。
func (c *Client) clientCaps() map[string]any {
	caps := map[string]any{}
	if c.elicitor != nil {
		caps["elicitation"] = elicitCaps
	}
	if c.sampler != nil {
		caps["sampling"] = map[string]any{} // 不声明 tools/context，sampling.go 会拒绝带这些的请求
	}
	return caps
}

// negotiate 决定走新版无状态协议还是旧版握手。实用主义顺序：先试旧版 initialize——
// 目前绝大多数部署的 MCP 服务器都是旧版，这样对最常见的情况最快；旧版服务器回
// "方法不存在"类错误（说明它可能是只认新版的服务器）才改试 server/discover。
// agentflow 的顺序正好反过来（先试新版），两种顺序都能连上双方都支持的服务器，
// 差别只是"先试的那一版如果用错了要多一次往返"，选哪个取决于假设哪边更常见。
func (c *Client) negotiate(ctx context.Context) error {
	if err := c.legacyInit(ctx); err == nil {
		return nil
	} else if !isMethodNotFoundErr(err) {
		return err
	}
	return c.modernDiscover(ctx)
}

func isMethodNotFoundErr(err error) bool {
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) {
		return isMethodNotFound(rpcErr)
	}
	return false
}

func (c *Client) legacyInit(ctx context.Context) error {
	resp, err := c.t.call(ctx, "initialize", initializeParams{
		ProtocolVersion: LegacyVersion,
		Capabilities:    c.clientCaps(),
		ClientInfo:      ClientInfo,
	})
	if err != nil {
		return fmt.Errorf("initialize 失败: %w", err)
	}
	if resp.Error != nil {
		return resp.Error // 让 negotiate 能用 isMethodNotFoundErr 判断要不要改试新版
	}
	var res initializeResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return fmt.Errorf("initialize 响应解析失败: %w", err)
	}
	c.modern, c.version, c.caps = false, res.ProtocolVersion, res.Capabilities
	if c.version == "" {
		c.version = LegacyVersion
	}
	// 握手完成后必须发一条 initialized 通知，这是旧版协议规定的最后一步
	return c.t.notify(ctx, "notifications/initialized", map[string]any{})
}

func (c *Client) modernDiscover(ctx context.Context) error {
	resp, err := c.t.call(ctx, "server/discover", discoverParams{
		ClientInfo: ClientInfo, ClientCapability: c.clientCaps(),
	})
	if err != nil {
		return fmt.Errorf("server/discover 失败: %w", err)
	}
	if resp.Error != nil {
		return fmt.Errorf("server/discover 被拒绝: %w（服务器可能既不支持旧版 initialize 也不支持新版协商）", resp.Error)
	}
	var res discoverResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return fmt.Errorf("server/discover 响应解析失败: %w", err)
	}
	c.modern, c.caps = true, res.Capabilities
	c.version = ModernVersion
	if len(res.SupportedVersions) > 0 && !containsVersion(res.SupportedVersions, ModernVersion) {
		c.version = res.SupportedVersions[0] // 服务器不支持本客户端的首选版本，退到它列出的第一个
	}
	// 新版无状态协议没有 initialized 通知这一步
	return nil
}

func containsVersion(vs []string, v string) bool {
	for _, x := range vs {
		if x == v {
			return true
		}
	}
	return false
}

// serveRequest 是服务器主动发来请求时的处理入口（stdioTransport.onRequest /
// httpTransport.onRequest 都指向它）：只认 ping、sampling/createMessage、
// elicitation/create，其余一律回"不支持"。
func (c *Client) serveRequest(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	switch method {
	case "ping":
		return map[string]any{}, nil
	case "elicitation/create":
		if c.elicitor == nil {
			return nil, &RPCError{Code: CodeMethodNotFound, Message: "client does not support elicitation"}
		}
		res, err := c.elicit(ctx, params)
		if err != nil {
			return nil, &RPCError{Code: -32603, Message: err.Error()}
		}
		return res, nil
	case "sampling/createMessage":
		if c.sampler == nil {
			return nil, &RPCError{Code: CodeMethodNotFound, Message: "client does not support sampling"}
		}
		res, err := c.sample(ctx, params)
		if err != nil {
			code := -32603
			if err == ErrSamplingDeclined {
				code = -1 // 旧版约定：用户/客户端拒绝采样用 -1
			}
			return nil, &RPCError{Code: code, Message: err.Error()}
		}
		return res, nil
	}
	return nil, &RPCError{Code: CodeMethodNotFound, Message: "client does not support " + method}
}

// ListTools 分页取出服务器提供的全部工具。
func (c *Client) ListTools(ctx context.Context) ([]rawTool, error) {
	var all []rawTool
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		resp, err := c.t.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		var res listToolsResult
		if err := json.Unmarshal(resp.Result, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// CallTool 调用服务器上的一个工具，返回格式化成文本的结果（见 protocol.go 的 formatResult）。
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage, outLimit int) (string, error) {
	var a any = map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", fmt.Errorf("参数不是合法 JSON: %w", err)
		}
	}
	resp, err := c.t.call(ctx, "tools/call", map[string]any{"name": name, "arguments": a})
	if err != nil {
		return "", err
	}
	if resp.Error != nil {
		return "", resp.Error
	}
	var res callResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return "", err
	}
	out := formatResult(res, outLimit)
	if res.IsError {
		return out, fmt.Errorf("工具报告了错误: %s", out)
	}
	return out, nil
}

func (c *Client) Close() error { return c.t.close() }

func (c *Client) Name() string { return c.name }

// Info 返回连接的协议信息，供日志/诊断用。
func (c *Client) Info() map[string]any {
	return map[string]any{"name": c.name, "modern": c.modern, "protocol_version": c.version}
}
