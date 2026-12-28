# Loom

运行、配置、审批、安全边界和数据备份说明见 [docs/OPERATIONS.md](docs/OPERATIONS.md)。
发布与跨平台构建说明见 [docs/RELEASING.md](docs/RELEASING.md)。
CLI 的 `-env` 可以放在子命令前或后；`loom resume -ctl :8787 <job_id>` 可在续跑期间继续处理审批。控制 API 仅允许 loopback 监听。没有开启 `-ctl` 时，需要确认的写入/执行操作会立即拒绝，不会无期限等待不可达的审批端点。

自动化验收由 `go test -race ./...` 覆盖；`plugins/orchestrate/loop/app_acceptance_test.go` 验证 OpenAI 兼容 HTTP Provider、真实工作区 `read_file` 工具、Planner → DAG Executor 持久化，以及从 SQLite 恢复未完成步骤。测试不依赖付费 API Key。另已在独立临时 Git workspace 中用本地真实 Provider 配置完成一次真实模型验收；该验收不上传本项目源文件，详见 [docs/CURRENT_STATUS_AUDIT.md](docs/CURRENT_STATUS_AUDIT.md)。

2026-12-27 已在独立临时 Git workspace 中完成一次真实 Provider 验收：Parent/Child 委派、`read_file`、Artifact 采集、SQLite Job/Session Event/Trace 持久化和中断后 Resume 均实际运行。分类器调用会记录为带 `purpose=intent_classification` 的审计事件，但不会污染对话回放；delegation review 的 acceptance criterion 必须逐字匹配持久化任务声明。完整验收记录见 [docs/CURRENT_STATUS_AUDIT.md](docs/CURRENT_STATUS_AUDIT.md) 和 [docs/SESSION_LOG.md](docs/SESSION_LOG.md)。需要人工审批的写入操作及真实外部副作用强杀/恢复仍未宣称完成。

一个"万物皆插件"的 Agent Harness 微内核骨架（personal profile 可运行版本，含 M3 编排能力）。

设计文档见 [docs/Loom_架构重设计.md](docs/Loom_架构重设计.md)。
启动 `loom worker` 后可打开本机 Workspace UI（启动日志会打印地址）：首页 `/` 提交目标，`/ui/jobs` 查看任务历史，`/ui/execution?job=<job_id>` 查看执行详情，`/ui/settings` 配置 OpenAI-compatible Provider、Base URL、API Key 和 Model ID。首次未配置 API Key 时，首页会引导设置并阻止浏览器提交；保存后会热更新运行中的 Router。密钥保存在 OS 用户配置目录的本地文件中（Unix-like 权限为 0700/0600），当前为明文存储；环境变量覆盖时设置页只读。首页不要求预选 Agent 或 Workflow；目标会先持久化排队，由 Worker 执行。该 UI 目前仅监听 loopback，不是远程 Web 服务。动态编排设计基线见 [docs/DYNAMIC_ORCHESTRATION.md](docs/DYNAMIC_ORCHESTRATION.md)：当前以顶层 Agent 作为编排者，复用工具调用、持久化委派 DAG 和 Session Event Log；D1 只读执行视图已实现：按 parent Job 聚合 Session Event Log、委派 DAG、child Job 与报告，并显式暴露未知工具副作用；D2 已增加受现有控制 API 认证保护的 `GET /execution?job=<job_id>` JSON 查询端点。D3 增加受同一认证保护的只读 HTML 页面 `/ui/execution?job=<job_id>`，展示多 Agent 活动时间线、完整性问题、未决工具副作用，以及可用时的总量和 Agent 级 Token/缓存统计；统计包含分类器等实际模型调用，未知价格与明确零价格分开记录，不把未知成本显示为零；运行中的任务每 15 秒刷新，终态任务停止自动刷新。
长期记忆采用 RAW-RAG 方向，设计与实现状态见 [docs/MEMORY_RAW_RAG.md](docs/MEMORY_RAW_RAG.md)。当前已实现 workspace-scoped FTS5 原始事件检索，并向 coder/researcher 提供 `memory_search`；结果带来源 ID、相邻事件上下文、去重、字符预算和检索 trace。离线检索质量评测、token-aware 预算、敏感数据治理与 artifact 归档仍在推进；暂不引入 Embedding。
各扩展点（Slot/接口）的接口定义者/实现者/消费者分离现状，以及哪些是动态插件化、
哪些只是构造期手工装配，见 [docs/SEAMS.md](docs/SEAMS.md)——如实记录差距，不只是理想状态。
当前文档入口和“哪些内容仍然有效”的判定规则见 [docs/DOCUMENT_STATUS.md](docs/DOCUMENT_STATUS.md)。剩余工作的执行计划（分阶段、带验收标准）见 [PLAN.md](PLAN.md)；当前开放项见 [TODO.md](TODO.md)。

team profile（多用户/多进程部署）的设计方案见 [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md)。
落地顺序前三步已完成：`kernel/coord`（`Locker` 接口 + `InProcessLock`，防止两个进程同时
resume 同一个 job）、`plugins/orchestrate/loop.JobStore`（把 `App.Store` 从裸的
`*sqlite.Store` 改成只含四个真实用到方法的小接口）、`kernel/perm.Gate.Decide` 现在会
读取 `IdentityScope.ApprovalScope`（rbac 模式下未声明策略的工具会给出不同的拒绝理由）。
`LOOM_COORD_PROFILE`/`LOOM_AUTH_PROFILE` 两个环境变量本身还没接入 `main.go`，`AuthMode`
字段仍是占位，personal profile 的 `IdentityProvider` 实现已落地（见下方），team 身份
认证和 Postgres 存储后端还没开始实现。
**`IdentityProvider`（personal 实现 + HTTP 认证钩子）已落地**（第3.2节，team 实现
仍未开始）：`kernel/api` 新增 `User`/`IdentityProvider`，`kernel/perm.ImplicitIdentity`
是 personal 实现（不校验凭据，永远放行）。`plugins/frontend/ctl.Server` 新增
`Identity` 字段（HTTP Basic Auth），为 nil 时（`main.go` 的默认装配，刻意不接
`ImplicitIdentity`——那样会变成"要求带认证头但填什么都通过"的半成品，比完全不要求
更容易误导人）完全跳过身份校验，五个路由统一走一个 `authenticate` 方法；
`/approve` 额外过一次 `CanApprove`，`Verdict.By` 现在真正填充 `User.Name`（之前
硬编码成 `"user"`）。实现时发现 `CanApprove` 需要工具名，但 `handleApprove` 手上
只有审批请求 ID——`approval.Approver` 没有"按 ID 查单条"的方法，新增
`toolForPendingRequest` 遍历 `Pending()` 解决，没有改 `approval` 包公开接口。新增
`kernel/perm/identity_test.go`、`plugins/frontend/ctl/server_test.go`（`ctl` 包
第一次有测试覆盖）。
**审批流程/owner 过滤两部分的设计已经深化**（第3.3/3.4节，
代码仍未开始，`Verdict.By` 字段/HTTP 认证钩子已经在上面 `IdentityProvider` 落地
时一起解决了，不重复列为待办）：owner 过滤的影响面比最初设想的更分散，
`kernel/eventlog.Backend`（会话事件日志，可能比任务结果本身更敏感）是原设计完全
没提到的一处隔离缺口，这部分仍然只有设计，依赖的 Postgres 存储实现本身因为需要
新链接驱动、现阶段环境没法跑 `go get` 生成正确的 `go.sum`，保持只有设计没有代码。

