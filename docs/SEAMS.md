#  Seam 文档：接口定义者 / 实现者 / 消费者

> 对应设计文档第 13.3 节"Seam 三件套"吸收点：接口定义者（Service Definition）、实现者（Provider）、
> 使用者（Consumer）三个角色分开，而不只是"注册了一个实现"。本文档盘点 **当前代码里实际存在的每一个
> Seam**，而不是设计阶段规划的理想状态——两者有意保留的差距在每一节里诚实标出，不回避。

## 0. 怎么读这份文档

每个 Seam 一张卡片：

- **接口**：类型/方法签名，定义在哪个文件。
- **定义者**：谁拥有这个接口的定义权（永远是 `kernel/api`，这是规则，不是选择——内核不 import
  任何 `plugins/`，接口必须由内核单方面定义）。
- **实现者**：当前代码里谁实现了它。
- **消费者**：当前代码里谁调用/依赖它。
- **装配方式**：这是本文档区别于设计文档第 3.2 节 Slot 表的地方——同一个接口可能通过三种不同
  方式从实现者传到消费者手上，必须分开说：
  - **动态 Slot 注册**（`Context.Provide` / `Host.Slots.Get`）：插件在 `Setup` 时注册，消费者运行期按名字查。这是唯一"真正插件化"的装配方式，换实现不用改调用方代码。
  - **构造期直接注入**（字段/构造函数参数）：`main.go` 在启动时 `new` 出具体实现，塞进消费者的字段。换实现要改 `main.go`，但调用方（比如 `kernel/session.Agent`）完全不知道具体类型，只认接口——这仍然满足"内核不 import 插件"的规则，只是losing 了"运行期可插拔"这一层。
  - **未装配**：接口存在、也许甚至有实现，但当前代码里没有任何东西把两者接起来。

- **现状评级**：✅ 完整Seam（三方分离且动态装配） / 🟡 部分Seam（三方分离但手工装配，换实现要改main.go）/ 🔴 仅声明（接口存在，没有实际的插拔关系）。

---

## 1. 动态 Slot 注册的两个 Seam（✅ 完整）

这是目前代码里唯一真正做到"实现者在 Setup 时注册、消费者在运行期按名字查"的两类接口。

### 1.1 `tool`

| | |
|---|---|
| 接口 | `api.Tool`（`kernel/api/types.go`），本身不是接口而是数据结构，但其 `Fn` 字段的签名`func(ctx, args) (string, error)` 是真正的契约 |
| 定义者 | `kernel/api` |
| 实现者 | `plugins/pack/general`、`plugins/pack/files`、`plugins/pack/research`、`plugins/pack/code`、`plugins/pack/mcptools` —— 各自在 `Setup` 里构造若干 `*api.Tool` |
| 消费者 | `plugins/orchestrate/loop/app.go`（`buildAgent`，按 `AgentDef.Tools` 里的名字逐个 `Host.Slots.Get(api.SlotTool, name)`） |
| 装配方式 | **动态 Slot 注册**。`ctx.Provide(api.SlotTool, t.Name, t)` |
| 评级 | ✅ |
| 备注 | `DefaultAction`/`Declared` 字段（见 `types.go` 注释）是这个 Seam 里权限判定的关键——工具"自己声明"默认策略，而不是消费者一侧统一写死。这对应 agentflow 的教训（分析项目却被跑起来，见摘要1）。新增一个工具包完全不需要改 `kernel/`，只要在自己的 `Setup` 里 `Provide` 就行，这是目前插件化程度最高的一个 Seam。 |

### 1.2 `agent_def`

| | |
|---|---|
| 接口 | `api.AgentDef`（数据结构，不是行为接口） |
| 定义者 | `kernel/api` |
| 实现者 | 同上五个场景包，各自在 `Setup` 里 `Provide` 一个或多个 `AgentDef`（如 `general`、`researcher`、`coder`、`coder_reviewed`） |
| 消费者 | `loop/app.go` 的 `buildAgent`（按名字 `Host.Slots.Get(api.SlotAgentDef, agentName)`，再据此解析 `Tools` 字段里列的工具名） |
| 装配方式 | **动态 Slot 注册** |
| 评级 | ✅ |
| 备注 | 新场景包要让自己的 Agent 可被 `-agent` 参数选中，只需要 `Provide` 一个 `AgentDef`，不用改 `main.go` 的 switch/case。 |

