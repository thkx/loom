# Loom 面试版架构说明

本文描述 Interview Edition 分支 HEAD 上的实际实现，是一份实现导览，不是目标态架构设计。

## 1. 系统形态

Loom 是一个基于 Go 的单用户 Agent Harness。CLI 作为应用组合根（composition root）：加载配置、打开 SQLite 存储、构建模型/provider 与路由组件、注册插件和场景 Pack，随后组装 Session 与编排运行时。

```mermaid
flowchart TD
    U[用户 / CLI] --> C[cmd/loom 组合根]
    C --> O[意图分类与任务编排]
    O -->|直接任务| S[Session / ReAct Agent]
    O -->|计划任务| P[Planner]
    P --> D[DAG Executor]
    D --> S
    S --> G[权限网关]
    G -->|只读 / 已允许| T[Tool]
    G -->|需要确认| A[通过 loopback 控制 API 审批]
    A --> T
    T --> E[Executor / 外部副作用]
    S --> L[Session Event Log]
    D --> DB[(SQLite Job / Step Store)]
    L --> DB
    S --> M[模型路由器]
    M --> K[OpenAI-compatible Provider / KeyPool / Budget]
    C --> X[Plugin Host / Slots / Hooks]
    X --> S
```

该图表达的是逻辑关系：运行时在同一进程内组装。它不是分布式控制平面、多租户服务，也不是一组独立部署的微服务。

## 2. 主要运行时边界

| 边界 | 职责 | 当前实现 |
|---|---|---|
| Composition Root | 配置加载与依赖组装 | `cmd/loom` |
| Kernel | 插件生命周期、Slot 注册表、Hook 总线、权限、Session、Agent 循环 | `kernel/` |
| Model Infrastructure | Provider 调用、模型选择、Key 轮换/冷却、预算感知路由 | `plugins/model` 及相关模型包 |
| Scenario Capabilities | 通用与编码工具/Agent | `plugins/pack/general`、`plugins/pack/code` |
| Orchestration | 意图分级、规划、DAG 校验/调度、Replan | `plugins/orchestrate/` |
| Execution | 感知 workspace 的本地或可选隔离命令执行 | `plugins/exec/` |
| Persistence | Job、DAG Step、事实/学习状态、Session Event | `plugins/store/sqlite` |
| Control Surface | Steer、Interrupt、Approval 与任务操作 | `plugins/frontend/ctl` |

这些包边界由真实的 Go interface 和进程内组件构成。不要将其描述为完整的动态远程插件市场或分布式 Service Mesh。仓库中的 seam inventory 记录了哪些扩展点是动态注册、哪些仍由代码手动组装。

## 3. 任务生命周期

1. CLI 创建应用依赖图，并打开配置的 SQLite 数据库。
2. 意图分类选择直接 Agent 路径或 Planning/Orchestration 路径。分类失败时回退到更保守的单 Agent 层级。
3. 对计划型任务，Planner 生成结构化步骤。DAG 层校验依赖关系和环，并调度依赖已就绪的工作。
4. Session 运行 Agent 循环。模型请求经过配置的 router/provider 路径。
5. Tool 调用经过权限网关。Tool 声明携带自身默认动作；有副作用的代码工具默认需要确认。
6. 获批工具通过配置的 executor 执行。Workspace 文件工具会检查相对路径、路径穿越和符号链接；这些检查不等于 OS 沙箱。
7. Job/Step 状态和 Session Event 持久化到 SQLite。Event Log 也用于恢复和 Self-heal 检查。
8. Resume 时，Loom 重新加载 Job 和持久化 Step 状态，重建 DAG，并复用已完成工作、继续符合条件的未完成工作。恢复能力受持久化状态和工具副作用约束，不保证 exactly-once。

具体执行路径取决于任务。除非运行 trace 和配置能够证明，否则不要宣称某个任务使用了 DAG、Replan、特定 executor 或某条 Self-heal 规则。

## 4. 权限与执行边界

