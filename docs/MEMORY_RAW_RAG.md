# RAW-RAG 记忆系统设计

> 状态（2026-12-16）：PR #126 候选已实现 workspace-scoped RAW-RAG 词法检索、strict-first/pairwise fallback、CJK trigram 查询、相邻事件扩展、去重、字符预算和检索 trace；增加了 task-derived P@3/Recall@3/MRR@3 确定性 smoke evaluation。真实任务标注集与检索质量验收仍未完成。Artifact V1 已有内容寻址 Blob、workspace-scoped provenance Ref、bounded read 和 metadata-only search；Artifact body 尚未接入 Agent `memory_search`。PR #126 仍为 Draft，候选能力不等于合并或产品验收。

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
| Artifact V1 | 内容寻址 Blob、workspace-scoped Ref/provenance、显式 capture/import、bounded read、metadata-only search | 已有独立不可变 artifact archive；Artifact body 尚未进入 `memory_search`，不得把 metadata search 描述成内容检索 |
| Retrieval / FTS / Embedding | workspace-scoped redacted projection + FTS5/trigram；strict-first 与 bounded pairwise fallback；CJK overlapping trigram；只读 `memory_search`；Embedding 尚未实现 | 已有确定性 P@3/Recall@3/MRR@3 smoke evaluation；真实任务标注评测、Artifact body retrieval 和是否需要语义检索仍待决 |

会话事件日志是已有 raw 记录基础，不应再复制一份内容相同的“总记忆表”。任务状态表和事实黑板也不应被误认为原始会话档案。

## 3. 逻辑结构

