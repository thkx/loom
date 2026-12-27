# Loom 待办清单

Loom 是对 [agentflow](kg://entity:02f1833e5435)（`github.com/thkx/agentflow`）做微内核化重构后的产物
（`github.com/thkx/loom`）。本清单分两类：**迁移清单**（agentflow 有、Loom 还没搬过来，或搬过来但不完整）
和**架构待办**（Loom 自己的设计文档《Loom_架构重设计.md》规划过、但实现阶段完全没碰的方向）。

这份清单只罗列"要做什么"；**执行顺序、验收标准、每一项具体怎么做**见 [PLAN.md](PLAN.md)。

## 当前有效状态（2026-12-27）

本节是本清单唯一的当前状态摘要；下方带日期的验收记录和历史条目用于保留证据，不应再当作“当前未完成工作”重复执行。核心 Runtime、Session Event、DAG Resume、Artifact、动态委派、Workspace UI 和跨平台沙箱路径已经实现；真实 Provider 已在独立临时 workspace 中完成一次 Parent/Child、`read_file`、Artifact、SQLite 持久化和 Resume 验收。

当前开放项只有：

- **安全闭环**：Artifact 生命周期的并发写入和真实文件系统故障注入；受控本地审批写入与外部副作用强杀/恢复已验收；仍需针对生产外部系统定义专门的 reconcile 场景。
- **事实闭环**：RAW-RAG 的人工标注 corpus 与真实检索质量基线；Observability 中决策、计划修订、恢复和 parent/child 关联的完整展示。
- **产品化**：team profile、process/WASM 插件隔离和部署运维完善。

真实 Provider 验收、验证边界和未宣称完成的能力见 [docs/CURRENT_STATUS_AUDIT.md](docs/CURRENT_STATUS_AUDIT.md)。执行顺序见 [PLAN.md](PLAN.md)。

> 清理规则：本文件后面的历史段落保留“为什么做过这些判断”的记录，但其中旧的“尚未真实运行”、“没有工具链”等状态以本节和当前审计为准；新工作完成后只更新本节，不在文末继续堆叠重复状态。

**2026-12 更新**：用户本地跑了一次完整 `go build` + `go test ./...`，这是迄今覆盖面
最广的一次真实验证。`go build` 发现一处真实编译错误（`loop.JobStore` 缺 `SaveStep`，
已修复，见本文件"team profile"条目和 [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md)
第2.1节）。`go test` 跑出四个真实失败，已全部修复：
1. `kernel/session` 的 `execTool` 把"给模型看的文本"和"记日志用的 result"混用，
   违反了 resume/replay 依赖的"result 为空表示没真正执行过"契约（真实 bug，影响
   replay 正确性，不只是测试断言）；
2. `plugins/exec/seatbelt` 的三处失败——一处测试断言本身写错、一处 `Profile` 真实
   漏了对 `home` 路径的符号链接解析（安全相关缺陷）、一处测试计算期望值的顺序和
   `Profile` 内部不一致；
3. `plugins/llm/router` 的 `callModel` 单 key 场景重试逻辑和冷却期机制互相打架，
   导致"重试3次"的设计意图在只有一个 key 时完全失效（真实 bug）。
详见 [README.md](README.md) 对应章节的完整说明。除此之外，大量此前"只静态审查过"
的包（`kernel/coord`/`kernel/eventlog`/`kernel/perm`/`plugins/approval`/
`exec/bwrap`/`exec/docker`/`llm/bandit`/`mcp`/`orchestrate/dag`/`intent`/`loop`/
`pluginproc`/`pluginproc/sdk`/`refine`/`selfheal`/`store/sqlite`）这次全部确认
`go test` 通过。

---

## 一、迁移清单（agentflow → Loom）

### 1.1 功能广度（当前是有意简化，不是 bug）

- [x] **MCP 新版无状态协商**（`server/discover` 协议握手）——已完成，`negotiate` 先试旧版
      `initialize`，服务器回"方法不存在"才改试新版
- [x] **MCP sampling/elicit**（服务器反向向客户端提问/采样）——已完成，stdio 和 HTTP 传输
      都支持服务器主动发请求；接到了 `approval.Asker`（elicitation）和 `router.Router.Do`
      （sampling）上
- [x] **MCP 订阅通知**（Watch：工具列表变化主动推送）——已完成 tools 的 `list_changed`；
      resources/prompts 没做（`mcptools` 包目前只暴露工具）
- [x] **搜索后端扩展**：Brave/Tavily 已接入（`plugins/web/search.go`），和 SearXNG 用同一个
      Searcher 接口切换

### 1.2 健壮性/精度改进

- [x] **Plan Mode 对所有工具一刀切 Deny，而不是按能力分类**（用户指出的架构问题）——
      已完成，见 [docs/PLAN_MODE.md](docs/PLAN_MODE.md)。原来 `Gate.Decide` 在
      Plan Mode 下不管工具是什么直接 Deny，连 `read_file`/`web_search` 这类真正只读
      的工具也被挡住。新增 `api.Tool.ReadOnly` 字段（和 `DefaultAction` 独立——核对
      发现 `put_fact` 声明 `DefaultAction: Allow` 但确实会写共享状态，复用
      `DefaultAction` 当只读判断会让它在 Plan Mode 下被错误放行），`Gate` 新增
      `RegisterReadOnly`，`Decide` 改成"声明了 ReadOnly 才跳过 Plan Mode 的 Deny"。
      逐个核对全部 `DefaultAction: Allow` 工具，八个真正只读的补了
      `ReadOnly: true`，`put_fact` 保持默认 false。新增/更新了
      `kernel/perm/gate_test.go`（替换了一条断言旧行为的测试）、
      `plugins/orchestrate/loop/app_planmode_test.go`（端到端验证 buildAgent 的装配）。
- [x] **`SaveStep` 错误被忽略导致内存/持久化状态不一致**（用户报告发现的真实缺陷）——
      已完成：`dag.Executor.save` 原来直接丢弃 `SaveStep` 的返回值，一个步骤的 agent
      跑成功、`SetDone` 标记内存成功后，如果紧接着的 `SaveStep` 写入失败，这个失败会
      被悄悄吞掉——内存继续认为成功，任务可能最终整体成功，但数据库里这一步还是旧状态，
      resume 时用这份过期数据重建 DAG 会和内存里真实发生的事完全对不上。修复：`save`
      现在返回错误，`runOne` 在成功路径的保存失败时把这一步在内存里也降级成 `Failed`
      （让 `Executor.Run` 的 `d.Failed()` 检查能捕到它，使整个任务停下来），并尝试把
      失败原因也落库一次。新增 `Executor.OnSaveError` 回调（`main.go` 默认打到
      stderr），新增 `save_error_test.go` 覆盖降级/回调触发/二次落库尝试/健康路径
      不变四种场景。
- [x] **意图分类器的模型兜底容错**——已完成：瞬时错误重试一次，解析模型输出容忍标点和
      多余文字（不要求严格只回答一个词），两层都失败退回最安全的默认档 Tier1
- [x] **`loom ope` 自动选强/便宜模型**——已完成：`buildPriceOnlyRouter` 建一个只查价格表的
      Router（不需要真实 API key），`strongCheapByPrice` 按输出单价自动挑最贵/最便宜的模型
- [x] **Docker 沙箱自检**——已完成：`Check` 会真的起一个临时容器验证 `--read-only`（尝试写
      根文件系统应该失败）和断网（`Network` 为 none 时应该连不上外网）确实生效，不只是
      检查配置参数本身

### 1.3 已知的架构性缺陷（有限风险，值得修但不紧急）

- [x] **`dag.Executor.Run` 并发安全**——已完成：`DAG` 加了 `sync.RWMutex`，所有 `Step`
      状态读写都通过 `State()`/`SetRunning()`/`SetDone()`/`SetFailed()` 方法，不再直接
      读写 `*Step` 字段；新增 `TestExecutorRunConcurrentStepsNoDataRace` 配合 `go test -race`
      验证
- [x] **Steer 机制统一**——已完成：`loop.App.Steer(jobID, SteerOptions)` 统一了
      Tier1（Inbox）和 Tier3（Reset 节点）两条路径，内部查 `runningDAGs` 自动判断，
      调用方不再需要预先知道目标任务是哪个 Tier。调研过程中发现并修复了一个真实 bug
      （DAG 任务不带 `-step` 调用 Steer 之前会静默无效，现在会报错）和一个独立的并发
      安全问题（`runningDAGs` 之前跨 goroutine 读写没加锁），详见 `README.md`
      "关于 Steer 统一" 和 `PLAN.md` 阶段二 2.2 的设计说明
- [x] **单 Agent 并行工具调用缺少资源上限**——已完成（PR #59）：`execAll` 原来为模型响应中的
      每个工具调用直接创建 goroutine，没有单 Agent 级并发预算。改为固定 Worker Pool，默认并发上限为
      4 个工具函数；`loop.App.MaxConcurrentTools` 可由宿主调整。保留确认/不可逆工具
      串行规则和结果顺序，新增并发上限、结果顺序、配置传递测试。该预算与委派任务数、
      Multi-Agent 子任务并发预算相互独立。CI：run 48544503704。

### 1.4 未迁移的更大能力（后续阶段）

- [x] **bwrap/Seatbelt 沙箱**——已完成：`plugins/exec/bwrap`（Linux，`-sandbox bwrap`）
      和 `plugins/exec/seatbelt`（macOS，`-sandbox seatbelt`），去掉了和 Go 工具链绑死的
      部分（`GOROOT` 探测等），改成整体只读挂载系统目录（bwrap）/ 默认允许按需收紧
      （Seatbelt）。两者都有运行时自检，见 `README.md` "关于 bwrap/Seatbelt" 的说明

---

## 二、架构待办

- [x] **动态编排执行视图（D1）**：已实现 `plugins/orchestrate/executionview` 只读投影、`sqlite.Store` 查询适配和 `loop.App.ExecutionView(ctx, jobID)`。按 parent event sequence 关联多次委派，展示 child Job 状态、报告和子会话事件；通过既有 `eventlog.Replay` 明确暴露未完成/结果未知的工具尝试。缺失 child Job 或委派事件会产生 integrity issue；损坏日志、未知状态、无效报告和身份不匹配会报错。无新表、无写状态、无模型/工具调用。SQLite close/reopen 集成测试验证多次委派和部分完成恢复。实现见 PR #63。

- [ ] **Agent Runtime 可观测性闭环**：已有 append-only Session Event、`kernel/trace` span/Exporter、SQLite 脱敏 projection 和只读 ExecutionView；尚需审计并补齐决策/计划修订/任务状态/恢复等事实事件，建立跨进程 parent-child Trace correlation，接入 opt-in 有界本地 trace sink，并把阶段、决策原因、耗时和失败原因呈现在执行页。禁止采集隐藏 chain-of-thought、原始密钥和不受控模型/工具正文；遥测不得影响恢复和副作用安全语义。设计与验收顺序见 [docs/AGENT_OBSERVABILITY.md](docs/AGENT_OBSERVABILITY.md)。

- [ ] **process/wasm 级插件隔离**（process 级设计 + 协议代码 + main.go 接入 +
      可运行示例均已完成；wasm 级设计已深化（数据怎么跨线性内存边界传递、
      和 process 级协议的对应关系、wazero/Extism 分层关系），代码仍未开始，
      原因不变：新依赖、无法验证 `go.sum`；见
      [docs/PLUGIN_ISOLATION.md](docs/PLUGIN_ISOLATION.md)）：核实发现
      `api.Manifest.Kind` 字段确实存在，`pack.mcptools` 确实声明了 `Kind: "process"`，
      但这纯粹是字符串标签——`kernel/plugin.Host.Boot` 从来不读它，和 `Irreversible`
      字段是同一个"声明了但没有消费逻辑"的模式。`pack.mcptools` 本身也不是进程隔离的：
      它是普通 Go struct，`Setup` 在宿主进程里同步执行，真正跑在子进程里的是用户配置的
      第三方 MCP 服务器，不是这个插件自己——`Kind: "process"` 这个标签名实际上有歧义
      （"和外部进程打交道"≠"插件本身被进程隔离"）。`kernel/slot.Registry` 存的是活的
      Go 接口值（`map[SlotName]map[string]any`），和内核同一地址空间，没有任何序列化
      边界，要支持真正跑在别处的插件必须换成 RPC/wasm 转发代理，不是现有注册表能直接
      存的东西。好消息：`api.Tool.Fn`（`func(ctx, json.RawMessage) (string, error)`）
      的参数/返回值本来就是纯 JSON 数据，没有 Go 专属类型跨边界的问题，不需要改接口
      形状。设计给 process 级规划了一个最小 JSON-RPC 方法集（`manifest`/`setup`/
      `tool.call`/`teardown`），复用 `plugins/mcp/transport.go` 的 `stdioTransport`
      传输层机制（子进程生命周期、按行 JSON-RPC、stderr 环形缓冲），但协议本身不是
      MCP——MCP 服务器不需要认识 Loom 的 `Plugin`/`Hook` 概念。wasm 级这次明确不展开
      具体实现：引入 wazero/Extism 是真正的新第三方依赖，当前环境没有 Go 工具链，没法
      验证 `go.sum`，和 Postgres/OpenTelemetry 是同一类障碍，只记录了协议层面和
      process 级的本质区别（能力安全模型 vs 操作系统进程边界）。
      **process 级已实现**：新增 `plugins/pluginproc`（宿主侧：`Pack` 实现
      `api.Plugin`，`Setup` 启子进程、调 `manifest`/`setup` 拿工具清单、给每个
      工具注册转发代理）+ `plugins/pluginproc/sdk`（子进程侧：`Serve(Plugin)`
      一个函数跑主循环）。**和原方案的一处修正**：没有把 `stdioTransport` 抽出来
      共用——核实发现 MCP 需要支持服务器主动发请求（sampling/elicitation），这次
      协议是纯单向调用，两边消息形状不完全一致，选择复制一份按需精简，而不是抽
      共用接口（和 `exec/bwrap`/`exec/seatbelt` 各自实现 `resolveSub` 是同一个
      既有模式）。`Pack.t` 的类型是只含 `call`/`close` 的私有接口（不是具体的
      `*childTransport`），测试用 `fakeProc`（和 `plugins/mcp` 的 `fakeTransport`
      同一个模式）驱动，不需要真实子进程。新增 `pack_test.go`/
      `ringbuffer_test.go`/`sdk/sdk_test.go`。**没有写真实启动子进程的集成测试**
      ——`plugins/mcp` 本身也没有（`Client` 测试全部走 `fakeTransport`），延续
      同一个判断。**`main.go` 接入已完成**：新增 `-plugin name=command arg1 arg2`
      标志（格式和 `-mcp` 一致，`run`/`resume` 都支持，可重复传多次），
      `buildApp` 新增 `pluginProcs []pluginproc.Pack` 参数，在 `host.Boot()` 之前
      逐个 `host.Register`。新增可运行示例 `cmd/plugin-demo`（两个纯函数工具：
      数字符数、反转文本），逐字段核对过协议两侧（`plugins/pluginproc/protocol.go`
      和 `plugins/pluginproc/sdk/sdk.go` 里独立手写的同名类型）的 JSON tag 完全
      一致。`kernel/plugin.Host.Boot` 仍然不读 `Manifest.Kind`（`pluginproc.Pack`
      和其它插件一样需要显式 `host.Register`，不是"看到 Kind 字段自动找插件"，
      这个边界没有被突破）。
- [ ] **team profile**（设计已完成，见 [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md)，
      落地顺序前三步 + `IdentityProvider` personal/`basic` team 实现已完成；
      Postgres 存储后端仍未开始）：盘点发现现状不是"personal 做好了、team 分支缺实现"，而是
      `IdentityScope` 从未被读取、`Store` 没有接口（`sqlite.Store` 是具体类型到处用）、
      设计文档里的 `event_bus`/`job_lock` 组件在代码里根本不存在。设计把 profile 拆成
      两条独立轴（协调轴 `LOOM_COORD_PROFILE`、身份轴 `LOOM_AUTH_PROFILE`），明确排除了
      NATS/Redis 事件总线（现有需求用一个 `JobLock` 接口即可满足，没有真实的多实例广播
      需求）。落地顺序：
      - [x] ①`Store` 接口提取——实现时发现最初方案（在 `kernel/api` 放一个大接口）
        不对，改成延续既有小接口模式，`loop` 包内新增 `JobStore` 接口（只含
        `JobStart`/`JobEnd`/`JobTask`/`LoadSteps` 四个真实用到的方法），`App.Store`
        字段类型从 `*sqlite.Store` 改成这个接口。新增 `app_resume_store_test.go`。
        **用户在本地 `go build` 报的真实编译错误（事后修复）**：`JobStore` 缺
        `SaveStep`，导致 `buildExecutor` 把 `a.Store` 赋给 `dag.Executor.Saver`
        （类型 `dag.StepSaver`，要求 `SaveStep`+`LoadSteps`）时编译失败——当初
        核实"App 自己用到的方法"只看了四处直接调用，没核对 `a.Store` 在别处还会
        被当成另一个接口用。已修复：`JobStore` 补上 `SaveStep`，`fakeJobStore`
        同步补上（写的时候发现 `dag.StepRow` 没有 `ID` 字段，第一版写错了，核对
        真实定义后改正）。见 [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md) 第2.1节。
      - [x] ②`JobLock` 接口+personal 实现——`kernel/coord` 新增 `Locker` 接口和
        `InProcessLock`，只接入 `App.Resume`（`RunTask` 系的路径每次生成全新 jobID，
        没有加锁的理由）。新增 `kernel/coord/lock_test.go`、`app_joblock_test.go`。
      - [x] ③让 `IdentityScope` 真正生效——实现时发现改 `api.Approver` 签名加角色参数
        范围太大（牵连 `kernel/session`/`plugins/approval`/已有测试），改成只让
        `Gate.Decide` 在 rbac 模式下给未声明策略的工具返回不同的 `reason` 文案。
        新增 `kernel/perm/gate_test.go`（这个包之前零测试覆盖）。**`LOOM_AUTH_PROFILE`
        环境变量本身还没接入 `main.go`**——目前只有能力，没有用户能真的打开的开关，
        要等 `IdentityProvider`（第3.2节）落地才有意义去接这个开关。
Postgres 实现和 `IdentityProvider` 的 team 实现需要真实 Postgres + Go 工具链
      才能验证，排在后面，且①②③三步目前也只做了静态审查，没有真的跑过
      `go build`/`go test`（环境没有 Go 工具链）。
`IdentityProvider`（personal 实现 + HTTP 认证钩子 + `basic` team 实现）已落地**（见
      [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md) 第3.2节；team 实现、审批流程
      角色过滤、owner 过滤仍未开始）：`kernel/api` 新增 `User`/`IdentityProvider`，
      `kernel/perm.ImplicitIdentity` 是 personal 实现（不校验凭据，永远放行）。
      `plugins/frontend/ctl.Server` 新增 `Identity` 字段（HTTP Basic Auth），为
      nil 时（`main.go` 的默认装配，刻意不接 `ImplicitIdentity`——那样会变成
      "要求带认证头但填什么都通过"的半成品）完全跳过身份校验，五个路由统一走一个
      `authenticate` 方法；`/approve` 额外过一次 `CanApprove`，`Verdict.By`
      现在真正填充 `User.Name`（之前硬编码成 `"user"`，这是原设计第3.2节指出的
      第一处真实落差）。实现时发现 `CanApprove` 需要工具名，但 `handleApprove`
      手上只有审批请求 ID——`approval.Approver` 没有"按 ID 查单条"的方法，新增
      `toolForPendingRequest` 遍历 `Pending()` 解决，没有改 `approval` 包公开
      接口。新增 `kernel/perm/identity_test.go`、
      `plugins/frontend/ctl/server_test.go`（`ctl` 包第一次有测试覆盖）。全项目
      116 个 `.go` 文件括号平衡、无导入循环，仍然没有真的跑过 `go build`/
      `go test`。
      **后续追加：`basic` team 实现已落地，没有等 Postgres**：用户要求"先接到
      已有的 `*sqlite.Store` 验证可行性"而不是继续停在设计层。新增
      `plugins/auth/basic`：`Provider` 实现 `api.IdentityProvider`，密码哈希
      没有引入 `golang.org/x/crypto`（bcrypt 需要新依赖，和 Postgres 是同一类
      障碍），改用标准库 `crypto/hmac`+`crypto/sha256` 实现的迭代 HMAC 派生
      （PBKDF2 算法本身的核心逻辑）。诚实边界：这不是生产级密码哈希算法，只是
      比明文/不加盐哈希强得多的最低合格线；`Iterations`/`Salt` 存进去是为将来
      升级到真正 bcrypt 留的路。`plugins/store/sqlite` 新增 `users` 表（name 上
      有 UNIQUE 索引）+ `CreateUser`/`UserByName` 方法。`Authenticate` 让"用户
      不存在"和"密码错误"返回完全相同的错误消息（防止用户名枚举）。`CanApprove`
      这次只做粗粒度角色判断（admin/approver 可批准，member 不可）。新增
      `plugins/auth/basic/hash_test.go`/`provider_test.go`、
      `plugins/store/sqlite/users_test.go`。全项目 121 个 `.go` 文件括号平衡、
      无导入循环，仍然没有真的跑过 `go build`/
      `go test`。
      **审批流程角色过滤、owner 过滤的设计已经深化**（代码仍未开始）：
      owner 过滤的影响面比最初设想的更分散——不是改一个 `Store` 接口，是好几个
      小接口背后共享的同一个 `*postgres.Store` 实例；`kernel/eventlog.Backend`
      （会话事件日志，可能比任务结果本身更敏感）是原设计完全没提到的一处隔离缺口。
      `Approver.Resolve` 的角色校验选择放在调用方（`ctl.Server`），不改
      `Approver` 自己的签名，避免把"请求生命周期管理"和"权限校验"两种职责混进
      同一个类型。
      **Postgres 实现的设计已经深化**（文档第2.2.1/2.2.2/2.2.3节，代码仍未开始）：
      核对 `plugins/store/sqlite` 的真实实现后发现 `Put`（FactStore 版本号自增）
      的 `SELECT`+`INSERT...ON CONFLICT` 两条独立语句在多进程下有真实竞争窗口，
      改成版本号自增完全交给 SQL 自己算（`ON CONFLICT DO UPDATE SET version =
      facts.version + 1 RETURNING version`）才能根除；`SaveState`/`LoadState`
      核实后发现不需要同样的修复（覆盖式写入，没有竞争问题）——不是所有"读-改-写"
      模式都有同一个问题，这次逐个核对才分清楚。owner 过滤采用混合方案：写入路径
      （`JobStart`）加显式 `ownerID` 参数，读取路径走 `api.WithOwner`/`OwnerFrom`
      的 ctx 透传（和已验证过的 `WithJobID` 模式一致）；`LoadEvents` 的过滤不在
      `session_events` 表单独存 owner，改成查询时从 session ID 解出 job 部分去查
      `jobs.owner_id`，避免两处 owner 信息不一致的风险。具体驱动选型（`lib/pq`
      vs `pgx`）、schema 迁移脚本、精确连接池参数这几项明确排除在这次深化之外，
      留给真正有 Go 工具链时现场决定，避免设计和实现脱节。
- [x] **会话日志作为唯一事实源**（设计已完成，见 [docs/SESSION_LOG.md](docs/SESSION_LOG.md)，
      落地顺序全部五步已完成）：盘点发现设计文档的前提是假的——`kernel/session` 从来没有 History
      这个概念（`RunHistory` 的消息序列只是函数调用栈局部变量，返回后就丢了），
      `sqlite.Store` 的 `events` 表从未被读写过（纯死 schema），`plugins/refine.Loop`
      还另有一份完全独立、不持久化的内存历史。这不是"改造现有 History"，是从零设计。
      按"最值得优先解决的真实问题"排序：resume 一个多轮 ReAct 步骤时，当前只恢复
      DAG 步骤级状态（`steps` 表），单步骤内部的模型/工具往返历史会从头开始，不是
      接着中断前的进度走——这是现有 resume 命令名不副实的真实缺陷，优先级最高。
      设计新增 `SessionEvent`/`SessionLog`（`kernel/api`）+ `kernel/eventlog.Logger`
      包装层 + sqlite 的 `session_events` 表，只接入 `kernel/session`（不接入
      `refine.Loop`，语义不同，混进来会模糊"用户可见交互"的定义）。明确排除 Fork、
      把 FactStore 降级成日志索引视图、独立的回放命令、跨会话长期记忆——这些都不是
      当前问题驱动的，不提前做。
      - [x] ①`kernel/api` 新增 `SessionEvent`/`SessionEventKind`/`SessionLog`——纯类型
        声明。新增 `session_event_test.go`。
      - [x] ②`plugins/store/sqlite` 新增 `session_events` 表 +
        `AppendEvent`/`LoadEvents`——用这个包自己的 `SessionEventRow`（不 import
        `kernel/api`，延续 `facts.Row`/`dag.StepRow` 模式）。**没有复用已存在但从未
        使用过的 `events` 死表**（列形状本来就不对）。新增 `session_events_test.go`
        （这个包之前零测试，用真实临时文件数据库测试，而不是只做静态审查）。
      - [x] ③`kernel/eventlog.Logger` 包装层——**和②的实现发现同一个落差**：②最初
        定义的 `sqlite.SessionEventRow` 被删掉了，改成 `sqlite.Store.AppendEvent`/
        `LoadEvents` 直接操作新建的 `eventlog.Row`（sqlite import eventlog，延续
        `ListFacts` 返回 `facts.Row` 的既有模式，不是消费者包反过来认识 sqlite 类型）。
        新增 `Logger`（四个 `LogXxx` 方法）+ `StoreAdapter`。**修复了一个真实 bug**：
        最初的 `append` 没给 `SessionEvent.ID` 赋值，sqlite 主键冲突会导致第二条
        事件写入失败；补了本地的 `newEventID()`（不复用 `session.NewID`，避免
        session → eventlog → session 循环 import）。新增 `logger_test.go`/
        `store_adapter_test.go`。
      - [x] ④接入 `kernel/session.Agent`——四个节点：循环开始记最后一条 user 消息、
        每次模型调用后记 `model_call`、每个 ReAct 步骤结束记 `step_boundary`、
        `execTool` 用命名返回值+`defer`统一记一次 `tool_call`（六个 return 点，
        不在每处重复写）。`loop.App` 新增 `EventLog` 字段，`buildAgent`/
        `buildReviewedAgent` 加 `sessionID` 参数，四个调用点都更新。`main.go` 默认
        开启。新增 `loop_eventlog_test.go`（`kernel/session`，这个包之前零测试）、
        `app_eventlog_test.go`（`loop` 包）。**编辑过程中出过一次真实事故**：给
        `main.go` 加字段时一次不准确的编辑把 `stopBackgroundSave()` 误截断成
        `stopBackg`，靠逐字核对编辑结果才发现并修复。
      - [x] ⑤`dag.Executor.runOne` 重放未完成步骤的历史——是设计文档 2.5 节里标注
        的复杂度最高的一步。**先修了一个前置 bug**：`LogToolCall` 从来没记录原始
        `ToolCall.ID`，回放时没法把"发起调用"和"返回结果"两条消息配对（不是信息
        不全，是格式错误）；补了 `id` 参数，更新了六处既有调用。新增
        `eventlog.Replay`：核心边界判断是"一个工具轮次只有全部调用都有 result 才
        纳入回放，缺一个就连同对应的 assistant 消息整轮丢弃，回放到上一个完整
        状态"（工具没真的跑过，重新发起不会有第二次副作用）；日志已经到最终答案
        的情况直接用那条答案，不再调用 agent。**和原方案不同的一处架构取舍**：
        `dag` 包原来刻意不 import `kernel/api`，这次为了把 `[]api.Message` 通过
        ctx 传给 `AgentRunner` 的具体实现，这条约束被打破了——包头注释如实记录了
        这个变化。`eventlog` 新增 `WithResumeHistory`/`ResumeHistoryFrom` 做这层
        ctx 传递（放在 `eventlog` 而不是 `dag`，避免 `dag` 反过来认识更多类型）。
        `loop.dagAgentRunner.Run` 取出重放历史、自己补一条 system 消息（日志从不
        记它）后调 `RunHistory`，**故意只接入普通路径，不接入
        `plugins/refine.Loop`**（设计文档本来就排除了这条）。新增
        `kernel/eventlog/replay_test.go`、`plugins/orchestrate/dag/resume_replay_test.go`。
      ①②③④⑤五步目前只做了静态审查，没有真的跑过 `go build`/`go test`（环境没有 Go
      工具链）——`session_events_test.go` 依赖真实 sqlite 执行 SQL，静态审查尤其
      不能替代真实运行，建议优先验证这批改动。
- [x] **selfheal 的异常检测规则**（设计 + 落地全部四步已完成，见
      [docs/SELFHEAL.md](docs/SELFHEAL.md)：类型声明 + `Rule` 接口/三个规则 +
      Hook 订阅者/决策层 + `cmd/loom` 的 `-selfheal` 开关，默认关闭；回滚能力
      的设计已补上，见该文档第7节，仍然只是设计不写代码）：
      盘点发现设计文档第11节的落地
      方案建立在三个不成立的假设上——Hook
      总线零订阅者（selfheal 会是第一个真正消费者）；`step.after`/`tool.after` 的
      Hook payload 根本不携带检测规则需要的数据（没有错误信息/耗时/token）；
      `api.Tool.Irreversible` 字段从来没被任何工具声明成 `true`，也没有逻辑读取它。
      设计做了一处修正：规则真正要分析的数据改成读 `kernel/eventlog` 的会话事件
      日志（数据比 Hook payload 丰富得多：完整的 Request/Response、token 用量、
      精确时间戳），Hook 总线只负责触发时机，不负责携带数据。范围收窄到两类有真实
      数据支撑的规则：
      - `ConsecutiveToolFailure`（同工具连续失败 N 次）
      - `TokenSpike`/`SlowStep`（和会话内此前几次调用的滑动平均比）
      明确排除"偏离目标"检测（需要额外调模型校验，不是免费的规则匹配）和"状态
      不一致"检测（需要工作区快照，而 `exec/local`/`docker`/`bwrap`/`seatbelt`
      四个执行器都没有任何快照/恢复机制——这是比"还没做"更深的落差，不是缺一步，
      是整个 Level 3 回滚依赖的能力完全不存在，涉及要不要对用户工作目录自动做
      git 操作这类产品决策，不该被这次设计顺带做掉）。决策层这次只接 Level 0
      （记录）/Level 1（原 agent 重试，复用现有 Steer/Inbox 机制注入，不新开
      一条注入路径）。`api.Tool.Irreversible` 的消费逻辑（`tool.before` 强制
      Confirm）是独立于这次范围的 `perm.Gate` 改动，明确排除。
      **已实现**：`kernel/api` 新增 `AnomalyKind`/`AnomalySignal`；新增
      `plugins/selfheal/rules.go`，`Rule` 接口 + `ConsecutiveToolFailure`/
      `TokenSpike`/`SlowStep` 三个纯函数规则实现，`plugins/selfheal/rules_test.go`
      覆盖触发/不触发/边界条件（刚好低于阈值、成功重置连续计数、不同工具不累加、
      执行出错也算失败、样本不足不比较、时间戳乱序不污染滑动平均、非 model_call
      事件不参与计时、空输入）。只静态验证过（括号平衡 + 全项目无导入循环，用
      这次会话环境自带的检查工具跑过），**没有真的跑过 `go test`**。写测试过程中
      手算验证发现并修正了一个测试用例本身的错误（`TestSlowStepTriggersOnOutlier`
      最初只给了2个历史样本就想触发阈值为3的规则，按规则逻辑这种情况不应该触发，
      是测试数据不对，不是规则逻辑的 bug，补够样本数后改对）。
      **第③步已实现**：`plugins/selfheal/plugin.go` 新增 `Plugin`（实现
      `api.Plugin`，和 general/code/files/research 等场景包同一套装配机制）。
      接入时发现一个真实接口落差：`eventlog.Logger.LoadEvents` 是绑死某个固定
      SessionID 的，selfheal 收到的会话 ID 是运行期才知道的，改成直接依赖更底层
      的 `api.SessionLog`（`Load(ctx, sessionID)` 按任意 ID 查询）。`Setup` 订阅
      `step.after`（读日志跑规则，命中就直接同步调用 `anomaly.detected` 的处理
      函数——不是真的走总线第二次 `Emit`，因为目前是唯一订阅者，效果一样，没有
      具体需求之前不提前设计"重新从总线广播"）和 `anomaly.detected`（Level 0
      记录 + Level 1 原 agent 重试，复用 `kernel/session.Registry.Send` 的
      Steer 路径，和 `loom steer` 命令同一条路径）。新增
      `plugins/selfheal/plugin_test.go`，用真实的 `*hook.Bus`/`*session.Registry`
      通过 `Bus.Emit` 真正触发驱动端到端场景——这是 Hook 总线第一次在测试里被
真正用起来验证，而不是只验证它自己的单元测试。
      **第④步已实现**：`cmd/loom/main.go` 的 `buildApp` 新增 `enableSelfheal bool`
      参数，`run`/`resume` 子命令都加了 `-selfheal` 标志（默认 `false`）。
      `Plugin.Log` 用 `eventlog.StoreAdapter{Backend: st}` 包一层既有的
      `*sqlite.Store`，`Plugin.Sess` 直接传已经建好的 `*session.Registry`。
      续跑一个开着 `-selfheal` 跑起来的任务时需要在 `resume` 也传同一个值——没有
      状态记录这个任务当初是不是开着检测跑的，由调用方自己保证一致。这条路径本身
      没有新增测试（`cmd/loom` 包此前没有任何测试，`buildApp` 依赖真实文件 I/O
      和环境变量）。**selfheal 整体仍然没有真的跑过 `go test`**，四步全部只经过
      静态审查（括号平衡 + 全项目无导入循环）。
      **第7节（回滚能力/工作区快照）的设计已补上**：先确认既有原则（沙箱执行器
      只保护已存在的 `.git`，从不自动创建），延续它，selfheal 不会为了支持回滚
      就自动 `git init`。点出一个更根本的限制：`run_command` 的副作用（调外部
      API、改数据库）大多发生在工作目录之外，快照机制结构性地看不到、更不可能
      回滚——回滚能力只覆盖"工作目录内的文件改动"这一个子集，不是"这一步做的
      所有事"。具体实现方案选 `git stash create`（不创建新 commit 污染用户历史，
      不出现在 `git stash list` 里）而不是 overlay 文件系统（跨平台实现复杂度
      远高于调用已经在 PATH 里的 git 命令）。`Snapshot` 接口怎么接进
      `dag.Executor.runOne`（每步开始前 `Capture`，Level 3 决策时 `Restore`）
      也设计清楚了。**仍然只是设计，没有写任何代码**。
- [x] **OpenTelemetry**（部分完成）——`kernel/trace` 给关键路径（模型调用、DAG 步骤、
      ReAct 循环、工具调用）加了 span/属性/父子关系/耗时记录，`LOOM_TRACE` 开启导出到
      stderr 或文件（JSON Lines）。**没做的**：没有真正接入 `go.opentelemetry.io/otel`
      SDK 本身（开发环境没有 Go 工具链，没法验证新依赖能正确解析/`go.sum` 是对的，
      手写可能出错的依赖条目风险比"没有真正的 OTel"更大）——这是一个零依赖、接口形状
      贴近 OTel 概念的追踪骨架，真的要接 Collector 时只需要写一个 `Exporter` 实现转发，
      不需要改调用方代码，详见 `README.md` "关于可观测性追踪骨架"
- [x] **Seam 三件套的接口文档化**（接口定义者/实现者/消费者分离）——见
      [docs/SEAMS.md](docs/SEAMS.md)。盘点结论：只有 `tool`/`agent_def` 两个 Slot
      真正做到"插件注册、运行期动态发现"；`Executor`/`FactStore`/`Searcher`/`Fetcher`/
      `Asker`/`Approver` 是接口分离了但构造期手工装配（换实现要改 `main.go`）；
      `model.provider`/`router`/`keypool`/`store.*` 四个 Slot 常量是死代码（从未
      `Provide`/`Get`）；Hook 总线造好了但零订阅者；`policy` 没开放插件扩展点。
      文档末尾给了把 `Executor` 升级成动态 Slot 的具体步骤，供以后参考。

---

## 三、验证与测试

- [x] **单元测试**——已完成覆盖八个包（[PLAN.md](PLAN.md) 阶段一全部完成）：
      - `plugins/orchestrate/dag`：DAG 校验（环检测、缺失依赖、重复 ID）、`Ready`/
        `Downstream`/`Reset` 的图算法逻辑、`Executor.Run` 的成功/失败/未知 agent 路径，
        以及一个专门的并发安全测试（配合 `go test -race`）
      - `plugins/orchestrate/intent`：规则匹配、模型兜底的宽松解析、瞬时错误重试、
        重试耗尽后的默认档
      - `plugins/exec/docker`：`resolveSub` 的路径校验（绝对路径/跳出 Root/不存在目录）、
        `args()` 生成的 docker 参数（网络/只读/资源限制/.git 挂载），都是不需要真实 Docker
        就能跑的纯函数测试
      - `plugins/llm/bandit`：特征向量构造、决策日志校验、`LinUCB` 的学习行为和状态持久化
      - `plugins/approval`：`Approver`/`Asker` 的阻塞等待/超时/ctx 取消三种路径
      - `plugins/mcp`：协议协商、`ListTools`/`CallTool`、elicitation/sampling 的解析校验、
        `ToolName`/`splitToolName` 往返，都用内存假 `transport` 驱动
      - `plugins/llm/router`：候选链排序、key 轮换重试、决策日志写入和 `Feedback` 回填、
        分类器递归断开
      - `plugins/refine`：生成→校验→修改循环的三种路径、`LLMVerifier` 的 JSON 解析重试、
        `Chain` 组合校验器
      - `plugins/orchestrate/loop`（新增）：统一后的 `Steer` 在 Tier1/DAG 两种目标下的
        路由、错误路径（DAG 不带 `-step`、Tier1 带 `-step`、未知 job）、`Interrupt`
        取消上下文、`SteerDAG` 兼容封装、`dagFor`/`trackDAG`/`untrackDAG` 的往返
      - `plugins/exec/bwrap`/`plugins/exec/seatbelt`（新增）：路径校验、`args()`/
        `Profile()` 生成的策略内容（纯函数，不需要真的有 bwrap/sandbox-exec）
      - `kernel/trace`（新增）：span 父子关系、属性、成败记录、`End` 幂等性、
        `NoopExporter`/`JSONLExporter` 行为
      没有覆盖的：`kernel/{api,plugin,slot,hook,perm,session}`、
      `orchestrate/{planner,ctl}`、`store/sqlite`、`web`、
      `exec/local`、`facts`、`pack/*`——大部分依赖更重的集成环境或者是胶水代码，留给后续
      按需补充
- [x] **确定性端到端集成测试**：`plugins/orchestrate/loop/app_acceptance_test.go` 覆盖两条集成路径：本地 OpenAI 兼容 HTTP Provider + 实际 `read_file` 工具 + SQLite job/session log；以及 Planner → DAG Executor → AgentRunner + SQLite 步骤/子会话日志持久化；已纳入 CI。
- [ ] **真实模型端到端验收**：仍需在配置真实模型 API 的环境中跑完整任务，验证线上 tool calling 兼容性、审批交互和中断恢复；模拟服务测试不能替代这项真实环境验收
- [x] **`go build`/`go test` 本地验证通过**：用户已经实跑并反馈，修复了两处真实编译错误；
      这一轮新加的测试文件已经过本地 `go build && go test` 验证

## 四、运维

- [x] **CI/CD**：`.github/workflows/ci.yml` 已覆盖 changed-Go-file gofmt、`go vet ./...`、`go test -race ./...`、CLI 构建，以及 Linux/macOS/Windows 的 amd64/arm64 六平台交叉编译；`.github/workflows/release.yml` 按 `v*` 标签构建并发布六平台归档和 SHA-256 校验文件。CI 成功记录：[run 46992881674](https://github.com/thkx/loom/actions/runs/46992881674)
- [ ] **部署文档**：`loom.env.example` 之外没有说明怎么打包、怎么跑在服务器上、日志怎么收集


## 五、Autonomous Workspace 首页

- [x] Worker loopback UI 首页（/、/ui）：描述目标、查看当前 workspace 最近任务。
- [x] 浏览器表单提交复用 durable POST /jobs 队列入口，校验与 JSON API 一致，提交后跳转执行详情。
- [x] 首次启动 Provider/Model/API Key 本地配置体验：已实现设置页、连接测试、密钥脱敏、环境变量只读覆盖和 Router 热更新。
- [x] 首页、设置页和目标提交的真实浏览器端到端验证：Playwright/Chromium 覆盖首次配置、连接测试、密钥保存脱敏、目标提交、执行详情、最终结果、单 Agent 和动态委派；功能基线 `e84125d` 的 PR CI browser E2E 通过；后续文档提交 `c4ceb77` 的 Chromium browser E2E 也通过（run `50709526433`）。使用本地模拟 Provider，不代表真实外部 Provider 验收。


## P5 Artifact delivery UX — remaining acceptance

- [x] 在现有 Artifact Ref / SQLite 存储与只读执行视图之上，提供 workspace/Job/Child 所有权受限的产物清单和可检查入口；不创建第二套 Artifact 状态存储，不将原始 Blob 暴露到公共 Execution API。 已实现：受 workspace/Job/Child 归属约束的 Artifact ledger、只读执行页检查与受限下载。
- [x] **Acceptance 发布账本与幂等恢复**：在文件发布前持久化 `publishing`，发布后持久化 `accepted`；幂等身份使用 `(workspace_id, parent_job, tool_call_id, task_id, child_job, artifact_ref, target_name)`，其中 `tool_call_id/task_id/child_job` 必须从已持久化的直接 Child 委派关系解析，不接受模型另行提供的身份字段。账本保存 Artifact SHA-256、大小和目标文件名快照，不对 `artifact_refs` 建立级联外键；删除单个 Ref 或执行 `DeleteWorkspaceArtifacts` 后，接受事实仍保留。账本通过 `(parent_job, tool_call_id, task_id)` 关联 `delegation_tasks`，Task 被显式删除（包括 Workspace Purge）时随其生命周期清理；Purge 预览/执行需纳入计数，且现有 immutable Verification Reconciliation blocker 继续生效。重试时仅当目标文件 SHA-256 与快照一致才恢复为成功；不一致则记录 `conflict`，绝不覆盖。需要覆盖并发、发布前/后崩溃、目标已存在、清理语义及只读查询测试。账本只记录发布事实，不复制 Blob，也不替代 Parent Review / Child Verification。 已实现并有并发、崩溃恢复、冲突及清理语义测试；发布记录保留独立于 Blob 生命周期。
- [x] **浏览器到 Child Artifact 的端到端交付验收**：`tests/browser/first-run.spec.js` 的 `browser Parent-to-Child artifact publication and download` 覆盖浏览器提交目标、Parent 动态委派 Child、Child 写入并 capture Artifact、Parent read/accept、执行页展示 provenance/下载入口，以及浏览器实际下载并逐字节核对交付内容与文件名/长度。测试使用本地确定性 Provider 和临时 Git workspace，不调用真实模型服务。已由 PR #126 的 Chromium browser E2E 在 `aa9dc887` 通过；另有 Runtime/SQLite 测试覆盖账本、scope 校验、摘要核对与下载完整性。

## 2026-12-16 Runtime Resume consistency follow-up

- [x] 修复恢复历史重复记账：当进程在 `user_input` 已持久化、首个 `model_call` 尚未写入时中断，Resume 会重建只含用户消息的历史；此前 `RunHistory` 会再次把末尾 user 消息写成新输入。现在通过 `eventlog.ResumeHistoryFrom(ctx)` 判断恢复路径，恢复历史不再重复追加 `user_input`。
- [x] 新增 `TestRunHistoryDoesNotDuplicatePersistedResumeInput`，断言恢复后只追加 `model_call`，原始用户输入事件仍只有一条。
- [x] 失败日志写入的运行约束已有回归覆盖：关键输入事件无法持久化时，不得继续调用模型。
- [x] 最新代码头 `660a58e65e8bbc9a0812d20a6ba9003dfaf41dfb` 的完整 Standard CI 与 Host Runtime 验收：Go checks、Chromium E2E、六平台交叉构建、PR merge-tree audit、Linux Bubblewrap 与 macOS Seatbelt 均通过（2026-12-23）。


## 2026-12-16 Runtime recovery audit — P1 follow-up

- [x] 核对 Logger 的单实例并发序号保护、已有历史续号，以及多个 Logger 争用同一 Session 时的冲突刷新；对应 `TestLoggerConcurrentWritesHaveUniqueSequentialIDs`、`TestLoggerResumesSequenceFromExistingEvents`、`TestLoggerRefreshesSequenceAfterConcurrentAppendConflict`。
- [x] 核对 EventLog Replay 对不完整序列、未知工具执行结果、并行工具部分完成、人工 reconcile 的 fail-closed 行为；已有测试覆盖已完成结果保留和未知结果不自动重放。
- [x] 核对 Resume 的跨进程 JobLock、workspace 授权、queued/claimed/running/terminal 状态约束，以及 SQLite `RecoverJob` 的 Job/Step 原子恢复。
- [x] 核对 Parent/Child 跨进程恢复：Child 使用稳定 Job ID；已完成 Child Job 可从持久化 JobResult 重建报告；未知工具副作用保持阻塞，不能自动重试。
- [ ] P1 尚未最终关闭：仍需在真实 Provider 场景验证端到端 Resume；并补足真实进程强杀时序下的外部工具副作用验收。现有跨进程测试和模拟工具测试不能替代该项。


## 2026-12-16 Memory / Artifact lifecycle audit — partial P2

- [x] 核对 Artifact Memory 默认关闭、显式 opt-in、policy version 变更使旧 projection 失效、revoke 删除 projection。
- [x] 核对检索同时约束 workspace、enabled policy/version、Artifact SHA、source path 与 file name；返回内容仍是 redacted projection。
- [x] 核对 Artifact ref 删除时 policy/projection 通过外键级联删除，FTS delete trigger 同步清理索引；Blob 仅在 workspace 内无其他 ref 时回收。
- [x] 核对 Workspace purge 在同一 immediate transaction 内先删 Artifact refs/blobs，再删 Steps/Jobs；跨 workspace 相同 digest 不共享 Blob。
- [x] 核对 Session Event retention 仅删除可确认归属 workspace 且符合生命周期条件的事件；活动/可恢复 live Job 和未完成 DAG Step 受到保护，删除触发器同步清理脱敏 projection/FTS。
- [ ] P2 尚未关闭：仍需完成 Artifact import/export 生命周期、provenance 在 retention/purge 后的边界，以及 workspace purge 预览/执行一致性与故障注入审查。

## 2026-12-16 Artifact V4 provenance ownership follow-up

- [x] 在 Artifact V4 导出前检查已被 retention 清理的 EventID 是否被同一 workspace 的多个 Job 声明；存在冲突时拒绝导出，避免生成无法通过自身 preflight 的归档。
- [x] 新增 `TestExportArtifactArchiveRejectsConflictingPrunedEventProvenance`，覆盖两个 Job 引用同一已清理 EventID 的回归场景。
- [ ] 等待 `32107cde` 精确 HEAD 的 Standard CI 与 Host Runtime 结果；上一版测试夹具曾被 CaptureArtifact 的既有所有权校验正确拒绝，现已改为直接模拟历史数据库归属损坏。
- [x] 审查 purge Preview 使用只读事务维持一次预览内部的一致快照；Apply 使用 BEGIN IMMEDIATE 重新固定 Job ID 集合，Preview 与 Apply 之间允许因新写入而出现数量差异，且 Preview 不作为删除授权。
- [x] 核对 Apply 的故障注入测试覆盖事务中途失败时所有删除回滚；已有测试覆盖跨 workspace 与 orphan 行不误删。
- [ ] P2 继续：补齐更深的跨 workspace 关联异常审查，并完成本次精确 HEAD 自动化验收。


## 2026-12-23 Classifier usage accounting follow-up

- [x] 将分类器成功调用纳入 Job Usage；在 Job Agent 身份持久化后记录 Token、模型与路由归属。
- [x] 修复分类器补记路径漏传 `CostKnown` 的接口问题。
- [x] 区分未配置价格与显式零价格：只有存在显式价格条目时才将成本标记为已知；未知价格仍保留 Token 记录，但不伪装成零成本。
- [x] 增加回归测试，覆盖未知价格与显式零价格两种情况。
- [x] 精确 HEAD `660a58e65e8bbc9a0812d20a6ba9003dfaf41dfb` 的 Standard CI、Linux Bubblewrap 与 macOS Seatbelt 均通过（2026-12-23）。


## 2026-12-23 Artifact V4 lifecycle validation follow-up

- [x] Artifact V4 import preflight rejects unknown Job lifecycle states; accepted values are the durable Runtime states `queued`, `claimed`, `running`, `done`, `failed`, and `cancelled`.
- [x] Artifact V4 import preflight rejects unknown DAG Step states; accepted values are `pending`, `running`, `done`, and `failed`.
- [x] Artifact V4 export validates stored Job and Step lifecycle states before emitting archive records, preventing export of malformed durable rows.
- [x] Added positive/negative preflight tests and export regressions for malformed Job/Step rows.
- [ ] Exact-head validation for `915b99cac30196ee1c28239969a144bc2fe8e5cb`: Standard CI pending; Linux Bubblewrap passed; macOS Seatbelt queued. Do not reuse prior-head results.

## 2026-12-27 真实 Provider / Resume 验收

- [x] 使用本地配置的真实 Provider，在临时 Git workspace 中完成 Parent/Child 委派、真实 `read_file`、Artifact capture、SQLite Job/Step/Session Event/Trace 持久化验收；Parent 与两个 Child Job 均正常完成。
- [x] 修复分类器 `model_call` 污染 Resume 回放的问题：分类器事件保留用于 usage/observability，但带 `purpose=intent_classification`，Replay 不再将分类结果误判为最终答案。
- [x] 修复真实模型 delegation review 的 criterion 交互：Parent prompt 要求逐字复制持久化 acceptance criterion；校验失败会反馈可用原文；精确匹配安全边界保持不变。
- [ ] 仍需在真实 Provider 下完成需要人工审批的写入操作和真实外部副作用强杀/恢复验收；当前测试明确验证了无审批器时写入被拒绝。
