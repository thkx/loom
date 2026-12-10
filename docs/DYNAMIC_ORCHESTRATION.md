# Dynamic Orchestration：动态编排设计基线

状态：设计基线已提交；D1 只读查询边界已实现（PR #61），D2 最小 CLI JSON 消费入口已实现；人类可读摘要、HTTP/UI 尚未实现。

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
- 子 Agent 使用自己的 `AgentDef.Tools` allowlist；委派工具只授予顶层 Agent，子 Agent 不继承该能力。Agent 能力发现由 PR #55 提供的 `list_agents` 补充，尚需随 PR 集成。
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

### D1：只读执行视图 —— 查询边界已实现（PR #61）

实现位于 `plugins/orchestrate/loop/execution_view.go`：`loop.App.ExecutionView(ctx, parentJobID)`。

当前返回：

- Parent Job 的原始任务描述、状态和错误；
- 按 Session Event Seq 排序的顶层模型/工具事件摘要；
- 每次 `delegate_tasks` invocation 对应的任务集合与依赖；
- 每个 child Job 的 Job 状态、delegation 状态、结构化 report 和错误，两个状态分开保留；
- 未持久化委派与损坏的持久化记录有明确区分；后者 fail closed。

查询只读取 Job、Event Log、delegation execution 和 child Job 快照；计划存在性与任务记录通过同一 SQLite 读事务检查，避免并发写入造成瞬时误判。视图不返回原始提示词、工具参数和工具输出，不触发模型、工具、恢复或 reconciliation。

SQLite 自动化测试覆盖多次委派、部分完成、未持久化委派、未知工具结果、损坏计划记录、只读行为和关闭/重开 Store 后重建视图。GitHub Actions exact head `8512ec8b0295c3bd8f513de22dd799c1b8a19275` 的 7/7 Jobs 通过；后续 D1 补充测试与文档变更仍需在最终 head 重新验收。真实模型 API 不参与此项测试。

边界：当前是编排层查询 API，尚未接入 CLI/HTTP/UI；也没有把子会话完整事件时间线展开到每个 child 卡片。后续按 D2 的真实产品消费需求决定是否扩展。

### D2：进度消费 —— 最小 CLI JSON 入口已实现（PR #62）

新增 `loom inspect [-db loom.db] <job_id>`，输出 D1 的只读 JSON 视图。该命令：

- 不构造模型 Provider/Agent，不需要 API Key；
- 通过 `sqlite.OpenReadOnly` 以 SQLite `mode=ro` 打开已存在的数据库；
- 不执行 schema 初始化、迁移、恢复、工具调用或模型调用；
- 任务不存在、事件损坏或持久化数据不一致时返回错误，不输出伪造的成功状态。

README 已补充用法。当前先提供稳定的机器可读 JSON，尚未增加人类可读摘要、HTTP API 或 UI；是否需要这些体验改进，留待真实使用反馈决定。展示层只消费 D1 只读视图，不另建一份可写状态。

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