**Postgres 实现的设计已经深化**（文档第2.2.1/2.2.2/2.2.3节，代码仍未开始）：核对
`plugins/store/sqlite` 的真实实现后发现 `Put`（FactStore 版本号自增）的
`SELECT`+`INSERT...ON CONFLICT` 两条独立语句在多进程下有真实竞争窗口（两个进程读到
同一个旧版本号、都算出同一个新版本号），Postgres 实现要改成版本号自增完全交给 SQL
自己算（`ON CONFLICT DO UPDATE SET version = facts.version + 1 RETURNING version`），
不在应用层读出来再写回去；`SaveState`/`LoadState`（LinUCB 持久化）核实后发现不需要
同样的修复——它们是覆盖式写入（`version` 是 schema 版本，不是自增计数），没有竞争
问题。owner 过滤采用混合方案：写入路径（`JobStart`）加显式 `ownerID` 参数（创建时
必须明确决定归属，不应该隐藏在 ctx 里），读取路径走 `api.WithOwner`/`OwnerFrom` 的
ctx 透传（和已验证过的 `WithJobID` 模式一致，不改一堆调用点的签名）；`LoadEvents`
的 owner 过滤不在 `session_events` 表单独存一份 owner（避免和 `jobs.owner_id` 不
一致的风险），改成查询时先从 session ID 解出 job 部分去查 `jobs.owner_id` 再比较。
具体驱动选型（`lib/pq` vs `pgx`）、schema 迁移脚本、精确的连接池参数这几项明确
排除在这次深化之外——前两项本身不需要代码环境但没有在没有工具链的情况下先拍板，
避免设计和实现脱节；连接池参数给了方向性建议而不是假装精确的数字。

selfheal 异常检测规则引擎的设计见 [docs/SELFHEAL.md](docs/SELFHEAL.md)——**落地顺序
全部四步已实现**（类型声明 + Rule 接口与三个规则 + Hook 订阅者/决策层 + main.go
的 `-selfheal` 开关，默认关闭）；**第7节补上了之前排除的回滚能力（工作区快照）
设计**——先确认了既有原则（沙箱执行器只保护已存在的 `.git`，从不自动创建），
延续它，不自动 `git init`；点出一个更根本的限制：`run_command` 的副作用大多发生
在工作目录之外，快照机制结构性地看不到、更不可能回滚，回滚能力只覆盖文件改动这
一个子集；具体实现方案选 `git stash create`（不污染用户提交历史，不出现在
`stash list` 里）。这部分仍然只是设计，没有写代码。
盘点发现设计文档第11节的落地方案建立在三个不成立的假设上：
Hook 总线（`kernel/hook.Bus`）零订阅者（selfheal 会是第一个真正消费者）；
`step.after`/`tool.after` 的 Hook payload 根本不携带检测规则需要的数据（`step.after`
只有步数、`tool.after` 只有工具名+成功与否，没有错误信息/耗时/token）；
`api.Tool.Irreversible` 字段从来没有被任何工具声明成 `true`，也没有任何逻辑读取它。
设计做了一处修正：规则真正要分析的数据改成读 `kernel/eventlog` 的会话事件日志
（已经落地，数据比 Hook payload 丰富得多），Hook 总线只负责"该检查一下了"的触发
时机。范围收窄到两类有真实数据支撑的规则（连续工具失败、token/耗时异常），"偏离
目标"（需要额外调模型）和"状态不一致"（需要工作区快照，而四个执行器都没有任何
快照机制）明确排除。决策层这次只接 Level 0/1（记录、原 agent 重试），Level 3
回滚依赖的工作区快照能力完全不存在，明确排除。
已实现：`kernel/api` 新增 `AnomalyKind`/`AnomalySignal`；新增 `plugins/selfheal` 包，
`Rule` 接口（纯函数，输入会话事件列表输出信号，不碰 Hook/会话——故意的，先把"检测逻辑
对不对"和"怎么触发""触发了怎么办"分开）+ 三个规则：`ConsecutiveToolFailure`（同工具
连续失败 N 次，"失败"判定同时看 `action != "allow"` 和 `result == ""`，覆盖"工具被
确认挡下"和"工具真的跑了但返回空结果/出错"两种情况）、`TokenSpike`/`SlowStep`（和会话
内此前几次调用的滑动平均比，需要至少 `MinSamples` 次历史样本才开始比较，避免样本太少
时误判）。`plugins/selfheal` 只 import `kernel/api`，没有引入对 `kernel/hook`/
`kernel/eventlog`/`kernel/session` 的依赖（那些是第③步才需要的），已用项目自带的
导入循环检测工具确认全项目无循环导入。

第③步（`plugins/selfheal/plugin.go`）接入时发现一个值得记录的真实接口落差：
`kernel/eventlog.Logger.LoadEvents(ctx)` 是绑死在某个固定 `SessionID` 上的
（每个 agent 自己的 `*eventlog.Logger` 实例），不能直接给 selfheal 用——Hook 触发时
收到的会话 ID 是运行期才知道的，不能提前绑定。改成直接依赖更底层的
`api.SessionLog`（`Load(ctx, sessionID)` 按任意 ID 查询），`main.go` 装配时传
`eventlog.StoreAdapter{Backend: ...}` 就能满足。`Plugin` 实现 `api.Plugin`（和
general/code/files/research 等场景包同一套装配机制），`Setup` 订阅 `step.after`
（读日志跑规则，命中就直接同步调用自己的 `anomaly.detected` 处理函数——不是真的
通过总线 `Emit` 第二次，因为这个插件目前是 `anomaly.detected` 唯一的订阅者，效果
完全一样，没有第二个订阅者的具体需求之前不提前设计"重新从总线广播"的复杂度）和
`anomaly.detected`（只做 Level 0 记录通过可选的 `OnAnomaly` 回调 + Level 1 原
agent 重试——复用 `kernel/session.Registry.Send` 的 Steer 路径，和 `loom steer`
命令走的是同一条路径）。新增 `plugins/selfheal/plugin_test.go`，用真实的
`*hook.Bus`/`*session.Registry` 驱动端到端场景（通过 `Bus.Emit` 真正触发，不是
直接调用内部方法），这是 Hook 总线第一次在测试里被真正用起来验证。

第④步接入 `cmd/loom/main.go`：`buildApp` 新增 `enableSelfheal bool` 参数，`run`/
`resume` 子命令都加了 `-selfheal` 标志（默认关闭）。`Plugin.Log` 用
`eventlog.StoreAdapter{Backend: st}` 包一层既有的 `*sqlite.Store`（和 `loop.App.EventLog`
用的是同一个实例，不是新开一份存储），`Plugin.Sess` 直接传 `buildApp` 里已经建好的
`*session.Registry`。续跑一个开着 `-selfheal` 跑起来的任务时需要在 `resume` 也传同一个
值——没有状态记录"这个任务当初是不是开着检测跑的"，由调用方自己保证一致。这条路径本身
没有新增测试（`cmd/loom` 包此前没有任何测试，`buildApp` 依赖真实文件 I/O 和环境变量），
仍然只经过静态审查。

