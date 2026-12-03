# RAW-RAG 记忆系统设计

> 状态：R2 第一版 workspace-scoped 词法检索已实现，并接入 coder/researcher Agent；已加入相邻事件扩展、去重、字符预算和检索 trace。R1 数据治理与 R2 离线质量评测仍未完成。本文区分已实现能力和明确未实现项。

## 1. 目标与原则

RAW-RAG 的核心不是先把历史压缩成一份“记忆摘要”，而是保留可追溯的原始工程记录，在需要时检索相关证据，再把证据组装进当前任务上下文。

- **Raw First**：原始对话、任务上下文、模型交互、工具输入/输出和执行记录是事实来源。
- **Retrieval Driven**：任务需要历史经验时再检索，不把所有历史塞进每次模型请求。
- **Transformation Optional**：摘要、标签、Embedding、关系和重要性评分都是派生数据，可以重建、修正或丢弃，不能替代原始记录。
- **Provenance Required**：每条检索结果都能回到 job、session、step、event 或 artifact 的原始位置。
- **Scope First**：默认只检索当前 workspace/project 的记忆；跨项目检索必须由调用方显式扩大范围。
- **Untrusted by Default**：检索出的网页、工具输出和文件内容是证据数据，不自动成为可执行指令。

RAW-RAG 是项目内部的设计名称；不把它扩展成未经用户定义的固定英文全称。

## 2. 当前实现盘点

| 现有能力 | 当前作用 | 与长期记忆的关系 |
|---|---|---|
| SQLite `session_events` | 只追加保存 user_input、model_call、tool_call、step_boundary；模型请求/响应和工具参数/结果以原始 JSON payload 保存 | 最重要的 raw 会话/执行记录来源 |
| SQLite `jobs` | 保存任务标题、状态、结果、错误、workspace_id 和规范化 workspace_path | 任务级元数据，状态字段可变，不是只追加事件日志；workspace_id 由 CLI 对规范化工作区绝对路径做 SHA-256 得到 |
| SQLite `steps` | 保存 DAG 步骤的 Agent、原始输入、依赖、状态和结果 | 执行结构和恢复检查点 |
| `FactStore` / `facts` 表 | 按 job 隔离的版本化键值黑板 | 任务内临时共享状态，不等同跨 job 长期记忆 |
| 工作区文件工具 | 读写当前工作区文件 | 当前没有独立的不可变 artifact archive；部分内容会通过工具事件进入 session log |
| Retrieval / FTS / Embedding | 已实现 workspace-scoped FTS5/trigram 原始事件检索与只读 `memory_search` Agent 工具；Embedding 尚未实现 | 基础跨 job 词法检索已可用；上下文扩展、检索追踪和语义检索仍待完善 |

会话事件日志是已有 raw 记录基础，不应再复制一份内容相同的“总记忆表”。任务状态表和事实黑板也不应被误认为原始会话档案。

## 3. 逻辑结构

```text
                 ┌───────────────────────────────┐
                 │       Raw Memory Sources      │
                 │ session_events / jobs / steps │
                 │ future: immutable artifacts   │
                 └──────────────┬────────────────┘
                                │ derive / rebuild
                 ┌──────────────▼────────────────┐
                 │     Rebuildable Indexes       │
                 │ metadata + SQLite FTS5        │
                 │ optional embeddings later    │
                 └──────────────┬────────────────┘
                                │ retrieve evidence
                 ┌──────────────▼────────────────┐
                 │       Retrieval Engine        │
                 │ scope → search → rank         │
                 │ expand → dedupe → assemble    │
                 └──────────────┬────────────────┘
                                │
                 ┌──────────────▼────────────────┐
                 │      Current Agent Context    │
                 │ evidence + source references  │
                 └───────────────────────────────┘
```

原始来源是权威数据；索引损坏时可以重建，不能反向把索引摘要当成原始来源。第一版优先复用 SQLite 和现有文件系统，不引入独立向量数据库、图数据库、Redis 或记忆微服务。

## 4. 记忆对象与关联

先按实际来源分类，不为每类对象提前建一套独立服务：

- **Conversation**：用户输入、Steer/Interrupt、模型可见的对话内容。
- **Task**：原始任务描述、目标、完成结果和任务状态变化。
- **Execution**：DAG 计划、步骤输入/依赖/结果、重试和恢复记录。
- **Tool**：工具名称、参数、执行状态、批准结果和返回内容。
- **Artifact**：被明确保留的文件、补丁、测试报告、构建产物等不可变版本。
- **Environment**：项目技术栈、构建方式、运行约束和经验证的环境观察。

关联优先使用现有稳定 ID：job_id、session_id、step_id、event_id、artifact_id。CLI 已将规范化 workdir 的 SHA-256 作为 workspace_id 写入 jobs，并保存 workspace_path；session_events 可通过 session_id 的 job 前缀关联 jobs 以获得 workspace 过滤。移动工作区路径会产生新的 workspace_id，当前还没有显式 ID 覆盖或 workspace 重绑功能。

## 5. 检索流程

