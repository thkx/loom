# Loom 后续工作计划

本文档是 Loom 剩余工作的执行计划，基于 [TODO.md](TODO.md) 的待办清单排出顺序和验收标准。

## 当前有效计划（2026-12-27）

当前只推进以下五条主线：Artifact 生命周期故障注入审查、RAW-RAG 人工 corpus 与质量基线、
Observability 事实链路补全、审批/真实外部副作用强杀恢复验收，以及 team/deployment 产品化。
本节和 [TODO.md](TODO.md) 的“当前有效状态”优先于下方历史阶段中的旧状态描述；下方阶段记录
保留设计依据、已完成工作的验收标准和变更轨迹，不再作为新的重复待办。

文档判定规则见 [docs/DOCUMENT_STATUS.md](docs/DOCUMENT_STATUS.md)，当前审计见
[docs/CURRENT_STATUS_AUDIT.md](docs/CURRENT_STATUS_AUDIT.md)。
[agentflow](kg://entity:02f1833e5435) 核心迁移、健壮性改进、首批单元测试已经完成并通过本地
`go build`/`go test` 验证（见下方"已完成"）。**阶段一**（补测试空白）、**阶段二**
（DAG 并发安全 + Steer 统一）、**阶段三**（bwrap/Seatbelt 沙箱）、**阶段四的 OpenTelemetry
部分**（追踪骨架，见该小节"和原计划不同的地方"）已完成，见各自小节的状态标注。

**强制约定**（本计划本身，以及之后每一项工作完成时都要遵守）：
1. **每次写完代码都要更新文档**——至少同步 `README.md`（新增/变更的功能说明、用法示例）
   和 `TODO.md`（勾掉完成项、如果发现新问题就补一条）；涉及设计取舍的，补一段解释"为什么
   这么做、放弃了什么方案"，不是只写"做了什么"。
2. **每次写完代码都要有测试**——新增的纯逻辑（图算法、解析、校验、协议编解码）要有单元测试；
   依赖外部环境（真实 Docker、真实模型 API、真实文件系统并发）的部分，测试覆盖不到的地方要
   在文档里写清楚"这部分没有自动化测试覆盖，需要人工验证"，不能假装覆盖到了。
3. **本地验证优先于静态审查**——这次环境没有 Go 编译器时只能做括号平衡、导入依赖图这类静态
   检查，但它们不能代替真正的 `go build`/`go test`。只要有本地 Go 环境，每个阶段完成后都要
   实际跑一次 `go build ./... && go test ./... -race`，而不是只做静态审查就宣布完成。

**2026-12 里程碑**：用户第一次在本地跑了完整的 `go build` + `go test ./...`（覆盖全部
包，不是之前零散的几个包）。`go build` 发现并修复一处真实编译错误
（`loop.JobStore` 缺 `SaveStep`，见 [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md)
第2.1节）；`go test` 跑出四个真实失败并全部修复（`kernel/session` 的日志/replay
契约违反、`plugins/exec/seatbelt` 的一处测试断言错误+一处真实安全缺陷+一处测试
期望值计算顺序错误、`plugins/llm/router` 的单 key 重试/冷却期互相打架），详见
[README.md](README.md) 对应章节。这次验证之后，大量此前只经过静态审查的包
（`kernel/coord`/`eventlog`/`perm`、`plugins/approval`/`exec/bwrap`/`exec/docker`/
`llm/bandit`/`mcp`/`orchestrate/dag`/`intent`/`loop`/`pluginproc`/`pluginproc/sdk`/
`refine`/`selfheal`/`store/sqlite`）现在都确认 `go test` 通过——这是这份计划第3条
强制约定第一次被真正兑现到这个规模，不是继续停留在"没有 Go 工具链所以只能静态审查"。

## 已完成（供参照，不是本计划的工作范围）

- agentflow 核心能力迁移：模型层、SQLite 存储、ReAct Loop、沙箱执行器（本地 + Docker/podman）、
  审批 UI、files/research 包、MCP 客户端（stdio+HTTP 传输、新旧协议协商、sampling/elicit/
  订阅通知）、refine 审查循环、LinUCB 模型路由、任务分类器、决策日志 + 离线评估（OPE）、
  搜索后端（SearXNG+Brave+Tavily）、任务隔离修复
- 健壮性改进：意图分类器容错重试、`loom ope` 按价格自动选模型、Docker 沙箱运行时自检
- 单元测试：`dag`/`intent`/`exec/docker`/`llm/bandit`/`approval`/`mcp`/`llm/router`/
  `refine`/`orchestrate/loop`/`exec/bwrap`/`exec/seatbelt` 十一个包
- **阶段二 2.1** DAG 并发安全修复：`DAG` 加锁 + 状态访问方法化
- **阶段二 2.2** Steer 机制统一：`loop.App.Steer` 统一 Tier1/DAG 两条路径，顺带修复了
  一个真实缺陷（DAG 任务不带 `-step` 之前会静默无效）和 `runningDAGs` 的并发安全问题
- **阶段三 3.1** bwrap/Seatbelt 沙箱：`plugins/exec/{bwrap,seatbelt}`，去掉了 Go 工具链
  绑定，都有运行时自检
- **阶段四** OpenTelemetry 部分：`kernel/trace` 零依赖追踪骨架，覆盖模型调用/DAG 步骤/
  ReAct 循环/工具调用四条关键路径，`LOOM_TRACE` 开启导出
- 本地验证：`go build`/`go test` 通过（修复了 2 处真实编译错误），本地验证成功

## 新增方向：Agent 可观测性（架构基线已建立）

Agent 可观测性是 Runtime 的基础能力，不只是 Insights 图表。现有实现已经具备 append-only Session Event、分层 trace span/Exporter、SQLite 脱敏 projection、只读 ExecutionView 和单 Job 时间线；当前重点是审计覆盖缺口与关联链路，而不是重复造一套事件系统。

设计基线与交付顺序见 [docs/AGENT_OBSERVABILITY.md](docs/AGENT_OBSERVABILITY.md)。实施分为：
1. 审计现有事件/span 覆盖和 parent/child trace correlation；
2. 补充缺失的分类、计划修订、任务状态、恢复/最终化等结构化事实；
3. 在默认 Noop 保持不变的前提下接入 opt-in 本地 JSONL trace sink（有界存储/轮转）；
4. 将阶段、决策原因、耗时和失败结果呈现在现有 ExecutionView；
5. 基于持久化事实构建跨 Job Insights；
6. 通过动态 replan、部分失败、超时、取消、恢复和未知工具结果验证。

不采集或展示隐藏 chain-of-thought；只记录面向用户/运维的短 reason code 与结构化决策摘要。遥测不默认上传远端，也不得改变 Job 恢复和副作用安全语义。

---

## 阶段一：补齐测试覆盖的明显空白（优先级：高）—— ✅ 已完成

`router`/`refine`/`mcp`/`approval` 四个包当时完全没有测试。现在都用假的 Provider/Transport
覆盖了核心逻辑，不需要真实外部服务。

### 1.1 `plugins/llm/router` —— ✅ 已完成（`router_test.go`）
- [x] `Router.Do` 的候选链排序：预算吃紧时按价格降级 vs 正常时用 Policy.Order
- [x] `Router.Do` 的 key 轮换和重试（`callModel` 对 `RetryableError` 的处理）
- [x] `Router.Feedback` 的决策日志回填（`featureCache`/`recallPendingDecision` 的往返）
- [x] 分类器递归断开（`WithNoClassify` 确实阻止了分类调用自己分类自己）

### 1.2 `plugins/refine` —— ✅ 已完成（`refine_test.go`）
- [x] `Loop.Run` 的生成→校验→修改循环：校验通过/不通过/连续两轮不提升分数三种路径
- [x] `LLMVerifier` 的 JSON 打分解析（包括解析失败时的兜底行为）
- [x] `OnRound` 回调确实拿到了真实使用的模型别名（不是 agent 名字）

### 1.3 `plugins/mcp` —— ✅ 已完成（`client_test.go`/`elicit_test.go`/`sampling_test.go`/`manager_test.go`）
- [x] 协议协商：`negotiate` 在旧版 initialize 返回"方法不存在"时正确切换到 `server/discover`
- [x] `elicit.go`/`sampling.go` 的参数解析和校验（表单字段类型解析、拒绝带工具的采样请求等）
- [x] `ListTools` 的分页逐页拉取
- [x] `ToolName`/`splitToolName` 的往返一致性
- **实现笔记**：用了一个 `fakeTransport`（直接实现 `transport` 接口，`call`/`notify`/
  `setNotify`/`close` 四个方法都是可配置的回调），不需要真实启动子进程或开 HTTP 服务器——
  这和原计划的验收标准一致，`Client` 的协商/解析逻辑本身就该和传输层解耦测试。

### 1.4 `plugins/approval` —— ✅ 已完成（`approval_test.go`/`asker_test.go`）
- [x] `Approver.Request`/`Resolve` 的阻塞等待、超时、ctx 取消三种路径
- [x] `Asker.Ask`/`Answer` 同样三种路径
- **实现笔记**：`Request`/`Ask` 跑在单独的 goroutine 里，测试要先轮询等到请求真的进了
  `Pending()` 才能调 `Resolve`/`Answer`，否则会有"请求还没来得及注册就去确认"的时序竞争——
  加了 `waitForPending`/`waitForAskerPending` 两个小助手做有限时间的轮询等待，而不是固定
  `time.Sleep`（那样会偶尔在慢机器上 flaky，或者在快机器上白等）。

---

## 阶段二：已知的架构性缺陷修复（优先级：中）

### 2.1 `dag.Executor.Run` 并发安全 —— ✅ 已完成
**问题**：同一批次的多个步骤并发执行（`go func(st *Step) { e.runOne(parent, d, st) }`），
但 `*Step` 的字段读写（`Status`/`Output`/`Error`）没有加锁。`d.Done()`/`d.Failed()`/
`d.Ready()` 在主 goroutine 遍历所有 `d.Steps`（包括正在被其它 goroutine 写的），是真实的
数据竞争。

**实现的方案**：给 `DAG` 加了 `sync.RWMutex`，保护所有 `Step` 的 `Status`/`Output`/`Error`
字段读写。原计划里"给 `Step` 加锁"的方案改成了"给 `DAG` 加锁"（见下面的取舍说明），
新增了几个方法作为状态变更的唯一入口：
- `State(id) (StepState, bool)`：原子读出一次性快照，取代直接读 `*Step` 的三个字段
- `SetRunning(id)`/`SetDone(id, output)`/`SetFailed(id, errMsg)`：状态转换的唯一写入口
- `Ready()`/`Done()`/`Failed()`：内部已经改成持读锁遍历

`Executor.runOne` 改成全部通过这几个方法读写，不再直接给 `*Step` 字段赋值；
`notifyDone`（原 `OnStepDone` 回调）传一份读好的快照副本给调用方，而不是原始 `*Step`
指针，避免回调执行期间 DAG 继续并发修改导致回调里看到的值和触发那一刻不一致。

**取舍说明**（和原计划不同的地方）：原计划设想"给 `Step` 加一个 `sync.Mutex`"，实现时
改成了"给 `DAG` 加一个 `sync.RWMutex`"，因为：
1. `Reset()` 需要原子地读 `Downstream()`（遍历多个 `*Step` 的 `DependsOn`）再写多个
   `*Step` 的状态——如果每个 `Step` 自己有锁，`Reset` 要拿多把锁，顺序不一致时有死锁风险；
   `DAG` 一把锁覆盖整个状态转换，没有这个问题。
2. `Ready()` 本来就要读所有步骤的状态做依赖判断，一次性拿一把锁比逐个 `Step` 加锁解锁更简单，
   性能上也没有实质差别（批次数量不会很大，锁竞争不是瓶颈）。
- `Downstream()` 本身保持无锁（只读不变的 `DependsOn` 字段），`Reset()` 在持有 `DAG` 锁的
  情况下调用它——如果 `Downstream` 自己也加锁会死锁，这是包注释里特别记录的一点。

两个现有调用方（`planner.Replan`、`loop.lastOutput`）直接读 `d.Steps[i].Status`/`.Output`
没有改成用新方法，因为确认了它们只在 `Executor.Run` 的 `wg.Wait()` 返回之后才被调用
（`execWithReplan`/`Resume` 的逻辑决定的），这时候已经没有并发写者，按 Go 的内存模型
是安全的——改成新方法只是多一次方法调用，没有实质的安全性提升，所以保持原样。

- [x] 加锁保护 Step 字段（通过 DAG 级别的锁 + 方法化访问）
- [x] 写一个专门触发并发读写的测试（`TestExecutorRunConcurrentStepsNoDataRace`），
      故意起多个 goroutine 同时跑批次内的步骤 + 主 goroutine 轮询 `Ready()`/`Done()`/
      `Failed()`，配合 `go test -race` 验证

### 2.2 Steer 机制统一（Tier1 Inbox vs Tier3 Reset 节点）

**调研结论（设计说明）**：

两套机制概念不统一只是表面问题，调研中发现了一个更实质的 bug：

`loop.App.runDAG` 会用 `a.Sess.Start(parent, jobID)` 给 DAG 任务也注册一个顶层
`session.Session`（`jobID` 本身），但这个顶层 Session 的 Inbox **从来没有被轮询过**——
`dag.Executor.runOne` 给每个步骤单独开一个子会话（`job+":"+stepID`），`AgentRunner.Run`
轮询的是子会话的 Inbox，不是顶层 `jobID` 的。

后果：如果调用方对一个 DAG 任务调 `App.Steer(jobID, text, false)`（旧版 `loom steer` 不带
`-step` 时的默认路径），`a.Sess.Send(jobID, ...)` 会成功返回 `nil`——消息确实被放进了
`jobID` 的 Inbox，但没有任何代码会去读它。**调用方以为转向生效了（没有报错），实际完全没有
作用**。这是"两套机制不统一"表面问题之下的真实缺陷：不只是 API 形状不一致，是其中一条路径
在特定场景下是静默失效的。

**统一方案**：
1. `loop.App` 维护 `runningDAGs map[string]*dag.DAG` 本来就知道一个 jobID 当前是不是 DAG
   任务（`trackDAG`/`untrackDAG` 已经在维护这张表）。把这个判断提到 `Steer` 方法内部：
   - `Steer(jobID, text, opts)` 先查 `runningDAGs[jobID]`：
     - 存在（DAG 任务）且 `opts.Step` 非空 → 走 `Reset(opts.Step)`（原 `SteerDAG` 行为）；
     - 存在（DAG 任务）但 `opts.Step` 为空 → **返回明确的错误**
       （"这是一个动态规划任务，Steer 必须指定 -step"），而不是静默成功却没有效果；
     - 不存在（Tier1 任务）→ 走 Inbox（原 `Steer` 行为），`opts.Step` 非空时也报错
       （"这不是一个动态规划任务，不能指定 -step"）。
   - 对外合并成一个方法 `Steer(jobID string, opts SteerOptions) error`，`SteerOptions`
     包含 `Text string`、`Interrupt bool`、`Step string`，`loop.App.SteerDAG` 作为
     `Steer` 的瘦封装保留（避免破坏调用它的既有代码），内部都走同一份判断逻辑。
2. 不引入一个新的 `Steerable` 接口——`runningDAGs` 这张表已经是足够的判断依据，加一层接口
   抽象只是多一次方法调用，不会让调用方少做任何判断（调用方还是要传 `jobID`，`App` 内部
   查表就能确定路径，不需要调用方自己先查"这是不是 DAG"再决定调哪个方法）。
3. `plugins/frontend/ctl` 的 HTTP 接口形状不变（`/steer` 还是同一个 JSON 结构：
   `job`/`text`/`interrupt`/`step`），只是内部从"客户端决定调哪个方法"改成
   "服务端判断该不该成功"——`step` 为空时如果目标其实是 DAG 任务，现在会返回 400/500
   和明确的错误信息，而不是 200 + 静默无效。

- [x] 调研统一方案，写一份简短的设计说明（即上面这段）
- [x] 实现 + 测试
- [x] 更新 `plugins/frontend/ctl` 的 HTTP 接口说明（错误行为变化：DAG 任务不带 `-step`
      现在会收到明确错误，不再是静默成功）

### 2.3 `SaveStep` 错误被忽略，内存/持久化状态不一致 —— ✅ 已完成（用户报告发现）

**问题**：`dag.Executor.save` 调用 `e.Saver.SaveStep(...)` 之后直接丢弃返回值。
`runOne` 的成功路径是先 `d.SetDone(st.ID, out)`（内存标记成功）再 `e.save(..., Done, ...)`
（落库）——如果落库失败，这个失败被悄悄吞掉：内存继续认为这一步成功，`Executor.Run`
主循环的 `d.Done()`/`d.Failed()` 检查完全看不到任何异常，任务可能最终整体标记成功，但
数据库里这一步的记录还是旧状态（可能还是 running 或更早的状态）。`loop.App.Resume`
用 `LoadSteps` 读数据库重建 DAG 时，会看到和内存里真实发生过的事完全对不上的状态。

**修复**：
1. `save` 的签名从无返回值改成返回 `error`（`StepSaver.SaveStep` 本来就返回 `error`，
   问题只在调用方全部忽略它）。
2. `runOne` 成功路径：`d.SetDone` 之后调 `save`，失败时把这一步在内存里**降级**成
   `Failed`（带上说明"执行成功但保存失败"的错误信息），让 `Executor.Run` 的
   `d.Failed()` 检查能捕到它，使整个任务停下来——而不是带着一个只存在于内存、从未
   真正持久化的"成功"继续往后走。同时尝试把这个降级后的 `Failed` 状态也落库一次
   （这次保存可能也失败，比如数据库已经不可写，但不能因为"可能也会失败"就不尝试）。
3. 另外三个原本就已经在内存里标记失败的分支（未知 agent、session 创建失败、agent
   本身报错）：这些分支没有"降级"问题（本来就是 `Failed`，没有更差的状态可以降级到），
   但 `SaveStep` 失败同样要报出来——resume 时少了这条记录会影响进度重建。
4. 新增 `Executor.OnSaveError(job, stepID string, err error)` 回调（可为 nil），把
   持久化失败和"agent 本身出错"这两类完全不同的故障区分开，不然运维看到任务失败只会
   去查 agent 逻辑，查不到真正原因。`main.go` 的 `buildExecutor` 默认把它接到
   `fmt.Fprintf(os.Stderr, ...)`。
5. 新增 `plugins/orchestrate/dag/save_error_test.go`：用一个总是失败的 `failingSaver`
   验证成功路径的降级行为、`OnSaveError` 确实被调用、降级后仍会尝试二次落库（断言
   `SaveStep` 被调用了至少两次，第一次是 `done`，第二次是 `failed`）；另外验证
   `Saver` 健康时行为完全不变，以及三个"本来就失败"的分支也会报 `OnSaveError`。

还没做本地验证（环境没有 Go 工具链），只做了静态审查。

### 2.4 Plan Mode 对所有工具一刀切 Deny —— ✅ 已完成（用户指出的架构问题）

**问题**：`kernel/perm.Gate.Decide` 原来的 Plan Mode 分支是
`if mode == ModePlan { return api.Deny, ... }`，不管工具是什么都直接拒绝。设计文档
第 13.3 节对 Plan Mode 的描述是"只能读和规划"，但这个实现方式让 `read_file`/
`web_search` 这类真正只读的工具在 Plan Mode 下也被挡住，变成"什么都不能做"。

**修复**：
1. 新增 `api.Tool.ReadOnly bool` 字段，和 `DefaultAction` 完全独立。**没有复用
   `DefaultAction == Allow` 当只读判断**：核对发现 `plugins/pack/research` 的
   `put_fact` 声明 `DefaultAction: Allow`（正常模式下写自己任务的 FactStore 不需要
   确认）但确实会写共享状态，复用 `DefaultAction` 会让它在 Plan Mode 下被错误放行，
   违背"绝对不产生副作用"的设计意图。
2. `kernel/perm.Gate` 新增 `readOnly map[string]bool` + `RegisterReadOnly`，和
   `owners`/`tighten` 分开登记（`ReadOnly` 是事实声明，不是可协商的策略）。
3. `Decide` 改成 `mode == ModePlan && !readOnly` 才 Deny。
4. `loop.App.registerToolOwner` 同时调 `Gate.RegisterReadOnly(t.Name, t.ReadOnly)`。
5. 逐个核对全部声明 `DefaultAction: Allow` 的工具：`ask_user`/`read_file`/
   `list_dir`/`stat_path`/`web_search`/`fetch_url`/`get_fact`/`list_facts` 八个
   真正只读的补了 `ReadOnly: true`；`put_fact` 保持默认 `false` 并加了解释注释。
   `mcptools`（第三方 MCP 工具）一个都没声明——协议层的"只读"标注是工具作者自己填的，
   不是可信来源，维持保守默认。
6. 更新 `kernel/perm/gate_test.go`：原来有一条测试断言"Plan Mode 下连 Allow 的工具
   也会被 Deny"，这条测试本身断言的就是现在认定为错误的行为，替换成验证新语义的
   四个测试。新增 `plugins/orchestrate/loop/app_planmode_test.go`（端到端验证
   `buildAgent` 的装配链：声明 ReadOnly 的工具在 Plan Mode 下真的能跑）。

还没做本地验证（环境没有 Go 工具链），只做了静态审查。

### 2.5 单 Agent 并行工具调用资源上限 —— ✅ 已完成（PR #59）

**问题**：`session.Agent.execAll` 原来对模型一次返回的每个工具调用都创建一个 goroutine。
Multi-Agent 子任务有独立的 `MaxConcurrentChildren` 资源预算，但单个 Agent 内部的并行
工具调用没有对应限制；模型返回异常大的工具调用轮次时，会无界放大活跃工具函数和 goroutine 数量。

**实现**：
1. `session.Agent` 新增 `MaxConcurrentTools`，`loop.App` 提供同名装配字段。零值或负值
   使用保守默认值 4；显式正值可由宿主装配时调整。
2. 并行工具轮次改为固定 Worker Pool，worker 数不超过配置值和本轮调用数的较小者。
   结果写入原始调用索引，保持模型要求的 tool result 顺序。
3. 需要人工确认或标记为不可逆的工具轮次仍沿用原来的串行路径；没有改变权限判定、
   副作用语义、工具任务数量或主 Agent 的委派决策。
4. 新增 session 测试验证最大活跃工具数不超过预算、排队调用在 worker 释放后执行、
   返回顺序保持不变；新增 orchestrate 测试验证 App 配置确实传递给构造出的 Agent。

**取舍**：并发预算按 Agent 实例设置，而不是做全局 semaphore 或复用
`MaxConcurrentChildren`。前者避免不同任务/Agent 之间无意争抢一个新引入的全局锁；
后者是不同资源维度（子 Agent 数量 vs 单 Agent 工具调用数），不能混为一个限制。
默认值只约束资源，不是产品级 Agent 数量或工具调用数量限制。

**验证**：PR #59 精确 HEAD `e61ee2c65ab5b15e61eae69305b91cc586a75ae8`，
GitHub Actions [run 48544503704](https://github.com/thkx/loom/actions/runs/48544503704)
全部 7 个 Job 通过，包括 changed-file gofmt、`go vet ./...`、`go test -race ./...`、
命令构建和 Linux/macOS/Windows 六个平台交叉构建。没有声称本地 Go 测试通过；
真实模型 E2E 不属于此项验收范围。

---

## 阶段三：未迁移的能力（优先级：低，按需）—— ✅ 已完成

### 3.1 bwrap / Seatbelt 沙箱 —— ✅ 已完成（`plugins/exec/bwrap`、`plugins/exec/seatbelt`）
和 Go 工具链路径绑死是 agentflow 原版的设计，不是协议本身的限制——bubblewrap/sandbox-exec
完全可以做成语言无关的（挂载规则、网络规则都和"是不是 Go"无关，只有"要不要放行 GOROOT"
这类细节是语言特定的）。

**实现笔记**：两种沙箱的收紧方向刚好相反，去语言化的方式也不一样：
- bwrap 是"默认禁止、按需放开"（`--unshare-all` 之后显式 `--ro-bind`），去语言化就是把
  `/usr`、`/bin` 等系统目录整体只读挂载进去（而不是单独探测和挂载某种语言的安装目录），
  命令需要的工具链二进制本来就在这些路径或其符号链接下。
- Seatbelt 是"默认允许、按需收紧"（`(allow default)` 之后用 `deny` 规则限制），这个方向
  天然更容易语言无关——"禁止写入 except 工作区"之类的规则本来就不需要知道命令是什么语言，
  去掉 `GoRoot` 字段和 Go 专属环境变量就是全部要做的改动。

和原计划一致的部分：复用了 `docker.Executor` 的配置字段形状（`Root`/`Memory`/`CPUs`/
`Pids`/`Network`/`Env`/`Timeout`/`MaxOut`），都实现 `api.Executor` 接口；都有运行时自检
（bwrap 验证只读系统目录写不进去+断网生效，Seatbelt 验证读不到用户主目录+断网生效）；
都有不需要真实 bwrap/sandbox-exec 环境就能跑的单元测试（`args()`/`Profile()` 生成的
纯函数测试，参照 `docker_test.go` 的 `TestArgs*` 系列）。

和原计划不同的地方：两个包各自独立实现了 `resolveSub`（路径校验逻辑），没有提取成共享
辅助函数——`plugins/exec/{docker,bwrap,seatbelt}` 都是叶子插件，互相之间不应该 import，
这点和 `plugins/exec/local` 保持一致（local 也是独立实现自己的路径解析）。

- [x] 设计一版不依赖语言工具链探测的 bwrap `Executor`（Linux），复用 `plugins/exec/docker`
      的 `Env`/`Network`/`Memory` 等配置字段形状，保持和 `api.Executor` 接口一致
- [x] 同样设计一版 Seatbelt `Executor`（macOS）
- [x] 两者都要有和 `docker.Executor.selfCheck` 对应的运行时自检
- [x] 不需要真实 bwrap/sandbox-exec 环境就能测的部分（Profile/Args 生成）有单元测试，
      参照 `plugins/exec/docker/docker_test.go` 的 `TestArgs*` 系列

---

## 阶段四：架构待办（优先级：低，设计文档规划但未落地）

这些都是独立的大方向，建议每一项开始前先写一份简短的设计说明（可以是这份文档的新增小节，
也可以是独立文件），再动手实现，不要直接开始写代码——这些方向的设计空间比前面几项大得多。

- [ ] **process/wasm 级插件隔离**（process 级设计 + 协议代码 + main.go 接入 +
      可运行示例均已完成，wasm 级设计已深化（数据怎么跨线性内存边界传递、和
      process 级协议对应关系、wazero/Extism 分层关系））：产出
      [docs/PLUGIN_ISOLATION.md](docs/PLUGIN_ISOLATION.md)。先核实
      `api.Manifest.Kind` 的真实消费情况，发现 `pack.mcptools` 声明的 `Kind: "process"`
      是纯标签——`kernel/plugin.Host.Boot` 从不读它，插件本身也不是进程隔离的（真正
      跑在子进程里的是用户配置的 MCP 服务器，不是 `pack.mcptools` 自己），这个标签名
      实际上有歧义。`kernel/slot.Registry` 存活的 Go 接口值，没有任何序列化边界，这次
      是零基础设施（不像 selfheal 那次——Hook 总线真实存在只是没人订阅），process/wasm
      隔离目前唯一能复用的现成机制是 MCP 的 stdio 传输层。好消息：核对后发现
      `api.Tool.Fn` 的参数/返回值本来就是纯 JSON 数据，不需要改接口形状就能支持代理。
      **范围收窄**：process 级设计到协议形状（`manifest`/`setup`/`tool.call`/
      `teardown` 四个 JSON-RPC 方法，复用 `stdioTransport` 但协议本身不是 MCP）；
      wasm 级明确不展开——引入 wazero/Extism 是真正的新依赖，当前环境没有 Go 工具链
      没法验证 `go.sum`，和 Postgres/OpenTelemetry 是同一类障碍，只记录了协议层面
      和 process 级的本质区别。
      **实现笔记（process 级）**：新增 `plugins/pluginproc`（宿主侧）+
      `plugins/pluginproc/sdk`（子进程侧）。**和原方案的一处修正**：动手时核实
      `stdioTransport` 的内部消息类型和这次协议需要的形状不完全一致——MCP 要支持
      服务器主动发请求（sampling/elicitation），这次是纯单向调用，不需要那部分
      复杂度，选择复制一份按需精简而不是抽共用接口（抽共用会让两边都变复杂，和
      `exec/bwrap`/`exec/seatbelt` 各自实现 `resolveSub` 是同一个既有模式）。
      `Pack.t` 的类型是只含 `call`/`close` 的私有接口（`childProc`），不是具体的
      `*childTransport`——让测试能换成内存假实现（`fakeProc`），和 `plugins/mcp`
      的 `fakeTransport` 模式一致，`pack_test.go` 全部测试不需要真实子进程。
      子进程侧的 `sdk.Serve(Plugin)` 故意不 import `plugins/pluginproc`——两边
      唯一的契约是协议本身，不是共享 Go 类型，协议类型在两个包里各自手写一份，
      这是"协议而不是共享类型"这个设计目标的必要代价。新增测试：
      `pack_test.go`（`Setup`/`Teardown`/代理工具转发）、
      `ringbuffer_test.go`（纯数据结构）、`sdk/sdk_test.go`（`handle` 函数的
      协议分发，覆盖七种场景）。**没有写真实启动子进程的集成测试**——
      `plugins/mcp` 本身也没有，延续同一个判断。`main.go` 还没有接一个可以真正
      跑起来的示例子进程，`kernel/plugin.Host.Boot` 也还是不读 `Manifest.Kind`。
      **main.go 接入 + 可运行示例已完成**（用户明确要求后补上）：`buildApp` 新增
      `pluginProcs []pluginproc.Pack` 参数，`run`/`resume` 都加了
      `-plugin name=command arg1 arg2` 标志（格式和 `-mcp` 一致），注册时机在
      `host.Boot()` 之前，和 `mcptools.Pack` 同一套装配方式。新增 `cmd/plugin-demo`
      ——一个独立二进制，两个纯函数工具（数字符数、反转文本），刻意不依赖任何外部
      资源，让示例本身不需要额外配置就能跑。逐字段核对了协议两侧
      （`plugins/pluginproc/protocol.go` 和 `plugins/pluginproc/sdk/sdk.go` 里
      独立手写的同名类型）的 JSON tag，确认完全一致——这是两边故意不共用类型必须
      付出的代价，核对这一步不能跳过。也通过读代码验证了"子进程崩溃不会让 loom
      主进程跟着崩"这句写进 usage 说明的话站得住（`childTransport.call` 在子进程
      退出后走 `<-t.done` 分支干净返回错误）。`kernel/plugin.Host.Boot` 仍然不读
      `Manifest.Kind`，这个边界没有被突破。
      全项目 113 个 `.go` 文件括号平衡、无导入循环，**仍然没有真的跑过
      `go build`/`go test`**——这次协议代码本身不需要新依赖，理论上没有
证障碍，但这个环境从始至终没有 Go 工具链，
      约束没有变化。
      **wasm 级深化笔记**：核实了 wazero 的公开文档确认 wasm 函数签名只能传递
      数字类型，字符串/字节数据要通过"插件自己分配内存、宿主读写、打包
      (ptr,len)"这套标准 host function ABI——这是 wasm 规范本身的限制，不是
      运行时实现细节。`ToolSpec`/`setupResult`/`toolCallParams`/`toolCallResult`
      这几个纯数据类型可以直接复用 `plugins/pluginproc/protocol.go` 已有的定义
      （JSON 编码在线性内存里和在管道里没有区别，变的只是"怎么把字节送过去"这层）。
      确认了 wazero（运行时）和 Extism（建在它之上的插件 SDK，封装内存分配/
      指针打包细节）是分层关系，不是二选一——真要落地大概率直接用 Extism，不会
      在 wazero 上重新发明内存传递协议。设想的 `plugins/wasmproc` 和
      `plugins/pluginproc` 结构对应但不互相 import（和 process 级/MCP 不互相
      import 是同一个理由）。明确排除：具体选哪个运行时实现（仍需要真实
      `go get` 验证）、Extism PDK 的具体 API、能力授权模型怎么映射到 host
      function 导入表（这是比"怎么传数据"更大的一块）。
- [ ] **team profile**（设计 + 落地前三步 + `IdentityProvider` personal 实现/HTTP
      认证钩子已完成，见
      [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md)；Postgres 存储后端的设计已深化，
      `basic` team 身份认证已用 SQLite 落地）：前三步（`JobSto
      `InProcessLock`、`IdentityScope` 真正生效）和审批流程/owner 过滤的设计
      深化在之前几轮已完成。
      **这次新增的深化**：核对 `plugins/store/sqlite` 的真实
      实现，发现 `Put`（FactStore 版本号自增）的 `SELECT`+`INSERT...ON CONFLICT`
      两条独立语句在多进程下有真实竞争窗口（两个进程读到同一个旧版本号、算出同一个
      新版本号），Postgres 实现要改成版本号自增完全交给 SQL 自己算
      （`ON CONFLICT DO UPDATE SET version = facts.version + 1 RETURNING version`），
      不在应用层读出来再写回去——比照抄 sqlite 的"先 SELECT 再 INSERT"更安全，天然
      没有竞争窗口。`SaveState`/`LoadState`（LinUCB 持久化）核实后发现**不需要同样的
      修复**：它们是覆盖式写入（`version` 字段是 schema 版本，不是自增计数），没有
      竞争问题——这是深化时发现"不是所有读-改-写模式都有同一个问题"的具体例子，之前
      笼统地把两者归成一类处理是不准确的。owner 过滤采用混合方案而不是单一模式：
      写入路径（`JobStart`）加显式 `ownerID` 参数（创建时必须明确决定归属，不应该
      隐藏在 ctx 里悄悄退化成不过滤），读取路径走 `api.WithOwner`/`OwnerFrom` 的
      ctx 透传（和已验证过的 `WithJobID` 模式一致，不改一堆调用点的签名）；
      `LoadEvents` 的过滤不在 `session_events` 表单独存一份 owner，改成查询时从
      session ID 解出 job 部分去查 `jobs.owner_id` 再比较，避免两处 owner 信息
      不一致的风险。具体驱动选型（`lib/pq` vs `pgx`）、schema 迁移脚本、精确连接池
      参数这几项明确排除在这次深化之外，留给真正有 Go 工具链时现场决定。
      **`IdentityProvider` 实现笔记**：`kernel/api` 新增 `User`/`IdentityProvider`，
      `kernel/perm.ImplicitIdentity` 是 personal 实现。`plugins/frontend/ctl.Server`
      新增 `Identity` 字段，统一走一个 `authenticate` 辅助方法，为 nil 时（`main.go`
      默认装配）完全跳过——刻意没有把 `ImplicitIdentity` 接到 `main.go`，因为那样
      会变成"要求带认证头但填什么都通过"的半成品，比完全不要求更容易误导人。
      `/approve` 的 `CanApprove` 检查和 `authenticate` 故意不合并成一次判断（"认识
      这个人"和"这个人够不够格"是两个独立职责），`Verdict.By` 现在真正填充
      `User.Name`。**实现时发现设计没覆盖到的细节**：`CanApprove` 第三个参数设计
      写的是工具名，但 `handleApprove` 手上只有审批请求 ID，`approval.Approver`
      没有"按 ID 查单条"的方法——新增 `toolForPendingRequest` 遍历 `Pending()` 解决，
      不改 `approval` 包公开接口。新增 `kernel/perm/identity_test.go`、
      `plugins/frontend/ctl/server_test.go`（`ctl` 包第一次有测试覆盖，覆盖
      `authenticate` 四种路径、`handleApprove` 的 `CanApprove` 通过/拒绝两种路径、
      `Verdict.By` 填充、`toolForPendingRequest` 查找逻辑）。全项目 116 个 `.go`
      文件括号平衡、无导入循环，仍然没有真的跑过 `go build`/`go test`。
      **`basic` team 认证实现笔记（后续追加，用户要求先接到 SQLite 验证可行性，
      不等 Postgres）**：新增 `plugins/auth/basic`。密码哈希没有引入
      `golang.org/x/crypto`——和 Postgres 驱动是同一类新依赖障碍，改用标准库
      `crypto/hmac`+`crypto/sha256` 实现迭代 HMAC 派生，这正是 PBKDF2 算法本身
      的核心逻辑（PBKDF2 的库实现本质上也只是这个逻辑的薄包装），不是简化版或者
      发明新算法。诚实边界：这不是生产级密码哈希方案，只是比明文/不加盐哈希强
      得多的最低合格线；`Iterations`/`Salt` 存进 `users` 表是为将来升级到真正
      bcrypt 留的路，不强制迁移已有密码。`plugins/store/sqlite` 新增 `users`
      表（`name` 上有 `UNIQUE` 索引，`UserByName` 的查询正确性依赖它）+
      `CreateUser`/`UserByName`。`Authenticate` 让"用户不存在"和"密码错误"
      返回完全相同的错误消息，防止用户名枚举（专门写了一个测试断言两条路径的
      错误消息字符串相等）。`CanApprove` 这次只做粗粒度角色判断
      （admin/approver 可批准，member 不可），按工具区分权限的细粒度规则
      留给以后（见第3.3节，需要先给 `Gate.Decide` 补结构化角色要求，范围更大）。
      新增 `plugins/auth/basic/hash_test.go`/`provider_test.go`、
      `plugins/store/sqlite/users_test.go`。全项目 121 个 `.go` 文件括号平衡、
      无导入循环，仍然没有真的跑过 `go build`/`go test`。
- [x
      `dag.Executor.Run`/每个步骤、`session.Agent.RunHistory`/`execTool` 四条关键路径，
      span 带父子关系（通过 ctx 透传）、属性、耗时、成败。`LOOM_TRACE` 控制导出到
      stderr 或文件（JSON Lines）。

      **和原计划不同的地方**：没有真正引入 `go.opentelemetry.io/otel` 作为依赖——这次
      开发环境没有 Go 工具链，没法跑一次 `go get`/`go mod tidy` 验证新依赖的模块版本能
      正确解析、生成的 `go.sum` 条目是对的；手写一个可能哈希不对的 `go.sum`，一旦错了
      会让用户在自己的环境里直接编译失败，这个风险比"这次没有接入真正的 OTel"更大。

      做的是一个零依赖的追踪骨架：接口形状（`Start`/`End`、`Attr`、`Exporter`）贴近 OTel
      的核心概念，真的要接 OTel Collector 时，只需要写一个把 `*trace.Span` 转发成 OTel
      SDK span 的 `Exporter` 实现——调用方代码（`router.Router.Do` 等已经接了 `trace.Start`
      的地方）完全不需要改。这算是"用能验证正确性的方式满足 OpenTelemetry 这个需求的精神"，
      而不是"接入 OpenTelemetry 这个具体 SDK"——如果有 Go 工具链的环境要真的接 OTel，
      后续只是加一个适配器文件的工作量。

      没有接的路径：Hook 总线本身（`kernel/hook.Bus.Emit`）没有包 span——Hook 的调用链
      通常很短（同步调用一组回调），单独追踪的价值不如已经覆盖的四条路径高，留给以后
      如果发现 Hook 本身成为性能瓶颈再补。
- [x] **Seam 三件套接口文档化**：产出 [docs/SEAMS.md](docs/SEAMS.md)。做法是先用
      `ripgrep` 核实每个 `Slot` 常量在代码里有没有真的被 `Provide`/`Get` 调用过，
      而不是只读 `kernel/api` 的类型声明——核实后发现只有 `tool`/`agent_def` 两个
      Slot 真正走动态注册，`Executor`/`FactStore`/`Searcher`/`Fetcher`/`Asker`/
      `Approver` 是构造期手工装配，`model.provider`/`router`/`keypool`/`store.*`
      四个 Slot 常量是死代码，Hook 总线零订阅者，`policy` 没开放扩展点。文档如实
      记录这些落差，而不是把设计文档第 3.2 节的理想状态当成已经实现的样子。

- [ ] **team profile 设计**（设计完成，落地顺序前两步已完成）：产出
      [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md)。先盘点现状——核实后发现
      `IdentityScope` 是从未被读取的死代码，`Store` 没有接口抽象，设计文档 YAML
      示例里的 `event_bus`/`job_lock` 组件在 Loom 代码里根本不存在——结论是这不是
      "填缺实现"而是要从零引入抽象边界。设计把 profile 拆成协调轴
      （`LOOM_COORD_PROFILE: personal|distributed`）和身份轴
      （`LOOM_AUTH_PROFILE: personal|team`）两个独立开关，不做成单一二选一，避免
      "只想多机跑"的用户被迫启用用户表和 OAuth。明确排除 NATS/Redis 事件总线（现有
      协调需求一个 `JobLock` 接口就够，没有真实的多实例广播场景驱动它）、细粒度权限
      矩阵、多租户"组织"概念、OAuth provider 具体接入代码。
      **落地顺序**（按"改动小、能独立验证的先做"排列）：
      - [x] ①`Store` 接口提取——**和设计时的方案不同**：设计阶段设想在 `kernel/api`
        放一个覆盖 `sqlite.Store` 全部方法的大接口；动手前用 `ripgrep` 核实了真实调用点，
        发现代码库早就有"消费者按需定义小接口"的既有模式（`dag.StepSaver`/
        `facts.Backend`/`bandit.StateStore`），且唯一真正裸用 `*sqlite.Store` 具体类型
        的消费者只有 `loop.App`（四个方法）。改成在 `loop` 包内定义 `JobStore` 接口，
        范围更小、更贴近既有风格。新增 `kernel/coord/`（为下一步铺路）、
        `app_resume_store_test.go`。
        **用户本地 `go build` 报的真实编译错误（事后修复）**：`JobStore` 缺
        `SaveStep`，`buildExecutor` 把 `a.Store` 赋给 `dag.Executor.Saver`（类型
        `dag.StepSaver`）时编译失败——核实"App 自己用到的方法"只看了四处直接调用，
        没核对 `a.Store` 在别处还会被当成另一个接口用，这是静态审查（括号平衡、
        导入循环检测）结构性发现不了的错误类型，只有真实编译器的类型检查能抓到。
        修复：`JobStore` 补 `SaveStep`，`fakeJobStore` 同步补上（写的时候自己又
        犯了一次类似错误——想当然给 `dag.StepRow{ID: id}` 赋值，核对真实定义后
        发现这个结构体没有 `ID` 字段，改正后才提交）。详见
        [docs/TEAM_PROFILE.md](docs/TEAM_PROFILE.md) 第2.1节。
      - [x] ②`JobLock` 接口+personal 实现——**和设计时的方案不同**：设计阶段想
        复用 `loop.App.dagMu`/`runningDAGs`；实现时发现两者语义不同（一个是进程内
        Steer 路由表，一个是跨进程互斥锁）合并有死锁风险，改成独立的 `coord.Locker`
        接口 + `InProcessLock` 新类型，只接入 `App.Resume`。新增
        `kernel/coord/lock_test.go`、`app_joblock_test.go`。
      - [x] ③让 `IdentityScope` 真正参与 `Gate.Decide` 判断——**和设计时的方案不同**：
        设计阶段设想改 `api.Approver` 的方法签名加角色参数；动手前发现这会牵连
        `kernel/session.Agent`、`plugins/approval` 的 adapter、已有的 approval 测试，
        范围远超"让一个死字段生效"的目标。改成只让 `Gate.Decide` 在 rbac 模式下、
        且工具没有声明自己策略时，返回不同的 `reason` 字符串——不碰任何方法签名。
        新增 `kernel/perm/gate_test.go`（这个包之前零测试覆盖，新增六个测试）。
        **刻意没做的事**：没有在 `main.go` 接一个 `LOOM_AUTH_PROFILE` 环境变量来暴露
        这个开关——当前没有 `IdentityProvider`，"需要审批角色"这句话背后没有真的角色
        系统，接一个开关出来等于谎报能力，留给第3.2节落地之后再做。
      ①②③三步目前只做了静态审查（括号平衡、导入依赖图、接口签名核对），**没有真的跑过
      `go build`/`go test`**（环境没有 Go 工具链）——用户如果有 Go 工具链的环境，
      应该先跑一次验证再继续后续步骤，不要假设静态审查已经等价于编译通过。
      Postgres 实现和 `IdentityProvider` 的 team 实现需要真实 Postgres 环境和
      Go 工具链（`go get` 新依赖），留给有条件的环境去做。

- [ ] **`IdentityProvider`/审批流程/owner 过滤设计深化**（第3.2/3.3/3.4节，代码
      仍未开始）：动手前先核实现状，发现两处原设计没覆盖的真实缺口：
      ① `approval.Verdict.By` 字段已经存在（接口形状上早就具备"记录是谁批准的"的
      能力），但从来没被真正赋值过有意义的内容——唯一赋值的地方
      （`plugins/frontend/ctl` 的 HTTP 处理器）硬编码成字符串 `"user"`；
      ② `plugins/frontend/ctl` 的 HTTP 控制端口核对了全部五个路由，没有一个做
      身份校验——仅在 Go 类型层面加 `IdentityProvider` 不会真正生效，必须同时给
      HTTP 处理器加认证钩子，否则会出现"代码里有 RBAC 逻辑，但从 HTTP 层面完全
      绕得过去"的真实安全漏洞。`Approver.Resolve` 的角色校验选择放在调用方
      （`ctl.Server`）而不是改 `Approver` 自己的签名——避免把"请求生命周期管理"
      和"权限校验"两种职责混进同一个类型，这是方案 A/B 两个候选之间的取舍记录，
      见文档第3.3节。owner 过滤（第3.4节）的影响面也比最初设想的更分散：不是改
      一个 `Store` 接口，是 `loop.JobStore`/`kernel/eventlog.Backend`/
      `facts.Backend` 等好几个小接口背后共享的同一个 `*postgres.Store` 实例；
      `eventlog.Backend`（会话事件日志）是原设计完全没提到的一处隔离缺口——日志
      可能包含比任务结果本身更敏感的工具调用参数/模型回复原文。`bandit` 的决策
      日志/学习状态明确排除在过滤范围外（本来就该在用户间共享学习）。

- [x] **selfheal 异常检测规则引擎设计**（设计 + 落地全部四步已完成：类型
      声明 + `Rule` 接口/三个规则 + Hook 订阅者/决策层 + `cmd/loom` 的 `-selfheal`
      开关，默认关闭）：产出
      [docs/SELFHEAL.md](docs/SELFHEAL.md)。先核实设计文档第11节的落地方案
      （"新增 selfheal 插件订阅 Hook"）建立在哪些假设上，发现全部三个都不成立：
      ① Hook 总线零订阅者，selfheal 会是第一个真正消费者，不是"挂上去就行"；
      ② `step.after`/`tool.after` 的 Hook payload 根本不携带检测规则需要的数据
      （没有错误信息、耗时、token），`kernel/session/loop.go` 里每个 `emitHook`
      调用的 `Data` 字段都核对过了；③ `api.Tool.Irreversible` 字段从来没有被
      任何工具声明成 `true`，也没有逻辑读取它。
      **对原方案的一处修正**：规则真正要分析的数据改成读 `kernel/eventlog` 的
      会话事件日志而不是 Hook payload——Hook 总线只负责"该检查一下了"的触发
      时机，不该被改造成携带数据（会把 `HookCtx.Data` 变成什么都往里塞的垃圾桶）。
      **范围收窄**：设计文档原方案一次提四种检测信号，这次核对后发现"偏离目标"
      需要额外调模型校验（不是免费的规则匹配）、"状态不一致"需要工作区快照（核实
      `exec/local`/`docker`/`bwrap`/`seatbelt` 四个执行器**没有一个有任何快照/
      恢复机制**，这是比"还没做"更深的落差），两者都明确排除，只做
      `ConsecutiveToolFailure`/`TokenSpike`/`SlowStep` 三个有真实数据支撑的规则。
      Level 3 回滚同样因为依赖不存在的快照能力被排除，且涉及"要不要对用户工作
      目录自动做 git 操作"这类产品决策，不该被这次设计顺带做掉。决策层只接
      Level 0/1（记录、原 agent 重试，复用现有 Steer/Inbox 机制）。`Irreversible`
      字段的消费逻辑是独立于这次范围的 `perm.Gate` 改动，明确排除。
      **实现笔记**：`kernel/api` 新增 `AnomalyKind`/`AnomalySignal`，故意不给
      "偏离目标"/"状态不一致"预留占位常量（加了常量却没有规则产生它是又一个
      "接口占位但逻辑没跟上"的死代码模式，这个项目已经见过太多次）。
      `plugins/selfheal/rules.go` 的 `Rule` 接口和三个实现全是纯函数——输入事件
      列表输出信号或 nil，不碰 Hook/会话，这样最容易独立写测试、也最不依赖这次
      环境里验证不了的运行期装配。`ConsecutiveToolFailure` 的"相似参数"简化成
      "同一个工具名"（不比较参数内容，相似度算法没有具体场景驱动，不提前设计）；
      "失败"判定故意同时看 `action != "allow"` 和 `result == ""`，覆盖"工具被
      确认挡下"和"工具真的跑了但返回空结果/出错"两种情况，只看 action 会漏掉
      后一种。`TokenSpike`/`SlowStep` 分成两个独立规则而不是合并（token 和耗时
      是两个独立维度，一次调用可能 token 不多但耗时很长，合并会让 Evidence 语义
      含糊），都要求至少 `MinSamples` 次历史样本才开始比较。写测试时手算验证发现
      并修正了一处测试用例错误（最初的 `TestSlowStepTriggersOnOutlier` 只给了
      2 个历史样本就想触发 `MinSamples=3` 的规则，按规则逻辑这种情况本来就不该
      触发——是测试数据不够，不是规则逻辑的 bug）。已用项目自带的导入循环检测
api`，全项目 103 个 `.go` 文件
      括号平衡、无导入循环。仍然没有真的跑过 `go test`。
      **第③步实现笔记**：动手前核实 `eventlog.Logger.LoadEvents(ctx)` 的真实签名，
      发现它绑死在构造时传入的某个固定 `SessionID` 上（每个 agent 自己的 Logger
      实例），selfheal 的 Hook 订阅者收到的会话 ID 只有运行期才知道，不能像每个
      agent 那样提前绑定——改成直接依赖更底层的 `api.SessionLog` 接口
      （`Load(ctx, sessionID)`），`main.go` 装配时传
      `eventlog.StoreAdapter{Backend: ...}` 即可满足。`plugins/selfheal/plugin.go`
      的 `Plugin` 实现 `api.Plugin`，和 general/code/files/research 等场景包走的
      是同一套 `host.Register(&...{})` + `Setup(ctx)` 装配机制，不是另开一条特殊
      路径。`Setup` 订阅两个事件：`step.after`（读 `api.SessionLog` 里这个会话
      目前的全部事件，跑一遍规则）和 `anomaly.detected`（Level 0 记录 + Level 1
      原 agent 重试）。两者解耦成两个独立函数，但"检测"命中后触发"决策"的方式
      是直接同步调用自己的处理函数，不是真的再走一次 `Bus.Emit`——因为这个插件
      目前是 `anomaly.detected` 唯一的订阅者，效果完全一样，等真的出现第二个
      订阅者再改成通过总线广播（那时需要 Plugin 在 Setup 时保留一份 Hooks
      引用），没有具体需求不提前做这层扩展。Level 1 复用
      `kernel/session.Registry.Send` 的 Steer 路径（和 `loom steer` 命令同一条
      路径），`p.Sess` 为 nil 时只做 Level 0，不会 panic。新增
      `plugins/selfheal/plugin_test.go`：用真实的 `*hook.Bus`（`hook.NewBus()`）
      和真实的 `*session.Registry` 驱动六个场景（端到端检测+注入、未命中不注入、
      `Sess` 为 nil 时只触发 `OnAnomaly` 回调不 panic、日志读取出错时不让 Hook
      调用失败、`Log` 为 nil 时跳过、一条规则出错不阻止其它规则继续跑），全部
      通过 `bus.Emit(ctx, hc)` 真正触发（不是直接调用 `p.onStepAfter` 内部方法）
      ——这是 `kernel/hook.Bus` 写出来之后第一次在任何测试里被真正用起来验证
      `On`/`Emit` 这条链路，不只是验证 selfheal 自己的业务逻辑。全项目 105 个
循环（已用项目自带工具重新跑过）。仍然没有真的
      跑过 `go test`。
      **第④步实现笔记**：`cmd/loom/main.go` 的 `buildApp` 新增
      `enableSelfheal bool` 参数，注册时机放在 `host.Boot()` 之前（和其它场景包
      一样，`host.Register` 之后才能 `Boot`）。`Plugin.Log` 用
      `eventlog.StoreAdapter{Backend: st}` 包一层既有的 `*sqlite.Store`——`st`
      已经满足 `eventlog.Backend`，和 `loop.App.EventLog` 字段用的是同一个实例，
      不是新开一份存储；`Plugin.Sess` 直接传 `buildApp` 一开始建好的
      `*session.Registry`，和 `loop.App.Sess` 也是同一个实例。`run`/`resume`
      两个子命令都加了 `-selfheal` 标志（默认 `false`），usage 文档和命令行帮助
      文本同步更新。续跑场景需要调用方自己记得在 `resume` 也传同一个值——这次
      没有在任务元数据里记录"当初是不是开着 selfheal 跑的"，属于已知的体验缺口，
      不是遗漏（加这个记录需要动 Store 的任务元数据 schema，影响面超出这次范围）。
      `cmd/loom` 包本身此前没有任何测试，`buildApp` 依赖真实文件 I/O 和环境变量，
      没有为这条新增路径补测试，仍然只经过静态审查（括号平衡 + 全项目无导入循环）。
selfheal 的设计落地顺序全部四步完成，但**整体仍然没有真的跑过 `go test`**。
**第7节（回滚能力/工作区快照）设计补上（后续追加，仍然只是设计）**：先确认既有
原则——沙箱执行器只保护已存在的 `.git`，从不自动创建，延续它，不自动 `git init`。
点出一个更根本的、原方案没提到的限制：`run_command` 的副作用（调外部 API、改
数据库、装依赖）大多发生在工作目录之外，无论 git commit 还是 overlay 文件系统，
工作区快照结构性地看不到这些副作用，更不可能回滚——回滚能力只覆盖"工作目录内的
文件改动"这一个子集，这个限制要在实现里显式声明，不能让用户以为"回滚"等于撤销
这一步发生的一切。具体实现选 `git stash create`（创建但不应用、不出现在
`stash list` 里，只拿一个哈希句柄）而不是在当前分支打 commit（会污染用户自己的
提交历史）；也不选 overlay 文件系统（跨平台实现复杂度远高于调用已经在 PATH 里
的 git 命令，而且项目本来就已经假设用户装了 git）。`Snapshot` 接口怎么接进
`dag.Executor.runOne`（每步开始前 `Capture`，Level 3 决策时 `Restore`）也设计
清楚了，但不实现 Level 3 的决策逻辑本身（目前只接了 Level 0/1）。

- [x] **会话日志设计**（设计完成，落地顺序全部五步已完成）：产出
      [docs/SESSION_LOG.md](docs/SESSION_LOG.md)。先盘点现状——核实后发现设计文档
      "把 History 改成只追加的事件日志"这句话的前提是假的：`kernel/session` 从来没有
      History 这个概念（`RunHistory` 的消息序列只是函数调用栈里的局部变量），
      `sqlite.Store` 的 `events` 表是从未使用过的死 schema，
      `plugins/refine.Loop` 还另有一份独立的内存历史。这次是从零设计一个之前不存在的
      能力，范围明显大于前两次（Seam 文档化是盘点存量，team profile 前三步是给已有
      分散状态包一层接口）。
      按"真实问题"排序优先级，发现最值得优先解决的是：resume 一个多轮 ReAct 步骤时，
      当前只恢复 DAG 步骤级状态，单步骤内部历史会从头开始，这是现有 resume 命令名
      不副实的真实缺陷。Fork、回放命令、跨会话长期记忆都没有具体需求驱动，明确排除。
      设计新增 `SessionEvent`/`SessionLog`（`kernel/api`）+ `kernel/eventlog.Logger`
      包装层 + sqlite 的 `session_events` 表，只接入 `kernel/session`，**不接入
      `plugins/refine.Loop`**（它的多轮状态是生成-校验循环的内部机制，不是会话层面
      用户可见的交互，混进同一份日志会模糊"模型可见内容"这个 dsh 原则的边界）。
      落地顺序：
      - [x] ①纯类型声明——`kernel/api` 新增 `SessionEvent`/`SessionEventKind`/
        `SessionLog`，新增 `session_event_test.go`。
      - [x] ②sqlite 新表+方法——新增 `session_events` 表（**没有复用已存在但从未
        使用过的 `events` 死表**，那张表列形状本来就不对），`AppendEvent`/`LoadEvents`
        操作这个包自己的 `SessionEventRow`（延续 `facts.Row`/`dag.StepRow` 的"消费者
        按需定义小接口"模式，不让 `sqlite` import `kernel/api`）。新增
        `session_events_test.go`——这个包之前完全没有测试，用真实的临时文件 sqlite
        数据库跑（不是只做静态审查），覆盖往返、seq 排序、未知 session 返回空而不是
        报错、重复 ID 被拒绝（验证"只追加"设计原则真的生效）、不同 session 互不影响。
      - [x] ③`eventlog.Logger`包装层——**实现时发现②的 `SessionEventRow` 设计是
        多余的一步**：核实 sqlite 包已有的真实模式（`ListFacts` 返回 `facts.Row`、
        `LoadSteps` 返回 `dag.StepRow`，sqlite import 消费者包并直接返回它的类型，
        不是反过来）后，删掉 `SessionEventRow`，改成 `sqlite.Store.AppendEvent`/
        `LoadEvents` 直接操作新建的 `eventlog.Row`。新增 `Logger`（`LogUserInput`/
        `LogModelCall`/`LogToolCall`/`LogStepBoundary`）+ `StoreAdapter`（适配成
        `api.SessionLog`）。**修复了一个会在真实运行时触发的 bug**：最初的
        `append` 没给 `SessionEvent.ID` 赋值，sqlite 的 `session_events` 表以 ID
        为主键，第二条事件就会插入失败——补了 `newEventID()`，本地生成而不复用
        `kernel/session.NewID`（避免 session→eventlog→session 循环 import）。新增
        `logger_test.go`/`store_adapter_test.go`。
      - [x] ④接入`kernel/session.Agent`——`RunHistory` 记初始 user_input/每次
        model_call/每个 step_boundary；`execTool` 原来有六个 return 点，改成命名
        返回值 `result` + 顶部 `defer` 统一记一次 `tool_call`（action/approved 在
        各分支里单独赋值），不在每个 return 前重复写。`loop.App` 新增 `EventLog`
        字段，`buildAgent`/`buildReviewedAgent` 加 `sessionID` 参数并更新四个调用点，
        `main.go` 默认开启（`EventLog: st`）。新增 `kernel/session/loop_eventlog_test.go`
        （这个包之前零测试覆盖——核心 ReAct 循环之前完全没有单元测试，这次顺带补上）、
        `plugins/orchestrate/loop/app_eventlog_test.go`。
      - [x] ⑤`dag.Executor.runOne`重放未完成步骤的历史——是设计文档 2.5 节标注的
        复杂度最高的一步。**先修了一个前置 bug**：`eventlog.Logger.LogToolCall`
        从来没记录原始 `api.ToolCall.ID`，导致回放时没法把"assistant 发起调用"和
        "tool 返回结果"两条消息正确配对（模型 API 靠这个字段配对，不是信息不全，
        是格式错误）；补了 `id` 参数，更新了六处既有调用点和测试。新增
        `eventlog.Replay(events) (ReplayResult, error)`：核心边界判断是一个带
        `ToolCalls` 的 `model_call`，只有它的每个 `tool_call` 都有 `Result` 才会
        被纳入回放结果，缺一个就连同对应的 assistant 消息整轮丢弃，回放到上一个
        完整状态为止（工具没真的跑过，重新发起这次模型调用不会产生第二次副作用）；
        日志已经显示跑到最终答案（`Complete==true`）的情况直接用那条答案，不再
        调用 agent。**和原方案不同的一处架构取舍**：`dag` 包原来刻意不 import
        `kernel/api`（只通过 `AgentRunner`/`StepSaver` 接口和原始类型打交道），
        重放历史是 `[]api.Message`，要通过 ctx 传给 `AgentRunner` 的具体实现，
        这条约束被打破——包头注释如实记录了这个变化，不是回避。`eventlog` 新增
        `WithResumeHistory`/`ResumeHistoryFrom` 做这层 ctx 传递（放在 `eventlog`
        不是 `dag`，避免 `dag` 反过来认识更多类型）。`dag.Executor` 新增
        `EventLog eventlog.Backend` 字段（为 nil 完全跳过检查，行为不变）。
        `loop.dagAgentRunner.Run` 取出重放历史、自己补一条 system 消息（日志从不
        记它，只记"循环开始时最后一条 user 消息"）后调 `RunHistory` 而不是
        `Run`，**故意只接入普通 ReAct 路径，不接入 `plugins/refine.Loop`**
        （设计文档第3节本来就排除了这条）。新增
        `kernel/eventlog/replay_test.go`、
        `plugins/orchestrate/dag/resume_replay_test.go`。
      实现当时的环境没有 Go 工具链，因此最初只做了静态审查；之后用户已在本地完成
      全量 `go build`/`go test`，并修复了实际运行暴露的问题。现在 CI 进一步持续执行
      `go vet ./...`、`go test -race ./...` 和六个平台的交叉编译（见
      [run 47003751942](https://github.com/thkx/loom/actions/runs/46993905337)），
      `session_events_test.go` 也已在真实 SQLite 上由自动化测试执行。**实现这一轮还发生过
      一次真实的工具操作事故**：给 `main.go` 的 `loop.App{}` 构造块加字段时，一次编辑把
      `stopBackgroundSave()` 误截断成 `stopBackg`，靠逐字核对编辑结果才发现并修复——
      提醒以后每次编辑后都要读回受影响的代码段核对，不能只看"编辑成功"就当作改动正确。

---

## 阶段五：运维（优先级：低，按需）

- [x] **CI/CD**：已落地 `.github/workflows/ci.yml`：changed-Go-file gofmt、`go vet ./...`、`go test -race ./...`、CLI 构建；独立矩阵对 Linux/macOS/Windows 的 amd64/arm64 执行 `CGO_ENABLED=0 go build`。另有 tag-driven `.github/workflows/release.yml`，通过 `v*` 标签构建六平台归档并生成 SHA-256 校验文件。首次完整验证通过：[run 47000265458](https://github.com/thkx/loom/actions/runs/46992881674)。`golangci-lint` 暂不引入，避免在现有规则尚未明确前增加额外维护负担。
- [x] **部署与运维文档**：新增 [docs/OPERATIONS.md](docs/OPERATIONS.md)，覆盖模型配置、
      任务启动、审批/问答、沙箱选择、SQLite 备份/恢复、构建升级和当前生产部署限制。
      同时修复控制 API 的网络暴露风险：personal profile 只允许 loopback 监听，空 host
      自动规范化为 127.0.0.1，非 loopback 地址拒绝；CLI 在任务启动前同步完成 listener
      bind，失败时不会留下可等待但不可达的审批器。

---

## 阶段六：任务端到端验收（优先级：高）

- [x] **可重复的自动化验收**：新增 `plugins/orchestrate/loop/app_acceptance_test.go` 三条集成验收：①本地 OpenAI 兼容 HTTP 服务驱动真实 Provider/Router/Agent，执行真实工作区 `read_file` 工具，再把结果交回模型，并检查 SQLite job 状态和 session event log；②驱动 Planner → DAG Executor → AgentRunner，检查 DAG 任务和步骤状态、子会话事件持久化；③从 SQLite 恢复已完成上游步骤和 pending 下游步骤，确认不重复执行已完成步骤并持久化恢复结果。无需付费 API key，纳入 `go test -race ./...`。最新 CI 全部通过：[run 46993905337](https://github.com/thkx/loom/actions/runs/46993905337)。
- [x] **CLI 审批与续跑交互**：没有 `-ctl` 时把 `App.Approver` 置空，让 Confirm 工具立即拒绝而不是等待 10 分钟超时；`resume` 增加 `-ctl` 以便续跑时继续审批；`-env` 支持放在子命令前后。新增 `cmd/loom/main_test.go` 覆盖 env 参数提取、无控制端口时禁用审批，以及拒绝非 loopback 控制地址。
- [x] **DAG resume 自动验收**：新增集成测试，使用真实 SQLite 持久化一条已完成上游步骤和一条 pending 下游步骤，再调用 App.Resume；验证已完成步骤不重复执行、下游步骤收到上游结果、仅发起一次模型调用，且最终任务/步骤状态正确落库。
- [x] **工作区文件路径约束**：新增共享 `plugins/pack/internal/pathguard`，供 code/files 工具复用；除绝对路径和 `..` 逃逸外，也拒绝解析后指向工作区外的现存/悬空符号链接。增加 sibling-prefix、绝对路径和 symlink escape 测试。该约束只保护文件工具路径，不把 local 命令执行误称为沙箱。
- [ ] **真实模型验收**：在配置真实模型 API 的环境中跑完整任务，验证真实服务的 tool calling 兼容性、实际工具执行、审批交互与中断后恢复。模拟服务测试不能代替这一项。

---

## 后续主线：Dynamic Orchestration（D1-D2 已实现，D3 实现中）

当前主路径由顶层 Agent 自主决定是否直接执行、调用工具或通过 `delegate_tasks` 动态委派；每次委派是独立的持久化 DAG。工具调用、parent conversation、child Jobs 和 reports 已有持久化事实源。不要为了展示或控制再造一套可写 Workflow 状态库。

**D1 已实现（PR #63）**：`plugins/orchestrate/executionview` 提供只读 Builder，`sqlite.Store` 实现查询适配，`loop.App.ExecutionView(ctx, jobID)` 暴露调用边界。视图从 parent/child Session Event Log、delegation plan/execution、child Job 及结构化 report 重建；多次委派按 parent event sequence 排序。通过既有 `eventlog.Replay` 把未完成的工具调用作为 unresolved attempts 暴露，不将未知副作用误判为成功或安全重试。缺失关联数据显式列入 `IntegrityIssues`，损坏日志/无效报告/身份不匹配返回错误。SQLite close/reopen 测试覆盖多次委派、一个 child 完成、另一个 child 仍运行。没有新增表或可写 Workflow 状态。

**D2 已实现（PR #65）**：现有 loopback 控制服务增加受原认证钩子保护的 `GET /execution?job=<job_id>` JSON 只读端点，消费 `App.ExecutionView`，不调用模型/工具、不改变 Job 状态，响应设置 `Cache-Control: no-store`。

**D3 实现中（PR #67，Draft）**：在同一 loopback 服务增加 `/ui/execution?job=<job_id>` 服务端渲染详情页。D3-A 展示执行概况、委派任务和完整性/未决副作用；D3-B 合并 parent 与 child Agent 的活动时间线；D3-C 从真实模型调用事件采集并展示总量及每个 Agent 的 Input/Output/Total Tokens、Cache Hit/Miss 和可用的 Reasoning Tokens。缓存命中/未命中是 Input 的子集，不重复计入 Total；任一调用缺少指标时明确标为不可用；没有可靠价格表就不展示成本。页面不渲染原始任务提示词、模型正文或工具参数/输出，复用现有认证和 loopback 安全边界；仅在 Job 运行中每 15 秒刷新，终态停止刷新。D3 的自动化 CI 正在验证，尚未合并。

**后续顺序**：先完成 D3 的精确提交 CI 与代码审查，再判断执行视图是否暴露出需要暂停/恢复/追加任务/人工接管的具体问题；这些写控制不是为了凑功能而做。产品入口仍有一个独立缺口：用户目前不能从 UI 首页直接提出目标并启动任务。下一阶段应先审查 `RunTask` 的 Job 身份/生命周期与持久化查询能力，再设计真正可用的目标提交和任务列表入口；不先造假表单，也不在没有稳定取消/错误语义时把同步执行包装成不可靠的后台任务。

---

## 阶段七：RAW-RAG 长期记忆（优先级：高，按 R1 → R2 → R3 推进）

设计基线已完成：[docs/MEMORY_RAW_RAG.md](docs/MEMORY_RAW_RAG.md)。原则是 Raw First、Retrieval Driven、Transformation Optional：原始会话/执行记录是事实源，摘要、标签、Embedding 和关系都是可重建索引；默认按 workspace 隔离，不把外部内容提升为指令。

- [x] **总体设计**：盘点现有 session_events、jobs、steps 和 FactStore，明确 raw source 与派生索引的边界。
- [x] **R1 workspace 身份**：CLI 对规范化 workdir 计算 SHA-256 workspace_id，写入 jobs；resume 校验 workspace 归属，不允许跨工作区误恢复。
- [x] **R1 raw source 与本地文件权限**：复核 session_events 只追加保存完整模型请求/响应和工具输入/输出；Unix-like 系统 SQLite 文件权限收紧为 0600。
- [x] **R1 raw source export**：新增 `loom memory export`，按当前规范化 workdir 的 workspace_id 导出版本化 JSONL，包含 jobs、DAG steps 和原始 session_events；末尾增加 SHA-256 checksum trailer，覆盖所有前序 JSONL 行（含换行符），不导出可重建的 FTS 索引，默认拒绝覆盖已有文件，Unix-like 系统新文件权限为 0600。自动化测试覆盖 workspace 隔离、原始 payload 保真、checksum 正确性和 CLI 不覆盖已有文件；本次 checksum 格式升级的 PR CI 验证尚待完成。
- [ ] **R1 余项**：完成敏感字段脱敏/保留策略和 artifact capture 内容哈希；评估静态加密和 workspace 移动后的显式重绑方式。
- [x] **FTS5 运行时预检**：新增测试确认当前 modernc SQLite 构建包含 FTS5，正式索引实现可以基于现有依赖，不需要引入新数据库。
- [x] **R2 基础检索**：验证 FTS5/trigram；建立外部内容索引和增量触发器，支持从 session_events 重建；`SearchEvents` 按 workspace 过滤并返回原始 payload/source ID；coder/researcher 可通过只读 `memory_search` 工具检索，结果明确标记为不可信历史数据。
- [x] **R2 证据组装与检索 trace**：命中事件前后各扩展一条同 session 事件；对命中和上下文 event ID 去重；限制总返回 payload 约 16,000 字符（单条命中最多 4,000、上下文事件最多 2,000），按 UTF-8 rune 边界截断；返回 query、workspace scope、检索策略、命中/返回数、上下文数和截断状态。基础测试通过：[run 47005059978](https://github.com/thkx/loom/actions/runs/47005059978)。
- [x] **R2 离线回归查询集（第一版）**：新增 `plugins/store/sqlite/memory_index_test.go` 的固定查询集，覆盖 PostgreSQL 连接池、SQLite WAL checkpoint、DAG resume、跨 workspace 和无关查询；检查预期证据召回、无额外命中和 workspace 隔离。CI 全量测试与六平台构建通过：[run 47005667319](https://github.com/thkx/loom/actions/runs/47005667319)。这是一组小型确定性回归样例，不代表广泛语义检索 benchmark。
- [ ] **R2 检索质量评估（扩展）**：从真实工程任务补充多样化查询，评估 precision/recall、误召回和排序质量；将当前字符预算升级为 token-aware 预算前先验证必要性；评估前不做自动上下文注入。
- [ ] **R3 Optional Adaptive Memory**：仅在 R2 的实测质量不足时再加 embeddings/hybrid search；摘要、标签和经验提取始终保留原始来源引用，可重建、可纠正。
- 明确暂缓：向量数据库、图数据库、Redis/NATS、独立记忆微服务，以及默认跨 workspace 全局检索。

---

## 文档更新检查表（每次改动后过一遍）

- [ ] `README.md`：新功能有没有用法示例？现有的功能描述是不是因为这次改动过时了？
- [ ] `TODO.md`：完成的项打勾，新发现的问题补一条
- [ ] 本文档（`PLAN.md`）：如果某个阶段的方案在实现过程中变了（比如阶段二的 Steer 统一
      调研后发现需要更深的抽象），回来更新这份计划，不要让计划和实际实现脱节
- [ ] 代码里的包级注释：如果某个包的职责、依赖关系、已知限制变了，包头的注释要跟着改——
      这份项目里一直在用包头注释记录"和 agentflow 的差异"和"为什么这么设计"，是比
      README 更贴近代码的文档层，不要漏更新


## 阶段八：Autonomous Workspace 产品入口（D4-A 首版已实现）

目标是让用户第一次打开 Loom 就能描述想完成的结果，而不是先理解 Agent/Workflow/队列 API。D4-A 在现有 durable queue 之上增加服务端首页：

- [x] Worker SubmissionServer 增加 /、/ui 首页，显示目标输入框和当前 workspace 最近 10 个任务。
- [x] 浏览器表单 POST /jobs 与 JSON API 共用同一任务校验及 SQLite durable reservation；表单成功后 303 跳转到 Execution 页面。
- [x] 首页在存在 queued/claimed/running Job 时自动刷新；Jobs 与 Execution 页面提供返回首页的导航。
- [x] 对首页、提交和执行详情做真实浏览器端到端验证：`tests/browser/first-run.spec.js` 通过 Playwright/Chromium 覆盖首次 Provider 配置、连接测试、保存、浏览器目标提交、执行详情与最终结果，并覆盖单 Agent 和动态委派；PR CI 的 Chromium browser E2E 已在功能基线提交 `e84125d` 通过（run `50709526433`）；后续文档提交 `c4ceb77` 的浏览器 E2E 也已通过。该测试使用本地模拟 Provider，只证明浏览器/UI/Worker 集成，不替代真实外部 Provider 与远端副作用验收。
- [x] D4-B 首次使用引导与 Provider/Model/API Key 本地配置 UI：支持 OpenAI-compatible Provider、Base URL、API Key、Model ID、连接测试；密钥不进入 Job、事件日志或 HTML 响应。

约束：当前首页只提交到 Worker 绑定的 workspace；Worker 必须运行；首页不伪造执行百分比，也不让用户预选 Agent/Workflow。模型配置已由 D4-B 独立切片实现；跨 workspace 选择、预算设置和人工处理事项聚合仍未纳入。P5 交付闭环仍未完成：执行页尚无 Artifact 清单/已接受产物浏览入口，浏览器 E2E 与 Child Artifact capture→Parent read/accept Runtime E2E 仍是两条独立路径。当前 Accept 通过原子、不覆盖的文件发布提供安全边界，但没有持久化发布账本；发布成功后若在收据写回前中断，重试无法区分此前成功发布与用户预先存在的同名文件。后续需增加最小 `publishing/accepted/conflict` 账本与 SHA-256 幂等恢复，保持 Artifact Blob、Parent Review、Child Verification 三者职责不变。
