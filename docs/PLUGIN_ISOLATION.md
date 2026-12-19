# process/wasm 插件隔离：设计

> 本文保留 process/wasm 插件隔离的设计推导与历史决策。**当前状态（2026-12-16）：process 级隔离已有 `plugins/pluginproc` 宿主实现、SDK、CLI 接入和示例；wasm 隔离仍停留在设计阶段，未实现。** 后续章节中“本次设计”“当前没有基础设施”等措辞描述的是原始审查时点，不应覆盖本状态摘要。原文末尾“没有真的跑过 go build/go test”同样描述最初设计会话；当前 PR #126 候选由 Go CI、race suite、命令构建和跨平台构建持续验证，具体结论以对应精确 SHA 的 workflow 为准。

## 0. 先盘点现状：和 selfheal 那次是同一类落差，但原因不同

设计文档第 3.4 节规划了三级插件隔离：

| 级别 | 文档原方案 | 用途 |
|---|---|---|
| inprocess | Go `init()` 注册，编译进二进制 | 官方内置插件 |
| process | **MCP**（已有）+ hashicorp/go-plugin（gRPC） | 任意语言写的插件、需要崩溃隔离的插件 |
| wasm | wazero + Extism | 第三方插件市场，按能力授权 |

核实后发现一个和 selfheal 那次（"Hook 总线零订阅者"）同构、但根因不同的落差：

- **`api.Manifest.Kind` 字段确实存在，`pack.mcptools` 确实把它声明成 `"process"`**——
  但这纯粹是一个字符串标签，`kernel/plugin.Host.Boot` 从来不读它（已用 `ripgrep`
  核实，和 `Irreversible` 字段是同一个模式：声明了但没有任何逻辑消费）。`Boot` 对
  所有注册的插件做的事完全一样——调用 `p.Setup(ctx)`，不管 `Manifest().Kind` 写的是
  什么。
- **`pack.mcptools` 本身不是进程隔离的**：它是一个普通 Go struct，`Setup` 在宿主进程
  里同步执行，`p.Manager.Connect` 确实会启动子进程——但那个子进程是**用户配置的第三方
  MCP 服务器**，不是 `pack.mcptools` 这个插件自己。`pack.mcptools` 的 Go 代码本身如果
  panic，会直接打垄整个 `loom` 进程，和任何 inprocess 插件没有区别。`Kind: "process"`
  这个标签描述的是"这个插件会和外部进程打交道"，不是"这个插件本身被进程隔离"——和设计
  文档原意（"需要崩溃隔离的插件"）不是一回事，这次调研才发现这个标签名实际上有歧义。
- **选 Slot 的注册表完全没有序列化边界**：`kernel/slot.Registry.data` 是
  `map[SlotName]map[string]any`，存的是**活的 Go 接口值**，和内核运行在同一个地址
  空间、同一个 goroutine 调度器下。`api.Tool.Fn`（`func(ctx, json.RawMessage)
  (string, error)`）这类函数值本身就不能跨进程/wasm 边界传递——它是一段机器码地址，
  不是数据。要让一个真正跑在别的进程/wasm 沙箱里的插件提供工具，内核侧必须换一个
  "看起来像 `api.Tool`，实际上转发一次 RPC/wasm 调用"的代理实现，而不是指望现有
  `slot.Registry` 直接存下某种"远程函数值"。

**历史结论（原始设计审查时点）**：当时 process/wasm 隔离是零基础设施，而不是“有骨架缺实现”；当时唯一可复用的现成机制是 MCP stdio 传输层。随后第5–6节记录了 process 级实现及其边界。当前仍未实现的是 wasm 级隔离；不能把 process 插件实现误述为 wasm 或通用第三方插件市场已经完成。

## 1. 好消息：`api.Tool.Fn` 的签名本来就是 RPC 友好的

逐个检查会跨越隔离边界的几个 Slot 接口方法签名，发现至少工具这条路径不需要改接口
形状就能支持代理：

- `Tool.Fn(ctx context.Context, args json.RawMessage) (string, error)`——参数是
  `json.RawMessage`（已经是序列化好的 JSON 字节），返回值是 `string`，两边都是纯
  数据，没有任何 Go 专属类型（channel、interface、unexported struct）需要跨边界传递。
  `context.Context` 不需要真的序列化过去——代理实现在本地遵守 `ctx.Done()`/超时，
  边界另一侧只需要知道"超时多少秒"这一个数字。
