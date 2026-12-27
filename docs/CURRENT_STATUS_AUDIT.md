# Loom 当前实现审计

审计基线：`integration/runtime-artifact-v1-stack`，以当前分支最新提交为准；历史提交号仅保留在
Git 记录中，不再作为当前状态判断依据。

## 当前结论

Loom 已经具备一个可持久化、可恢复、带工作区隔离和沙箱执行能力的 Agent Runtime。当前代码主线已经覆盖 Runtime、Memory、Artifact、动态委派和本地 Workspace UI 的主要实现路径。

PR 126 的 GitHub 验证记录覆盖 Go checks、race tests、Chromium E2E、六平台交叉编译、Linux Bubblewrap 和 macOS Seatbelt。PR 126 仍是 Draft/Open，`main` 未合并；本地受限环境下的失败不能直接等同于代码回归。

2026-12-27 在允许 loopback 和 macOS sandbox 自检的环境中，当前 HEAD 的 `go test -race ./...`
已通过。此前失败的跨进程锁测试夹具生命周期和 macOS canonical path 期望已修正；这两类失败不是
Runtime 代码回归。

## 已实现能力

- Session Event Log、事件回放、DAG Resume、Job/Step 持久化和跨进程锁。
- 单 Agent 与动态 Parent/Child Agent 委派。
- Workspace 隔离、路径约束、Artifact capture/read/search 和 Child Artifact 交付。
- Artifact V4 导入导出：有界 spool、preflight、校验、回滚、冲突检测和 archive execution mode。
- Artifact Memory 显式 opt-in、脱敏 projection、FTS 检索、rebuild、revoke 和 workspace purge 清理。
- ExecutionView、只读执行 API、Workspace UI 和浏览器端交付验收。
- Linux Bubblewrap 与 macOS Seatbelt 执行器及进程树取消测试。
- 离线 Memory corpus 准备、人工标注页面、匿名转换、质量报告和 SessionEvent/Artifact 评估入口。

## 未闭环事项

当前工作按问题簇推进，而不是按文档条目逐个重复处理：

1. **安全闭环**：Artifact 并发/文件系统故障注入；受控本地审批写入和真实外部副作用强杀已验收；生产外部系统仍需专门 reconcile 场景。
2. **事实闭环**：决策、计划修订、恢复和 parent/child trace 的 Observability；RAW-RAG 仍缺人工复核语料与可代表性的真实质量基线。
3. **产品化**：process/WASM 插件隔离、team profile、部署与日志运维。

三条主线共享当前 Runtime 基线，但安全闭环优先；产品化不阻塞核心 Runtime 的安全验收。

### P1：真实运行验收

已在独立临时 Git workspace 中用真实 Provider 验证 tool calling、动态委派、Resume、审批写入和受控外部副作用中断恢复。

受控本地命令的真实进程强杀时序已通过；未知工具结果继续保持阻塞，不能被自动恢复为成功。

### P2：Artifact 生命周期

代码和测试已经覆盖大部分边界，包括 retention、purge、pruned event provenance、跨 workspace 隔离、导入回滚和索引清理。剩余工作是一次完整的故障注入审查，重点检查：

2026-12-27 自动化审查结果：`go test ./plugins/store/sqlite -count=1` 通过；补充验证了已完成的
Child Artifact acceptance ledger 会随 workspace purge 清理，而 `publishing` 状态仍会阻塞 purge。
本轮未发现新的代码缺陷。

- retention/purge 后 provenance 的长期可解释性；
- 跨 workspace 关联异常；
- import/export 中途失败后的全部回滚；
- Preview 与 Apply 在并发写入下的差异是否被用户明确理解。

### P7-E：检索质量

评估工具链已实际跑通：从真实本地 Job 生成私有快照和 worksheet，补齐标签后完成匿名转换、质量预检和 SessionEvent-only 评估。当前仅有 1 个查询、3 个候选，标签是本轮助手的初步标注而非人工 ground truth；因此报告只能作为链路诊断，不能作为真实质量基线，也不能据此调整生产排序。下一步仍需人工复核并扩充查询集。

### Observability

已有 trace、Session Event、usage 和 ExecutionView，但还需要补齐决策、计划修订、恢复、阶段耗时和 parent-child trace 的完整展示。不得记录隐藏思维链、原始密钥或不受控的模型/工具正文。

### 产品化

process/WASM 插件隔离、team profile、真实部署/日志运维文档仍未完成。

## 后续执行顺序

1. 获取真实 Provider 配置后，完成真实任务和 Resume 验收。
2. 在不改变现有 Artifact 数据契约的前提下完成 P2 故障注入审查。
3. 补齐 Agent Observability 的事实事件和执行页展示。
4. 对已生成的本地私有 worksheet 做人工复核并扩充样本，形成第一份可解释的真实检索基线。
5. 最后选择性整理 PR 112 文档；不把 PR 112 整体合并到当前代码线。

## 验证边界

本地受限环境中，部分需要 loopback 监听、macOS sandbox-exec 或特定临时目录映射的测试可能失败。当前 HEAD 的权威跨平台验证以 GitHub Actions 精确提交结果为准；本地测试失败时必须区分环境限制和代码回归。

## 真实 Provider 验收记录

使用仓库中的本地配置文件，在不发送项目源文件的临时 Git 工作区中完成了真实 Provider 验收：

- 真实模型成功完成 Agent 调用、`read_file`、Parent/Child 委派和 Artifact capture。
- SQLite 持久化了 Parent/Child Job、delegation task、model call、tool attempt 和统一 Trace ID。
- 人工中断后，Job 保持 `running`，事件和工具执行事实没有丢失。
- 修复了分类器 `model_call` 污染 Resume 对话回放的问题。分类器事件仍保留用于 usage/observability，但带有 `intent_classification` purpose，不再被当作最终答案。
- 修复后的 Resume 已继续进入 Child 恢复和 Artifact review 流程，证明分类器污染问题已消失。

真实恢复测试曾暴露一个模型契约问题：Provider 生成的 `review_child_artifact` criterion 与持久化 delegation task 的声明不一致时，系统会按 fail-closed 规则拒绝 review。已修复 Parent orchestration prompt 和工具错误反馈，使模型明确复制持久化 criterion 的原文；精确匹配校验仍然保留。修复后的真实 Provider 委派测试已完成：Parent 和两个 Child Job 均为 `done`，最终结果正确，未发生未经批准的写入。

2026-12-27 受控真实副作用验收：`write_file` 请求先进入 pending，人工批准后文件写入成功，Job
为 `done`，事件记录 `action=confirm/approved=true/executed=true/completed=true`。随后用真实
`run_command` 执行“写入 marker 后 sleep”的命令，在 marker 已落盘后中断 Loom；恢复明确返回
`tool outcome unknown` 并拒绝自动重试，marker 保留，Job 记录为 `failed/process restarted`。

2026-12-27 RAW-RAG 本地链路验收：使用上述真实 Provider 审批 Job 的本地 SQLite，生成了 owner-only
私有快照、脱敏 worksheet 和 source manifest；修复了 manifest 新增快照指纹字段未被 converter 接受、
以及 bootstrap worksheet 缺少 `category`/`split` 的契约不一致。补齐初步标签后，`corpus-report`、
`corpus-convert` 和固定快照上的 `corpus-evaluate -retriever session_event` 均成功。该样本为
`queries=1/candidates=3`，报告为诊断数据，不是人工标注或统计意义上的质量结论；私有文件未进入 Git。