会话日志作为唯一事实源的设计见 [docs/SESSION_LOG.md](docs/SESSION_LOG.md)——**落地顺序
全部五步已完成**。盘点发现设计文档"把 History 改成日志"
的前提是假的：`kernel/session`
从来没有 History 这个概念（`RunHistory` 的消息序列只是函数调用栈里的局部变量），
`sqlite.Store` 的 `events` 表是从未使用过的死 schema，`plugins/refine.Loop` 还有另一份
完全独立、互不相干的内存历史。这次是从零设计一个之前不存在的能力，不是改造存量。
已完成：`kernel/api` 新增 `SessionEvent`/`SessionLog` 类型；`plugins/store/sqlite` 新增
独立的 `session_events` 表，`AppendEvent`/`LoadEvents` 直接操作 `kernel/eventlog.Row`
（sqlite import eventlog，而不是反过来，延续 `ListFacts` 返回 `facts.Row` 的既有模式，
没有复用那张从未用过的 `events` 死表）；`kernel/eventlog.Logger`（四个 `LogXxx` 便捷
方法）+ `StoreAdapter`；`kernel/session.Agent` 新增 `Log` 字段并在四个节点记录事件；
默认开启（传 `*sqlite.Store`）。
`dag.Executor.runOne` 重放步骤历史（设计文档 2.5 节，复杂度最高的一步）**已完成**——
实现前发现 `eventlog.Logger.LogToolCall` 从来没记录原始 `ToolCall.ID`（回放时没法
把"发起调用"和"返回结果"两条消息配对，是先修的一个前置 bug），新增
`eventlog.Replay`（核心边界：带副作用但没跑完的工具轮次整轮丢弃，回放到上一个完整
状态）。`dag` 包为此 import 了 `kernel/api`（打破了它原来"不认识 api 类型"的约束，
包头注释如实记录），只接入普通 ReAct 循环路径，不接入 `plugins/refine.Loop`
（设计文档本来就排除了这条）。

**已修复的架构问题**：Plan Mode 原来对所有工具一刀切地 Deny（用户指出的设计问题），
见 [docs/PLAN_MODE.md](docs/PLAN_MODE.md)。新增 `api.Tool.ReadOnly` 字段
（和 `DefaultAction` 独立，不能互相替代——`put_fact` 声明 `DefaultAction: Allow`
但确实会写共享状态，如果复用 `DefaultAction` 当只读判断，Plan Mode 下会错误放行它），
`kernel/perm.Gate` 新增 `RegisterReadOnly`，`Decide` 改成"声明了 ReadOnly 的工具才
跳过 Plan Mode 的 Deny"。逐个核对了全部声明 `DefaultAction: Allow` 的工具，八个真正
只读的工具（`ask_user`/`read_file`/`list_dir`/`stat_path`/`web_search`/`fetch_url`/
`get_fact`/`list_facts`）补了 `ReadOnly: true`，`put_fact` 保持默认 `false` 并加了
说明注释。

**已修复的可靠性缺陷**：`dag.Executor.runOne` 里 `SaveStep` 的返回值之前被完全忽略
（用户报告发现）——一个步骤的 agent 本身跑成功了，`d.SetDone` 把内存状态标记成功，
但如果紧接着的 `SaveStep` 写入失败，这个失败会被悄悄吞掉：内存继续认为这一步成功，
任务可能最终整体标记成功，但数据库里这一步的记录还是旧状态（可能还是 running），
resume 时用这份过期数据重建 DAG 会和内存里真实发生过的事完全对不上。修复：`save`
现在会把 `SaveStep` 的错误原样返回，`runOne` 在成功路径的保存失败时把这一步在内存里
也降级成 `Failed`（让 `Executor.Run` 的 `d.Failed()` 检查能捕到它，使整个任务停下来，
而不是带着一个只存在于内存、从未真正持久化的"成功"继续往后走），并尝试把这个失败原因
也落库一次。新增 `Executor.OnSaveError` 回调（`main.go` 默认打到 stderr），新增
`plugins/orchestrate/dag/save_error_test.go` 覆盖降级、回调触发、失败时仍尝试二次
落库、`Saver` 本身健康时行为不变四种场景。

## 当前范围

### M0+M1+M2：内核骨架
- **内核**（`kernel/`）：插件宿主（`plugin`）、Slot 注册表（`slot`）、生命周期 Hook 总线（`hook`）、
  权限网关（`perm`，含 Plan Mode 和 personal/team 身份分层）、Session（`session`，含暂停/取消/
  Inbox 的 Steer/Interrupt）、最小 ReAct Agent Loop。
- **模型层插件**：OpenAI 兼容 Provider、KeyPool（轮询 + 分级冷却）、Router（预算感知的降级链）、
  层级 Budget。
- **存储插件**：SQLite（personal profile 默认实现，文档 12.3.1 节）。
- **场景包**：`pack.general`（通用问答 + ask_user 工具）。

### M3.5：沙箱执行器 + code 包（本次新增）
- **本地执行器**（`plugins/exec/local`）：实现 `api.Executor`，在指定根目录下跑命令，带超时、
  进程组整体 kill、输出截断、路径越界校验。`Isolated()` 诚实返回 `false`——这不是真正的沙箱隔离，
  只是朴素的本地执行，Docker/bwrap/Seatbelt 那种强隔离留给后续阶段。
- **`code` 场景包**（`plugins/pack/code`）：`read_file` / `write_file` / `run_command` 三个工具，
  注册了一个新的 `coder` agent。对应文档第 11 节"分析项目却被跑起来"的教训：
  `read_file` 声明默认 `Allow`，`write_file`/`run_command` 声明默认 `Confirm`——
  同一个包里的工具按各自的风险单独声明权限，不会因为同属一个包就一起放行。
- **权限网关修复**：`api.Tool` 加了 `DefaultAction`/`Declared` 字段，`buildAgent` 不再对所有工具
  硬编码 `Allow`，而是读取每个工具自己声明的默认策略；没声明的工具保守地按 `Confirm` 处理。

### M3：编排能力
- **意图分档**（`plugins/orchestrate/intent`）：Tier0 直答 / Tier1 单 Agent / Tier3 动态规划，
  规则匹配 + 模型兜底分类（文档第 5.1 节）。Tier2 模板 DAG 暂未接模板存储，先降级走 Tier3。
  模型兜底分类做了两层容错：瞬时错误（超时/限流）重试一次，解析模型输出时容忍标点和多余
  文字（不要求严格只回答一个词）；两层都失败就退回最安全的默认档 Tier1，不会因为分类失败
  就拒绝执行任务。
- **DAG 执行引擎**（`plugins/orchestrate/dag`）：步骤依赖校验（含环检测）、按依赖批次并发执行、
  落 Store、Steer 的"受影响下游节点"计算（文档第 5.2 节"双轨执行引擎"）。