---

## 2. 构造期直接注入的 Seam（🟡 部分）

接口定义和实现分离做到了（消费者只认接口类型，不 import 具体插件包），但"谁在用哪个实现"是
`main.go` 在启动时硬编码决定的，不经过 Slot 注册表。换一个实现（比如把 sqlite 换成别的存储）
要改 `main.go` 里的构造代码，不是加一个新插件就自动生效。

### 2.1 `Executor`

| | |
|---|---|
| 接口 | `api.Executor`：`Run(ctx, dir, cmd, args) (stdout, stderr string, err error)` + `Isolated() bool` |
| 定义者 | `kernel/api` |
| 实现者 | `plugins/exec/local`、`plugins/exec/docker`（含 podman）、`plugins/exec/bwrap`、`plugins/exec/seatbelt` —— 四个互不 import 的叶子插件，各自满足接口 |
| 消费者 | `plugins/pack/code`（`run_command` 工具的 `Fn` 直接调 `p.Exec.Run`） |
| 装配方式 | **构造期直接注入**。`main.go` 的 `buildExecutor` 按 `-sandbox` 参数 `switch` 出具体类型，赋给 `code.Pack{Exec: ...}` |
| 评级 | 🟡 |
| 备注 | 四个实现互相之间没有耦合（各自实现自己的 `resolveSub` 路径校验，而不是共享一个基类），这点在摘要2第九节明确提到是有意的设计——叶子插件之间不应该互相 import。但"选哪个"这件事发生在 `main.go` 的 `switch`，不是插件自己注册"我能处理 sandbox=bwrap"。如果要让这个 Seam 升级成 ✅，需要让每个 exec 插件在 `Setup` 时 `Provide(api.SlotExecutor, "bwrap", impl)`，`main.go` 只按名字 `Get`。目前没有这么做：`SlotExecutor` 常量在 `kernel/api/plugin.go` 里声明了，但代码里没有任何地方真正拿它调用 `Provide`/`Get`（已用 `ripgrep` 核实）。 |

### 2.2 `FactStore` / `Searcher` / `Fetcher` / `Asker`

| | |
|---|---|
| 接口 | `api.FactStore`（Put/Get/List）、`api.Searcher`（Search）、`api.Fetcher`（Fetch）、`api.Asker`（Ask） |
| 定义者 | `kernel/api` |
| 实现者 | `plugins/facts`（FactStore，包着 sqlite.Store）、`plugins/web`（Searcher 的 searxng/brave/tavily 三种 + Fetcher，带 SSRF 防护）、`plugins/approval`（Asker） |
| 消费者 | `plugins/pack/research`（四个工具的 `Fn` 直接调 `p.Facts`/`p.Searcher`/`p.Fetcher`），`plugins/pack/general`（`ask_user` 工具调 `p.Asker`，`research` 包复用这一个 Asker 而不是自己再声明一份，见摘要1 bug修复记录） |
| 装配方式 | **构造期直接注入**。`main.go` 里 `new` 出 `facts.Store{}`、`web.NewSearcher(...)`、`web.Fetcher{}`、`approval.Asker{}`，直接赋给 `research.Pack{Searcher: ..., Fetcher: ..., Facts: ...}` 和 `general.Pack{Asker: ...}` 的字段 |
| 评级 | 🟡 |
| 备注 | `research/pack.go` 的注释里直接写明了这个选择（"具体的 Searcher/Fetcher/Facts/Asker 实现，通过构造 Pack 时传入，而不是运行时从 domain.Env 取"）——这不是疏漏，是显式决定不用 `api.Env` 结构体。`api.Env` 类型本身在 `kernel/api/types.go` 里定义了，但全代码库没有任何地方真正构造一个 `api.Env{}` 实例（已用 `ripgrep` 核实）。换句话说：**`Env` 目前是一个没有被使用的设计——接口契约本身（`Searcher`/`Fetcher`/`Facts`/`Asker` 四个类型）是活的 Seam，但"打包成一个 Env 结构体下发"这一层没有落地**，实际装配是四个独立字段。 |