- 这不是巧合，是 `Tool.Fn` 这个签名本来的形状决定的——`mcptools.Pack.wrapTool`
  已经在做类似的事：把 MCP 协议层的 `CallTool` 结果包成这个签名的闭包，本质上就是
  "一次远程调用伪装成本地函数"，process/wasm 隔离的工具代理要做的是同一类事情，
  只是远程调用走的协议不同（JSON-RPC over stdio for process，wasm host function
  import for wasm）。
- 其它几个有具体消费者的 Slot（`agent_def`）形状是纯数据结构（`api.AgentDef`），
  同样没有跨边界问题。`Executor`/`FactStore`/`Searcher`/`Fetcher`/`Approver` 这几个
  （docs/SEAMS.md 盘点过，是"接口分离但构造期手工装配"，不是真正的 Slot）这次不在
  范围内——它们目前都是内核自带能力，不是"第三方插件可以提供的东西"，process/wasm
  隔离的设计文档原意（"第三方插件市场"）主要针对 `tool`/`agent_def` 这类插件主动
  提供的扩展点，不是这几个内核装配时用的基础设施接口。

## 2. process 级隔离：复用 MCP 的 stdio 传输，但协议不是 MCP

`plugins/mcp/transport.go` 的 `stdioTransport` 已经实现了 process 隔离需要的全部
传输层机制：子进程生命周期管理（启动/`cmd.Wait`/清理）、按行收发 JSON-RPC、服务器
主动发请求的处理（`onRequest`，独立 goroutine 避免卡住读循环）、stderr 环形缓冲
（崩溃时能看到最后一段输出）、`context` 取消时终止子进程。这些机制和"这个子进程
说的是不是 MCP 协议"无关，是纯粹的"管理一个按行 JSON-RPC 通信的子进程"能力。

**但协议不能直接用 MCP 的**：MCP 的方法集（`initialize`/`tools/list`/`tools/call`
等）是为"连接别人实现的、不受你控制的服务器"设计的，服务器不需要认识 Loom 的
`Plugin`/`Manifest`/`Hook` 概念。process 级插件隔离要支持的是"一个 Loom 插件，
碰巧跑在子进程里"——它需要表达 `Setup(ctx) error`（插件要能在 `Setup` 时调
`ctx.Provide`/`ctx.Hook`，这是 MCP 协议完全没有的概念）。

**这次设计的方案**：不是"把 process 插件伪装成一个 MCP 服务器"（那样要么阉割掉
`Provide`/`Hook`，要么給 MCP 协议硬塞进不属于它的方法，两者都不干净），而是定义一个
新的、专门给 Loom 插件用的最小 JSON-RPC 方法集，复用 `stdioTransport` 的传输层代码
（抽出来给两边共用，或者直接拷贝一份改名——这次不展开选哪种，留给真正实现时决定，
取决于到时候 `stdioTransport` 内部实现离"可以直接复用"有多远）：

```
manifest          → 子进程回它的 api.Manifest（JSON 序列化）
setup             → 子进程执行 Setup 逻辑，返回它要 Provide 哪些 Slot/Tool
                    （子进程自己不能直接调宿主的 ctx.Provide——那是本地 Go 调用，
                    不能跨进程；改成 setup 返回一个"我提供这些工具"的清单，
                    宿主侧收到清单后，对每个工具名在本地注册一个转发代理）
tool.call         → {name, args} → 子进程跑 Tool.Fn，返回 {result, error}
teardown          → 子进程执行 Teardown 逻辑，然后宿主杀掉子进程
```

**权限边界**：设计文档原意"超出声明范围的调用直接 Deny"——`perm.Gate` 已经有这个
机制（`RegisterOwner`/`RegisterTighten`/`ReadOnly`），process 插件声明的工具一样
要走 `Gate.Decide`，不会因为是远程调用就绕过权限网关，这点不需要新设计，直接复用。

## 3. wasm 级隔离：范围比 process 级更窄，这次设计明确排除落地细节（第3.1节深化）

设计文档原方案点名 wazero + Extism。核实后发现这条线和 Postgres/OpenTelemetry 是
同一类障碍：引入任何一个都是真正的新第三方依赖，需要 `go get` 解析版本、生成正确的
`go.sum`，当前环境没有 Go 工具链，没法验证。**这次设计不展开 wasm 侧的具体实现**，
原因和之前两次一样——手写一个可能哈希不对的依赖条目，风险比"没有这个功能"更大。

