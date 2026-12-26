# RAW-RAG 记忆系统设计

> 状态（2026-12-17）：RAW source、脱敏检索 projection、workspace-scoped FTS5/trigram、mixed SessionEvent/Artifact Memory 检索、Artifact CLI capture/read/search/显式索引授权、V4 archive 与 workspace dry-run/显式 purge 已实现。真实用户任务检索评测、完整 retention/erasure、静态加密与密钥生命周期仍未完成；本文区分已实现能力和明确未实现项。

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
| Artifact V4 (`artifact_blobs` / `artifact_refs`) | 按内容 SHA-256 保存不可变 blob，并以 workspace-scoped ref 关联 job/step/event provenance；支持 V4 snapshot export/import | 已实现显式 capture、读取、引用删除/孤儿 blob 回收、workspace artifact 删除；Memory indexing 是独立 opt-in 的派生 projection |
| Retrieval / FTS / Embedding | 已实现 workspace-scoped FTS5/trigram 脱敏 projection 检索、SessionEvent/Artifact 混合检索与只读 `memory_search` Agent 工具；Embedding 尚未实现 | 已包含上下文扩展、去重、来源 trace 和 RRF 融合；真实任务质量评测仍待完成 |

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

关联优先使用现有稳定 ID：job_id、session_id、step_id、event_id、artifact_id。CLI 将绝对化、清理并在可解析时通过 `filepath.EvalSymlinks` 解析的 workdir 路径做 SHA-256，作为 workspace_id 写入 jobs，并保存规范化 workspace_path；因此同一目录的真实路径与 symlink alias 得到相同身份。目录移动/重命名会改变路径和 workspace_id，即使底层目录 inode 未变也不会自动继承旧身份；当前没有显式 ID 覆盖或 workspace rebind 流程。回归测试 `TestResolveWorkspaceCanonicalizesSymlinkAndTreatsMoveAsNewIdentity` 固定了这两条边界。

## 5. 检索流程

1. **Scope**：确定 workspace/project、记忆类型、时间范围和可见性边界。
2. **Search**：当前已用 SQLite FTS5 trigram 对独立的脱敏 search projection 建立外部内容索引；原始 session_events 不直接进入 FTS。projection 在写入时由 Go 结构化脱敏后生成，支持增量更新、删除同步、版本迁移重建和 workspace 过滤。短于 3 个字符的查询回退到有 workspace 边界的 projection substring scan。Embedding/向量检索仍是独立可选通道，等词法检索的实测召回不足再接入。
3. **Rank**：结合文本相关性、来源类型、时间和任务状态排序；不要只按“最近”排序。
4. **Evidence expansion**：从命中的 event/chunk 回读原始 payload 和必要的相邻事件，避免只把脱离上下文的片段交给模型。
5. **Deduplicate**：按 source event/artifact 去重，避免同一内容经不同索引重复注入。
6. **Context assembly**：按 token 预算组装证据，保留来源标识和时间；宁可返回少量高相关证据，也不要把整个历史塞入 prompt。
7. **Retrieval trace**：记录查询范围、命中的来源 ID、排序依据和最终注入项，方便解释“为什么 Agent 看到了这段记忆”。

当前 coder/researcher 可调用只读 `memory_search` 工具；结果保留 job/session/event ID 和脱敏 payload，并明确标记为不可信历史数据。相邻事件从 raw session log 读取后也会在进入 Agent 上下文前经过同一脱敏器。RAG 的输出是“带来源的证据包”，不是一段没有出处的自动总结。当前实现已包含同 session 相邻事件扩展、event ID 去重、16,000 rune 总 payload 预算（命中项最多 4,000、上下文事件最多 2,000）和 retrieval trace；预算按 Unicode rune 而非模型 tokenizer 计算，因此仍不是 token-aware 预算。

## 6. 原始数据与安全边界