### 2.3 `Approver`

| | |
|---|---|
| 接口 | `api.Approver`：`Request(ctx, job, agent, tool, args, reason) (approved bool, note string, err error)`，阻塞直到有结果 |
| 定义者 | `kernel/api` |
| 实现者 | `plugins/approval`（真正阻塞等待的实现，`Request`/`Resolve`/`Pending` 三个方法） |
| 消费者 | `kernel/session.Agent.execTool`（`a.Gate.Decide` 判定为 `Confirm` 时调 `a.Approver.Request`；`a.Approver == nil` 时直接拒绝并说明原因，不是静默放行——见 `loop.go` 注释） |
| 装配方式 | **构造期直接注入**。`main.go` 构造 `approval.Approver{}` 实例，赋给每个 `session.Agent{Approver: ...}` |
| 评级 | 🟡 |
| 备注 | `kernel/session` 完全不 import `plugins/approval`，只认 `api.Approver` 接口——这点严格遵守了"内核不认识具体插件"的规则。唯一缺的是动态 Slot 注册这一层；如果以后要支持"CLI 阻塞等待"和"Web 推送通知"两种审批 UI 可切换，需要补一个 `SlotApprover` 常量 + `Provide`/`Get`（目前 `kernel/api/plugin.go` 的 Slot 常量列表里没有 `Approver` 这一项，是本文档盘点中发现的一个空白,与上面"仅声明未使用"的几个常量性质不同——这个是**连常量都没声明**）。 |

### 2.4 `model.provider` / `model.router` / `model.keypool` / `store.*`

| | |
|---|---|
| 接口 | `llm.Provider`（Chat/ChatStream，复用的旧接口名，不在 `kernel/api` 里）、`router.Router`（`Do(ctx, RouteReq) (*Response, error)`）、keypool 的 Acquire/Report/Status、`sqlite.Store` 的 Jobs/Usage/Facts/Events/Decisions/PolicyState 各表方法 |
| 定义者 | 严格说：**不是 `kernel/api`**——这四类目前的"接口"定义在各自的插件包内部（`plugins/llm/router`、`plugins/store/sqlite` 等），不是内核契约 |
| 实现者 | `plugins/model/openai`（Provider）、`plugins/llm/router`+`bandit`（Router）、`plugins/llm/keypool`（KeyPool）、`plugins/store/sqlite`（Store） |
| 消费者 | `main.go` 自己（组装 Router/Store 后，把它们的方法通过更上层的闸口间接传给 `kernel/session`——比如 `Agent.Call` 字段是一个裸函数类型 `ModelCaller`，不是 `api.Provider` 接口） |
| 装配方式 | **构造期直接注入，且装配发生在 `kernel/api` 契约之外** |
| 评级 | 🔴（不是"部分"，是"目前根本不构成 Seam"——下面解释为什么） |
| 备注 | 这是本次盘点里最值得注意的一处落差。设计文档第 3.2 节的 Slot 表把 `model.provider`/`model.router`/`model.keypool`/`store.*` 列为四个独立 Slot，隐含的意思是"内核认识这四类能力的抽象接口"。但实际代码里，`kernel/session.Agent` 依赖的不是 `api.Provider` 这样的内核接口，而是一个裸函数类型 `ModelCaller func(ctx, api.Request) (*api.Response, error)`（`kernel/session/loop.go` 第21行）——内核只认"一个能把 Request 换成 Response 的函数"，不关心这个函数背后是 Router、KeyPool、还是直接调 Provider。这个设计本身没问题（函数类型比接口更轻量，一样满足"内核不认识具体实现"），但意味着 `SlotModelProvider`/`SlotModelRouter`/`SlotKeyPool`/`SlotStore` 这四个常量在 `kernel/api/plugin.go` 里声明了，却没有对应的接口类型、也没有任何 `Provide`/`Get` 调用——它们目前是**纯粹的死代码**（已用 `ripgrep` 核实整个代码库没有引用）。诚实的结论：这四个 Slot 目前只是"设计阶段的占位符"，还没有真正的 Seam。要激活它们，需要先在 `kernel/api` 里补上对应的接口类型（比如 `type Provider interface { Chat(...)(...) }`），`kernel/session.Agent.Call` 的类型从裸函数换成这个接口，才能谈得上"定义者/实现者/消费者分离"。 |

