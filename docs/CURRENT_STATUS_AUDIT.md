# Loom 当前状态审计（PR 112 文档线）

本文件是 PR 112 的文档/审计视角，代码实现以 PR 126 `integration/runtime-artifact-v1-stack` 为准。

文档阅读顺序和历史内容处理规则见 [docs/DOCUMENT_STATUS.md](DOCUMENT_STATUS.md)。本文件是当前审计摘要，
不是 PR 112 长篇历史记录的复制品。

## 当前判断

Loom 的产品定位是 **Autonomous Engineering Workspace**；Independent AI Agent Harness / Runtime 是其核心技术基础。当前代码已形成可持久化、可恢复、带 workspace 隔离、Artifact、Memory、动态 Parent/Child 委派和沙箱执行的工程执行底座。产品成熟度仍以完整工程任务闭环（理解、规划、执行、恢复、验证和交付）的端到端证据判断。PR 112 继续承担主计划、历史审计和风险记录，不应被当作另一套可直接合并的代码基线。

## 最新实现证据

PR 126 当前实现已完成一次真实 Provider 验收：

2026-12-27 验证补充：在允许 loopback 和 macOS sandbox 自检的环境中，PR 126 当前代码的
`go test -race ./...` 已通过。此前暴露的跨进程锁测试夹具生命周期和 macOS canonical path
期望问题已修正，不能再作为当前代码缺陷记录。

- Parent/Child Job、delegation plan、Session Event、tool attempt 和 Trace 均持久化；
- 真实 `read_file` 和 Child workspace 分配正常运行；
- 中断后的 Job 保持可恢复状态，Resume 继续进入恢复流程；
- 分类器事件已从对话回放中隔离，避免 Resume 把分类结果当作最终答案；
- delegation review criterion 必须逐字匹配持久化 acceptance criterion，模型提示和错误反馈已增强；
- 无审批器时写入操作保持拒绝，没有通过真实测试绕过权限门。

## 未关闭事项

当前按三个问题簇推进：安全闭环（Artifact、审批和外部副作用恢复）、事实闭环
（Observability 与 RAW-RAG 质量基线）、产品化（插件隔离、team profile、部署运维）。
不会把历史文档中的旧条目重新当作独立当前任务。

- Artifact 生命周期完整故障注入审查：自动化 SQLite 路径已复核并通过，仍需并发写入和真实文件系统故障注入；
- 受控本地审批写入和外部副作用强杀/未知结果恢复已验收；生产外部系统仍需专门 reconcile 场景；
- Artifact V4 retention/purge 后 provenance 的故障注入审计；
- Agent Observability 的决策、恢复和 parent-child trace 展示闭环；
- P7-E 人工复核 corpus 与可代表性的真实检索质量基线；本地私有链路已跑通，但当前只有助手初标的诊断样本；
- process/WASM 隔离、team profile 和部署运维文档。

2026-12-27 自动化 Artifact 审查：`go test ./plugins/store/sqlite -count=1` 通过；已明确验证
已完成的 Child Artifact acceptance ledger 随 workspace purge 清理，`publishing` 状态继续阻塞 purge。
本轮未发现新的代码缺陷。

2026-12-27 当前 HEAD 的 Artifact source/test re-review（PR #126 `d9b43902006bc0b553cc4766ba3d3ce27aca1270`）未发现已确认的生产正确性或安全缺陷。现有覆盖包括多连接 capture/GC、单快照 export、同目的地并发 import、注入式事务回滚和 purge 回滚。完整故障注入仍未关闭：真实文件系统读/临时 spool create-write-sync-seek-close-remove 失败，以及跨进程并发语义仍需专门验证。详见 [Artifact Lifecycle Re-review — 2026-12-27](reviews/ARTIFACT_LIFECYCLE_REVIEW_2026-12-27.md)。

2026-12-27 受控真实副作用验收：真实 Provider 产生 `write_file` 请求后，审批队列先 pending，
人工批准后文件才写入，Job 为 `done`，事件记录 approved/executed/completed。随后中断一个真实
`run_command`（命令先写 marker 再 sleep），恢复明确返回 `tool outcome unknown` 并拒绝自动重试，
marker 保留，Job 记录为 `failed/process restarted`。

2026-12-27 RAW-RAG 本地链路补充验收：使用受控真实 Provider Job 的本地 SQLite，生成了 owner-only
私有快照、脱敏 worksheet 和 source manifest，并实际完成 `corpus-report`、`corpus-convert` 及固定快照
上的 `corpus-evaluate -retriever session_event`。本轮修复了两个真实契约问题：converter 接受快照指纹
字段；bootstrap worksheet 提供保守的 `category=literal` / `split=development` 默认值，避免生成不可转换
的 worksheet。样本为 1 个查询、3 个候选，标签是助手初步标注，不是人工 ground truth；因此只记录为链路
诊断，不关闭 P7-E、不调整生产排序，后续仍需人工复核和扩充样本。

跨进程委派恢复测试在受限本地 macOS 环境中曾因 `httptest` loopback listener 被拒绝；随后已在允许 loopback 的环境中完成复验，当前 PR 126 HEAD 的 `go test -race ./...` 通过。受限本地环境的失败不作为当前代码回归。

## 当前决策

PR 126 是活动代码候选，PR 112 是配套计划/审计文档线。历史 CI 结论必须绑定精确 SHA；不把 PR 112 整体合并到 PR 126，也不在真实外部副作用验收和 P7-E 质量基线完成前推进 P8。