- session_events 当前仍保存完整模型请求/响应和工具参数/结果，内容可能包含用户代码、网页内容或敏感数据；Unix-like 系统上的 SQLite 主数据库文件设置为 owner-only（0600），但 WAL/SHM 侧文件遵循进程 umask，在默认 CI umask 022 下实测为 0644。当前没有静态加密；敏感部署必须使用私有数据库父目录（建议 0700），并在启动前设置 `umask 077` 或服务管理器等效的 `UMask=0077`。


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
- SQLite 主文件在 Unix-like 系统设置为 0600，但运行时 WAL/SHM 侧文件遵循进程 umask；默认 umask 022 下曾观察到 0644。部署要求现已在 `docs/OPERATIONS.md` 明确：数据库应放在 0700 私有父目录中，并以 `umask 077`（或服务管理器 `UMask=0077`）启动。不要在并发 Go 库内部修改进程全局 umask；主文件权限和私有目录仍不等于静态加密，也不能替代对备份/导出文件的独立保护。Windows 权限依赖文件 ACL。
- **部署要求（Unix-like）**：将数据库放在专用且仅当前用户可访问的目录中（目录权限建议 0700），不要把原始 session 数据库放在其他本地用户可遍历的共享目录。示例：`mkdir -p "$HOME/.local/share/loom" && chmod 700 "$HOME/.local/share/loom"`，并将 `-db` 指向该目录内的文件。该措施同时保护 WAL/SHM 文件名和内容免受其他本地用户通过目录遍历读取；它仍不提供静态加密，也不保护已复制到其他位置的备份/导出。

**实现决策：不在当前原始事件上做不可逆的静默脱敏。** 这会改变 RAW source，损害回放和来源证据。也不把“正则扫描后提示用户”误称为数据保护，因为明文仍会进入 SQLite、FTS 和导出。

当前已落地两条数据路径的第一版分离：

1. **Raw source**：原始 payload 继续保存在 session_events，供可靠回放和 provenance 使用；目前仍是 SQLite 明文，没有静态加密。
2. **Derived search projection**：由 Go 在写入时派生，先做结构化字段和常见凭据格式的启发式脱敏，再写入独立 projection/FTS；Agent 检索结果只返回脱敏视图，projection 可删除、可从 raw source 重建。

**安全边界：** 当前脱敏是 best-effort heuristic，不是完整 DLP，也不能保证识别所有秘密（例如任意编码、拆分或未知凭据格式）。不能把它当成 raw source 加密或防泄漏的替代品。下一步仍需评估静态加密、密钥生命周期、导出保护和 retention。保留/清理策略必须覆盖原始事件、派生索引和关联导出/备份；需要先定义明确的保留范围和 dry-run，再实现删除。

## 6.2 Session event retention（第一版）

已提供 workspace-scoped 的 session event 清理入口：

- `loom memory prune-events -before <RFC3339> -workdir <path>` 默认只做 dry-run；只有显式添加 `-apply` 才会永久删除。
- workspace 归属沿用 session_id → job_id → jobs.workspace_id；无法关联到 job 的 orphan event 不会被自动删除。
- 正在运行的 job，以及仍有非 `done` DAG step（pending/running/failed）的 job，其事件不会进入清理范围，以保护 resume 所需的历史回放。
- 删除在 SQLite 事务中执行；raw `session_events`、脱敏 projection 和 FTS 派生索引保持一致。
- 当前只清理 session events，不删除 jobs、steps、facts、usage，也不处理用户自行复制的 exports、数据库副本或 backups；这不是完整 workspace erasure。

执行前应检查 dry-run 报告的 workspace、路径、截止时间和数量。完整数据治理仍需分别定义其他数据类型及外部备份的保留责任。


### 6.3 Artifact V4 与 Memory 生命周期审查（2026-12-17）

本轮对 `plugins/store/sqlite/artifact.go`、`artifact_export_v4.go`、`artifact_import_v4.go`、`artifact_import_v4_preflight.go`、`artifact_memory_policy.go`、`artifact_memory_index.go`、`artifact_memory_search.go`、`memory_retention.go` 及对应测试进行了逐项核对。

已验证的实现边界：