---

## 3. 存在但未装配的 Seam（🔴 仅声明）

### 3.1 Hook 总线

| | |
|---|---|
| 接口 | `api.HookFunc func(ctx, *HookCtx) error`，九个生命周期事件（`session.start` 到 `session.end`，`kernel/api/plugin.go`） |
| 定义者 | `kernel/api` |
| 实现者 | **无**。全代码库没有任何插件调用 `ctx.Hook(...)` 注册处理函数（已用 `ripgrep` 核实） |
| 消费者 | `kernel/session.Agent` 在关键节点忠实地 `Emit`：`model.before`/`model.after`/`tool.before`/`tool.after`/`step.after`/`steer.received`（`loop.go` 第74、81、93、100、158、206、225行） |
| 装配方式 | 总线本身（`kernel/hook.Bus`）完整实现了，`Agent` 也忠实地在每个节点发事件——**但没有订阅者**，所以目前 `Emit` 调用等价于空操作 |
| 评级 | 🔴 |
| 备注 | 这是本次盘点发现的最大落差，比"Slot 常量声明了没用上"更严重：设计文档第 3.3 节原本设想 budget/trace/approval 这三类横切逻辑应该迁成 Hook 插件（"现在写死在 `agent.RunWith` 里的逻辑迁到 Hook 插件"表格），但实际实现走了另一条路——budget 检查写在 `router.Router.Do` 内部（直接调用，不是 `model.before` Hook）、trace 是 `kernel/trace` 包用显式的 `trace.Start`/`span.End` 调用打点（不是 Hook）、approval 是 `Agent.Approver` 字段直接调用（不是 `tool.before` Hook 拦截）。换句话说：**Hook 总线是一个完整造好但从未真正启用的旁路**，当前所有横切关注点都是通过"直接依赖接口字段"实现的，不是通过事件总线解耦的。这不是 bug（忠实 Emit 不会导致功能缺失，只是空转），但如果以后真的要靠插件在 Hook 里插入新的横切逻辑（比如新增一种审计日志、或者第三方插件想在 `tool.before` 插入自己的检查），目前这条路径虽然"接口上通"，实践上从没被验证过能正常工作——没有任何测试覆盖"注册一个 Hook 并验证它被调用"。 |

### 3.2 `policy`（权限策略的插件化点）

| | |
|---|---|
| 接口 | `api.PolicyFunc func(tool string, args json.RawMessage) (Action, string)` |
| 定义者 | `kernel/api` |
| 实现者 | `kernel/perm.Gate` 内部自己实现策略判定逻辑（结合 `Tool.DefaultAction`/`Declared` 和 Plan Mode），不是作为外部插件提供的 `PolicyFunc` |
| 消费者 | `kernel/session.Agent`（`a.Gate.Decide`） |
| 装配方式 | **未装配为插件点**。`PolicyFunc` 类型存在，但没有任何插件通过它注入自定义策略；`Gate` 是内核自带的固定实现 |
| 评级 | 🔴 |
| 备注 | 设计文档里 `policy` 被列为一个 Slot（"只能收紧"），意图是允许场景包提供额外的收紧规则。当前 `perm.Gate` 的判定逻辑是内核内置的（读 `Tool.DefaultAction` + Plan Mode 开关），没有开放"插件可以注册额外 PolicyFunc 进一步收紧"的扩展点。这与"工具所属的包先判定默认策略"（通过 `Tool.DefaultAction` 字段，属于 1.1 节已经做到的部分）是两件事——`DefaultAction` 是工具自己声明初始策略，`policy` Slot 原本设想的是"运行时任意插件都能追加收紧规则"，这一层没做。 |

