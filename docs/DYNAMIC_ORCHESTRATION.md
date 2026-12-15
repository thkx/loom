# Dynamic Orchestration：动态编排设计基线

状态（2026-12-16）：设计基线已完成；只读 ExecutionView、受控 HTTP 查询和浏览器 Jobs/Execution 页面已在 PR #126 累积候选中实现。父 Agent 的 invocation-scoped `list_agents` 与 `delegate_tasks` 已集成；候选仍是单父级、单层级委派，不代表递归或分布式执行。PR #126 Draft/未合并；真实外部 Provider 与用户级 Multi-Agent 验收未完成。

## 1. 目标

Loom 的动态 Workflow 不是先让一个独立 Planner 一次性生成不可变的完整流程，再机械执行到底。顶层 Agent 应持续负责目标理解、任务拆分、资源选择、委派、结果验证和重新规划：

1. 先判断自己能否直接完成；简单任务不创建子任务。
2. 需要并行或专业能力时，查看可用 Agent 能力，按目标和验收标准动态委派。
3. 等待子任务报告，验证报告是否真正满足目标。
4. 根据工具结果、子 Agent 报告和失败原因继续执行、追加委派或调整策略。
5. 只有顶层 Agent 对最终目标负责，不能把子任务报告拼接后直接当作最终答案。

Workflow 是一次目标执行过程中的动态执行结构，不是产品的唯一入口，也不要求每个任务都必须创建 DAG。

## 2. 当前已有能力（不重复造轮子）

当前主路径已经从“单独 Planner 先生成完整 DAG”转向“顶层 Agent 负责编排”：

- `loop.App.RunTask` 对 Tier0 直答；其余任务进入顶层 Agent。独立的 `Planner.Plan` 不再抢先替顶层 Agent 决策，DAG Planner/Executor 仍保留给显式或内部 Workflow。
- 顶层 Agent 在具备持久化委派条件时获得 invocation-scoped `delegate_tasks` 工具。它可以在一次 ReAct 循环中决定是否委派、委派多少任务以及任务依赖。
- 每次 `delegate_tasks` 调用以 parent Job ID + ToolCall ID 作为稳定身份；完整计划先持久化，再启动子任务。任务依赖由 DAG 校验，执行由有界 wave scheduler 负责。
- 顶层 Agent 可以在收到一轮报告后再次调用 `delegate_tasks`，因此能够分批追加后续工作，而不是只能在开始时提交一次完整计划。不同委派调用目前是独立的持久化 DAG，不伪装成一张已经存在的全局 DAG。
- 子 Agent 使用自己的 `AgentDef.Tools` allowlist；委派工具只授予顶层 Agent，子 Agent 不继承该能力。父 Agent 通过 invocation-scoped `list_agents` 发现已注册 Agent 与其 allowlisted tool metadata；该工具仅暴露能力描述，不替代权限校验。此实现已在 PR #126 候选中，尚未合并。
- 单个 Agent 的并行工具调用预算与委派任务数、子 Agent 并发预算分开控制。工具调用输入在执行前按 JSON Schema 验证。
- 工具调用意图和结果写入 Session Event Log。结果未知时 fail closed，不能因为超时或重启就自动重跑可能有副作用的操作；需要证据或操作员核对。

因此，动态规划和动态追加任务的基础能力已经存在。下一步不是重写 Planner，也不是再造一个 Workflow DSL。

## 3. 真实缺口

当前有多个相互关联、但各自承担不同事实职责的持久化记录：

- parent Session Event Log：顶层 Agent 看到了什么、调用了什么工具、工具返回了什么，以及模型如何继续。
- delegation plan/execution：每次委派调用的任务 DAG、稳定 child Job ID、依赖关系和结构化报告。
- child Job / Session Event Log：子 Agent 的执行状态、工具调用历史和最终结果。

这些记录足以支持现有恢复路径，但还没有一个**只读的顶层执行视图**把它们按一次 parent Job 关联起来。由此产生的缺口是：

1. 恢复后可以重建对话和委派执行，但没有一个统一查询结果展示“顶层 Agent 做过哪些决定、调用过哪些工具、创建过哪些子任务、各自处于什么状态”。
2. 多次 `delegate_tasks` 调用各自有 DAG；调用之间的先后和因果存在于 parent event log / 模型上下文中，但没有被表达为跨调用 DAG 依赖边。
3. 用户和运维人员难以从一个稳定视图理解当前任务进度、阻塞位置和下一步动作。

这首先是**可观测性与执行状态投影**缺口，不是现有动态委派不能工作的证明。不能为了解决展示问题，立即再引入一套重复写入的 Workflow 状态库。

## 4. 建议的最小架构

### 4.1 一个 Job 是一次目标执行的根

沿用现有 parent Job ID，不新增另一套 Workflow ID。它关联：

- 顶层 Agent 的模型轮次和工具调用事件；
- 以 parent Job ID + ToolCall ID 标识的委派 invocation；
- invocation 下的 DAG task、child Job 和结构化 report。

### 4.2 执行记录仍是事实源，统一视图是可重建投影

第一版只增加只读查询/投影能力，不增加新的执行状态写入路径：

- 从 parent Event Log 按 Seq 重建顶层时间线。
- 从持久化 delegation executions 读取每次委派计划、任务依赖、child Job ID 和 report。
- 从 child Job 状态与 child Event Log 读取执行状态和恢复阻塞原因。
- 以 parent Job ID 关联这些信息，形成一次目标执行的结构化视图。

投影不得覆盖或重新解释底层事实。若某个来源读取失败，应明确返回不完整/错误，不得把缺失数据推断为成功或未执行。

### 4.3 关系语义保持诚实

第一版可以表达：

