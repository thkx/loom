package pluginproc

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/thkx/loom/kernel/api"
)

// childProc 是 Pack 依赖的最小接口（call/close）——只为了让测试能换成一个内存
// 假实现而不需要真的起子进程，和 plugins/mcp 的 fakeTransport 是同一个既有模式
// （该包的 Client 测试直接实现私有的 transport 接口驱动协议协商/工具调用等
// 逻辑，完全不需要真实子进程或网络连接）。*childTransport 满足这个接口。
type childProc interface {
	call(ctx context.Context, method string, params any) (*rpcResponse, error)
	close() error
}

// Pack 是宿主侧的 api.Plugin 实现：Setup 时启动一个插件子进程，调 manifest/setup
// 两个 RPC 方法拿到它要提供的工具清单，给每个工具注册一个转发代理；Teardown 时
// 调 teardown 方法再杀掉子进程。
//
// 一个 Pack 对应一个子进程——如果要同时接多个 process 级插件，main.go 这边多次
// host.Register(&pluginproc.Pack{...})，和接多个 MCP 服务器时 plugins/mcp.Manager
// 管理多个连接是类似的思路，但这次没有做"管理器"这一层：process 级插件的数量预期
// 比 MCP 服务器少得多（这是内核自己的扩展机制，不是用户随手配置一堆的外部服务），
// 没有看到需要一个 Manager 类型的具体场景，不提前设计。
type Pack struct {
	// Command/Args/Env/Dir 描述怎么启动子进程，形状和 plugins/mcp.ServerConfig
	// 类似但不共用类型（这个包不 import plugins/mcp，见包注释里"故意不互相 import"
	// 的说明）。
	Command string
	Args    []string
	Env     []string
	Dir     string

	// CallTimeout 是单次 tool.call 的超时，零值当 30 秒处理——工具调用本身可能很慢
	// （比如子进程又在跑一个耗时的外部请求），但不能无限等，否则一个卡死的插件子
	// 进程会让调用它工具的 agent 整个卡住。
	CallTimeout time.Duration

	// Name 显式指定这个插件的 Manifest 名字；留空时默认 "pluginproc." + Command。
	Name string

	// t 是真正通信用的连接；测试可以在 Setup 之前直接赋值一个假实现（跳过
	// Setup 里 startChild 的真实子进程启动），其它字段/方法完全不需要特殊处理
	// 测试场景。
	t childProc
}

func (p *Pack) Manifest() api.Manifest {
	name := p.Name
	if name == "" {
		name = "pluginproc." + p.Command
	}
	return api.Manifest{Name: name, Version: "0.1.0", API: ">=1.0 <2.0", Kind: "process"}
}

func (p *Pack) Setup(ctx api.Context) error {
	if p.t == nil {
		t, err := startChild(p.Command, p.Args, p.Env, p.Dir)
		if err != nil {
			return err
		}
		p.t = t
	}

	callCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// manifest 方法目前只用于启动时的自检（确认子进程真的在说这个协议，不是随便
	// 一个不认识 manifest 方法的程序被误配成了插件命令）——返回值本身这次没有
	// 再利用（比如校验 API 版本范围），那是独立的一块校验逻辑，这次不展开。
	if _, err := p.call(callCtx, "manifest", nil); err != nil {
		p.t.close()
		return fmt.Errorf("插件子进程 %s 没有正确响应 manifest：%w", p.Command, err)
	}

	resp, err := p.call(callCtx, "setup", nil)
	if err != nil {
		p.t.close()
		return fmt.Errorf("插件子进程 %s 的 setup 失败：%w", p.Command, err)
	}
	var sr setupResult
	if err := json.Unmarshal(resp.Result, &sr); err != nil {
		p.t.close()
		return fmt.Errorf("插件子进程 %s 的 setup 响应格式不对：%w", p.Command, err)
	}

	for _, spec := range sr.Tools {
		tool := p.newProxyTool(spec)
		if err := ctx.Provide(api.SlotTool, tool.Name, tool); err != nil {
			p.t.close()
			return fmt.Errorf("注册插件子进程 %s 提供的工具 %s 失败：%w", p.Command, tool.Name, err)
		}
	}
	return nil
}

func (p *Pack) Teardown() error {
	if p.t == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// teardown 调用失败不阻止关闭子进程——"子进程没有正确响应 teardown 请求"本身
	// 就是需要强制关闭的理由之一，不能因为这一步失败就放着子进程不管。
	p.call(callCtx, "teardown", nil)
	return p.t.close()
}

// call 是 Pack 内部统一走的 RPC 调用入口，response.Error 非空时转成 Go error，
// 调用方不需要每次都重复这个判断。
func (p *Pack) call(ctx context.Context, method string, params any) (*rpcResponse, error) {
	resp, err := p.t.call(ctx, method, params)
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("插件子进程返回错误：%s", resp.Error)
	}
	return resp, nil
}

// newProxyTool 把一条 ToolSpec 包成一个真正的 *api.Tool：Fn 在本地构造，调用时
// 转发一次 tool.call RPC 到子进程，拿到结果包成 (string, error) 返回——这和
// plugins/pack/mcptools.Pack.wrapTool 把 MCP 的 CallTool 包成同一个签名的闭包
// 是同一类手法，"一次远程调用伪装成本地函数"（docs/PLUGIN_ISOLATION.md 第1节）。
func (p *Pack) newProxyTool(spec ToolSpec) *api.Tool {
	return &api.Tool{
		Name:          spec.Name,
		Description:   spec.Description,
		Schema:        spec.Schema,
		Irreversible:  spec.Irreversible,
		Idempotent:    spec.Idempotent,
		DefaultAction: api.Action(spec.DefaultAction),
		Declared:      spec.Declared,
		ReadOnly:      spec.ReadOnly,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			timeout := p.CallTimeout
			if timeout <= 0 {
				timeout = 30 * time.Second
			}
			callCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			resp, err := p.call(callCtx, "tool.call", toolCallParams{Name: spec.Name, Args: args})
			if err != nil {
				return "", err
			}
			var tr toolCallResult
			if err := json.Unmarshal(resp.Result, &tr); err != nil {
				return "", fmt.Errorf("工具 %s 的返回结果格式不对：%w", spec.Name, err)
			}
			if tr.Error != "" {
				// 工具执行本身报的错误（不是 RPC 层面的错误）当成普通的
				// (string, error) 错误返回——和 api.Tool.Fn 的既有语义一致，
				// 这类错误会原样返回给模型当成"数据"处理（kernel/session 的
				// execTool 把工具报错当数据不当指令，不是异常）。
				return "", fmt.Errorf("%s", tr.Error)
			}
			return tr.Result, nil
		},
	}
}