---

## 4. 小结表

| Seam | 定义者 | 装配方式 | 评级 |
|---|---|---|---|
| `tool` | kernel/api | 动态 Slot | ✅ |
| `agent_def` | kernel/api | 动态 Slot | ✅ |
| `Executor` | kernel/api | 构造期注入 | 🟡 |
| `FactStore`/`Searcher`/`Fetcher`/`Asker` | kernel/api | 构造期注入（未走 `Env`） | 🟡 |
| `Approver` | kernel/api | 构造期注入（无 Slot 常量） | 🟡 |
| `model.provider`/`router`/`keypool`、`store.*` | 插件内部，非 kernel/api | 构造期注入，脱离 Slot 常量 | 🔴 |
| Hook 总线 | kernel/api | 总线已建，零订阅者 | 🔴 |
| `policy` | kernel/api | 未开放插件扩展 | 🔴 |

**诚实的全局结论**：目前只有"工具"和"Agent 定义"两类真正做到了设计文档设想的"插件在 Setup
时注册、内核/消费者运行期动态发现"。其余所有能力（执行器、存储、模型路由、审批、搜索/抓取/
黑板）都通过 `kernel/api` 定义的接口类型实现了"内核不认识具体实现"这一半的解耦，但"动态可插拔"
的另一半——不改 `main.go` 就能换实现、新增实现——没有做到。Hook 总线和 `policy` Slot 则是
"连手工装配都没有"，是纯粹的设计遗留。

这不代表架构失败：对一个目前仍是单二进制、个人 profile 为主的项目，构造期直接注入是合理的
成本控制（动态注册表要解决版本兼容、依赖顺序、运行期失败处理等一整套问题，在只有一个 `main.go`
入口、插件都是 inprocess 编译进二进制的阶段，收益有限）。这份文档的目的是让下一个要"把某个 🟡
或 🔴 升级成 ✅"的人，清楚看到现状和落差在哪，而不是以为设计文档描述的就是已经实现的样子。

## 5. 如果要把一个 🟡 升级成 ✅，大致要做什么

以 `Executor` 为例（最接近可以升级的一个，因为已经有四个互不耦合的实现）：

1. `kernel/api/plugin.go` 不需要改——`SlotExecutor` 常量已经存在。
2. 四个 `plugins/exec/*` 包各自在 `Setup` 里 `ctx.Provide(api.SlotExecutor, "docker", impl)`
   （name 用 sandbox 模式名，和现在 `-sandbox` 参数的取值保持一致）。
3. `main.go` 的 `buildExecutor` 从"按 switch 构造具体类型"改成"按名字 `Host.Slots.Get`"。
4. 没有被选中的 sandbox 实现仍然会被编译进二进制（inprocess 插件的固有限制——真正的按需加载
   要等 process/wasm 隔离落地，这是 `TODO.md` 里本来就标注为未完成的阶段四项）。

`model.provider`/`router`/`keypool`/`store.*` 这组要先走第 2.4 节末尾说的前置步骤（先在
`kernel/api` 补接口类型），工作量明显更大，不是简单加几行 `Provide`/`Get` 能解决的。


## Current implementation correction — Hook adoption (2026-12-26)

The original §3.1 / summary table above is stale with respect to the current integration branch. It states that no plugin subscribes to Hook events and that the bus has zero subscribers. Current code has one real, optional consumer: `plugins/selfheal.Plugin.Setup` registers handlers for `step.after` and `anomaly.detected`; `cmd/loom/main.go` registers this plugin only when `-selfheal` is enabled. `plugins/selfheal/plugin_test.go` exercises the actual `hook.Bus.Emit(step.after)` path and verifies detection can inject a Steer message into the session Inbox. The default remains disabled, so existing behavior is not changed unless explicitly enabled.

