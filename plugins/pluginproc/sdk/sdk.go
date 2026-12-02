// Package sdk 是 process 级插件子进程要 import 的辅助库：实现
// docs/PLUGIN_ISOLATION.md 第2节协议的子进程这一侧，插件作者只需要提供一份
// api.Manifest 和若干 *api.Tool，调 sdk.Serve 就能跑起来，不需要自己写
// JSON-RPC 读写循环。
//
// 用法（插件作者在自己的 main.go 里）：
//
//	func main() {
//	    sdk.Serve(sdk.Plugin{
//	        Manifest: api.Manifest{Name: "my-plugin", Kind: "process"},
//	        Tools: []*api.Tool{
//	            {Name: "my_tool", Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
//	                return "...", nil
//	            }},
//	        },
//	    })
//	}
//
// 这个子进程是一个完全独立的 Go 模块/二进制（也可以是其它语言写的程序，只要按同样
// 的协议读写 stdin/stdout——这个 SDK 只是方便用 Go 写插件时不用自己实现协议细节，
// 不是说只有 Go 才能写 process 级插件，协议本身语言无关，这个包不是协议的唯一
// 合法实现）。它不和 Loom 主二进制共享进程、不需要和 Loom 主模块用同一个 go.mod
// ——这正是 process 级隔离的意义：插件的依赖、Go 版本、甚至语言都可以和内核完全
// 独立。
package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/thkx/loom/kernel/api"
)

// Plugin 是插件作者要填的全部内容：声明自己是谁（Manifest），提供哪些工具（Tools）。
// 这次的协议只覆盖 tool 这一个 Slot（docs/PLUGIN_ISOLATION.md 第1节已经说明范围——
// agent_def 等其它 Slot 这次不展开），所以 Plugin 这里也只有 Tools 字段，没有
// Agents/Hooks 等字段；真的需要扩展到其它 Slot 时再加，不提前设计不确定要不要用的
// 字段。
type Plugin struct {
	Manifest api.Manifest
	Tools    []*api.Tool
}

// rpcRequest/rpcResponse 这里不复用 plugins/pluginproc 包里的同名类型——那个包
// 是宿主侧实现，子进程侧不应该依赖宿主侧的内部包（它们之间唯一的契约是协议本身，
// 不是共享 Go 类型；子进程甚至可能不是用这个 SDK 写的，不能假设它能 import
// plugins/pluginproc 这个非导出友好的内部包）。字段形状和协议定义必须手动保持
// 一致——这是协议而不是共享类型的代价，但也是"子进程不必是 Go 程序"这个设计
// 目标的必要代价。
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

type toolSpec struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	Schema        string `json:"schema"`
	Irreversible  bool   `json:"irreversible"`
	Idempotent    bool   `json:"idempotent"`
	DefaultAction int    `json:"default_action"`
	Declared      bool   `json:"declared"`
	ReadOnly      bool   `json:"read_only"`
}

type setupResult struct {
	Tools []toolSpec `json:"tools"`
}

type toolCallParams struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type toolCallResult struct {
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

// Serve 是插件子进程的主循环：从 stdin 按行读请求，处理后把响应写到 stdout，
// 直到 stdin 关闭（宿主退出或主动结束这次会话）。阻塞运行，插件作者的 main 函数
// 调用它就不需要再写别的东西。
func Serve(p Plugin) {
	tools := map[string]*api.Tool{}
	for _, t := range p.Tools {
		tools[t.Name] = t
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue // 不是合法的请求行，忽略（和宿主侧的宽容策略一致）
		}
		resp := handle(context.Background(), p, tools, req)
		b, err := json.Marshal(resp)
		if err != nil {
			continue
		}
		fmt.Fprintln(os.Stdout, string(b))
	}
}

func handle(ctx context.Context, p Plugin, tools map[string]*api.Tool, req rpcRequest) rpcResponse {
	switch req.Method {
	case "manifest":
		b, err := json.Marshal(p.Manifest)
		if err != nil {
			return rpcResponse{ID: req.ID, Error: err.Error()}
		}
		return rpcResponse{ID: req.ID, Result: b}

	case "setup":
		var specs []toolSpec
		for _, t := range p.Tools {
			specs = append(specs, toolSpec{
				Name: t.Name, Description: t.Description, Schema: t.Schema,
				Irreversible: t.Irreversible, Idempotent: t.Idempotent,
				DefaultAction: int(t.DefaultAction), Declared: t.Declared, ReadOnly: t.ReadOnly,
			})
		}
		b, err := json.Marshal(setupResult{Tools: specs})
		if err != nil {
			return rpcResponse{ID: req.ID, Error: err.Error()}
		}
		return rpcResponse{ID: req.ID, Result: b}

	case "tool.call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{ID: req.ID, Error: "参数格式不对：" + err.Error()}
		}
		t, ok := tools[params.Name]
		if !ok {
			return rpcResponse{ID: req.ID, Error: "未知工具：" + params.Name}
		}
		out, err := t.Fn(ctx, params.Args)
		tr := toolCallResult{Result: out}
		if err != nil {
			tr.Error = err.Error()
		}
		b, merr := json.Marshal(tr)
		if merr != nil {
			return rpcResponse{ID: req.ID, Error: merr.Error()}
		}
		return rpcResponse{ID: req.ID, Result: b}

	case "teardown":
		return rpcResponse{ID: req.ID, Result: json.RawMessage(`{}`)}

	default:
		return rpcResponse{ID: req.ID, Error: "不支持的方法：" + req.Method}
	}
}