- **单 Agent 工具并发预算**：一个模型响应包含多个并行工具调用时，`session.Agent` 使用固定
  Worker Pool 限制同时执行的工具函数数，默认上限为 4；`loop.App.MaxConcurrentTools`
  可由宿主装配时调整。需要确认或声明为不可逆的工具调用仍按原规则串行，结果按模型原始调用顺序
  返回。该预算独立于 Multi-Agent 子任务并发预算，不限制主 Agent 动态决定的委派任务数量。
- **动态规划器**（`plugins/orchestrate/planner`）：调用一次模型把任务拆成 JSON 步骤列表；
  失败后 `Replan` 把已完成步骤的结果和失败原因喂回模型，重新规划剩余步骤
  （文档第 11.2 节 Level 2，纠正动作走和普通步骤一样的 agent/权限路径）。
- **resume**：进程重启后，`loom resume <job_id>` 从 Store 里恢复已完成的步骤，只重跑未完成的部分
  （文档第 11.2 节"崩溃/中断"）。
- **Steer / Interrupt 控制端口**（`plugins/frontend/ctl`）：极简 HTTP 端口，支持运行期对单 Agent
  任务转向/中断，也支持对 DAG 任务重置某个步骤及其下游重跑。`loop.App.Steer` 内部自动判断
  目标任务是哪一种，调用方不需要预先知道（见下方"关于 Steer 统一"的说明）。

### 未实现（见文档第 10 节迁移路线，属于 M4 之后的阶段，详见 [TODO.md](TODO.md)）
模板 DAG 的加载器、spawn_agent（动态派生子 Agent 插入当前 DAG）、Browser/Computer Use、
wasm 级插件隔离（设计已深化，见 [docs/PLUGIN_ISOLATION.md](docs/PLUGIN_ISOLATION.md)
第3节——数据怎么跨 wasm 线性内存边界传递、和 process 级协议的对应关系、wazero/Extism
的分层关系都已经设计清楚，代码仍未开始，原因不变：新依赖、无法验证 `go.sum`）、
team profile 的 Postgres 存储后端（`IdentityScope` 仍是未生效占位的那部分指的是
`AuthMode` 字段本身，不是身份认证整体——`basic` 认证已经用 SQLite 实现，见下方）。
**team 身份认证（`basic`，用 SQLite 而不是等 Postgres）已经落地**：
`plugins/auth/basic.Provider` 实现 `api.IdentityProvider`，密码哈希没有引入
`golang.org/x/crypto`（bcrypt 需要新依赖，和 Postgres 是同一类障碍），改用标准库
`crypto/hmac`+`crypto/sha256` 实现的迭代 HMAC 派生（PBKDF2 算法本身的核心逻辑，
不是简化版）——诚实说明：这不是生产级密码哈希算法，只是比明文/不加盐哈希强得多的
最低合格线，`Iterations`/`Salt` 存进去是为将来升级到真正 bcrypt 留的路。
`plugins/store/sqlite` 新增 `users` 表 + `CreateUser`/`UserByName` 方法。
`Authenticate` 故意让"用户不存在"和"密码错误"返回完全相同的错误消息（防止用户名
枚举）。`CanApprove` 这次只做粗粒度角色判断（admin/approver 可批准，member
不可），按工具区分权限的细粒度规则留给以后（见 docs/TEAM_PROFILE.md 第3.3节已经
指出这需要先给 `Gate.Decide` 补结构化角色要求，范围更大）。
process 级插件隔离已经接到 `main.go`（`-plugin name=command arg1 arg2`，格式和
`-mcp` 一致，`run`/`resume` 都支持），并新增了可以真正跑起来的示例插件
`cmd/plugin-demo`（两个纯函数工具：数字符数、反转文本），见
[docs/PLUGIN_ISOLATION.md](docs/PLUGIN_ISOLATION.md) 第5/6节：
```bash
go build -o bin/plugin-demo ./cmd/plugin-demo
go run ./cmd/loom run -task "数一下这句话有多少个字符：你好世界" -plugin demo=./bin/plugin-demo
```
wasm 级隔离仍然只有设计（第3节），原因不变。
（refine 审查循环、真正的沙箱 Executor、MCP、OpenTelemetry 风格的追踪骨架已经完成，
Seam 三件套的接口文档化见 [docs/SEAMS.md](docs/SEAMS.md)、selfheal 异常检测规则引擎见
[docs/SELFHEAL.md](docs/SELFHEAL.md)、会话日志作为唯一事实源见
[docs/SESSION_LOG.md](docs/SESSION_LOG.md)，均已完成。）

## 构建与自动化验证

每次推送到 `main` 或提交 Pull Request，GitHub Actions 自动执行：

- `go vet ./...`
- `go test -race ./...`
- 构建 `cmd/loom` 和 `cmd/plugin-demo`
- 对 Linux、macOS、Windows 的 amd64/arm64 六个平台做交叉编译