Scope must not be overstated. The `step.after` subscription is routed through `Bus.On/Emit`, but the plugin's current `anomaly.detected` dispatch calls its own handler directly rather than re-emitting through the shared bus. Thus the second registered handler is not yet a general broadcast extension point for other subscribers. Budget checks, model routing, tracing, and approval also remain on their existing direct call/injection paths; this does not make Hook the universal cross-cutting mechanism. No evidence justifies migrating those paths to Hooks merely for architectural uniformity.

Updated assessment: Hook is no longer an unused/zero-subscriber design remnant; it is a narrowly adopted, opt-in extension point with an end-to-end tested consumer. Keep its present scope unless a concrete additional subscriber or cross-cutting requirement demonstrates a need to expand it. The rest of this document's Seam inventory should be revalidated against the current code before its ratings are treated as current architecture facts.


## Plugin Host lifecycle review — confirmed gap (2026-12-26)

Current integration-branch code review confirms a lifecycle gap beyond the earlier Seam inventory:

- `kernel/plugin.Host.Boot` invokes `Setup` in registration order, marks a name in `started` only after success, but does not use that map for cleanup. On the first Setup error it returns immediately; already-started plugins are not rolled back.
- `kernel/plugin.Host.Shutdown` iterates every registered plugin in reverse registration order, not only successfully started plugins. It stops at the first Teardown error, so later cleanup handlers are skipped.
- The main runtime path calls `host.Boot()` but has no corresponding `host.Shutdown()` call/defer. This matters for process plugins: `plugins/pluginproc.Pack.Teardown` sends the teardown RPC and closes/kills its child transport. Without Host.Shutdown, normal application return does not run that plugin cleanup path.
- `Host.Boot` has no dependency sorting/validation; `Manifest.Requires` is documented as informational and caller registration order is the contract. This is an explicit current simplification, not automatically a defect while all dependencies are assembled in one binary.
- There are no dedicated `kernel/plugin` Host lifecycle tests or `kernel/slot` Registry tests in the current tree. Plugin-specific tests cover process Pack teardown, but not that the Host reliably invokes it.

Decision: classify lifecycle cleanup as **Fix** before expanding process-plugin use; classify dependency ordering as **Defer** unless independently loaded plugins or real ordering failures become a requirement. The cleanup fix should track only successfully started plugins, roll them back in reverse order on Boot failure, attempt all Teardown calls during Shutdown while aggregating errors, make Shutdown idempotent, and be invoked from the main runtime path after successful Boot. Add focused Host tests for partial Boot failure, reverse cleanup, cleanup-error continuation, idempotence, and normal shutdown invocation. Do not introduce a dependency graph/topological loader solely to make the plugin architecture look more dynamic.

This is a code-backed architecture finding, not yet a code change. PR #126 remains the implementation target; this document records the review decision and acceptance criteria only.


## Plugin Host lifecycle fix — exact-head validation (2026-12-26)

The lifecycle finding above has been fixed on PR #126 and validated on the exact implementation head:

- Code head: `c01d1c8d9775c0b7ffc167d7c75beccf12a47e99`.
- `Host.Boot` is single-use. If a plugin's `Setup` fails, Host attempts `Teardown` on that partially initialized plugin, then rolls back previously started plugins in reverse order. Cleanup failures are joined with the original setup error.
- `Host.Shutdown` only tears down successfully started plugins, in reverse order; it attempts every teardown, aggregates errors, and is idempotent. Boot after shutdown is rejected.
- `buildApp` returns a cleanup function that shuts down Host and reports shutdown errors; the `run`, `resume`, and `worker` callers defer that function so the Host remains alive for the returned App's lifetime.
- Focused tests cover partial Boot rollback, reverse order, idempotence, continuing after teardown errors, repeated Boot, and Boot after Shutdown.
- Exact-head GitHub Actions: Standard CI run `51826576665` passed; Host Runtime run `51826576705` passed; PR Standard CI run `51826580903` passed; PR Host Runtime run `51826580819` passed.