- **Raw Artifact**：`artifact_blobs` 以 workspace + SHA-256 存储原始 bytes；`artifact_refs` 保存独立引用和 job/step/event provenance。Capture 有字节上限、规范化相对 POSIX source path、workspace/job/step/event 归属校验；工作区入口还校验根目录身份、拒绝 symlink escape 和非普通文件。
- **V4 export**：使用单个只读 SQLite snapshot，按确定顺序输出 jobs、steps、raw session events、被保留的 opaque event provenance、blobs 和 refs；校验孤儿 blob、悬空 ref、冲突的已裁剪 event provenance、存储中的非法 ref metadata。payload 以 frame 传输，不做 Base64/JSON 二次编码。
- **V4 import**：输入先进入权限为 0600 的私有 spool；完整 preflight 校验 record order、严格 metadata schema、身份唯一性、step dependency closure、event/session/job 归属、ref/blob/event/step 关联、blob digest、总 archive/record/event/blob/identity 限额和 trailer checksum。应用阶段在单个 SQLite transaction 内写入；目标 workspace 必须为空，job ID 与遗留表冲突会拒绝；所有导入 job 强制 `execution_mode=archive`，raw event projection 重建，任一失败整体 rollback。
- **Memory policy**：Artifact capture 默认不创建索引策略，缺少 policy row 即 default-off；只有显式 opt-in 才可重建可检索 projection。索引只接受受限文本扩展、拒绝常见敏感目录/文件名、拒绝二进制/超限内容，并使用共享启发式脱敏器。检索按 workspace、enabled policy、policy version、当前 ref digest/path/name 一致性过滤；撤销策略会在事务中删除 projection，FTS delete trigger 同步清除；删除 ref 会级联清理 policy/projection。
- **Retention/deletion**：Session-event prune 只针对可安全归属的 workspace、过期事件及不可恢复的历史 job；活跃/可恢复 live jobs 和未完成 steps 受保护，raw event 与 projection/FTS 同事务删除。Artifact refs 对 job/step 删除施加限制；显式 ref 删除仅在同 workspace 无其他 ref 时回收 blob；workspace artifact erase 删除该 workspace 的 refs/blobs。
- **Archive semantics**：V4 archive 不传递 Artifact Memory opt-in policy；导入后默认不可被 Artifact Memory 检索，需在目标 workspace 再次显式授权。这避免把来源 workspace 的授权意图静默迁移到另一个 workspace。

对应回归覆盖包括 `TestExportArtifactArchiveUsesOneReadSnapshot`、`TestArtifactArchivePreservesOpaqueEventProvenanceAfterRawEventPruning`、`TestImportArtifactArchiveRoundTripsIntoRemappedWorkspace`、`TestArtifactV4ExportImportExportPreservesPayloadAndProvenance`、`TestImportArtifactArchivePreservesRawEventAndRedactsSearchProjection`、`TestArtifactV4ImportDoesNotTransferMemoryIndexOptIn`、`TestArtifactMemoryProjectionPolicyMutationAndRefDeletionRemoveFTSContent`、`TestSessionEventRetentionIsWorkspaceScopedAndKeepsDerivedIndexConsistent` 以及 `TestSessionEventRetentionRollsBackWhenDeleteTriggerFails`。

**审计结论：** 本轮未发现足以证明 Artifact V4 导入/导出、workspace provenance、Artifact Memory opt-in/revoke 或 session-event prune 存在确定性实现缺陷的证据；不做无依据的生产代码改动。以上测试是代码/SQLite 层回归证据，不代表静态加密或完整数据擦除已经实现。

- **Workspace purge**：`PreviewWorkspacePurge` 是只读清点，按 workspace-owned Job IDs 统计 jobs/steps/facts/usage/decisions/legacy events/session events/delegation plans/tasks，并独立报告无法归属的 NULL/orphan rows；preview 不构成 apply 的删除授权。`ApplyWorkspacePurge` 在 `BEGIN IMMEDIATE` 后重新快照精确 Job ID 集合，再按依赖顺序删除 artifact refs/blobs、job-owned rows、session events（由 trigger 同步删除 projection/FTS）、delegation rows 和 jobs。无法证明归属的 orphan/NULL 数据、其他 workspace 数据和全局 policy state 保留。测试覆盖只读 preview、跨 workspace 隔离、artifact-only workspace、幂等二次执行、晚期删除失败全量 rollback、Artifact Memory projection/FTS 清理及 delegation 数据清理。 已补齐 CLI 的用户操作入口：`loom memory purge-workspace -db <loom.db> -workdir <workspace>` 默认只执行 dry-run，展示可归属数据各类计数和无法安全归属的 orphan/NULL 诊断；只有显式添加 `-apply` 才调用 `ApplyWorkspacePurge` 永久删除。Apply 会在 `BEGIN IMMEDIATE` 内重新快照 Job IDs，不把先前 preview 当作删除授权。CLI 回归测试覆盖 dry-run 不修改数据、apply 后只删除目标 workspace 的 jobs/session events/artifact refs，并保留其他 workspace。当前仍没有 UI；用户自行复制的数据库、exports 和外部 backups 不受该命令控制。