值得先说清楚的是 wasm 这条线在**协议层面**和 process 级有什么本质不同（即使不写
代码，这个区别决定了"等有 Go 工具链了要往哪个方向实现"）：

- process 级的子进程本身是一个完整的操作系统进程，有自己的文件描述符、网络栈，
  "隔离"主要靠操作系统的进程边界（和 bwrap/Seatbelt 沙箱是同一个维度的隔离）。
- wasm 级的隔离边界在 wasm 运行时内部（线性内存、host function 导入表），插件代码
  本身不能发起任何系统调用——它能做的事完全由宿主导入了哪些 host function 决定。
  这是比 process 级更强的隔离（真正的能力安全模型，不是"信任子进程会乖乖听话"），
  但也意味着协议形状完全不同：不是"发一条 JSON-RPC 消息等回复"，是"调用插件暴露的
  一个导出函数，参数通过线性内存传递"。

**这次设计的结论**：process 级隔离设计到可以实现的细节（第2节），wasm 级只记录
"为什么不展开"和"协议层面的本质区别是什么"，具体用哪个 wasm 运行时、内存传递的
序列化格式怎么定，留给真正有 Go 工具链、能验证新依赖的时候再设计。

### 3.1 深化：数据怎么跨边界传递（协议形状，不依赖选定哪个 wasm 运行时）

上面说"协议形状完全不同"，这次把这句话具体化——即使不写代码、不选运行时，协议
形状本身可以先想清楚，和"选 wazero 还是 wasmtime-go"这个真正需要新依赖才能验证的
问题是分开的两件事。

**wasm 线性内存的硬限制**：wasm 函数签名只能传递数字类型（i32/i64/f32/f64），不能
直接传字符串或字节切片——这是 WebAssembly 规范本身的限制，不是哪个运行时的实现
细节，核实了公开的 wazero 文档确认这一点（host function 的参数/返回值类型只能是
这四种数字类型，读写内存要通过一个额外的 `Memory` 句柄，在 guest 暴露的线性内存
里按地址读写）。这意味着 `api.Tool.Fn` 的 `(ctx, json.RawMessage) (string, error)`
签名不能像 process 级那样"direct 写一个 JSON-RPC 消息发过去"，必须先解决"怎么把一段
字节数据送进/取出 wasm 线性内存"这个更底层的问题。

**标准做法**（这是 wasm host function 生态的通用惯例，不是这次发明的）：

```
调用一个工具（宿主 → 插件）：
  1. 宿主把 JSON 参数编码成字节，调用插件导出的 alloc(len) 函数，拿到一个指针 ptr
     （插件自己的线性内存里分配的一块空间，宿主不知道怎么分配，只能让插件自己分配
     再告诉宿主地址）。
  2. 宿主通过 Memory().Write(ptr, jsonBytes) 把参数字节写进插件的线性内存。
  3. 宿主调用插件导出的 call_tool(namePtr, nameLen, argsPtr, argsLen) 函数
     （比 process 级的 tool.call 方法更底层：没有"方法名"这个概念，一个插件
     可能需要导出多个函数，或者用同一个函数 + 第一个参数当 opcode 区分）。
  4. 插件执行，把结果字节写进它自己的线性内存，返回一个打包的 (ptr, len)
     ——wasm 函数只能返回一个值，i32/i64 都不够装两个数字，常见做法是把
     ptr 和 len 压进一个 i64（高 32 位是 ptr，低 32 位是 len）。
  5. 宿主用 Memory().Read(ptr, len) 读出结果字节，JSON 解码。
```

这一整套"怎么分配内存、怎么打包指针和长度"就是 Extism 这类框架存在的理由——它们
把这套样板代码封装成一层更友好的 SDK，插件作者不需要自己写 `alloc`/打包 `(ptr,len)`
这些细节。**这也解释了为什么设计文档原方案同时提到 wazero + Extism**：wazero 是
底层运行时（跑 wasm 字节码），Extism 是建在它之上的"插件 SDK"（封装内存传递协议），
两者不是二选一，是分层关系——如果真的要落地，大概率是直接用 Extism（不是自己在
wazero 上重新发明一遍内存传递协议），这次设计明确记录这个分层关系，但不展开
Extism 自己的 PDK（Plugin Development Kit）具体怎么用，那是等真正有工具链验证
这个依赖时才该做的事。