Assessment: **Fix completed and validated**. The previously recorded acceptance criteria are satisfied for the current in-process Host lifecycle. This does not establish dependency ordering, process-plugin crash recovery, or general dynamic plugin loading; those remain outside this fix. Dependency topological loading remains **Defer** absent a concrete requirement. PR #126 remains Draft/Open and unmerged; no main-branch change was made.


## Plugin Host caller-lifetime correction — follow-up review (2026-12-26)

A follow-up inspection of the actual `buildApp` call graph found an integration issue that Host unit tests alone could not detect: placing `defer host.Shutdown()` inside `buildApp` shut the Host down as soon as `buildApp` returned, even though the returned `loop.App` still depended on the Host's Slots and process-plugin transports.

Correction on PR #126: remove the function-local Host shutdown defer and include `host.Shutdown()` in the cleanup function returned by `buildApp`. The `run`, `resume`, and `worker` callers already defer that returned cleanup function, so plugin resources now remain active for the App's full lifetime and are shut down before LinUCB persistence and SQLite closure. Shutdown errors are reported while the remaining cleanup continues.

Implementation commit: `76f908814d7edb680bb513252b173bb70fabfc0d`. Exact-head validation is now complete:

- Push Standard CI: `51872777025` — passed.
- Push Host Runtime: `51872776993` — passed.
- PR Standard CI: `51872809452` — passed.
- PR Host Runtime: `51872809447` — passed. Both real runtime jobs passed: Linux Bubblewrap isolation/cancellation and macOS Seatbelt isolation/cancellation.
- The PR-triggered macOS Seatbelt job `160400800809` completed successfully; Linux Bubblewrap job `160400803797` also completed successfully.
- The documentation branch's PR CI for the preceding record update (`943062dde2fea2056514acee8b5da9f9673a18a8`) passed as run `51872799538`.

Assessment: **caller-lifetime correction validated on the exact implementation head**. The Host remains alive while the returned App uses its Slots and process-plugin transports, and cleanup is attached to the App's caller-owned lifetime. This closes the identified lifecycle integration gap for the exercised run/resume/worker call paths; it does not claim process-plugin crash recovery or dynamic dependency loading. PR #126 remains Draft/Open and unmerged; no main-branch change was made.


## Runtime cleanup on fatal exits — follow-up finding (2026-12-26)

A further caller-path inspection found that the returned buildApp cleanup function was correctly deferred on normal returns, but the command handlers call the process-level fatal helper on several post-construction errors. fatal calls os.Exit(1), which bypasses all deferred functions in the process. Consequently, failures after buildApp could skip Plugin Host teardown, LinUCB persistence, and the App-owned SQLite close even though a defer closeFn() / defer closeApp() was present.

The integration branch now invokes the relevant cleanup function synchronously immediately before each post-buildApp fatal exit in cmdRun, cmdResume, and cmdWorker. Pre-construction validation failures remain unchanged because no App-owned resources exist yet. Normal-return cleanup remains deferred.

Implementation commits: initial error-path correction 0bbb2c312ba04a709d9117f94799d61d7088549c; consolidated Worker cleanup e35cfdd3bf4ee570f6a0448a14de3c3144c7e03f; formatting-only corrections db84dd61b4ff6df93242ce74dfb3a1199a5dea79 and bcf6c3550da9ea6614f105827c48704c425b9234. The first exact-head CI exposed a gofmt-only failure in cmd/loom/main.go; the formatting was corrected without behavioral changes. The Worker cleanup closes its submission listener, cancels its signal context, closes the queue-store connection, and then runs App/Plugin Host cleanup before fatal exits; normal return uses the same cleanup closure. Exact-head Standard CI and Host Runtime validation for bcf6c3550da9ea6614f105827c48704c425b9234 subsequently passed; see the exact-head validation section below. This is a narrow error-path lifecycle correction; it does not change the Host's single-use semantics or add a new lifecycle abstraction.