仍未完成的数据治理边界：
1. SQLite raw source、WAL、备份和导出文件没有统一静态加密/密钥生命周期；0600 文件权限不是加密。
2. Session retention 只清理 session events；没有统一的 jobs/steps/facts/usage/artifact TTL 或完整 workspace erasure orchestration。
3. 用户自行复制的 exports、数据库副本和外部 backups 不受本地 prune/delete 控制；需要明确外部副本的保留与删除责任。
4. Workspace path hash 作为 workspace identity；移动/重命名工作区后的显式 rebind 流程尚未实现。

因此 P2 继续开放于数据治理与生命周期闭环，不把 Artifact V4 功能存在等同于完整 retention/erasure 完成。


### 6.4 Export、导入临时文件与外部副本边界（2026-12-17）

补充核对了 `cmd/loom/memory_export_atomic.go`、`cmd/loom/main.go`、`plugins/store/sqlite/memory_export.go`、`artifact_export_v4.go` 和 `artifact_import_v4_spool.go`：

- **Memory JSONL 文件导出**：CLI 先在目标文件同目录创建临时文件，显式设置 POSIX mode 0600，写完后 Sync/Close，再用 hard link 原子发布且不覆盖已有目标。失败时正常清理临时文件；进程被强制终止时可能遗留隐藏临时文件。Windows 上 Go 的 chmod 不建立限制性 DACL，最终访问权限依赖父目录继承的 ACL。
- **Artifact V4 导出 API**：底层接收调用方提供的 `io.Writer`，负责一致性快照、归档帧和校验 trailer，不负责创建文件、设置文件权限或保护调用方目标目录。当前 CLI 没有独立的 Artifact V4 文件导出入口；不能把 Memory JSONL CLI 的 0600 文件保证套用到任意 V4 调用方。
- **V4 导入 spool**：输入先复制到系统临时目录中的临时文件，显式 chmod 0600、Sync 并 rewind；正常流程由调用方 Close 删除。异常强制终止可能留下临时文件，临时目录及其宿主存储仍属于部署环境安全边界。
- **导入源文件**：Memory Import 以只读方式打开用户指定归档，不复制或改写源文件，也不负责调整源文件权限。导入成功不代表源归档已安全删除。
- **备份与副本**：当前没有统一在线备份、静态加密、密钥轮换或远端副本清理机制。SQLite 数据库、WAL/SHM、Memory JSONL、未来由调用方创建的 Artifact V4 文件，以及手工复制的备份都可能包含原始事件/工具内容；本地 prune/purge 不能撤销已复制的内容。

**操作结论**：敏感数据部署仍应把数据库、导出目标和临时文件所在目录放在受控的私有存储位置；归档传输应使用受控通道，接收端限制访问；按组织策略管理副本保留和销毁。删除 Loom workspace 不等于删除其导出文件、备份或其他副本。当前不增加“自动清理临时文件”的定时任务，也不把文件权限描述成静态加密。


## 7. 分阶段落地

### R1：Raw Foundation