### 3.2 和 process 级协议的对应关系（复用第2节已经验证过的分工思路）

process 级协议的 `manifest`/`setup`/`tool.call`/`teardown` 四个方法在 wasm 这边
**不是协议层面的新设计**，是同一套语义换一层传输：

| process 级（已实现） | wasm 级（设计，未实现） |
|---|---|
| `manifest` RPC 方法，JSON 响应 | 导出函数 `manifest() -> (ptr, len)`，返回值按3.1节的内存协议读出 JSON |
| `setup` RPC 方法，返回工具清单 | 导出函数 `setup() -> (ptr, len)`，同样返回 JSON 编码的 `ToolSpec` 列表 |
| `tool.call` RPC 方法 | 导出函数 `call_tool(namePtr, nameLen, argsPtr, argsLen) -> packed(ptr, len)` |
| `teardown` RPC 方法 | 导出函数 `teardown()`，可以不返回任何东西 |

**`ToolSpec`/`setupResult`/`toolCallParams`/`toolCallResult` 这几个纯数据类型
可以直接复用**（`plugins/pluginproc/protocol.go` 里已经定义好的——它们本来就是
纯 JSON 可序列化的数据形状，和"消息怎么从 A 传到 B"这件事完全解耦，JSON 编码在
wasm 线性内存里和在 stdio 管道里没有任何区别）。真正要新写的只是"内存分配/
指针打包/解包"这一层，协议语义层不需要重新设计一遍——这是第2节"Hook 负责触发，
事件日志负责数据"同一类分工原则的延伸：**传输方式变了，数据形状不用跟着变**。

### 3.3 宿主侧装配：和 `pluginproc.Pack` 同构，但不是同一个类型

设想中的 `plugins/wasmproc`（这次不创建，只记录形状）应该和 `plugins/pluginproc`
结构对应：`Pack` 实现 `api.Plugin`，`Setup` 时不是 `exec.Command` 启动子进程，是
`wazero.NewRuntime` 编译并实例化一个 `.wasm` 文件；拿到工具清单后同样给每个工具
注册一个 `newProxyTool`，`Fn` 里调用 3.1 节的内存传递协议转发调用。**两个包不应该
互相 import**（和 `pluginproc`/`plugins/mcp` 不互相 import 是同一个理由：两条
隔离路径的失败模式、资源管理方式完全不同——wasm 实例的生命周期由 wazero 的
`api.Module` 管理，子进程的生命周期由 `os/exec.Cmd` 管理，没有共同的底层原语
值得硬抽出来共用）。`main.go` 的装配方式也应该对应：`-plugin` 之外新增一个
`-wasm-plugin path/to/plugin.wasm` 之类的标志，各自独立注册。

### 3.4 明确排除的部分（这次真正不展开的边界）

- **具体选 wazero 还是 wasmtime-go**：这次调研确认了 wazero 是纯 Go 实现
  （不需要 cgo，和 `modernc.org/sqlite` 选型的考量一致——当前项目的两个依赖
  都是纯 Go，没有引入 cgo 工具链的要求），这是一个真实的选型依据，但依据本身
  不等于"已经验证过能用"，仍然需要真正的 `go get`/`go build` 才能确认。
- **Extism PDK 的具体用法**（插件作者侧怎么写一个 `.wasm` 插件）：这次只确认了
  它存在、分层关系是什么，没有读它的 API 文档细节，等真正要实现时再查。
- **能力授权模型**（设计文档原方案"按能力授权"，比如限制一个 wasm 插件能不能
  读文件/发网络请求）：wasm host function 模型天然支持这个（插件代码物理上
  不可能调用没有被宿主导入的函数），但具体怎么把 `perm.Gate` 的策略判断映射成
  "该不该给这个插件导入哪些 host function"，这次没有设计——这是比"怎么传数据"
  更大的一块，涉及给 wasm 插件设计一套它自己能调用的"内核能力" API 集合，不是
  这次顺手能定下来的。

## 4. 这次设计做什么、不做什么（原计划，落地状态见第5节）

**做**（设计层面，不写代码）：