## Runtime cleanup on fatal exits — exact-head validation (2026-12-26)

The narrow fatal-exit cleanup correction on PR #126 is validated at exact code head `bcf6c3550da9ea6614f105827c48704c425b9234`:

- Push Standard CI run `51884715261` — passed.
- Push Host Runtime run `51884715211` — passed.
- PR Standard CI run `51884719455` — passed.
- PR Host Runtime run `51884719435` — passed.
- The documentation update on #112 at `fb470c278619f05f18d67cb74a649c31658b16c6` passed Documentation CI `51884729075` and PR CI `51884735867`.

A follow-up source inspection of `cmdWorker` confirms that the queue store is opened immediately before `buildApp`, and the shared cleanup closure is installed immediately after `buildApp` returns. Every explicit fatal path after that closure is created invokes it synchronously; normal return uses the defer. There is no intervening Worker-specific fatal branch between queue-store open and closure creation. If `buildApp` itself exits fatally before returning, the process exits and the OS closes process-owned file descriptors; Host Boot failure performs its own rollback. After successful Host Boot, `buildApp` has no further fatal exit before returning the App and cleanup function.

Assessment: **fatal-exit cleanup correction validated** for the exercised run/resume/worker call paths. The Worker listener, signal context, queue-store handle, Plugin Host, LinUCB persistence, and App SQLite handle are covered by the shared cleanup path after App construction. This does not claim graceful cleanup on uncatchable termination (for example SIGKILL), nor exactly-once external side-effect handling. No additional code change was warranted by the Worker boundary inspection. PR #126 and #112 remain Draft/Open and unmerged; main is unchanged.


## Plugin Host registration lifecycle follow-up (2026-12-26)

A further source review found that `Host.Register` appended plugins unconditionally, even after `Boot` had completed or `Shutdown` had begun. Such a plugin would never receive `Setup` and would not be included in the Host's started-plugin cleanup set, despite appearing to have been registered successfully.

The narrow correction on PR #126 now rejects late registration with a fail-fast panic, preserving the existing no-error-return registration API while making its documented precondition enforceable. Regression tests cover registration after successful Boot and after Shutdown. The guard is synchronized by the Host mutex, so it is ordered against concurrent Boot/Shutdown transitions.

The current application assembly registers MCP, process plugins, and optional SelfHeal before calling Boot; this change does not alter that path. `Manifest.Requires` remains informational and caller registration order remains the contract. Dependency validation/topological sorting is deferred until a concrete dynamic plugin loader or dependency-order requirement exists.

Process plugin review: `pluginproc.Pack.Setup` closes its transport on setup/manifest/registration failure; Host then invokes Teardown for the failing plugin as part of rollback. Teardown's RPC against the already-closed transport returns immediately and the transport close path is best-effort/idempotent in practice. No additional process-plugin code change is justified by the current contract; a dedicated explicit Pack teardown-after-partial-setup test remains a useful adjacent test candidate, not a demonstrated runtime defect.

Code change commits: `b4debcbe047a51f250d5f4b5e35bc4629e27b989` (Host guard), `318e3a5654cdd91c710ffcbbfd0585bbabaaf20c` (regression tests). Exact-head validation is complete for code head `318e3a5654cdd91c710ffcbbfd0585bbabaaf20c`:

- Push Standard CI `51887164422` — passed.
- Push Host Runtime `51887164398` — passed.
- PR Standard CI `51887166604` — passed.
- PR Host Runtime `51887166576` — passed.
- Documentation CI for this record `51887179566` — passed; PR documentation CI `51887184327` — passed.

Assessment: **late-registration guard validated**. Host registration is now restricted to the pre-Boot assembly phase, with regression coverage for both post-Boot and post-Shutdown calls. This does not add runtime plugin hot-loading or dependency sorting. PR #126 and #112 remain Draft/Open and unmerged; main is unchanged.