- [x] 明确并持久化 workspace/project 身份：CLI 对规范化 workdir 计算 SHA-256 workspace_id，写入 jobs，并在 resume 时校验工作区一致性。
- [ ] 为工作区移动/重命名设计显式身份重绑方式（当前路径哈希会形成新 workspace）。
- [x] 完成 session event payload 写入、检索和导出链路安全审查。
- [x] 将 Agent 检索改为独立脱敏 projection，原始 session event 保持不变；启发式脱敏不等于完整 DLP 或静态加密。
- [ ] 设计并实现 raw SQLite 数据静态加密与密钥生命周期。
- 定义 artifact capture 的最小入口与内容哈希；只归档明确产生/引用的工程产物，不扫描复制整个工作区。
- [x] 提供 `loom memory export`：按 workspace 导出版本化 JSONL（格式版本 2），包含 jobs、DAG steps 和原始 session_events；末尾 checksum 记录提供覆盖 header/job/step/event 行（含换行符）的 SHA-256 完整性校验，FTS 派生索引不导出，可由 raw source 重建。命令拒绝覆盖已有文件，Unix-like 系统输出权限为 0600；当前提供导出，不提供导入。
- 验收：跨 job 的原始事件和 artifact 能按 workspace 查询；索引删除后可以重建；来源定位不丢失；不同 workspace 之间无交叉结果。

### R2：Retrieval Engine

- [x] 使用 SQLite FTS5 trigram 对独立脱敏 projection 建立 external-content 可重建索引；`session_events` 仍是唯一 raw source，新事件在同一事务内生成 projection，删除时同步清理，索引缺失/版本变化时可重建。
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


### 6.5 Artifact 运行时接入审查（2026-12-17）

本轮沿着存储 API、CLI、Agent Pack 和 Orchestrator 入口核对 Artifact 是否已经形成实际可用的工作流。

已确认的底层能力：

- `CaptureArtifactFromWorkspace` 提供 workspace-root 限制的文件打开和有界 capture；`CaptureArtifact` 负责内容哈希、blob/ref 和 provenance 的事务写入。
- `ReadArtifact` 提供 workspace-scoped 读取、大小上限和 SHA-256 校验。
- `SearchArtifacts` 只搜索来源元数据，不把 blob 内容读入搜索结果。
- `SetArtifactMemoryIndexing` 提供显式的 per-ref Memory 授权/撤销；`SearchArtifactMemory` 只返回脱敏 Artifact projection。
- Workspace purge 已包含 Artifact refs/blobs 的清理。

本轮检查的接入边界：

- `cmd/loom/main.go` 的用户可见 Memory 命令目前包括 export、prune-events 和 purge-workspace；未发现 Artifact capture/list/read/search/index 的 CLI 命令。
- `plugins/pack/memory/pack.go` 注册的 `memory_search` 使用 `api.MemorySearcher`；当前具体实现 `Store.Search` 已合并 SessionEvent 与显式授权的 Artifact Memory projection，并通过 RRF 融合排序。memory response builder 保留 Artifact evidence 类型和 provenance，不会把 Artifact 伪装成 SessionEvent 或扩展相邻会话上下文。因此 Agent 已能通过既有 `memory_search` 检索显式授权的脱敏 Artifact 内容，但还没有直接执行 Artifact capture/read 的 Agent 工具。
- `plugins/pack/files/pack.go` 提供工作区目录/文件元数据工具，但没有调用 Artifact Capture/Read/Search API。
- `plugins/orchestrate/loop/app.go` 与 `plugins/pack/code/pack.go` 的当前实现没有把 Artifact API 接入任务执行、产物发布或 Agent 工具链。
- 因此 Artifact Memory 检索已经接入现有 Agent `memory_search`，但普通用户的 capture/read 操作入口此前仍缺失；不能把“Agent 能检索已授权 projection”误写成“Agent 能管理原始 Artifact”。底层 API、Memory 检索接入和用户操作入口是三个不同验收项。

**阶段结论：** Artifact storage/provenance/index policy 属于已实现的底层能力；Artifact 的用户/Agent 运行时入口仍未闭环。本轮未发现需要立即修改存储实现的确定性缺陷，也不通过隐式自动索引来弥补入口缺失。

**最小垂直切片决策（已开始落地）：**

