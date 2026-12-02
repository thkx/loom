// Package pluginproc 实现 docs/PLUGIN_ISOLATION.md 第2节设计的 process 级插件隔离：
// 一个 Loom 插件跑在独立子进程里，宿主通过 JSON-RPC over stdio 和它通信。
//
// 和 plugins/mcp 的关系：复用同一类"管理一个按行 JSON-RPC 通信的子进程"的传输层
// 思路（plugins/mcp/transport.go 的 stdioTransport），但协议本身不是 MCP——这次
// 没有把 transport.go 抽出来共用，是刻意的：两边的消息类型字段形状不同
// （rpcRequest.ID 用 int64，这里的请求/响应形状更简单，不需要 MCP 的双向主动请求
// 能力——process 插件这次的协议是纯"宿主发请求、子进程回复"的单向调用，不需要像
// MCP 那样处理"服务器主动发请求给客户端"这类场景），抽共用接口反而会让两边都变得
// 更复杂（要么给这边也加一堆不需要的字段，要么给 MCP 那边的类型加能力开关）。
// docs/PLUGIN_ISOLATION.md 第2节本身也说了这个选择留给实现时决定——这次选择
// "复制再按需精简"，不是"强行抽象"。
//
// 协议方法集（宿主发起，子进程应答，一问一答，没有子进程主动发起的请求）：
//
//	manifest    params=null                              → api.Manifest（JSON）
//	setup       params=null                               → {"tools": [ToolSpec, ...]}
//	tool.call   params={"name": "...", "args": <raw>}     → {"result": "...", "error": "..."}
//	teardown    params=null                                → {}
//
// 子进程侧："setup 不能直接调宿主的 ctx.Provide"（那是本地 Go 调用，不能跨进程）
// ——改成 setup 返回"我提供这些工具"的清单（ToolSpec 列表，只含工具的元数据，不含
// Fn，因为函数值不能序列化），宿主收到清单后，对每个工具名在本地注册一个转发代理
// （proxyTool，见 pack.go），代理的 Fn 调 tool.call 把真正的执行转发回子进程。
package pluginproc

import "encoding/json"

// rpcRequest/rpcResponse 是这个协议自己的 JSON-RPC 2.0 envelope，字段形状和
// plugins/mcp 的 rpcRequest/rpcMessage 类似但不共用类型（见包注释）。
type rpcRequest struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// ToolSpec 是 setup 响应里每个工具的元数据——故意不含 api.Tool.Fn（函数值不能
// 跨进程序列化），字段集合照抄 api.Tool 里能被 JSON 表示的那部分。宿主收到后用
// newProxyTool 包成一个真正的 *api.Tool，Fn 字段在宿主侧本地构造，转发调用。
type ToolSpec struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	Schema        string `json:"schema"`
	Irreversible  bool   `json:"irreversible"`
	Idempotent    bool   `json:"idempotent"`
	DefaultAction int    `json:"default_action"` // 对应 api.Action 的整数值
	Declared      bool   `json:"declared"`
	ReadOnly      bool   `json:"read_only"`
}

// setupResult 是 setup 方法的响应形状。
type setupResult struct {
	Tools []ToolSpec `json:"tools"`
}

// toolCallParams/toolCallResult 对应 tool.call 方法。
type toolCallParams struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type toolCallResult struct {
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

// manifestResult 对应 manifest 方法的响应——直接是 api.Manifest 的 JSON 形状，
// 这里不需要单独的包装类型，调用方直接 json.Unmarshal 进 api.Manifest。