- 时间/因果顺序：parent event sequence；
- 工具调用归属：parent Job + ToolCall ID；
- 委派归属：delegation invocation；
- 子任务依赖：delegation plan 中显式的 `depends_on`；
- 子任务执行：child Job ID、状态和 report。

**不推断跨委派 invocation 的 DAG 边**。顶层 Agent 可能在收到前一批报告后，基于模型推理决定下一批任务；这段因果应由 parent event timeline 表达，除非未来有真实需求要求显式记录依赖。

## 5. 分阶段实施

### D1：只读执行视图

先实现一个小型查询边界（具体放置位置以代码依赖审查为准），输入 parent Job ID，返回：

- Job 基本状态；
- 按顺序排列的顶层模型/工具事件摘要；
- 每次委派 invocation 的任务 DAG；
- 每个 child Job 的状态、报告和恢复阻塞信息；
- 数据完整性/读取错误。

测试使用 SQLite 和确定性 fake Agent/Provider，不需要真实模型 API。重点验证多次委派调用、部分完成、重启后读取、child report 已落库但 parent 结果未落库，以及未知工具结果等路径。

### D2：进度消费

**已实现第一种消费入口：** 控制 API 增加 `GET /execution?job=<parent_job_id>`，直接调用 `loop.App.ExecutionView` 并返回 JSON。它复用控制服务现有的身份认证钩子和 loopback 监听边界，响应设置 `Cache-Control: no-store`。该端点只接受 GET，不要求启动模型或 Agent，也不创建第二份状态；缺少 job 参数返回 400，认证失败返回 401，投影读取/完整性错误返回 500。它为后续 CLI/网页 UI 提供稳定的只读消费入口，但本阶段不增加独立前端、轮询推送或任务控制功能。

### D3：动态控制增强（按真实需求）

只有在 D1/D2 暴露出具体问题后，再评估暂停/恢复/追加任务/人工接管等控制能力。现有 Session Inbox、Job Lock、工具审批和 reconciliation 优先复用。

## 6. 明确不做

- 不替换当前顶层 Agent 编排主路径，不让一次性 Planner 重新抢占主 Agent 决策。
- 不创建新的通用 Workflow DSL、可视化拖拽编辑器或 marketplace。
- 不把所有工具调用都强制转换为 DAG 节点。
- 不在第一版实现跨 Job 依赖、任意递归 Multi-Agent、常驻 Agent 组织或分布式 Runner。
- 不复制一套独立的 workflow 状态库，与 Event Log / delegation execution / Job Store 形成双重事实源。
- 不把 Agent 数量或每次委派任务数设成产品固定值；预算只负责资源保护。

## 7. 验收原则

D1 完成时必须证明：

1. 只凭已持久化的 Job、Event Log、delegation execution 和 child Job 数据，可以在进程重启后重建同一份顶层执行视图。
2. 多次委派调用不会互相覆盖，ToolCall ID 与 child Job ID 的关联稳定。
3. 部分成功、失败、取消、未知副作用和恢复阻塞都能被准确区分。
4. 读取投影不会执行工具、触发模型调用、改变任务状态或绕过权限网关。
5. 缺失或损坏的数据不会被静默显示为成功。

真实模型 E2E 仍然是独立验收项，不是 D1 自动化测试的替代品。

## 8. D1 实现记录（PR #63）

- 新增 `plugins/orchestrate/executionview`：只读 Builder、Job/事件摘要/委派/子任务视图类型。
- 新增 SQLite 查询适配：读取 Job 快照和某个 parent Job 下的全部委派 invocation；先关闭 invocation 查询 Rows，再加载每次 invocation 的子任务，兼容 SQLite 单连接配置。
- 新增 `loop.App.ExecutionView(ctx, jobID)`，只依赖现有 Job Store 与 Event Log。
- Parent 和 child 会话事件只投影事件类型、顺序、工具身份和执行状态，不复制原始 prompt、工具参数、工具输出或模型正文。
- 复用 `eventlog.Replay` 暴露 unresolved tool attempts，保留 idempotent/irreversible 属性；未知副作用不被显示为已完成。
- 缺失 child Job、缺少对应 parent invocation event 作为 integrity issue；日志序号损坏、payload 无法解析、委派身份不匹配、未知 execution status、无效 report 直接报错。
- 对仍处于 `planned` 的 child，稳定 Job ID 已预留但 scheduler 可能尚未物化 Job 行；这是合法的短暂状态，不误报为数据损坏。终态执行必须有与 execution status 一致的结构化 report；非终态不得提前附带最终 report。
- 测试覆盖多次委派按 parent event 顺序重建、隐私字段不进入事件摘要、未知工具结果保持 unresolved、缺失 child Job 告警，以及 SQLite 关闭并重新打开后仍能重建部分完成的任务。
- D2 的第一种消费入口由 PR #65 提供：受现有控制 API 认证与 loopback 边界保护的只读 HTTP JSON 端点；当前仍没有专门的可视化前端。



## 9. D2 实现记录（HTTP 查询端点）

- `plugins/frontend/ctl` 新增 `GET /execution?job=<parent_job_id>`，通过现有 `Server.authenticate` 认证路径保护执行视图。
- 端点委托给 `loop.App.ExecutionView`，不重复实现投影逻辑，不执行模型/工具，不改变 Job 状态。
- 响应为 JSON，并设置 `Cache-Control: no-store`，避免浏览器或中间缓存保留可能包含任务描述和报告的执行数据。
- 测试使用真实临时 SQLite 数据库验证投影响应和读取不改变 Job 状态；另覆盖 GET 限制、必需参数和认证失败。
- 当前只提供只读 API；没有引入 Web UI、轮询机制、事件推送或控制操作。