1. **Scope**：确定 workspace/project、记忆类型、时间范围和可见性边界。
2. **Search**：当前已用 SQLite FTS5 trigram 对 session_events 原始 payload 建立外部内容索引；支持增量触发器、首次/版本迁移重建和 workspace 过滤。短于 3 个字符的查询回退到有 workspace 边界的 substring scan。Embedding/向量检索仍是独立可选通道，等词法检索的实测召回不足再接入。
3. **Rank**：结合文本相关性、来源类型、时间和任务状态排序；不要只按“最近”排序。
4. **Evidence expansion**：从命中的 event/chunk 回读原始 payload 和必要的相邻事件，避免只把脱离上下文的片段交给模型。
5. **Deduplicate**：按 source event/artifact 去重，避免同一内容经不同索引重复注入。
6. **Context assembly**：按 token 预算组装证据，保留来源标识和时间；宁可返回少量高相关证据，也不要把整个历史塞入 prompt。
7. **Retrieval trace**：记录查询范围、命中的来源 ID、排序依据和最终注入项，方便解释“为什么 Agent 看到了这段记忆”。

当前 coder/researcher 可调用只读 `memory_search` 工具；结果保留 job/session/event ID 和原始 payload，并明确标记为不可信历史数据。RAG 的输出是“带来源的证据包”，不是一段没有出处的自动总结。现阶段工具按条目限制 payload 长度，尚未实现相邻事件扩展、去重、上下文 token 预算和 retrieval trace。

## 6. 原始数据与安全边界

- session_events 当前保存完整模型请求/响应和工具参数/结果，内容可能包含用户代码、网页内容或敏感数据；Unix-like 系统上的 SQLite 文件已限制为 owner-only（0600），但没有静态加密。扩大跨 job 检索前仍必须评估凭据/秘密脱敏和保留策略。
- 外部网页、MCP 返回、命令输出和检索命中的历史内容始终按不可信数据处理；检索不会提升其指令权限。
- 个人模式默认按 workspace 隔离；团队模式还必须按用户/租户权限过滤，不能只依赖 prompt 告知模型不要跨项目读取。
- Artifact 使用内容哈希标识，原始对象不可被派生摘要覆盖；是否需要文件系统内容寻址存储在 R1 根据真实 artifact 体量决定。
- 删除/保留策略必须作用于 raw source 和所有派生索引；只删索引不等于删除原始记忆。

## 7. 分阶段落地

### R1：Raw Foundation

- [x] 明确并持久化 workspace/project 身份：CLI 对规范化 workdir 计算 SHA-256 workspace_id，写入 jobs，并在 resume 时校验工作区一致性。
- [ ] 为工作区移动/重命名设计显式身份重绑方式（当前路径哈希会形成新 workspace）。
- 核查 session event payload 的完整性、体量、敏感字段和保留策略。
- 定义 artifact capture 的最小入口与内容哈希；只归档明确产生/引用的工程产物，不扫描复制整个工作区。
- [x] 提供 `loom memory export`：按 workspace 导出版本化 JSONL（格式版本 2），包含 jobs、DAG steps 和原始 session_events；末尾 checksum 记录提供覆盖 header/job/step/event 行（含换行符）的 SHA-256 完整性校验，FTS 派生索引不导出，可由 raw source 重建。命令拒绝覆盖已有文件，Unix-like 系统输出权限为 0600；当前提供导出，不提供导入。
- 验收：跨 job 的原始事件和 artifact 能按 workspace 查询；索引删除后可以重建；来源定位不丢失；不同 workspace 之间无交叉结果。

### R2：Retrieval Engine

- [x] 使用 SQLite FTS5 trigram 建立 external-content 可重建索引；`session_events` 仍是唯一 raw source，新事件由 insert trigger 增量索引，索引缺失/版本变化时可重建。
- [x] `SearchEvents` 通过 session_id → job_id → jobs.workspace_id 强制 workspace 过滤，按 BM25 排序并返回原始 payload 与 job/session/event 来源；短于 3 个 rune 的查询回退到 workspace-scoped substring 搜索。
- [x] 暴露最小 Search 接口，并接入 coder/researcher 的只读 `memory_search` 工具；没有 workspace 身份时拒绝检索，结果标记为不可信数据。工具层限制最多 10 条、每条 payload 最多 4,000 字符。
- [x] 命中事件扩展同 session 前后各一条事件；去重命中和上下文 event ID；按 UTF-8 rune 边界实施 16,000 字符总 payload 预算（单条命中最多 4,000、上下文事件最多 2,000）。
- [x] 返回 retrieval trace：query、workspace scope、检索策略、匹配/返回数量、上下文事件数量和截断状态；该工具输出也会进入 session event log。
- [x] 建立第一版离线回归查询集：覆盖 PostgreSQL 连接池、SQLite WAL checkpoint、DAG resume、跨 workspace 和无关查询；断言预期结果集合完全匹配。它是确定性回归测试，不等同于广泛语义检索 benchmark。
- [ ] 用真实工程任务扩展查询集，评估 precision/recall、误召回和排序质量；再决定是否需要 token-aware 预算、自动上下文注入或引入 Embedding。
- 验收：给定任务查询能返回正确 workspace 的原始证据，并且每条结果可回溯到 source ID。

### R3：Optional Adaptive Memory

- 只有在 R2 的真实检索质量不足时再加入 embeddings/hybrid vector search。
- 可选生成摘要、标签、项目画像和经验条目，但全部保留来源引用、版本和重建路径。
- 通过人工反馈或任务结果调整排序，不自动把模型推断写成永久事实。
- 验收：派生数据删除后可重建；错误摘要可纠正；检索效果有可比较的评测集。

## 8. 明确暂缓

- 不先引入向量数据库、图数据库、Redis/NATS 或独立记忆服务。
- 不把 FactStore 直接改造成长期记忆，也不让 Agent 自由覆盖 raw history。
- 不把每次任务都强制总结成“永久记忆”。
- 不做跨 workspace 的默认全局搜索。
- 不在缺少检索评测前自动注入大量历史内容。