1. 指出 `Manifest.Kind` 目前是纯标签、`Host.Boot` 不读它，和 `Irreversible` 是
   同一个模式——先说清楚现状，不是"process 隔离已经有骨架"。
2. 确认 `api.Tool.Fn` 的签名形状天然适合跨进程代理，不需要改接口。
3. process 级隔离的协议方案（`manifest`/`setup`/`tool.call`/`teardown` 四个方法），
   明确复用 `stdioTransport` 的传输层机制而不是重新发明，也明确协议本身不是 MCP
   （两者概念模型不同：MCP 服务器不需要认识 Loom 的 Plugin/Hook）。
4. 指出权限网关（`perm.Gate`）不需要为 process 级插件新增任何机制，远程工具一样
   走现有的 `Decide`。

**不做（明确排除）**：

- wasm 运行时选型和具体协议设计——依赖新的第三方 Go 依赖，当前环境没法验证
  `go.sum`，和 Postgres/OpenTelemetry 是同一类障碍。
- process 级隔离的具体代码实现——这次只设计协议形状，不写 `kernel/plugin` 的
  改动、不写新的 transport 代码。协议设计本身值得先经过一次真人（有 Go 工具链的
  环境）review，确认"把 MCP 的 transport 抽出来共用"这个判断在真正写代码时站得住，
  不是只在设计阶段看起来合理。
- `Manifest.Kind` 字段的消费逻辑（让 `Host.Boot` 真的按 `Kind` 做不同的启动流程）
  ——这是 process 级隔离落地的前提之一，但这次没有展开"`Boot` 看到 `Kind: "process"`
  该怎么找到对应的子进程命令、怎么处理连接失败"这些运行期细节，留给真正实现时一起做。
- 插件市场/签名机制（设计文档 M7 阶段提到的"插件脚手架 `loom plugin new`、签名"）
  ——这是比隔离机制本身更晚一步的生态问题，没有隔离机制本身就没有意义讨论市场形态。

## 5. 落地结果（事后记录，process 级协议代码已实现）

`plugins/pluginproc`（宿主侧）+ `plugins/pluginproc/sdk`（子进程侧）已实现，和第4节
"不做"里原来排除的"process 级隔离的具体代码实现"不同——用户明确要求动手写代码后，
这次补上了。**没有变**的是 wasm 这条线，仍然只有设计，原因不变（新依赖，无法验证
`go.sum`）。

**和第2节原方案的一处修正**：原方案说"复用 `stdioTransport` 的传输层代码（抽出来
给两边共用，或者直接拷贝一份改名——留给真正实现时决定）"。动手时核实
`stdioTransport` 的内部类型（`rpcMessage`/`rpcRequest`/`RPCError`）和这次协议需要
的消息形状不完全一致——MCP 需要支持服务器主动发请求给客户端（sampling/elicitation），
这次的协议是纯"宿主发请求、子进程应答"的单向调用，不需要那部分复杂度。选择**复制
再按需精简**，不是抽共用接口：抽共用会让两边都变复杂（要么给这边加不需要的字段，
要么给 MCP 那边的类型加能力开关），这和 `plugins/exec/bwrap`/`plugins/exec/seatbelt`
各自独立实现 `resolveSub` 而不互相 import 是同一个既有模式。

**宿主侧**（`plugins/pluginproc`）：
- `protocol.go`：`rpcRequest`/`rpcResponse`/`ToolSpec`/`setupResult`/
  `toolCallParams`/`toolCallResult` 几个纯数据类型，字段形状照抄设计文档第2节的
  方法集。
- `transport.go`：`childTransport`（启动子进程、按行收发 JSON-RPC、`ringBuffer`
  捕获 stderr），比 `stdioTransport` 简化——没有 `onRequest`/`setNotify`，因为这次
  协议不需要子进程主动发消息。
- `pack.go`：`Pack` 实现 `api.Plugin`，`Setup` 调 `manifest`/`setup` 两个方法拿到
  工具清单后给每个工具注册一个转发代理（`newProxyTool`，和
  `plugins/pack/mcptools.Pack.wrapTool` 把远程调用包成本地函数闭包是同一类手法）。
  为了让测试能换掉真实子进程，`Pack.t` 的类型是一个只含 `call`/`close` 的私有接口
  （`childProc`），不是具体的 `*childTransport`——和 `plugins/mcp` 的 `fakeTransport`
  模式一致，`pack_test.go` 全部测试都通过这个接口驱动，不需要真实子进程。

