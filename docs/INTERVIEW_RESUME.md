# Loom 项目简历与面试摘要

> 本文用于从当前 Interview Edition 分支提炼简历和面试材料。项目能力以当前代码、自动化测试和实际运行证据为准。真实模型端到端演示、审批记录和中断恢复演示完成前，不应声称这些场景已经在目标机器上验收。

## 项目名称

**Loom — 基于 Go 的个人 AI Agent Runtime 与任务编排平台**

## 项目简介

独立设计并开发一个本地优先的 AI Agent Runtime，将 Agent/Session 生命周期、模型访问与路由、工具权限治理、任务规划与 DAG 执行、执行状态持久化和恢复整合到统一运行时中。重点解决 Agent 执行过程的可检查性、工具调用的授权边界，以及任务中断后的状态重建问题。

当前定位是个人/单用户 Runtime，不将其包装成已交付的企业级多租户平台。

## 技术栈

Go、SQLite、OpenAI-compatible API、ReAct、DAG、Plugin Architecture、MCP、Docker/Podman、SQLite FTS5、Go race detector。

## 可用于简历的项目描述

- 设计并实现 Go Agent Runtime 内核，通过 Plugin Host、Slot、Hook、Session 和权限网关组织运行时扩展与 Agent 生命周期。
- 实现直接 ReAct Agent 与 Planner/DAG 两类任务路径，支持依赖校验、步骤调度、Replan、任务状态持久化和 Resume。
- 将 Job、DAG Step 与 Session Event 持久化到 SQLite，围绕完整 Tool-call round 定义恢复边界；对无法确认提交状态的有副作用工具调用采取保守恢复策略，不承诺外部副作用 exactly-once。
- 建立 Tool 风险声明、Plan Mode 只读策略和人工审批流程；集成 MCP stdio/Streamable HTTP 工具接入，并为本地执行与可选隔离执行器明确区分授权和 OS 隔离边界。
- 实现 OpenAI-compatible Provider 接入、Key Pool、模型路由和预算控制；支持基于反馈的 LinUCB 路由学习及离线策略评估。
- 基于 SQLite FTS5 实现 workspace-scoped RAW-RAG 记忆检索，将原始 Session Event 与脱敏派生搜索投影分离，并保留检索来源追踪。
- 建立自动化工程验证，包括 Go vet、race-enabled tests、CLI 构建、跨平台交叉编译和针对恢复/权限/数据隔离边界的回归测试。

## 面试时重点讲的工程决策

1. **权限模型拆分**：区分 Tool 默认动作和 Plan Mode 下是否只读可用，避免把“默认允许”误当成“无副作用”。
2. **持久化失败处理**：将 Step 状态写入视为状态提交的一部分；持久化失败时不能让内存调度器继续报告成功。
3. **Replay 边界**：不把未完成的有副作用 Tool round 当成成功结果；明确系统无法保证任意外部副作用 exactly-once。
4. **RAW-RAG 数据边界**：原始事件作为证据保留，搜索索引使用脱敏派生投影，避免为检索而篡改原始记录。
5. **Self-heal 范围控制**：只对 Runtime 可观测的事件信号采取有限动作，不承诺无法证明或无法回滚的通用自愈。

## 必须主动说明的边界

- 默认 `local` executor 不是 OS sandbox；人工审批不是隔离机制。
- Control API 仅限 loopback，当前 personal-profile 控制 API 没有身份认证，不应暴露到公网或通过端口转发开放。
- Resume 需要相同数据库、workspace 和相关运行时配置；预算消耗不会跨进程持久化。
- 工具外部副作用不保证 exactly-once。
- 多租户身份与隔离、PostgreSQL 共享部署、分布式 Runner、Kubernetes 编排和公网控制平面不属于当前已验证能力。
- CI 的跨平台交叉编译不等于在所有操作系统完成真实运行时验收。

## 当前验证状态

- Interview Edition 专属 CI 曾在代码检查点 `b04c825f44f3061bb5afe5d57f51e8dd78842277` 的 Push 与 PR 事件上通过 vet、race tests、构建和演示 fixture 断言。
- 同一检查点的仓库通用 PR CI 暴露出 `cmd/loom/main.go` 一处 gofmt 空行问题；已修复，并将 changed-Go-files 格式检查补入 Interview workflow。
- 格式修复后的最新分支状态仍需由 GitHub Actions 对最新 HEAD 重新验证；不得将旧 SHA 的 CI 结果冒充为最新 SHA 的绿灯。
- 真实模型任务、实际审批行为和真实中断/恢复演示尚待本地执行，操作步骤见 [INTERVIEW_DEMO.md](INTERVIEW_DEMO.md)。

## 30 秒口述版本

我独立设计并实现了一个基于 Go 的个人 AI Agent Runtime。它把 Agent 生命周期、模型路由、工具权限、任务编排和执行持久化放在同一个运行时里。简单任务走 ReAct，复杂任务可以通过 Planner 生成 DAG；任务和会话事件会持久化到 SQLite，支持在明确边界内恢复。我花了较多精力处理工具权限、持久化失败和副作用 Replay 这些工程问题，同时明确区分人工审批与操作系统沙箱，不把个人 Runtime 包装成已经完成的企业级分布式平台。

## 面试演示入口

- 演示操作手册：[INTERVIEW_DEMO.md](INTERVIEW_DEMO.md)
- 架构说明：[INTERVIEW_ARCHITECTURE.md](INTERVIEW_ARCHITECTURE.md)
- 工程故事库：[INTERVIEW_STORY_BANK.md](INTERVIEW_STORY_BANK.md)
- 推进与验证记录：[INTERVIEW_PROGRESS.md](INTERVIEW_PROGRESS.md)