1. 先交付 workspace-scoped CLI：capture、元数据 search、带大小上限的 read，以及独立的 Memory opt-in/revoke。
2. Capture 默认不启用 Memory 索引；索引授权必须是独立、可审计的用户动作。
3. 复用现有 SQLite API，不增加 Artifact repository/service 或第二套 blob 存储。
4. 每个命令都从本地 workspace 路径计算身份；原始读取必须显式指定 Ref 和字节上限。
5. Agent 继续复用现有 `memory_search` 读取脱敏 Artifact projection；直接 Agent capture/read 工具暂缓，待操作审批与敏感内容暴露边界明确后再决定。
6. CLI 集成测试覆盖默认关闭、授权可检索、撤销后不可检索、路径越界和超大文件拒绝；底层测试继续覆盖读取完整性、workspace 隔离和 purge。

CLI 通过精确 head 的 CI 后，可将 Artifact 状态更新为“底层实现完成、Agent Memory 检索已接入、CLI 操作入口已接入”；直接 Agent capture/read 与 UI 入口仍是后续产品工作。


### 6.6 Artifact CLI 垂直切片（2026-12-17）

已在 `cmd/loom/artifact.go` 增加第一条用户可调用入口，并在 `cmd/loom/main.go` 注册：

- `loom artifact capture -path <relative-file>`：从 workspace 内捕获普通文件，默认上限 1 MiB，自动生成 Ref ID；底层 `os.Root` 路径约束拒绝 traversal/symlink escape；不会自动授权 Memory。
- `loom artifact search -query <text>`：按文件名、路径、Job/Step/Event ID 或 digest 搜索 metadata；不返回 blob 内容。
- `loom artifact read -ref <id> -max-bytes <n>`：按当前 workspace 读取，必须有正数大小上限；SHA-256 和 payload size 由既有 `ReadArtifact` 校验；原始 bytes 仅在显式 read 命令时写到 stdout。
- `loom artifact memory enable -ref <id>`：显式记录授权并重建当前 workspace 中所有已授权 Artifact 的脱敏 projection。
- `loom artifact memory disable -ref <id>`：撤销单个 Ref 授权并事务性清除派生 projection/FTS postings。
- `loom artifact memory search -query <text>`：只搜索当前 workspace 中显式授权、已脱敏的 projection。

新增 `cmd/loom/artifact_test.go` 覆盖 Capture 默认不进入 Memory、显式授权后可检索、撤销后不可检索，以及 traversal 和 oversized capture 被拒绝。现有 SQLite 测试继续覆盖 workspace 隔离、digest 验证、受限读取、索引敏感路径排除和 purge。

验证状态（head `8cb91b6bf13187064ca7ebe00c341cf2a336f232`）：
- Executor Host Runtime run `49973793112`：Linux Bubblewrap 与 macOS Seatbelt 均 SUCCESS。
- Standard CI run `49973793081`：当时仍为 PENDING，不能据此标记完整验收。
- PR #126 继续 Draft/Open/unmerged，base 未变化。


## 6.5 Memory archive scope and derived-memory portability (2026-12-25)

The raw evidence archives and the derived long-term-memory governance store are separate portability boundaries:

- Memory Export V2/V3 is a history-only archive of Jobs, DAG Steps, and raw SessionEvents. It does not include DerivedMemory, Claims/lineage, Pin/Unpin, Correction, Clarification, Retraction, Conflict governance events, or derived-memory ID reservations.
- Artifact V4 is a separate raw Artifact archive. It does not transfer Artifact Memory indexing opt-in/projections or DerivedMemory governance state; imported Artifact content remains unindexed until explicitly authorized in the destination workspace.
- These formats are not a complete workspace backup, portable long-term-memory snapshot, or governance restore. A valid checksum detects corruption, not archive authorship or trusted governance authority.
- A portable derived-memory archive is explicitly deferred pending a separately versioned identity/source-remapping, claim/lineage provenance, reservation-collision, and imported-governance trust contract. Do not silently extend V2/V3 or import governance actions as authoritative policy.
- Local workspace purge cannot erase user-copied exports, database copies, or external backups; those copies require independent retention and access controls.

The user-facing command/API contract and exact exclusions are maintained in [MEMORY_IMPORT.md](MEMORY_IMPORT.md). This section records the RAW-RAG architecture boundary; it does not claim that derived-memory export/import has been implemented.