**子进程侧**（`plugins/pluginproc/sdk`）：`Serve(Plugin)` 一个函数跑主循环，插件
作者只需要填 `Manifest` 和 `[]*api.Tool`。故意**不** import `plugins/pluginproc`
——两边唯一的契约是协议本身（JSON 消息格式），不是共享 Go 类型；子进程甚至不必是
Go 程序，不能假设它能访问宿主内部包。协议类型在两个包里各自手写了一份（`rpcRequest`
等），这是"协议而不是共享类型"这个设计目标的必要代价，不是疏忽。

**范围内确认没有做的**（和第4节"不做"保持一致，没有在写代码时偷偷扩大范围）：
`Manifest.Kind` 仍然不被 `kernel/plugin.Host.Boot` 读取——`pluginproc.Pack` 是一个
独立的 `api.Plugin` 实现，用户在 `main.go` 里 `host.Register(&pluginproc.Pack{...})`
和 `host.Register(&mcptools.Pack{...})` 一样显式装配，不是"`Host.Boot` 看到某个
`Kind` 字段自动去找对应的插件"——这次没有改 `kernel/plugin` 一行代码。只覆盖 `tool`
这个 Slot，没有扩展到 `agent_def`。

**测试**：`pack_test.go`（`Pack` 的 `Setup`/`Teardown`/代理工具转发，用 `fakeProc`
驱动）、`ringbuffer_test.go`（纯数据结构）、`sdk/sdk_test.go`（`handle` 函数的协议
分发逻辑，覆盖 manifest/setup/tool.call 成功/工具级错误/未知工具/参数格式错误/
teardown/未知方法七种场景）。**没有写真实启动子进程的集成测试**——和
`plugins/mcp` 本身的既有模式一致（该包也没有 `transport_test.go`，`Client` 测试
全部通过 `fakeTransport` 驱动），这次延续同一个判断：子进程管理这部分代码本身
（`childTransport`/`startChild`）足够薄，通过接口替换验证上层逻辑的收益远大于
维护一个真实子进程集成测试的成本。

## 6. main.go 接入 + 可运行示例（事后记录）

用户要求接一个可以真正跑起来的示例后补上：`cmd/loom/main.go` 新增 `-plugin
name=command arg1 arg2` 标志（`run`/`resume` 都支持，格式和 `-mcp` 一致，可重复
传多次），`buildApp` 新增 `pluginProcs []pluginproc.Pack` 参数，在 `host.Boot()`
之前逐个 `host.Register`——和 `mcptools.Pack` 的装配方式完全一致，`kernel/
plugin.Host.Boot` 仍然不读 `Manifest.Kind`（第4节"不做"里的边界没有被突破）。

新增 `cmd/plugin-demo`：一个独立的 Go 二进制，用 `plugins/pluginproc/sdk` 实现
两个纯函数工具（数字符数、反转文本）——故意选不依赖任何外部资源的工具，让示例本身
不需要额外配置就能跑，读者关注的重点在"这是不是真的在另一个进程里跑"，不是"这个
工具本身做了什么"。核对了协议两侧（`plugins/pluginproc/protocol.go` 的
`rpcRequest`/`rpcResponse`/`ToolSpec`/`setupResult`/`toolCallParams`/
`toolCallResult` 和 `plugins/pluginproc/sdk/sdk.go` 里独立手写的同名类型）
逐个字段的 JSON tag，确认完全一致——这是两边故意不共用类型（第5节已说明）必须
付出的代价，手动核对这一步不能跳过，核对后确认没有不一致。

也验证了使用说明里"子进程崩溃不会让 loom 主进程跟着崩"这句话站得住：
`childTransport.call` 在子进程退出后走 `<-t.done` 分支干净返回错误，不会 panic
或挂住，`usage()` 新增的说明文字是基于读代码确认过的事实，不是没验证的断言。

**全项目 113 个 `.go` 文件括号平衡、无导入循环**（已用项目自带工具确认）。**仍然
没有真的跑过 `go build`/`go test`**——这次新增的协议代码完全基于标准库（无新依赖），
理论上没有 Postgres/wasm 那样的 `go.sum` 验证障碍，但约束本身没有变：这个会话环境
从始至终都没有 Go 工具链，所有静态审查都不能替代真实编译/测试结果。