```text
                 ┌───────────────────────────────┐
                 │       Raw Memory Sources      │
                 │ session_events / jobs / steps │
                 │ Artifact Blob + provenance    │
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
2. **Search**：当前已用 SQLite FTS5 trigram 对独立的脱敏 SessionEvent search projection 建立外部内容索引；原始 session_events 不直接进入 FTS。projection 在写入时由 Go 结构化脱敏后生成，支持增量更新、删除同步、版本迁移重建和 workspace 过滤。检索先执行 strict AND；无命中时才执行有词项数上限的 pairwise-AND fallback，CJK run 使用 overlapping trigrams。无可用 trigram 时回退到有 workspace 边界的 projection substring scan。Artifact 目前只有 metadata search；Artifact body indexing 受独立 opt-in policy 约束。Embedding/向量检索仍是独立可选通道，等真实任务评测证明词法召回不足再接入。
3. **Rank**：结合文本相关性、来源类型、时间和任务状态排序；不要只按“最近”排序。
4. **Evidence expansion**：从命中的 event/chunk 回读原始 payload 和必要的相邻事件，避免只把脱离上下文的片段交给模型。
5. **Deduplicate**：按 source event/artifact 去重，避免同一内容经不同索引重复注入。
6. **Context assembly**：按 token 预算组装证据，保留来源标识和时间；宁可返回少量高相关证据，也不要把整个历史塞入 prompt。
7. **Retrieval trace**：记录查询范围、命中的来源 ID、排序依据和最终注入项，方便解释“为什么 Agent 看到了这段记忆”。

当前 coder/researcher 可调用只读 `memory_search` 工具；结果保留 job/session/event ID 和脱敏 payload，并明确标记为不可信历史数据。相邻事件从 raw session log 读取后也会在进入 Agent 上下文前经过同一脱敏器。RAG 的输出是“带来源的证据包”，不是一段没有出处的自动总结。当前实现已包含同 session 相邻事件扩展、event ID 去重、16,000 rune 总 payload 预算（命中项最多 4,000、上下文事件最多 2,000）和 retrieval trace；预算按 Unicode rune 而非模型 tokenizer 计算，因此仍不是 token-aware 预算。

## 6. 原始数据与安全边界

- session_events 当前仍保存完整模型请求/响应和工具参数/结果，内容可能包含用户代码、网页内容或敏感数据；Unix-like 系统上的 SQLite 主数据库文件已限制为 owner-only（0600），但没有静态加密。


- 外部网页、MCP 返回、命令输出和检索命中的历史内容始终按不可信数据处理；检索不会提升其指令权限。
- 个人模式默认按 workspace 隔离；团队模式还必须按用户/租户权限过滤，不能只依赖 prompt 告知模型不要跨项目读取。
- Artifact 使用内容哈希标识，原始对象不可被派生摘要覆盖；是否需要文件系统内容寻址存储在 R1 根据真实 artifact 体量决定。
- 删除/保留策略必须作用于 raw source 和所有派生索引；只删索引不等于删除原始记忆。

### 6.1 Session event 数据安全审查（2026-12）

已按真实写入链路核查 `kernel/eventlog/logger.go`、`kernel/session/loop.go`、`plugins/store/sqlite/session_events.go`、`plugins/store/sqlite/memory_index.go` 和 memory export：

- `LogUserInput` 原样记录用户输入；`LogModelCall` 记录完整 `api.Request`/`api.Response`（消息、工具定义、模型输出）；`LogToolCall` 记录工具参数和结果。工具参数/结果是任意文本，因此可能包含访问令牌、连接串、私钥片段、环境变量或用户业务数据。
- `Store.AppendEvent` 在同一 SQLite 事务中保存原始 `eventlog.Row.Payload`，并生成独立的 search projection；原始 payload 不被改写。
- FTS5 现在只索引 `session_event_search_projection.payload`。projection 对敏感 JSON 字段名（如 api_key、token、password、authorization、private_key、credential）递归替换，并对常见 Bearer、OpenAI/GitHub token、AWS access key、PEM private key 和 key=value 形式做文本规则遮盖。
- `SearchEvents` 返回脱敏 projection；memory tool 对命中内容和相邻 raw events 再执行一次同一脱敏器，避免相邻上下文绕过 projection。原始事件仍可通过内部 `LoadEvents` 用于回放。
- Memory Export V2 仍原样导出原始 payload。SHA-256 trailer 只检测意外损坏/截断，不提供加密、访问控制或恶意篡改防护。
- 模型供应商的 HTTP 认证头不属于 `api.Request`，当前这条日志路径不会主动记录传输层 Authorization header；但消息、工具内容和模型输出本身仍可能带有秘密。
- 当前权限措施只覆盖 Unix-like 系统的 SQLite 主文件 chmod 0600；它不是静态加密，也不能替代对 WAL/备份/导出文件的独立保护。Windows 权限依赖文件 ACL。

**实现决策：不在当前原始事件上做不可逆的静默脱敏。** 这会改变 RAW source，损害回放和来源证据。也不把“正则扫描后提示用户”误称为数据保护，因为明文仍会进入 SQLite、FTS 和导出。

当前已落地两条数据路径的第一版分离：

1. **Raw source**：原始 payload 继续保存在 session_events，供可靠回放和 provenance 使用；目前仍是 SQLite 明文，没有静态加密。
2. **Derived search projection**：由 Go 在写入时派生，先做结构化字段和常见凭据格式的启发式脱敏，再写入独立 projection/FTS；Agent 检索结果只返回脱敏视图，projection 可删除、可从 raw source 重建。

**安全边界：** 当前脱敏是 best-effort heuristic，不是完整 DLP，也不能保证识别所有秘密（例如任意编码、拆分或未知凭据格式）。不能把它当成 raw source 加密或防泄漏的替代品。下一步仍需评估静态加密、密钥生命周期、导出保护和 retention。保留/清理策略必须覆盖原始事件、派生索引和关联导出/备份；需要先定义明确的保留范围和 dry-run，再实现删除。

## 7. 分阶段落地

### R1：Raw Foundation

- [x] 明确并持久化 workspace/project 身份：CLI 对规范化 workdir 计算 SHA-256 workspace_id，写入 jobs，并在 resume 时校验工作区一致性。
- [ ] 为工作区移动/重命名设计显式身份重绑方式（当前路径哈希会形成新 workspace）。
- [x] 完成 session event payload 写入、检索和导出链路安全审查。
- [x] 将 Agent 检索改为独立脱敏 projection，原始 session event 保持不变；启发式脱敏不等于完整 DLP 或静态加密。
- [ ] 设计并实现 raw SQLite 数据静态加密与密钥生命周期。
- [x] 实现 Artifact V1 显式 capture/import、workspace-scoped content-hash Blob + provenance Ref、bounded read 和 metadata-only search；不扫描复制整个工作区。Artifact body 的 memory indexing 另按 `ARTIFACT_MEMORY_RETRIEVAL_POLICY.md` 决策。
- [x] 提供 `loom memory export`：按 workspace 导出版本化 JSONL（格式版本 2），包含 jobs、DAG steps 和原始 session_events；末尾 checksum 记录提供覆盖 header/job/step/event 行（含换行符）的 SHA-256 完整性校验，FTS 派生索引不导出，可由 raw source 重建。命令拒绝覆盖已有文件，Unix-like 系统输出权限为 0600；当前提供导出，不提供导入。
- 验收：跨 job 的原始事件和 artifact 能按 workspace 查询；索引删除后可以重建；来源定位不丢失；不同 workspace 之间无交叉结果。

### R2：Retrieval Engine

- [x] 使用 SQLite FTS5 trigram 对独立脱敏 projection 建立 external-content 可重建索引；`session_events` 仍是唯一 raw source，新事件在同一事务内生成 projection，删除时同步清理，索引缺失/版本变化时可重建。
- [x] `SearchEvents` 通过 session_id → job_id → jobs.workspace_id 强制 workspace 过滤，按 BM25 排序并返回原始 payload 与 job/session/event 来源；短于 3 个 rune 的查询回退到 workspace-scoped substring 搜索。
- [x] 暴露最小 Search 接口，并接入 coder/researcher 的只读 `memory_search` 工具；没有 workspace 身份时拒绝检索，结果标记为不可信数据。工具层限制最多 10 条、每条 payload 最多 4,000 字符。
- [x] 命中事件扩展同 session 前后各一条事件；去重命中和上下文 event ID；按 UTF-8 rune 边界实施 16,000 字符总 payload 预算（单条命中最多 4,000、上下文事件最多 2,000）。
- [x] 返回 retrieval trace：query、workspace scope、检索策略、匹配/返回数量、上下文事件数量和截断状态；该工具输出也会进入 session event log。
- [x] 建立 task-derived deterministic retrieval smoke set，报告 P@3、Recall@3、MRR@3，并把跨 workspace 泄漏设为 hard failure；它不是私有真实历史语料或真实工程任务标注集的 benchmark。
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


## 9. P7 governance boundary (2026-12-23)

- Retrieval relevance and historical truth are separate: temporal decay may lower retrieval priority but never delete, rewrite, or invalidate the source event.
- Importance is explicit, explainable metadata with a neutral missing-value default; repeated model mentions do not automatically increase importance.
- Confidence describes evidence quality (source provenance, verification, freshness where relevant), not model certainty or fluent wording. Conflicting evidence remains separately traceable.
- Corrections are append-only superseding/retraction records that point to the prior source and preserve actor, reason, and time. Raw events remain immutable.
- Ranking must be deterministic under an injected/fixed clock, bounded against stale/future timestamps, and decomposable into lexical relevance, source/evidence quality, importance, and temporal contribution. Do not add these signals to production until the labelled evaluation can detect regressions.
- Workspace isolation is an authorization boundary, not merely a ranking preference. No global fallback is permitted.
- Erasure claims must name each storage class: raw SQLite rows, search projections/FTS, Artifact refs/blobs, exports, backups, and external copies. A successful workspace purge does not erase user-created exports or backups outside Loom's control.
- P7-A is contract/evaluation work; it does not introduce embeddings, a vector database, a memory microservice, or paid Provider calls.