- Tool 风险由每个 Tool 自己声明。Plan Mode 可以允许只读工具；写入/命令工具默认需要确认。
- 人工审批是授权检查点，不是进程隔离。
- 默认的 `local` executor 继承 Loom 进程的 OS 权限运行，明确不具备隔离能力。
- Docker/Podman、Linux bwrap 和 macOS Seatbelt 的主机前置条件及隔离限制不同。面试演示前必须在实际机器上验证可用性并通过运行时自检。
- Control API 仅监听 loopback。当前 personal-profile control API 没有身份认证；不得通过反向代理、端口转发或公网接口暴露。
- 文件工具的 workspace 路径检查，无法约束 local executor 执行的任意命令所产生的副作用。

面试演示应使用一次性 workspace，并在接受前检查每一条审批请求。

## 5. 持久化、恢复与记忆

SQLite 是当前 personal-profile 路径的持久化后端，保存任务/Job 状态、DAG Step、Session Event 和其他本地状态。Session Event Log 提供可审计的执行历史，也是恢复输入；它不是分布式事件总线。

RAW-RAG 记忆采用 workspace scope，并通过 SQLite FTS5 对原始 Session Event 证据的脱敏派生投影进行检索。检索结果可返回来源 ID 和相邻事件上下文。当前实现不包含 embedding/vector search。

当前恢复契约有明确边界：

- Resume 需要相同数据库和 workspace identity。
- 相关启动参数（例如 sandbox、MCP/process plugins 和 self-heal flags）必须由操作者保持一致；完整启动配置不会自动持久化。
- Resume 也支持重新指定 `-no-linucb`，以保持模型路由配置一致。`-budget` 只设置续跑进程的新预算上限；预算消耗不会跨进程恢复，因此不构成整个 Job 的累计预算保证。
- 工具可能在中断前已产生外部副作用，但其完成状态尚未记录；根据持久化状态和 replay boundary，恢复时可能再次执行。
- 不保证外部副作用 exactly-once。

## 6. 值得讨论的可靠性机制

- 调度前进行 DAG 依赖校验和环检测。
- 持久化 Job/Step 状态和 Session Event，以支持重启与恢复。
- Tool-call replay 会丢弃未完成的、有副作用风险的工具轮次，而不是将其当作已完成的一轮。
- 传播 Step 持久化错误：状态写入失败时，不允许内存中的 DAG 仍将该 Step 标记为成功。
- 基于连续工具失败、Token 激增和慢 Step 的 Self-heal 规则；当前自动动作范围刻意保持有限。
- CI 中启用 race 的自动化测试和跨平台编译检查。

这些机制提升可观测性和可恢复性，但不能消除所有故障窗口，也不能让任意工具变成事务操作。

## 7. 当前范围与明确的非目标

当前 personal-profile 路径已实现：

- 进程内 Plugin/Kernel 架构和 ReAct Session。
- OpenAI-compatible 模型访问和预算感知路由。
- 直接 Agent 与 Planner/DAG 编排路径。
- Tool 权限声明和人工审批流程。
- SQLite 持久化、Session Event 和有边界的 Resume 行为。
- Workspace-scoped FTS5 RAW-RAG 检索。
- Local execution，以及依赖平台条件的可选隔离后端。

尚不能视为已验证的生产能力：

- 多租户团队身份与租户隔离。
- 基于 PostgreSQL 的共享部署。
- 分布式 Runner、Kubernetes 编排或控制平面水平扩展。
- 对公网开放且带身份认证的 Control API，或内置 TLS/反向代理部署。
- 外部副作用 exactly-once。
- 对所有 executor 都提供强安全沙箱的保证。

## 8. 推荐的面试叙述

一个可信的架构故事不应该是“我构建了一个完整的分布式企业级 Agent 平台”，而应该是：

> 我构建了一个基于 Go 的个人 Agent Runtime，重点解决执行过程可检查、可恢复的问题。核心将 Agent/Session 生命周期、模型路由、工具策略、任务编排、执行和持久化拆分为清晰的小接口。Planning 可以生成带依赖关系的 DAG；Tool 调用经过显式权限决策；Job/Step 状态和 Session Event 会持久化，使中断后的工作能够在明确边界内重建。实现过程中，我修复了真实的边界问题，例如 Plan Mode 对所有 Tool 一视同仁，以及 Step 状态写入失败却被忽略的问题，并为这些问题增加了回归测试。我会明确说明当前单用户和本地执行的限制，而不会把计划中的企业功能说成已经交付。

只使用与正在讨论的精确代码版本和 CI 证据相符的能力声明。
