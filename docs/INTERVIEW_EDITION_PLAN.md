# Loom 面试版

## 目标

为 AI Agent 架构师岗位面试构建一套可复现、可运行的 Loom 演示版本。本分支是面试用途的独立交付线，不改变也不阻塞持续推进的 `main` 主线。

重点展示：
- Agent Runtime 与生命周期管理
- Planning 与 DAG 任务编排
- 执行可靠性与故障恢复
- 工具权限策略、人工审批与安全边界
- 模型 Provider、路由与预算控制
- 工程验证与运维边界意识

## 分支策略

- 分支：`release/interview-mvp`
- 起点：`main` 的提交 `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`
- 本工作不合并或重定向已有 Draft PR。
- 未经用户明确批准，不将本分支合并到 `main`。
- 所有能力描述必须对应实际代码和可复现的验证结果。
- 优先采用小而易审查的提交，沿用现有 Go 架构；不为假设性的未来需求扩张平台复杂度。

## 基线能力盘点

起点版本的 README 描述了以下能力：
- Kernel / Plugin Host、Slot 注册表、Hook 总线、权限网关、Session 与 ReAct 循环。
- OpenAI-compatible 模型 Provider、Key Pool、模型路由和分层预算。
- 基于 SQLite 的个人 Profile 存储。
- 通用与代码场景 Pack，包含读写和命令工具。
- Planner、DAG 依赖执行、Replan、Resume，以及仅监听 loopback 的控制 API。
- Session Event Log 与 DAG 恢复。
- 基于 SQLite FTS5 的 workspace-scoped RAW-RAG 记忆检索，并将脱敏后的派生搜索投影与原始事件分离。

明确记录的限制：
- 默认 local executor 不是隔离沙箱。
- Team Profile / PostgreSQL 及若干企业级多用户能力尚未完成。
- Memory 评估、Artifact 归档和部分治理能力仍在开发中。
- README 虽描述了 Docker / bwrap / Seatbelt executor，但在作为演示保证前，必须检查实际运行时可用性和平台前置条件。

## 交付策略

### P0 — 可运行的面试路径

1. 在精确分支 HEAD 上验证干净构建、测试、vet 和 CLI help。
2. 建立清晰的配置流程，使用文档说明的 OpenAI-compatible endpoint。
3. 在真实临时/本地 workspace 中端到端执行一个任务：检查文件、制定计划、对写入和命令请求审批、执行、测试并汇报结果。
4. 演示任务中断与恢复，并解释持久化状态的边界。
5. 让安全默认值和失败行为清晰可见，不通过预设成功结果掩盖问题。

### P1 — 架构证据

1. 产出基于当前实现的架构总览。
2. 说明任务生命周期以及数据/状态转换。
3. 说明权限、审批决策和工具风险边界。
4. 说明故障模式、恢复保证和明确不保证的内容。
5. 记录精确 CI / 测试证据以及可复现的演示命令。

### P2 — 仅在确有必要时推进

- 更完整的遥测和运维指标。
- 企业级多租户部署。
- Kubernetes / 分布式 Runner 集成。
- 额外的 Memory / Artifact 能力。

## 验收标准

- 新用户能够按照文档，从干净 checkout 构建并运行该版本。
- 至少使用一个真实配置的模型 endpoint，在临时 workspace 中完成一次端到端任务。
- 对一个有副作用的操作演示审批行为。
- 在真实中断或受控停止后演示恢复行为。
- 自动化测试覆盖关键安全性和可靠性声明。
- CI 证据对应精确的最终 commit SHA。
- 文档区分已实现、已测试、依赖平台条件和计划中的能力。
- Resume / Recovery 演示不得在系统无法证明时宣称外部副作用 exactly-once。

## 简历与面试证据

推进过程中持续记录：
- Commit SHA 与变更摘要
- 测试命令及结果
- CI Run ID 与结论
- 可复现的演示记录/步骤
- 架构决策及被否决的替代方案
- 已知限制与诚实的面试边界

最终简历项目描述必须基于已验证的实现和证据记录生成，不能仅依据本计划书。