最近一次完整通过记录：[CI run 47006756011](https://github.com/thkx/loom/actions/runs/47006756011)。

自动化集成测试覆盖 OpenAI 兼容 Provider、工作区文件工具、Planner/DAG 执行、SQLite 持久化与中断恢复；RAW-RAG 覆盖 workspace 隔离、索引重建、相邻事件证据组装、检索 trace、离线查询回归和 JSONL 导出。

这些测试使用本地 stub/provider，不依赖付费模型 API。真实线上模型的 tool-calling 兼容性、长任务表现和实际成本仍需在配置真实凭据的环境中验收。

正式发布由维护者推送 `v*` tag 触发，不会自动创建版本 tag。发布步骤见 [docs/RELEASING.md](docs/RELEASING.md)。

## 配置

两种方式任选，可以混用（`export` 的值始终优先于文件）：

**方式一：配置文件（推荐，不用每次重新 export）**

```bash
cp loom.env.example loom.env
vi loom.env   # 填入真实的 LOOM_API_KEY 等
go run ./cmd/loom run -task "用一句话介绍一下你自己"   # 自动读取当前目录下的 loom.env
```

`loom.env` 已经在 `.gitignore` 里，不会被提交。想用别的路径，加 `-env` 参数：

```bash
go run ./cmd/loom -env configs/prod.env run -task "..."
```

**方式二：环境变量**

```bash
export LOOM_API_BASE="https://api.openai.com/v1"
export LOOM_API_KEY="sk-..."
export LOOM_MODEL="gpt-4o-mini"
export LOOM_PLAN_MODEL="gpt-4o"   # 可选：给动态规划用更强的模型
```

想让 coder agent 操作某个真实目录，加 `-workdir`（默认是当前目录，且只能在这个目录之下读写/执行，
不能用 `..` 或绝对路径跳出去）：

```bash
go run ./cmd/loom run -task "给这个项目补一下单测" -agent coder -workdir /path/to/project

# 带代码审查循环的版本：生成后自动审查打分，不通过会带着问题重新生成，最多 3 轮；
# 每轮的分数会喂给 LinUCB，多跑几次之后它会倾向选表现更好的模型
go run ./cmd/loom run -task "实现一个 LRU 缓存" -agent coder_reviewed -workdir /path/to/project -ctl :8787

# 关掉 LinUCB，退回固定降级链
go run ./cmd/loom run -task "..." -no-linucb

# 学到的状态存在 -db 指定的文件里（默认 loom.db），换个文件就是另一份独立的学习状态
go run ./cmd/loom run -task "..." -db myproject.db

# 开启异常检测规则引擎（默认关闭，见 docs/SELFHEAL.md）
go run ./cmd/loom run -task "..." -ctl :8787 -selfheal
```

想让 researcher agent 能搜网页，三种后端任选一个配置：

```bash
# 免费、可自建，不需要 API key
export LOOM_SEARXNG_URL="https://searx.example.com"

# 或者用 Brave / Tavily 的商用 API（只配 key 默认当 Brave，想用 Tavily 显式指定 LOOM_SEARCH_PROVIDER）
export LOOM_SEARCH_API_KEY="..."
export LOOM_SEARCH_PROVIDER="tavily"   # 可选：显式指定 searxng / brave / tavily

go run ./cmd/loom run -task "查一下这个话题最新的进展" -agent researcher -ctl :8787
```

写文件、跑命令、MCP 工具、以及 researcher 的 ask_user 都需要人工确认/回答，任务会停下来等。
开着 `-ctl` 的情况下，另开一个终端处理：

```bash
loom approve                          # 列出等待审批的请求
loom approve <request_id> yes         # 批准（no 拒绝）

loom ask                              # 列出 agent 正在等回答的问题
loom ask <question_id> "回答内容"
```

接入 MCP 服务器（stdio 传输，比如官方的文件系统/Git MCP 服务器）：

```bash
go run ./cmd/loom run -task "..." -ctl :8787 \
  -mcp 'fs=npx -y @modelcontextprotocol/server-filesystem /tmp'
```

接上之后这些工具会注册成一个新的 "mcp" agent，工具名是 "服务器名__工具名"（双下划线）。

不设置 `LOOM_API_KEY`（两种方式都没配）也能编译和启动，只是模型调用会报错——用来验证内核装配本身是否正确。

## 运行

```bash
# Tier0/1：简单问题或单 Agent 任务
go run ./cmd/loom run -task "用一句话介绍一下你自己"

# 可能分档到 Tier3 动态规划的复合任务，并开启控制端口以便运行期 Steer
go run ./cmd/loom run -task "先调研一下这个话题，再写一份结构化的总结" -ctl :8787

# 另一个终端：对正在跑的任务转向（必须把 job_id 从第一个终端的输出里取到）
go run ./cmd/loom steer -ctl :8787 <job_id> "补充一个约束：总结控制在 300 字以内"

# 中断
go run ./cmd/loom steer -ctl :8787 -interrupt <job_id> ""

# 进程崩溃或被杀死后，从中断的 DAG 任务继续跑
go run ./cmd/loom resume <job_id>

# 导出当前工作区的 RAW-RAG 原始记录（JSONL + SHA-256 完整性校验，不覆盖已有文件）
go run ./cmd/loom memory export -db loom.db -workdir . -out loom-memory.jsonl
```

## 目录结构

```
loom/
├── cmd/loom/main.go          # run / resume / steer / approve / ask / memory export 等 CLI 子命令
├── kernel/
│   ├── api/        插件与内核之间的稳定契约（v1）
│   ├── plugin/      插件宿主：注册、Boot、Teardown
│   ├── slot/        扩展点注册表
│   ├── hook/        生命周期 Hook 总线
│   ├── perm/        权限网关（Plan Mode、personal/team 身份分层）
│   ├── session/     Agent Loop + 暂停/取消 + Inbox(Steer/Interrupt)
│   └── trace/       可观测性追踪骨架（span/属性/父子关系，LOOM_TRACE 开启）
├── plugins/
│   ├── model/openai/        OpenAI 兼容 Provider
│   ├── llm/{router,keypool,budget,bandit}/
│   ├── exec/local/          本地非隔离执行器
│   ├── exec/docker/         Docker/podman 隔离执行器（-sandbox docker/podman）
│   ├── exec/bwrap/          Linux bubblewrap 隔离执行器（-sandbox bwrap）
│   ├── exec/seatbelt/       macOS sandbox-exec 隔离执行器（-sandbox seatbelt）
│   ├── web/                 网页搜索（SearXNG）+ 抓取（带 SSRF 防护）
│   ├── facts/               FactStore 适配器（把 sqlite.Store 包成 api.FactStore）
│   ├── approval/            真正阻塞等待的审批器 + Asker（ask_user 的交互实现）
│   ├── store/sqlite/        personal profile 默认存储（含步骤级状态，用于 resume）
│   ├── pack/general/        示例场景包（ask_user 归属在这里，research 包复用）
│   ├── pack/memory/        workspace-scoped RAW-RAG memory_search 工具
│   ├── pack/code/           读写文件 + 跑命令，按工具分级声明权限
│   ├── pack/files/          list_dir / stat_path，通用文件只读工具
│   ├── pack/research/       web_search / fetch_url / put_fact / get_fact / list_facts
│   ├── pack/mcptools/       把已连接 MCP 服务器的工具注册成一个 "mcp" agent
│   ├── mcp/                 MCP 客户端（stdio + HTTP 传输，initialize 握手 + tools/list + tools/call）
│   ├── refine/              生成→校验→修改循环（coder_reviewed agent 用它）
│   ├── llm/bandit/          LinUCB + Thompson Sampling + 任务分类器 + 决策日志/离线评估（OPE）
│   ├── orchestrate/
│   │   ├── intent/          意图分档（Tier0-3 分类器）
│   │   ├── dag/             DAG 结构、校验、执行、Steer 影响范围计算
│   │   ├── planner/         动态规划 + replan
│   │   └── loop/            顶层编排 App：串联分档 → 执行 → replan/resume
│   └── frontend/ctl/        运行期 Steer（统一 Tier1/DAG）/审批/问答的 HTTP 控制端口
├── loom.env.example          配置文件模板，复制为 loom.env 后填真实的 key
└── docs/Loom_架构重设计.md   设计文档（含成熟度路线图、同类项目对比等）
```

## agentflow 迁移进度

| 模块 | 状态 |
|---|---|
| 模型层（Router/KeyPool/Budget/Provider） | ✅ 已迁移 |
| 存储（SQLite） | ✅ 已迁移 |
| 单 Agent ReAct Loop | ✅ 已迁移 |
| 沙箱执行器 + code 包 | ✅ 已迁移（本地非隔离版本），本轮补上了 Docker/podman 隔离，见下方说明 |
| **审批 UI**（真正阻塞等待人工确认，而不是返回一句提示） | ✅ 本次新增（`plugins/approval`） |
| **files 包**（list_dir/stat_path） | ✅ 本次新增 |
| **research 包**（web_search/fetch_url/put_fact/get_fact/list_facts） | ✅ 本次新增 |
| **网页抓取的 SSRF 防护**（拒绝内网/回环/云元数据地址，防 DNS rebinding） | ✅ 本次新增，安全逻辑原样迁移，没有削弱 |
| **ask_user 的真正交互**（阻塞等待回答，而不是直接返回"已记录"） | ✅ 本次新增（`plugins/approval.Asker`） |
| **真正的沙箱隔离**（Docker/podman/bwrap/Seatbelt） | ✅ 全部完成（`plugins/exec/{docker,bwrap,seatbelt}`），四种执行器任选，见下方说明 |
| **MCP 客户端 + mcptools 包**（stdio + HTTP 传输，新版/旧版协议协商，sampling/elicit/订阅通知） | ✅ 本次新增（`plugins/mcp`），本轮补上了新版无状态协商（server/discover）、sampling（服务器请客户端代为调用模型）、elicitation（服务器向用户提问）、Watch 订阅通知，见下方说明 |
| **refine 审查循环**（generate → review，带 coder_reviewed agent） | ✅ 本次新增（`plugins/refine`） |
| **LinUCB 模型路由**（按反馈学习排模型顺序，Thompson Sampling 兜底） | ✅ 本次新增（`plugins/llm/bandit`），状态持久化到 SQLite 的 `policy_state` 表，启动读回 + 按次数/定时/后台协程/正常退出四道保险自动保存 |
| **任务分类器**（规则→缓存→小模型兜底，给 LinUCB 的特征向量用真实的 category/difficulty/needs_tools） | ✅ 本次新增（`plugins/llm/bandit/classifier.go`），连带修复了一个更大的 bug：见下方说明 |
| **决策日志 + 离线评估（OPE）**（IPS/SNIPS/DR，`loom ope`） | ✅ 本次新增（`plugins/llm/bandit/decision.go`+`ope.go`，`plugins/store/sqlite/decisions.go`），见下方说明 |
| 搜索后端（SearXNG + Brave + Tavily） | ✅ 本次补全（`plugins/web/search.go`），三种后端通过同一个 Searcher 接口切换 |
| 任务内共享状态按 job 隔离 | ✅ 本次修复（见下方说明） |
| **可观测性追踪骨架**（`LOOM_TRACE`，模型调用/DAG 步骤/ReAct 循环/工具调用的 span） | ✅ 本次新增（`kernel/trace`），不是真正接入 OpenTelemetry Collector，见下方说明 |

> **关于 MCP**：stdio 和 Streamable HTTP 两种传输都支持，`-mcp name=http://...` 或
> `https://...` 走 HTTP 传输，否则走 stdio；HTTP 传输需要鉴权头时设置环境变量
> `LOOM_MCP_HTTP_HEADERS_<NAME>`（格式见 `loom run` 的 usage）。
>
> **协议协商**（`plugins/mcp/client.go` 的 `negotiate`）：先试旧版 `initialize` 握手——
> 目前绝大多数部署的 MCP 服务器都是旧版，这样对最常见的情况最快；服务器回"方法不存在"
> 类错误才改试新版无状态协议 `server/discover`。两种协议都能连上，差别只是"猜错一次要
> 多一次往返"。
>
> **sampling**（服务器请客户端代为调用模型，规范已标记不推荐但仍有服务器在用）和
> **elicitation**（服务器向用户提问，表单或链接两种模式）都需要传输层支持"服务器主动
> 发消息给客户端"：stdio 上任何时候都可以（见 `transport.go` 的 `onRequest`），HTTP 上
> 利用 Streamable HTTP 的 SSE 响应体——服务器在等待期间的流里插入请求，客户端单独 POST
> 回复，不打断原来在等的那次调用（见 `http_transport.go` 的 `readSSEServing`）。
> 两者默认都不声明支持：`main.go` 把它们接到已有的基础设施上——elicitation 转成一个
> 文本问题交给 `approval.Asker`（和 `ask_user` 工具走同一套阻塞问答机制，结构化表单被
> 压扁成"字段名=值"逐行文本，不做字段级类型校验），sampling 接到 `router.Router.Do`
> （和 agent 自己的模型调用走同一个 Router，受同样的预算限制），见
> `plugins/pack/mcptools/adapters.go`。
>
> **订阅通知**（`Watch`，工具/资源/提示词列表变化的主动推送）：stdio 上通知本来就会
> 出现在主读循环里；HTTP 上要单独 GET 打开一条 SSE 流，服务器不提供（404/405）时
> `IsStreamUnsupported` 能判断出来，调用方应该退回定时轮询而不是报错重试。
> 这一版只支持 `tools` 的 `list_changed` 通知——没有迁移 resources/prompts 的完整支持，
> 因为 `mcptools` 包目前只暴露工具，没有相应的资源/提示词 pack 需要这些通知。
>
> 第三方 MCP 工具默认声明需要人工确认，不盲目信任其自称的只读/写入标注。

> **关于 refine**：`coder_reviewed` 是生成（`coder` agent，带全部工具）→ 校验（独立的一次模型
> 调用，输出 JSON 打分，不经过任何 agent/工具）→ 不通过就把问题和建议塞回对话历史再生成一轮，
> 最多 3 轮或连续两轮分数不提升就停。校验路由可以配 `LOOM_REVIEW_MODEL` 换一个和生成不同的模型，
> 避免"同一个模型自己审查自己"。

> **关于 LinUCB**：每个 (route, model) 一个岭回归，用 softmax + ε-greedy 混合出概率分布再采样，
> 不是每次都选分数最高的那个，持续保留探索。默认开启，`-no-linucb` 关闭退回固定顺序。
> 只有会调用 `Router.Feedback` 的调用方（目前只有 `coder_reviewed`）才会真正产生学习信号；
> 没有反馈来源的路由，LinUCB 和固定顺序效果一样。
>
> **本次修的一个比"分类器用关键词猜测"更大的 bug**：之前 `Router.Do` 从来没有调用过
> `bandit.WithFeatures` 把特征向量放进 `ctx`——`BuildFeatures`/`WithFeatures` 两个函数都
> 导出了，但没有任何调用方真正用过它们，`LinUCB.Order`/`Feedback` 读到的永远是空特征，
> 等于 LinUCB 配了 `Policy` 也完全没有学习效果，退化成"没有特征就退回 Fallback 或固定顺序"
> 的静默降级。现在 `Router.Do` 自己在排序之前构造特征、调用 `WithFeatures`，调用方
> （`kernel/session.Agent`）完全不需要知道 bandit 的存在。
>
> 还有一层要处理：`Feedback` 通常在跟产生它的 `Do`不同的 `ctx` 里被调用（比如
> `refine.Loop.OnRound` 用的是 `context.Background()`），特征没法通过 ctx 从 `Do` 带到
> `Feedback`。解法是 `Router` 自己按 `(route, model)` 短期缓存 `Do` 用过的特征（10 分钟
> TTL），`Feedback` 查表取回来再放进它自己的 ctx——调用方的签名完全不用变。
>
> 分类器（`plugins/llm/bandit/classifier.go`，原样迁移 agentflow `llm.Classifier` 的
> "规则→缓存→小模型兜底"）给出真实的 category/difficulty/needs_tools/confidence，
> 配置了就用 `BuildFeaturesFromDecision` 构造特征（`router.Router.Classifier` 字段），
> 没配置时退回 `BuildFeatures` 的关键词猜测。分类器自己调模型要经过 `Router.Do`
> 走配额/预算/key 轮换这套逻辑，但 `Do` 又会在一开始调用分类器——用
> `router.WithNoClassify(ctx)` 标记"这次调用不要再分类一次"断开递归。
>
> 学到的参数（岭回归的 A/b 矩阵）存进 `-db` 指定的 SQLite 文件，`sqlite.Store` 实现了
> `bandit.StateStore` 接口（`SaveState`/`LoadState`，对应 agentflow 的 `policy_state` 表）。
> 四道保险尽量减少丢失的学习进度：① 启动时读回；② 每 5 次 `Feedback`，或者距上次保存超过
> 2 分钟（先到者触发），顺便存一次；③ 另开一个后台协程每 2 分钟无条件存一次，兜底"长任务里
> 一次 `Feedback` 都没发生"的情况；④ 正常退出（命令跑完、Ctrl+C）时最后再存一次。
> `kill -9` 等强杀依然会丢最近一小段时间的进度，但窗口从"整个进程生命周期"缩小到了"几分钟"。
> `SaveTo` 在持锁状态下深拷贝 `Arms` 再在锁外序列化，避免后台协程和正常的 `Feedback`
> 调用并发读写同一份切片。

> **关于沙箱隔离**：`-sandbox docker`（或 `podman`）让 `run_command` 的每条命令在一个用完
> 即删的容器里执行：只挂载 `-workdir` 指定的目录（`.git` 只读）、默认断网（`-net` 改）、
> `--read-only` 只读根文件系统、`--cap-drop ALL`、`no-new-privileges`、非 root 用户，
> 还可以用 `-mem`/`-cpus`/`-pids` 限制资源。必须配 `-image`，启动时检查 docker/podman
> 是否可用、镜像是否存在，检查失败直接退出，不会静默退回不隔离执行。
> 去掉的是 agentflow 原版里和 Go 工具链绑死的部分（`GOPATH`/`GOMODCACHE` 等环境变量、
> `internal/lang.Toolchain` 探测）——Loom 的 `code` 包是语言无关的，`run_command` 可以是
> 任何命令，不应该替特定语言的工具链做假设，环境变量全部交给 `-mem`/`Env` 之类的配置显式声明。
> `bwrap`（Linux 的 bubblewrap）和 Seatbelt（macOS 的 `sandbox-exec`）两种更轻量的隔离
> 没有迁移：它们比 Docker 更依赖"知道要隔离的是什么工具链"（需要探测 `GOROOT`、单独放行
> Go 二进制的路径），照搬到语言无关的场景意义不大；真的需要免 Docker 的隔离时，这是
> 留给后续阶段的方向。
>
> **自检**（`Check` 里的 `selfCheck`）：配置参数写对了不代表运行时真的生效（比如某些
> Docker 配置下 `--read-only` 被忽略，或者守护进程本身是特权模式跑的），所以 `Check`
> 会真的起一个临时容器验证——在容器内尝试写根文件系统（非挂载点、非 `/tmp`）应该失败，
> 验证 `--read-only` 真的生效；`Network` 为空或 `"none"` 时还会验证容器内确实连不上外网。
> 任何一项自检失败都当作 `Check` 失败直接退出，不会静默放行。自检用的是独立的临时工作区，
> 不会污染 `-workdir` 指定的真实目录。

> **关于 bwrap/Seatbelt**：`-sandbox bwrap`（Linux，`plugins/exec/bwrap`）和
> `-sandbox seatbelt`（macOS，`plugins/exec/seatbelt`）原样迁移了 agentflow 的隔离机制，
> 但去掉了和 Go 工具链绑死的部分（`GOROOT` 探测、`internal/lang.Toolchain`、
> `GOPATH`/`GOMODCACHE` 等专属环境变量）——两种策略本身的收紧方式刚好相反，去语言化的
> 难度也不一样：
> - **bwrap** 默认禁止、按需放开（`--unshare-all` 之后显式 `--ro-bind` 需要的路径），
>   原版要单独探测并挂载 Go 的安装目录；去语言化的做法是把系统目录（`/usr`、`/bin` 等）
>   整体只读挂载进去——命令需要的工具链二进制本来就在这些路径或者它们的符号链接下，
>   不需要知道具体是哪种语言。
> - **Seatbelt** 默认允许、按需收紧（`(allow default)` 之后用 `deny` 规则限制），这个
>   方向天然更容易语言无关——不管命令是什么，"禁止写入 except 工作区/缓存/临时目录"
>   "禁止读取用户主目录"这些规则都不需要知道命令是什么语言，去掉 `GoRoot` 字段和
>   Go 专属环境变量就是全部要做的。
>
> 两者都做了运行时自检（和 Docker 一样的思路）：bwrap 验证只读挂载的系统目录确实写不进去、
> 断网确实生效；Seatbelt 验证沙箱内确实读不到用户主目录、断网确实生效。
>
> 局限（和 agentflow 原版一致，原样保留）：bwrap 本身不限制内存/CPU/进程数，只有检测到
> 可用的 systemd 用户会话时才能通过 `systemd-run` 加上去；Seatbelt 完全没有资源限制
> （macOS 没有 cgroup），`-mem`/`-cpus`/`-pids` 对它无效，`buildExecutor` 配置了会打印
> 警告而不是静默忽略。

> **关于决策日志 + 离线评估**：开着 LinUCB 时，`router.Router.Do` 每次选模型都会调用
> `LinUCB.OrderProbs`（`bandit.ProbPolicy` 接口，`Policy.Order` 的扩展版，多返回这次用的
> 概率分布 `π(a|x)` 和实际抽中的模型）写一条 `bandit.DecisionLog`，`Feedback` 拿到奖励后
> 回填 `Executed`/`Quality`/`Cost`/`Reward`。两次都是整行 `INSERT OR REPLACE`
> （`sqlite.Store.WriteDecision`），`Feedback` 回填时会先把 `Do` 存的那份完整决策对象
> 原样取回来再改要改的字段，不会把 `Cands`/`Probs` 冲成空值。
> `loom ope` 用攒下来的日志做离线评估（迁移 agentflow `internal/llm/ope.go` 的算法，一行
> 没改）：按路由分组、按时间切成训练/测试集，训练集上拟合一个奖励模型（`FitRewardModel`，
> 结构和 LinUCB 的岭回归一样）、回放训练出一个独立的 LinUCB（`ReplayTrain`），在测试集上
> 对几个候选策略（始终用某模型、规则按 hard/needs_tools 二选一、回放出的 LinUCB 贪心版）
> 算 DM/IPS/SNIPS/DR 四种估计量，DR 额外给 95% bootstrap 置信区间。
> `ValidateLogs` 会丢弃不一致的记录（概率不归一、动作不在候选里、特征维度不对、链上第一个
> 模型失败换了后备模型导致 `Executed != Action`），每条路由至少要攒够 20 条有效记录才会跑。
> 预算吃紧触发的价格降级排序不写决策日志——那时候排序依据是价格不是策略的概率分布，
> 写了会是假数据，污染评估结果。
> `-strong`/`-cheap` 不指定时按单价自动挑候选里最贵/最便宜的模型（`strongCheapByPrice`，
> 原样迁移 agentflow 的逻辑）：用和 `buildApp` 同一组 `LOOM_MODEL`/`LOOM_PLAN_MODEL`/
> `LOOM_REVIEW_MODEL` 环境变量单独建一个只查价格的 Router（`buildPriceOnlyRouter`，
> Provider 是个不会被调用的占位函数，不需要真的有 API key）；读不到完整配置时退回候选链
> 第一个（重复用），`RuleHard` 对照策略会在 strong==cheap 时自动跳过，不会拿一个没意义的
> 规则污染评估结果。

> **关于 Steer 统一**：`loop.App.Steer(jobID string, opts SteerOptions)` 替代了原来
> `Steer`（Tier1）/`SteerDAG`（Tier3）两个分开的方法，内部查 `runningDAGs` 判断
> `jobID` 当前是不是动态规划任务：是就必须指定 `opts.Step` 走 `dag.DAG.Reset`，不指定
> 直接报错；不是就走原来的 Inbox 排队/转向/中断，指定了 `opts.Step` 同样直接报错。
> `SteerDAG` 保留作为 `Steer` 的瘦封装，不破坏已经依赖这个方法名的代码。
>
> 调研这个统一方案时发现了一个比"两套机制概念不一致"更实质的 bug：DAG 任务的顶层
> `session.Session`（`runDAG` 用 `a.Sess.Start` 注册过）的 Inbox 从来没有被轮询过——
> `dag.Executor.runOne` 给每个步骤开的是独立的子会话（`job+":"+stepID`），真正被
> `AgentRunner.Run` 轮询的是子会话自己的 Inbox。这意味着之前对一个 DAG 任务调用
> `Steer(jobID, text, false)`（不带 `-step`）会"成功"返回却什么也不会发生——消息确实
> 被放进了 `jobID` 的 Inbox，但没有任何代码会去读它。统一之后这种调用会直接收到明确的
> 错误，而不是静默无效。
>
> `runningDAGs` 这张表本身也有一个独立的并发安全修复：之前跨 goroutine 读写
> （`trackDAG`/`untrackDAG` 由跑任务的 goroutine 写，`Steer`/`SteerDAG` 由处理 HTTP
> 请求的 goroutine 读）没有加锁，是真实的数据竞争；现在 `App` 加了 `dagMu sync.Mutex`
> 保护这张表，`dagFor` 是统一的读入口。

> **关于可观测性追踪骨架**：`kernel/trace` 不是接入 `go.opentelemetry.io/otel` 本身——
> 这个开发环境没有 Go 工具链，没法真的跑一次 `go get`/`go mod tidy` 验证新依赖的模块
> 版本能解析、`go.sum` 条目是对的；手写一个可能哈希不对的 `go.sum` 条目，一旦错了会在
> 用户环境里直接编译失败，风险比"没有真正的 OTel"更大。这里做的是一个零依赖的追踪
> 骨架，接口形状贴近 OTel 的核心概念（`Start`/`End`、属性、父子 span、可插拔的
> `Exporter`），真的要接 OTel Collector 时只需要写一个把 `*trace.Span` 转成 OTel SDK
> span 的 `Exporter` 实现，不需要改任何调用方代码。
>
> `trace.Start(ctx, name, attrs...)` 返回带着新 span 的 `ctx`；如果 `ctx` 里已经有一个
> 活跃 span（上层调用者也用了 `trace.Start`），新 span 会作为它的子 span（同一个
> TraceID，`ParentSpanID` 指向父 span），不需要手动维护父子关系，只要把 `trace.Start`
> 返回的 `ctx` 一路往下传。已经接上的关键路径：
> - `router.Router.Do`（一次模型调用，记路由和实际选用的模型）
> - `dag.Executor.Run`（整次 DAG 执行）/`runOne`（每个步骤，挂在 `Run` 的 span 下面）
> - `session.Agent.RunHistory`（一次 ReAct 循环，`Router.Do` 的 span 会自然挂在它下面）/
>   `execTool`（一次工具调用；拒绝/审批不通过不算 span 的 error——那是设计上的预期路径）
>
> 默认关闭（`NoopExporter`，几乎零开销：只多分配一个结构体和生成两个随机 ID，没有 IO）。
> `LOOM_TRACE=stderr` 每个 span 结束时打一行 JSON 到标准错误；`LOOM_TRACE=path/to.log`
> 追加写入文件。字段名贴近 OTel 习惯叫法（`trace_id`/`span_id`/`parent_span_id`/
> `duration_ms` 等），方便以后要落盘转发到 OTel Collector 时不用大改格式。

> **关于任务隔离的修复**：加了 `kernel/api.WithJobID`/`JobIDFrom`，把当前任务 ID 放进 `ctx`
> 传给工具的 `Fn`，`research` 包的 `put_fact`/`get_fact`/`list_facts` 不再固定传空字符串。
> 有一个容易踩的坑：DAG 的每个步骤跑在一个 `"job:step"` 的子会话里，如果直接拿子会话自己的 ID
> 当 job id，facts 会按步骤隔离，"研究步骤写、后续步骤读"这种跨步骤共享就会失效——
> 所以顶层任务 ID 是在 `loop.App` 的三个入口（`runSingleAgent`/`runDAG`/`Resume`）显式设进 `ctx`
> 的，`kernel/session.Agent.execTool` 只在 `ctx` 里还没有 job id 时才用子会话 ID 兜底，
> 不会覆盖调用方已经设好的值。

## 已知限制（不是 bug，除非专门标注）

- Planner 的 JSON 解析只做了最基础的容错（提取第一个 JSON 数组，解析失败就直接报错），
  没有重试；意图分类器的模型兜底已经做了重试和宽松解析（见上面的测试覆盖说明），这里还没跟上。
- Steer 已经统一成一个方法（`loop.App.Steer(jobID, SteerOptions)`）：内部查
  `runningDAGs` 判断目标是 Tier1 还是 DAG 任务，自动走 Inbox 或 Reset，调用方不需要
  预先知道任务分到了哪个 Tier——调研过程中发现并修复了一个真实缺陷：之前对一个 DAG
  任务不带 `-step` 调用 Steer 会"成功"但什么也不会发生（文本被塞进一个没有任何代码会
  去轮询的顶层 Inbox），现在会直接返回明确的错误。详见 [PLAN.md](PLAN.md) 阶段二 2.2。
- `loom ope` 的 `-strong`/`-cheap` 不指定时按单价自动挑最贵/最便宜的模型
  （`strongCheapByPrice`，见上面"关于决策日志"的说明），查不到价格表时才退回候选链第一个。
- Docker 沙箱执行器的 `Check` 会真的起一个临时容器验证 `--read-only` 和断网确实生效
  （见上面"关于沙箱隔离"的说明），但没有像 agentflow bwrap/Seatbelt 版本那样做更深的自检
  （比如确认读不到主目录——Docker 场景下主目录本来就不会被挂载进容器，这项自检对 Docker
  意义不大，所以没有照搬）。
- `dag.Executor.Run` 并发执行同一批次的步骤时的数据竞争已经修复：`DAG` 现在用
  `sync.RWMutex` 保护所有 `Step` 字段的读写，外部代码应该通过 `DAG` 的方法
  （`State()`/`SetRunning()`/`SetDone()`/`SetFailed()`）访问状态，不要直接读写
  `*Step` 的 `Status`/`Output`/`Error` 字段——这几个字段仍然是导出的（`StepRow`/
  `Resume` 等构造场景需要直接赋值），但那些场景都发生在执行开始之前，不涉及并发。
