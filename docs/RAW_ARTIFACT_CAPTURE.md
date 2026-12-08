# RAW-RAG Artifact Capture：最小设计提案

> 状态：设计审查中，未实现、未进入生产存储。本文先固定最小语义与验收边界，避免把任意工作区文件扫描/复制变成隐式记忆采集。

## 1. 要解决的问题

当前 RAW-RAG 已有原始 session events、jobs、DAG steps 和可重建的检索投影，但没有独立的不可变 artifact archive。工具事件可能记录文件读写的参数/结果，却不能可靠替代一个可校验、可重新取回的文件快照。

Artifact capture 应让 Loom 保留**明确选定的工程产物版本**，并能回答：

- 归档的字节内容是什么？
- 它属于哪个 workspace、job、step 或 event？
- 它从哪个相对路径/产物来源捕获、何时捕获？
- 导出/恢复后，内容哈希是否仍一致？

它不是工作区备份、文件索引或自动文件监控。

## 2. 范围与非目标

第一版只允许显式捕获：
- 用户明确指定的文件；
- Agent/工具明确产出的文件，且调用方明确请求归档；
- 后续明确选定的补丁、测试报告或构建产物。

第一版不做：
- 递归扫描工作区、自动捕获所有 write_file、监听文件系统变化；
- 自动保存整个 Git 仓库、依赖目录、缓存或构建目录；
- 自动把 artifact 内容送进 FTS/Embedding；
- 将“删除 session events”解释为删除 artifact；
- 跨 workspace 默认共享或搜索。

捕获必须经过现有 workspace path guard，拒绝 workspace 外路径和路径逃逸。该 guard 已检查词法路径及现有符号链接，但自身明确提示并发不可信进程替换路径组件时仍有 TOCTOU 边界；首版调用应避免与不可信并发写者共享工作区，或在实现时采用安全打开方式缩小检查与读取之间的窗口。捕获的是调用时字节快照；之后源文件变化不改变已归档版本。

## 3. 对象模型

最小模型分成内容和引用两层：

- **Artifact blob**：在单个 workspace 内按 SHA-256 内容寻址的不可变字节内容。同一 workspace 的相同字节只存一份；不同 workspace 不共享 blob 行，避免通过跨 workspace 去重暴露内容相等关系或产生删除耦合。
- **Artifact reference**：一次捕获事实，包含 workspace_id、可选 job_id/step_id/event_id、相对 source_path、原始文件名、捕获时间和 blob hash。同一 workspace 内相同 blob 可以有多个 provenance references。

建议的 SQLite 关系（字段名可在实现时按现有命名规范调整）：

    CREATE TABLE artifact_blobs (
      workspace_id TEXT NOT NULL,
      sha256 TEXT NOT NULL,
      size_bytes INTEGER NOT NULL,
      media_type TEXT NOT NULL DEFAULT 'application/octet-stream',
      content BLOB NOT NULL,
      created_at INTEGER NOT NULL,
      PRIMARY KEY (workspace_id, sha256)
    );

    CREATE TABLE artifact_refs (
      id TEXT PRIMARY KEY,
      workspace_id TEXT NOT NULL,
      job_id TEXT,
      step_id TEXT,
      event_id TEXT,
      source_path TEXT NOT NULL,
      file_name TEXT NOT NULL,
      sha256 TEXT NOT NULL,
      captured_at INTEGER NOT NULL,
      FOREIGN KEY (workspace_id, sha256)
        REFERENCES artifact_blobs(workspace_id, sha256)
    );
    CREATE INDEX idx_artifact_refs_workspace
      ON artifact_refs(workspace_id, captured_at DESC);

约束：
- hash 对原始字节计算，不对文件名、路径或元数据计算。
- blob 行不可原地更新；内容变化产生新 hash 和新 ref。
- artifact_refs 是 provenance；不能只保留 hash 而丢掉来源关系。
- 引用必须按 workspace 查询；跨 workspace 查询需要显式调用方授权。
- media type 是提示性元数据，不作为信任依据；读取内容时仍按不可信数据处理。
- SQLite 外键只有在连接启用 foreign_keys pragma 时才会执行；实现时必须明确启用并测试，不能仅声明 FOREIGN KEY 就假设约束生效。

## 4. 第一版存储选择：SQLite BLOB

建议第一版把 blob bytes 存入现有 SQLite 数据库，而不是先引入旁路文件目录。

原因：
- Loom 当前是本地单数据库架构；单事务可同时写入 blob 和 reference，避免文件已落盘但 DB 引用失败、或 DB 已提交但 blob 丢失。
- 现有 SQLite 备份/复制能包含完整 artifact 数据，不需要先发明 sidecar 目录备份协议。
- 同一 hash 的内容去重可通过主键冲突处理。
- 当前没有证据证明首版产物体量必须使用独立对象存储；先测量真实大小和写入性能，再决定是否拆分。

代价：
- 大 blob 会增加数据库、WAL、备份和导出体积。
- SQLite BLOB 不适合无限制的大型构建产物归档。

因此首版必须设定并测试单 artifact 大小上限，以及总数据库增长的可观测性；具体上限应在实现前用真实典型产物测量后确定，不在本设计中随意指定数字。超过上限时明确拒绝并提示，不静默截断。

## 5. 写入与读取语义

建议最小 API：
- CaptureArtifact(ctx, workspaceID, provenance, reader) -> ArtifactRef
- GetArtifact(ctx, workspaceID, refID) -> metadata + bytes
- ListArtifacts(ctx, workspaceID, filters) -> refs

Provenance 必须满足可验证的归属关系，而不是只保存调用方传入的字符串：
- 若提供 job_id，该 job 必须存在且属于 workspace_id。
- 若提供 step_id，必须同时提供 job_id，且该 step 必须属于该 job。
- 若提供 event_id，且该 event 仍存在，则必须通过 session_id 的 job 前缀规则归属于 workspace 内的 job；若同时提供 job_id，两者必须指向同一个 job。若 event 已被 retention 删除，则保留 event_id 作为 opaque historical provenance，不因事件缺失而拒绝 capture，也不重建事件。
- 不允许 step_id/event_id 只因字符串非空就被接受。引用来源无法验证时，拒绝 capture，而不是保存一个看似可信的 provenance。
- source_path 必须是 workspace 内规范化的相对路径；拒绝绝对路径、空路径和包含路径逃逸的路径。原始文件名只是展示元数据，不能替代 source_path 的校验。

写入过程：
1. 校验 workspace_id 非空，并在同一事务中验证 job_id、step_id 的存在性和 workspace/job 归属；event_id 若仍存在则验证其 session 所属 job，若已被 retention 删除则仅作为历史 provenance 保存。
2. 调用方先通过 path guard 解析显式相对路径；存储层不自行扫描文件系统。
3. 读取完整字节并计算 SHA-256；超过上限则失败，不产生半成品。
4. 在一个 SQLite transaction 中插入 blob（已存在 hash 则复用）和 provenance ref。
5. 返回 ref ID、hash、大小和来源；不把文件内容写进 session event payload。

读取过程：
- 必须传入当前 workspace_id；不允许只凭 ref ID 绕过 workspace 边界。
- 读取后可重新计算 hash，至少在导出/恢复验收中强制验证。
- 不自动执行、渲染或信任 artifact 内容；Agent 消费时仍按不可信数据处理。

## 6. 删除与保留

- 删除某个引用只删除该 workspace 下的 reference。
- 只有在同一 workspace 内没有任何 reference 指向某个 blob 时，才允许回收该 workspace 的 blob。
- 第一版不做自动 TTL、不跟随 session-event retention 删除 artifact。
- 后续 workspace erasure 必须明确处理 refs、blobs、exports 和备份；删除 refs 不代表备份副本已被清除。
- blob 的主键包含 workspace_id，首版不允许跨 workspace 共享 blob；即使字节相同，也在各自 workspace 内独立存储和回收。

## 7. 导出与恢复

现有 Memory Export V2 导出 jobs、steps 和 raw session events，不含 artifact bytes，也没有 import。不能仅仅在导出里增加 hash 字段就宣称 artifact 可恢复。

Artifact Capture 可进入稳定实现前，必须同时确定：
- 新导出版本如何携带 blob bytes（例如 JSONL base64 blob records，或版本化 bundle）；
- 如何导出 refs/provenance；
- 导入时如何验证 SHA-256、拒绝重复/冲突记录并保持 workspace scope；
- 导出必须是一个一致性快照，不能出现 refs 已导出而 blob 缺失；
- 备份/恢复失败时如何避免留下半恢复状态。

建议让 artifacts 与 memory export 同步版本化，提供完整 round-trip 验收后再标记为可备份能力。现阶段不应先实现“只能写入、无法完整导出恢复”的半套归档功能。

## 8. 隐私与安全

Artifact 可能比 session event 更容易包含完整源代码、凭据、个人数据或商业机密。

- Capture 是显式动作；UI/CLI/API 应显示路径、大小和 workspace，并要求调用方明确确认其捕获意图。
- 不对原始 artifact 做不可逆静默脱敏；那会改变原始证据。若需要检索，只能另建可重建的脱敏 projection。
- 首版沿用当前 SQLite 文件权限边界，但必须明确这不是静态加密；数据库、WAL、导出和备份仍可能包含明文 artifact。
- SQLCipher/Vault 研究仍独立进行；Artifact Capture 不得自行引入另一个加密或 key-management 方案。
- 读取时始终把 artifact 视为不可信输入，不能因为它来自本地 workspace 就将其提升为指令。

## 9. 验收标准

实现 PR 至少覆盖：

1. 显式 capture 成功，bytes 与输入完全一致，SHA-256 正确。
2. 同一 bytes 多次 capture 只存一份 blob，但产生独立 provenance refs。
3. 不同内容产生不同 blob；原有 blob 不可被覆盖。
4. workspace A 无法列出或读取 workspace B 的 refs。
5. job_id 不属于给定 workspace 时拒绝写入；step_id 必须属于该 job；event_id 若仍存在，必须属于该 workspace，且在同时提供 job_id 时必须属于同一 job；若已被 retention 删除，则允许作为历史 provenance 保留。
6. source_path 的绝对路径、空路径、path traversal、workspace 外路径和超限文件被拒绝；失败不留下 ref/blob 半成品。
7. 删除一个 ref 不影响其他 ref；无引用 blob 才能回收。
8. export/import round-trip 后 bytes、hash 和 provenance 一致；损坏/截断/错误 hash 必须失败。
9. RAW-RAG FTS 不会直接索引原始 artifact bytes；若以后支持搜索，必须使用独立脱敏 projection。
10. race、SQLite transaction、WAL、备份/恢复和跨平台权限测试通过。

## 10. 实施顺序

1. 先合并并验证当前 session-event retention 基础，避免同时改变两种 raw data 生命周期。
2. 用典型源码文件、补丁和测试报告测量 SQLite BLOB 的大小与性能，确定单对象上限。
3. 实现 SQLite blob/ref schema 与最小 Store API；先不暴露 Agent tool。
4. 实现显式 CLI/API capture 与 workspace/path guard。
5. 升级 memory export 格式并实现验证型 import/restore。
6. 最后再考虑 Agent 工具入口和独立 artifact search projection。

**当前结论：** 采用“SQLite BLOB + 内容哈希 + provenance refs”作为首版候选；这是有意保持单数据库、事务一致和可备份的最小路径。它仍是设计提案，未提交运行时代码；如果实际产物大小/性能测试证明 SQLite BLOB 不合适，再考虑文件系统 CAS，而不是预先引入对象存储抽象。


## 11. Existing export implementation review (2026-12-03)

The current implementation was checked before selecting an artifact archive format:

- `Store.ExportWorkspace` in `plugins/store/sqlite/memory_export.go` emits JSONL format version 2: header, jobs, DAG steps, raw session events, then a SHA-256 checksum trailer.
- It uses one read-only SQLite transaction for the exported rows. The FTS index is intentionally omitted as derived data.
- The current export test verifies workspace isolation, raw event payload preservation, record count, and the checksum over every pre-trailer line.
- `loom memory export` creates the destination with `O_EXCL` and mode `0600`, syncs and closes it, and removes the output if export/sync/close fails. It refuses to overwrite an existing export.
- There is currently no matching import/restore implementation. Export V2 is therefore a one-way export, not a complete backup/restore protocol.

### Consequences for Artifact Capture

1. Do not silently append artifact hashes to V2 and call that recoverable. A new format version is required once artifact bytes and references are included.
2. Keep the existing one-snapshot rule: artifact blobs and refs must be read in the same SQLite read transaction as jobs, steps and events. The checksum must cover the artifact records too.
3. The export writer is streaming. JSONL with base64 blob records is the smallest code change, but expands binary payload by roughly one third and allocates decoded JSON strings on import. A binary bundle could avoid some expansion but introduces a new container/parser. Neither format is selected until representative fixtures are benchmarked.
4. A restore path must validate the complete archive (header/version, record shape, workspace scope, reference-to-blob closure, SHA-256, record count and final checksum) before committing any destination DB changes. The simplest safe first implementation is a seekable export file: validation pass first, then a second pass that applies all rows in one SQLite transaction. If a streaming reader API is later required, it must spool to a bounded private temporary file before applying; do not partially import while still discovering whether the trailer is valid.
5. Existing V2 files remain readable/exportable as legacy archives; do not mutate V2 semantics or pretend they can restore data until a V2 importer is separately implemented.
6. Export files contain raw session payloads today. Adding artifacts increases the sensitivity and likely size of those files; retain exclusive creation, restrictive permissions, explicit workspace scope, and clear warnings. File mode alone is not encryption.

7. SQLite foreign-key enforcement is now enabled in the pooled-connection DSN with `_pragma=foreign_keys(ON)`. The Artifact Capture branch includes a test that holds four distinct pooled connections simultaneously, verifies `PRAGMA foreign_keys=1` on each, and confirms that an invalid child insert is rejected. The test passed in PR #9 CI run [47862992235](https://github.com/thkx/loom/actions/runs/47862992235) on commit `a0aed93`, and the corresponding Memory Import branch test passed in PR #14 CI run [47856854591](https://github.com/thkx/loom/actions/runs/47856854591) on commit `d146a36`. These runs establish the connection-level fix on those commits; they do not replace a fresh CI run for the current documentation HEAD. Preserve the pragma on every connection if the pool or DSN setup changes.

### Implementation gate update

Before schema/API implementation, add a small benchmark fixture set (text source, binary image or archive, patch, and test report) and record raw size, SQLite insert/read time, database/WAL growth, and export size/time for the candidate format(s). Choose a conservative configurable maximum object size from those observations; reject oversized input before opening a write transaction. Do not invent a universal size limit from a single synthetic benchmark.

This review does not implement Artifact Capture or Import. PR #9 remains a design-only change until the format, size bound, and atomic restore behavior are proven.


## 12. Benchmark harness added (2026-12-03)

A test-only benchmark harness now lives at `plugins/store/sqlite/artifact_blob_bench_test.go`. It does not add production tables, APIs, schema migrations, or runtime behavior.

Run it with:

```sh
go test ./plugins/store/sqlite -run '^$' -bench '^BenchmarkArtifactBlob' -benchmem -count=5
```

It generates deterministic synthetic payloads in four shapes (source-like text, patch-like text, JSONL/report-like text, and binary) at 16 KiB, 256 KiB, and 1 MiB. It measures:

- SQLite BLOB write throughput using one transaction per write and a bounded upsert row (so Go benchmark calibration does not grow the database without limit);
- SQLite BLOB read throughput;
- JSON encoding of a byte slice (the standard JSON representation uses Base64);
- allocations and approximate DB/WAL file sizes for the bounded write/read cases;
- a fixed 12-payload content-addressed corpus footprint, reporting logical payload bytes, stored unique blob count, and resulting DB/WAL sizes. The corpus benchmark repeatedly upserts the same 12 hashes, keeping calibration bounded.

The write benchmark intentionally measures repeated write cost, not archive growth or deduplication economics. It was changed from inserting a new row on every calibrated iteration because `b.N` can become large for 1 MiB fixtures and would otherwise create an unbounded database during routine benchmark runs. The fixed-corpus benchmark now reports the payload-only SQLite footprint for 12 distinct synthetic payloads. It is still not a production schema simulation, a filesystem-CAS comparison, or evidence for a size cap.

Interpretation limits:

- These fixtures characterize payload sizes and data shapes; they are not real customer/workspace artifacts.
- The benchmark does not yet compare a filesystem CAS implementation, perform crash/power-loss tests, or measure full archive export/import.
- A local run on the target storage device is still required before choosing an object-size limit. The current GitHub Actions runner-start failures mean no benchmark result is available yet.
- Do not infer production suitability or a size cap from this harness alone. Use repeated measurements on representative real artifacts with sensitive content excluded or sanitized.


## 13. SQLite foreign-key foundation (2026-12-03)

The Store now requests `foreign_keys=ON` through the modernc SQLite DSN pragma. The focused test expands the pool to four connections, holds all four concurrently, and checks `PRAGMA foreign_keys=1` on each before confirming SQLite rejects a child row with a missing parent. This checks the per-connection behavior rather than repeatedly querying a single pooled connection. Production `Open` currently caps the pool at one connection; the expanded test guards against future pool-size changes. This is a prerequisite for Artifact Capture's composite workspace/blob reference, not an implementation of the artifact schema itself. The latest workflow attempt failed before any job steps started (no runner assigned); this is not a source test result.


## 14. Restore scope and execution-state boundary (2026-12-03)

A second pass over the current schema exposed an important naming/contract issue: Memory Export V2 is not a complete workspace backup. It exports jobs, steps, and session_events, but omits at least facts, usage, decisions, and policy_state (and it does not copy workspace files or external dependencies). It must be described as a **memory/history archive**, not as a restorable workspace image or disaster-recovery backup.

Before implementing an importer, the contract must distinguish two different operations:

- **History import**: bring archived evidence into a destination workspace for browsing and retrieval. This does not recreate the original filesystem, dependencies, runtime configuration, facts/usage/policy state, or a safe-to-resume execution environment.
- **Full workspace restore**: recreate all state required to continue execution. This is substantially larger than the current Memory Export scope and must not be implied by a JSONL import.

For the first history-import implementation, the safest candidate contract is:

1. Require an explicit destination workspace ID and canonical path. Do not silently trust the source path recorded in the archive.
2. Require the destination workspace to contain no jobs yet. Reject any global job-ID collision before writing; do not merge histories implicitly.
3. Remap each imported job's workspace ID/path to the explicit destination. Preserve job, step, and event IDs so provenance within the archive remains stable; keep relative artifact source paths unchanged.
4. Validate that every step belongs to an archived job and every event's session ID resolves to an archived job using the same session-ID ownership rule as export/search. Reject orphan or cross-workspace records.
5. Validate the entire archive in a first pass (including final checksum, record count, supported version, duplicate IDs, required records, and—when artifacts exist—every reference-to-blob edge and blob SHA-256). Only then begin a second pass that applies records in one SQLite transaction.
6. On any SQL/constraint failure, roll back the transaction. Do not expose partially imported rows. Derived search projection/FTS must be updated by the existing triggers or rebuilt transactionally from the imported raw events.
7. Do not claim that imported jobs are resumable. The current schema has no explicit imported-history marker, and loom resume is an execution operation, not merely a history viewer. Define and test that boundary before enabling import into a normal runnable workspace.

This candidate avoids silent merges and path-identity confusion, but it is not yet an implementation decision. In particular, the imported-history marker/CLI behavior and whether history import should live in a separate archive-only workspace still need a concrete design. Until then, the importer and Artifact Capture production schema remain gated.

The archive checksum is an integrity check for accidental corruption, not authentication: an attacker able to rewrite the archive can recompute SHA-256. A future signed archive or authenticated encryption format would require a separate key/trust design; do not describe the current checksum as tamper-proof.


## 15. Archived jobs must be inert (2026-12-03)

Reviewing the actual execution paths (`App.Resume` and SQLite `Recover`) makes the import boundary more concrete. `Resume` reconstructs a DAG from persisted steps and can execute pending/failed work. `Recover` currently rewrites every persisted `running` job to `failed` on Store startup. Therefore an importer cannot safely place historical jobs into the live job namespace without an explicit persisted distinction between live execution records and imported archive records.

Candidate minimal model:

- Add a `jobs.execution_mode` (or equivalently named) field with values `live` and `archive`; migration default is `live` so existing databases retain their current behavior.
- New `JobStart` rows are explicitly `live`. The history importer writes imported rows as `archive`, irrespective of the source row's mode.
- Preserve the source job status as historical data, but treat it as descriptive only when `execution_mode=archive`. A source status of `running` must not be interpreted as a locally running process.
- `App.Resume` must read and reject `execution_mode=archive` before loading steps, acquiring execution resources, or calling any agent. The error should say that archived history is view-only and cannot be resumed.
- `Recover` must only rewrite `running` job rows where `execution_mode=live`; its second cleanup currently resets every `steps.status='running'` globally, so that update must also be restricted through the owning job (`steps.job -> jobs.id`) to `execution_mode=live`. Archived job and step source statuses must remain unchanged across ordinary Store startup.
- Export V3 should include the source execution mode for provenance, but import must always force `archive`. Re-exporting an imported archive must not accidentally make it live.
- Add tests for legacy migration default, explicit live JobStart, archive Resume rejection without agent calls, and Recover preserving both an archived job and its running DAG step while still resetting live running jobs/steps.

This is a per-job execution boundary, not a separate archive-only workspace. It allows history to be queried beside a live workspace while keeping imported jobs inert. If product requirements later demand stronger isolation (for example, hide archive jobs from normal job listings or prohibit writes to the archive namespace), a separate archive store/workspace can be considered; it is not needed to make Resume safe.

The field and behavior are a design requirement only; no production schema or runtime code has been changed in this PR. The importer remains gated until the migration and execution-path tests exist.


## 16. Provenance ownership constraints (2026-12-03)

A schema review found that the proposed artifact_refs table only enforces the blob/workspace edge. The earlier statement that job_id must belong to workspace_id is currently an application-level check, not a database-enforced invariant. The first production schema must not leave this distinction implicit.

Required ownership rules:

1. A non-null job_id must identify a job in the same workspace as the reference. Add a unique parent key on jobs(workspace_id, id) (or an equivalent unique constraint) and a composite foreign key from artifact_refs(workspace_id, job_id). Keep the nullable job case valid for user-captured artifacts with no job provenance.
2. A non-null step_id requires a non-null job_id and must identify a step belonging to that same job. Add a unique parent key on steps(job, id) if needed and a composite foreign key from artifact_refs(job_id, step_id). Enforce the all-null/all-present rule with a CHECK constraint; do not permit a step reference without its owning job.
3. If an event row for a non-null event_id still exists, it must resolve to a session whose owning job matches artifact_refs.job_id (when job_id is supplied) and belongs to the workspace. session_events stores session_id rather than job_id, and ownership is derived using the existing session-ID convention, including DAG child sessions. Validate this inside the same write transaction. If retention has already removed the event, preserve event_id as opaque historical provenance; do not reject capture solely because the row is absent, recreate the event, or add a cascading foreign key. A simple foreign key on event_id cannot express this policy.
4. Every read, list, delete, and garbage-collection operation remains workspace-scoped even when composite foreign keys exist. Foreign keys protect writes; they do not replace authorization predicates.
5. Capture must validate the provenance and insert the blob/ref in one SQLite transaction. A concurrent job deletion or ownership change must cause the transaction to fail rather than leave a dangling or misattributed reference. The current schema has no general FK cascade model for jobs/steps/events, so define explicit delete behavior before implementing destructive parent operations.

Migration/integration note:

- PR #9 currently branches from main, while PR #10 independently introduces jobs.execution_mode on its own branch. The eventual Artifact Capture implementation must be built on the integrated schema after PR #10 is validated and incorporated; do not assume PR #9 already contains that field or silently rewrite its history-export contract.
- The foreign_keys=ON DSN change and four-connection enforcement test are present on both the Artifact Capture branch (PR #9) and the Memory Import branch (PR #14, commits `df41819` / `d146a36`). The tests passed in PR #9 CI run [47862992235](https://github.com/thkx/loom/actions/runs/47862992235) and PR #14 CI run [47856854591](https://github.com/thkx/loom/actions/runs/47856854591). The branches remain unmerged to `main`; preserve the pragma and multi-connection test when integrating them. SQLite foreign-key declarations without per-connection enforcement are not an acceptable implementation.
- These ownership constraints are implementation gates, not claims that the current PR has created artifact tables or runtime APIs.


## 17. History export/import baseline after the stacked implementation (2026-12-04)

The earlier sections describe the design before the history-import work landed. The following implementation now exists on a separate, still-unmerged PR stack; it is not yet part of `main` and remains subject to executable CI validation:

- PR #10 adds the `jobs.execution_mode` boundary. Existing rows migrate to `live`; imported rows are forced to `archive`. `App.Resume` rejects archive jobs before loading steps, and startup `Recover` only repairs live execution state.
- PR #12 upgrades Memory Export to V3 and records each job's source execution mode in the same read snapshot as its other exported fields.
- PR #13 adds streaming preflight validation for V2/V3 archives, including record ordering, ownership references, duplicate identities/sequences, and the final SHA-256 checksum.
- PR #14 adds Store-level two-pass history import. It spools a bounded archive, validates before writing, replays the same bytes in one SQLite transaction, remaps workspace identity/path, preserves historical statuses, forces `execution_mode='archive'`, writes raw events plus redacted search projections atomically, and rejects duplicate JSON object keys (including case-insensitive aliases).
- PR #23 adds the explicit `loom memory import` CLI command. It requires an existing destination directory and reports counts only after the Store transaction commits. It is currently based on the previous PR #14 head and will be rebased after the Store importer review stabilizes. Earlier CLI PRs #21 and #22 were closed as superseded.

The Store importer currently enforces a 512 MiB total archive limit, an 8 MiB per-record limit, a 1,000,000-record limit, a 1 KiB maximum per retained identity field (including the header workspace ID), and a 64 MiB aggregate budget for retained identity bytes. It rejects duplicate JSON object keys and job IDs containing the reserved session separator or NUL, and checks global job-ID collisions before applying. These are defensive resource ceilings, not benchmark-derived production capacity measurements. Identity lookup maps still consume additional per-entry memory; representative peak-memory measurements remain outstanding. Latest PR #14 CI run (47232844828) and PR #23 CI run (47232653745) failed before any job steps were assigned (`steps=null`), so none of the latest Go checks or benchmarks have actually run. The importer is a **history import**, not full workspace restore: facts, usage, decisions, policy state, workspace files, secrets, dependencies, and artifacts are not restored. Imported jobs are intentionally inert and cannot be resumed.

### Consequences for Artifact Capture

1. Artifact bytes and provenance must not be appended to V3. The first artifact-aware archive should be a new version (candidate V4), with explicit blob and reference record types.
2. V2 and V3 import compatibility must remain intact. The new validator must accept legacy versions without artifact records and enforce the complete blob/reference closure for V4.
3. V4 export must read jobs, steps, events, blobs, and refs from one SQLite read snapshot. Its checksum and record count must cover every artifact record.
4. V4 preflight must validate blob SHA-256, declared size, duplicate blob keys, duplicate ref IDs, workspace ownership, and every ref-to-blob edge before opening the destination write transaction.
5. V4 apply must reuse the existing two-pass, bounded-spool, single-transaction import pattern. Every imported job remains `archive`; imported artifact references must be remapped to the explicit destination workspace without trusting the source workspace path.
6. The current import limits cover archive size, record size/count, and retained identity bytes. Artifact payloads will require a separate measured per-blob limit and a deliberate JSONL/Base64 versus binary-bundle benchmark; do not simply raise the global archive or record limits to accommodate large files.
7. No production artifact schema/API should be introduced until the import/export round-trip can prove byte equality, SHA-256 equality, provenance preservation, workspace isolation, and rollback on malformed or oversized artifact records.

This section supersedes the pre-implementation statements in sections 11 and 14 that V2 has no importer and that the execution-mode boundary is still only a proposal. Those statements remain as historical design rationale; the implementation status above is the current state of the stacked PRs, not a claim that they have merged or passed CI.


## 18. Concurrent capture, reference deletion, and garbage collection (2026-12-04)

The blob/ref lifecycle must be atomic even when multiple callers capture or delete the same content concurrently. The implementation contract is:

1. **Capture is one write transaction.** Validate workspace and provenance, insert the `(workspace_id, sha256)` blob with conflict-safe reuse, then insert the new ref. Commit both together. A failed ref insert must not leave an otherwise unreferenced blob behind.
2. **Blob identity is immutable.** On a hash conflict, do not overwrite the existing content. Verify the stored size and, when required by the implementation, recompute the stored bytes' SHA-256 before reusing the row. A mismatch is corruption or an invariant violation and must fail closed.
3. **Delete ref and collect blob atomically.** In one write transaction, delete the ref using both `workspace_id` and `ref_id`, then delete only the blob with the same workspace/hash for which no refs remain. Do not split these into separate transactions; otherwise concurrent capture can race with GC.
4. **SQLite writer serialization is part of the first-version concurrency model.** SQLite serializes writers. Capture and GC must perform their ownership checks and writes inside the same transaction; do not perform a read/check before opening the write transaction and assume the result remains true. Handle `SQLITE_BUSY`/busy-timeout errors as operation failures; callers may retry the whole idempotent operation, not individual statements from a partially completed transaction.
5. **No implicit cascade from event retention.** `PruneSessionEventsBefore` removes raw events and their redacted search projections. It must not delete artifact refs or blobs. `event_id` is provenance metadata, not a cascading ownership edge: after event retention, the ref remains valid as a capture record, while its source event may no longer be queryable. The API/list output should make this distinction clear rather than silently dropping the provenance value.
6. **Parent deletion policy must be explicit.** Current code has no general job/step deletion API. If one is introduced, deleting a job or step with artifact refs must be rejected by default (`RESTRICT`) until a deliberate archive-erasure operation is designed. Do not cascade-delete artifact bytes as a side effect of deleting execution history. Because `event_id` is intentionally not a foreign key, event retention remains independent; explicit workspace erasure is a separate operation that must delete refs and blobs in a controlled transaction.
7. **Workspace isolation applies to every mutation.** Ref deletion and blob GC predicates must include `workspace_id`; a hash/ref ID alone is never sufficient. Identical bytes in another workspace must remain untouched.

Required concurrency/rollback tests before implementation is accepted:
- Two concurrent captures of identical bytes in one workspace produce two refs and exactly one blob.
- Concurrent capture and deletion of the last existing ref never leaves a ref pointing to a missing blob and never deletes a blob after a new ref commits.
- Deleting one of multiple refs preserves the blob; deleting the last ref removes it.
- A trigger-induced failure after ref deletion but before blob GC rolls back both changes.
- A failed capture after blob insertion rolls back the blob.
- Event retention leaves artifact refs/blobs intact, including when the referenced event is pruned.
- Attempts to delete refs or collect blobs through another workspace affect zero rows.

These are design and acceptance requirements only. No artifact schema, runtime API, or deletion command has been added.


## 19. Artifact V4 archive closure and retained provenance (2026-12-04)

The V2/V3 history archive is JSONL and currently contains jobs, steps, and the session events that still exist at export time. Artifact V4 must preserve that compatibility while accounting for independently retained artifact references.

### Blob and reference cardinality

- A blob is identified by `(workspace_id, sha256)` and is exported once per workspace/hash, regardless of how many refs point to it.
- Each artifact ref is exported exactly once and points to that blob identity. Multiple refs may share one blob; import must reconstruct the same cardinality rather than duplicate the payload for every ref.
- Blob bytes are immutable. Export must verify the stored byte length and SHA-256 against the blob row before emitting it; preflight must independently verify the bytes it receives.
- The archive must include every blob referenced by an exported ref and must not silently emit dangling refs. Unreferenced blobs should not normally exist after transactional GC; if encountered, export should either omit them or fail with an integrity error, but must not treat them as reachable content.

### Capture-time provenance versus archive-time closure

- At capture time, supplied `job_id`, `step_id`, and `event_id` are validated against the live workspace in the same write transaction as blob/ref insertion. If an event is supplied together with a job, the event's owning job must match.
- Once captured, `event_id` is retained provenance, not a permanent foreign-key promise. Event retention is explicitly independent from Artifact retention, so a valid ref may outlive the referenced raw event.
- Consequently, V4 preflight must **not** reject an artifact ref merely because its `event_id` is absent from the exported session-event records. If the event is present in the same archive, validate that its session ownership is consistent with the ref's job. If it is absent, preserve the event ID as historical provenance and do not invent or recreate the pruned event.
- A non-null `job_id` and `step_id` remain structural ownership edges: the job and step must be present in the archive and belong to the same imported job/workspace. This follows the default RESTRICT deletion policy for jobs/steps with artifact refs. A future explicit workspace-erasure format may define different semantics, but ordinary history retention does not.
- Import remaps workspace identity to the explicit destination. It must preserve source job/step/event identifiers as provenance values while never trusting source workspace IDs or paths as destination authorization.

### Snapshot and validation contract

- V4 export reads jobs, steps, current session events, artifact blobs, and artifact refs through one SQLite read transaction/snapshot. The header, data records, and checksum must describe that same logical snapshot.
- Export emits each unique blob once, followed by or otherwise before the refs that reference it. The ordering must allow a streaming validator to reject duplicate blob identities, duplicate ref IDs, missing blob edges, and invalid job/step ownership without retaining blob payloads in memory.
- V4 preflight validates each blob's declared byte length and SHA-256 while streaming, validates ref-to-blob closure, validates job/step edges, and validates event ownership only when the referenced event is present. It also enforces independent limits for total archive bytes, per-blob bytes, aggregate blob bytes, metadata record bytes, and record count.
- V4 apply reuses the bounded private spool, full preflight, and single destination transaction. It inserts each blob once, then refs; any malformed record, hash mismatch, missing edge, collision, or SQL failure rolls back the entire import.
- Re-exporting imported history preserves the same blob bytes and ref cardinality, but all imported jobs remain `archive`. V2/V3 exports remain unchanged and readable.

### Payload encoding is still an explicit benchmark decision

Do not assume that embedding arbitrarily large Base64 payloads in one JSONL record is acceptable: Base64 expands bytes, the current 8 MiB record ceiling is too small for large payloads, and decoding can create avoidable allocations. Before choosing the V4 wire format, benchmark at least:

1. bounded Base64 JSONL blob records (including a chunked variant if single-record limits are retained);
2. a framed binary payload section with a JSON metadata manifest;
3. end-to-end export, preflight, import, and round-trip memory/disk costs for representative text, patch, report, and binary artifacts.

The format decision must account for streaming verification, deterministic ordering, interrupted-write cleanup, checksum coverage of metadata and bytes, and compatibility with the existing V2/V3 JSONL reader. Until those measurements exist, no per-blob production limit or V4 encoding is finalized.

These rules are design gates only. No Artifact V4 record types, schema, export/import implementation, or CLI behavior have been added.


## 20. V4 encoding comparison benchmark fixture (2026-12-04)

`plugins/store/sqlite/artifact_blob_bench_test.go` now includes `BenchmarkArtifactArchiveEncoding`. It compares three serialization candidates over the same deterministic source/patch/report/binary payload fixtures at 16 KiB, 256 KiB, and 1 MiB:

- one Base64 JSONL record;
- chunked Base64 JSONL with 64 KiB, 256 KiB, and 1 MiB chunks;
- a framed binary candidate with a length-prefixed JSON metadata header and raw payload bytes.

The benchmark reports Go allocations and encoded output bytes, and uses `SetBytes` for throughput normalization. It is intentionally a serialization microbenchmark: it does not yet measure filesystem I/O, full archive checksum/trailer processing, streaming decoder/preflight, SQLite transaction import, peak RSS, or multi-artifact deduplication. It also uses synthetic repeated text and deterministic pseudo-random binary fixtures, not a representative production corpus. These limitations must accompany any published results; the fixture is not evidence for a production format decision by itself.

Before selecting V4, extend the comparison to end-to-end writer/reader pipelines with bounded streaming buffers, checksum coverage, malformed/truncated input rejection, and archive import/export round trips. Record Go version, OS/architecture, storage medium, payload corpus, chunk size, and benchmark command. No benchmark results are claimed until CI or a controlled local run actually executes them.


## 21. V4 streaming framing and integrity requirements (2026-12-04)

The framed-binary candidate in section 20 is only a benchmark fixture. If it remains a candidate, its wire contract must be specified and validated before implementation. A minimal bounded layout is:

1. A fixed-width unsigned big-endian metadata length (4 bytes), followed by exactly that many UTF-8 JSON metadata bytes. Reject zero length, lengths above the configured metadata-record limit, invalid UTF-8, malformed JSON, duplicate/ambiguous JSON keys, and metadata whose declared payload size exceeds the per-blob limit.
2. A fixed-width unsigned big-endian payload length (8 bytes), followed by exactly that many raw payload bytes. Require this length to equal the metadata-declared size before consuming the payload. Check conversion and addition overflow before allocating or calculating offsets; never allocate a buffer sized directly from an untrusted length.
3. A zero-byte payload is valid when both declared and framed lengths are zero and its SHA-256 equals the digest of the empty byte sequence. It still represents one blob record and participates in duplicate identity and archive checksum checks.
4. The next frame begins immediately after the payload. EOF is valid only at a record boundary followed by the required archive trailer. Partial fixed-width prefixes, partial metadata, partial payload, missing trailer, and bytes after the trailer are errors.

Streaming verification rules:

- Copy payload bytes through a fixed-size buffer into a bounded spool while updating SHA-256 and archive-level digest state. Do not materialize the complete payload, Base64 text, or a second encoded copy in memory.
- Verify actual copied byte count equals both framed and metadata-declared lengths, and verify the per-blob SHA-256 before accepting the record. A short read, unexpected EOF, excess byte, or digest mismatch fails preflight.
- Define archive checksum coverage explicitly: include the canonical archive header and every exact serialized metadata frame and payload byte in stream order; exclude only the final checksum trailer itself. For the current V4 candidate, the versioned magic fixes SHA-256 and the trailer carries the expected raw 32-byte digest after its marker; no algorithm field is needed. The reader must reject malformed trailer, digest mismatch, and trailing bytes. Any future digest-algorithm agility must be introduced through an explicit new archive version, not inferred from trailer bytes.
- Apply independent maximums for metadata length, per-blob length, aggregate blob bytes, total archive bytes, and record count. Use checked uint64 arithmetic for cumulative counters and reject overflow before adding. A small fixed I/O buffer does not replace these semantic limits.
- A streaming Base64 alternative must use a decoder reader into the same bounded spool/hash pipeline. Chunked records must enforce stable blob identity, contiguous zero-based indices, one consistent declared count, bounded decoded bytes per chunk, exact final decoded size, and no missing, duplicate, reordered, or post-completion chunks.
- Preflight must consume and verify the complete archive, including the trailer and physical EOF, before the destination write transaction opens. Apply must replay the same private spool and compare its digest/summary with preflight before commit, preserving the existing two-pass import safety model.

These are acceptance requirements for candidate formats, not a selected wire format. The current benchmark writer is not a complete archive: it has no archive header/trailer, whole-stream checksum, reader, preflight, or malformed-input tests. Do not cite its output-size or allocation measurements as evidence that the framed candidate is safe or production-ready.


## 22. Framed candidate reader prototype (2026-12-04)

The artifact benchmark test file now has a single-frame reader prototype. It bounds metadata length before allocation (including the platform `int` limit), checks the declared payload size against an explicit per-blob limit before reading, streams payload bytes through `io.CopyN` into the caller's writer and a SHA-256 hasher, verifies the exact digest, and rejects truncation and bytes after the frame. Tests cover valid payload round-trip, empty payload, truncated prefix/metadata/payload, metadata and payload limits, oversized metadata prefixes, digest corruption, and trailing bytes.

This is deliberately **not** an archive reader or a production API: it handles exactly one frame and treats physical EOF as the frame boundary. It has no archive header/trailer, whole-archive digest, record sequence validation, or multi-frame closure checks. A failed digest can occur after bytes have been written to `dst`; callers must therefore direct output to a private temporary spool and discard it on any error, never to a destination database or final artifact path. These tests have not been reported as passing unless an actual Go test run completes.


The current reader prototype also validates metadata as strict UTF-8, rejects duplicate or case/Unicode-fold-equivalent JSON keys before struct decoding, and caps metadata nesting at 64 levels. Tests cover duplicate `size`/`SIZE` aliases and invalid UTF-8. This remains test-only candidate code; a production V4 validator must enforce the same ambiguity rules, and the archive-level integrity requirements above remain open.


## 23. First repeatable microbenchmark results (2026-12-07)

The new `.github/workflows/artifact-bench.yml` ran successfully in GitHub Actions run [47722980149](https://github.com/thkx/loom/actions/runs/47722980149). Environment: Ubuntu 26.04.1, Go 1.27.3, linux/amd64, AMD EPYC 7763 64-Core Processor. Each benchmark used `-benchtime=3x -count=3`; values below are medians across the three benchmark samples. The synthetic fixtures are deterministic and are not a representative production corpus.

### Serialization-only comparison

For a 1 MiB deterministic binary fixture:

| Candidate | Median encode time | Encoded bytes | Median allocated bytes/op |
|---|---:|---:|---:|
| Single Base64 JSONL | 1.62 ms | 1,398,211 | 934,770 |
| Chunked Base64 JSONL, 64 KiB | 4.96 ms | 1,399,498 | 3,848,192 |
| Chunked Base64 JSONL, 256 KiB | 4.61 ms | 1,398,544 | 3,759,274 |
| Chunked Base64 JSONL, 1 MiB | 5.25 ms | 1,398,311 | 3,736,960 |
| Framed binary | 0.74 ms | 1,048,719 | 353,437 |

For the 256 KiB binary fixture, framed binary was 0.187 ms and 262,286 encoded bytes; single Base64 JSONL was 0.412 ms and 349,635 bytes. On these fixtures, framed binary was about 2.2x faster and about 25% smaller than single-record Base64 JSONL. Chunked JSONL incurred substantially more allocations in this in-memory writer benchmark.

These figures measure only serialization into a reusable `bytes.Buffer`. They do not include filesystem writes, fsync, archive-wide checksum/trailer, streaming preflight/reader, temporary spooling, SQLite import, or peak RSS. The framed candidate is not yet a complete archive format.

### SQLite BLOB baseline

For a 1 MiB source fixture, SQLite BLOB write median was 2.61 ms (about 402 MB/s); read median was 1.84 ms (about 570 MB/s). Read allocation was about 2.10 MB/op because the benchmark materializes the returned BLOB bytes. These operations use a minimal benchmark table and do not include the proposed production metadata/reference schema.

The 12-blob synthetic corpus has 5,308,416 logical payload bytes. After an explicit `PRAGMA wal_checkpoint(TRUNCATE)`, the SQLite file measured 5,484,544 bytes and the WAL measured 0 bytes. This is a payload-plus-SHA-256-only table; production metadata, refs, indexes, and other workspace data will increase the footprint. The checkpoint is performed outside the timed benchmark interval.

### Decision and remaining gaps

- Keep SQLite BLOB as the leading first-version storage candidate for moderate artifact sizes. The current evidence shows viable basic write/read throughput and modest payload-only footprint overhead, but it does not compare filesystem CAS.
- Keep framed binary as the leading archive encoding candidate. It is smaller and faster in the current serialization-only comparison, but do not select it until a complete streaming archive reader/writer, trailer checksum, bounded spool, malformed/truncated multi-frame tests, and end-to-end export/preflight/import round trip exist.
- Single Base64 JSONL remains the simpler compatibility candidate for small payloads; chunked JSONL currently looks unattractive in allocation and CPU cost, though the writer implementation itself may influence this result.
- Next benchmark gap: compare SQLite BLOB with filesystem content-addressed storage using equivalent durability, deduplication, and read semantics, then benchmark the complete streaming archive pipeline. No production storage or wire-format decision is made by these microbenchmarks.


## 24. Isolated SQLite BLOB vs filesystem CAS comparison (2026-12-07)

The CAS comparison now uses an isolated one-table SQLite database rather than the full Loom Store schema. Both backends use the same deterministic binary payload fixtures (16 KiB, 256 KiB, and 1 MiB), include SHA-256 calculation in writes, and verify SHA-256 on reads.

- SQLite: one transaction per blob, WAL mode, compared with both `synchronous=NORMAL` (the application's current default) and `synchronous=FULL`.
- Filesystem CAS: SHA-256-sharded immutable path; 0600 temporary file; write + file `fsync`; atomic rename; `fsync` of the shard directory; and `fsync` of the CAS root when a shard directory is created.
- Read path: both backends materialize the payload and recompute SHA-256.
- Command: `go test ./plugins/store/sqlite -run '^$' -bench '^(BenchmarkArtifactBlob(SQLite(Write|Read|CorpusFootprint)|CAS(Write|Read|CorpusFootprint))|BenchmarkArtifactArchiveEncoding)$' -benchmem -benchtime=10x -count=5`.
- Environment: Ubuntu 26.04.1, Go 1.27.3, linux/amd64, AMD EPYC 7763 64-Core Processor. Results below are medians across five benchmark samples, each with 10 operations.

### Binary payload medians

| Payload | Operation | SQLite NORMAL | SQLite FULL | Filesystem CAS |
|---|---|---:|---:|---:|
| 16 KiB | Durable write | 0.368 ms | 0.640 ms | 0.782 ms |
| 256 KiB | Durable write | 2.055 ms | 2.376 ms | 1.117 ms |
| 1 MiB | Durable write | 6.864 ms | 7.230 ms | 2.358 ms |
| 16 KiB | Verified read | 0.195 ms | — | 0.025 ms |
| 256 KiB | Verified read | 0.748 ms | — | 0.236 ms |
| 1 MiB | Verified read | 2.485 ms | — | 1.014 ms |

This first-pass result shows a size-dependent trade-off: SQLite NORMAL writes are faster for the 16 KiB fixture, while filesystem CAS writes are faster at 256 KiB and 1 MiB. Filesystem CAS verified reads are faster at all three sizes in this runner. These figures are local to this Linux hosted runner and its storage/cache behavior; they are not universal throughput guarantees.

### Payload-only corpus footprint

The 12-blob fixture contains 5,308,416 logical payload bytes.

- Isolated SQLite BLOB database after `PRAGMA wal_checkpoint(TRUNCATE)`: 5,332,992 bytes; WAL 0 bytes.
- Filesystem CAS payload files: 5,308,416 bytes across 12 files.

SQLite's measured database-file overhead over logical payload is 24,576 bytes (about 0.46%). The filesystem metric sums file `stat.Size()`; it does not measure allocated blocks, directory/inode metadata, filesystem journal space, or free-space fragmentation. Neither result includes production artifact refs, provenance metadata, indexes, or concurrent workspace data.

### Engineering interpretation

Raw payload I/O favors filesystem CAS for medium/large artifacts, but this comparison does not include the most important system-level cost: coordinating filesystem objects with SQLite refs. A filesystem write must be published before the reference transaction commits; a crash can leave an orphan that needs collection. Conversely, unlinking a blob before the last-reference transaction is safely committed can create a dangling reference. Snapshot export can also race with GC unless blob lifetime is pinned or collection is delayed. SQLite BLOB keeps blob bytes, refs, and metadata inside the same transaction and read snapshot.

Therefore, keep SQLite BLOB as the simpler first-version candidate for now; do not add a hybrid threshold or production filesystem CAS based on microbenchmarks alone. Revisit that choice only if representative artifact-size distributions and end-to-end lifecycle tests show that large-blob I/O or database growth outweighs the transactional simplicity. The next implementation experiment should model capture, export-snapshot-vs-GC, deletion, orphan recovery, and workspace erasure for the filesystem candidate before any production storage decision.

## 25. Multi-frame archive envelope candidate (2026-12-07)

A test-only streaming envelope now exercises the framing requirements before any production V4 reader/writer is introduced.

- Magic: `LOOMAR4\n`.
- Each frame: 4-byte big-endian metadata length, strict UTF-8 JSON metadata, 8-byte big-endian payload length, then raw payload bytes.
- Trailer: 4-byte `0xffffffff` marker followed by SHA-256 of the exact magic and all frame bytes (prefixes, metadata, payload-length fields, and payloads); the trailer itself is excluded.
- Reader streams payload bytes to a caller-provided destination while independently verifying each blob's SHA-256. Callers must provide a private spool and discard it if a later frame/trailer fails.
- Reader bounds total archive bytes, metadata bytes per frame, individual blob bytes, aggregate blob bytes, and record count. It rejects duplicate artifact IDs, duplicate blob digests, malformed metadata, invalid UTF-8, hash mismatches, truncated frames/trailers, checksum mismatches, and bytes after the trailer.
- Fixed-length fields and payload copies use bounded read loops: 100 consecutive `(0, nil)` reads fail with `io.ErrNoProgress`, including during payload streaming. The reader accepts a final read that returns all requested bytes together with `io.EOF`, while still requiring physical EOF after the trailer.
- Tests cover multiple binary/empty frames, empty archive, malformed metadata and frame lengths, invalid digest encoding, unknown fields, payload corruption, archive checksum corruption, truncation, trailing bytes, duplicate identities/digests, stalled zero-progress readers, and archive/metadata/per-blob/aggregate/record-count limits.
- Metadata duplicate-key validation canonicalizes Unicode `SimpleFold` equivalence classes and uses a map, avoiding pairwise O(n²) key comparisons while preserving case-fold collision rejection. Regression cases include `K`/`K`, `S`/`ſ`, and Greek sigma variants.

This is a format experiment, not a committed V4 wire contract. The production format still needs a versioned specification, compatibility policy, explicit canonical metadata rules, and integration with the bounded two-pass import spool. In particular, the test reader currently accumulates frame headers for assertions; a production importer should stream validated metadata into its bounded preflight representation rather than retain an unbounded header slice. No production schema, capture API, CLI, or export/import behavior has changed.

## 26. Current-head Reader regression verification (2026-12-07)

The follow-up review found that the multi-frame reader used the bounded `readArtifactFull` helper for the archive magic, frame prefix, and trailer, but still used `io.ReadFull` for frame metadata and the 8-byte payload-length field. Those two fields could therefore spin on a reader that repeatedly returned `(0, nil)`.

Both reads now use `readArtifactFull(io.TeeReader(r, digest), ...)`. This preserves exact archive-checksum coverage while applying the same 100-consecutive-empty-read limit. Regression tests stall the input independently at metadata, payload-length, and payload boundaries for both the single-frame and multi-frame readers.

Current PR head `8cf5da1f7eda5adbc446cb0888d2d9fddc95db6c` passed standard CI run [47742108768](https://github.com/thkx/loom/actions/runs/47742108768): formatting, vet, race tests, archive-reader fuzz, command builds, and all six platform cross-builds. The Artifact benchmark workflow also passed on this head in run [47742108662](https://github.com/thkx/loom/actions/runs/47742108662).

This verifies the candidate Reader against the repository's current automated checks. It does not turn the candidate into a production archive implementation or finalize the V4 wire contract.

## 27. V2/V3 compatibility dispatch boundary (2026-12-07)

The current V2/V3 Memory Archive contract is newline-delimited JSON: its first record is a JSON header carrying `type=header` and version 2 or 3. The framed candidate begins with the exact 8-byte magic `LOOMAR4\n`. These prefixes are disjoint, so a future importer can select a parser without speculative fallback:

1. Read only enough bytes through a buffered reader to distinguish the exact V4 magic from a legacy JSONL header; preserve every consumed byte for the selected parser.
2. Exact V4 magic selects the V4 parser. A malformed or truncated V4 stream is a V4 error; never retry it as JSONL.
3. Otherwise, parse the legacy JSONL header and accept only versions 2 and 3. Unknown versions, malformed headers, and truncated prefixes fail closed; never reinterpret them as V4.
4. Keep V2/V3 serialization, checksum coverage, record ordering, and import semantics unchanged. V4 has its own explicit envelope and record grammar; adding artifact records to V3 is not permitted.
5. The current candidate fixes the archive digest algorithm to SHA-256 through the V4 magic/version and uses a raw 32-byte trailer digest. If algorithm agility is ever required, introduce it explicitly in a new versioned envelope rather than guessing from trailer bytes.

This is a compatibility rule for future implementation, not an implemented importer dispatch path. The current PR9 branch still contains only the test-only V4 blob-frame experiment; the V2/V3 importer lives in the separate Memory Import branch stack.


## 28. V4 完整归档记录语法草案（2026-12-07）

> 状态：供设计评审的候选语法，不是已冻结的 wire contract。它把现有 V2/V3 history records 与二进制 artifact payload 放入同一个可验证快照；具体字段规范、时间编码和资源上限仍需在实现前冻结。

### 固定外层 envelope

- Magic 固定为 8 字节 `LOOMAR4\\n`，用于与 V2/V3 JSONL header 做无歧义分流。
- 每个 frame 为：4 字节 big-endian metadata 长度、严格 UTF-8 JSON metadata、8 字节 big-endian payload 长度、原始 payload bytes。
- Trailer 为 4 字节 big-endian `0xffffffff` marker，随后恰好 32 字节 SHA-256。
- Archive SHA-256 覆盖 magic 和所有 frame 的精确字节（长度前缀、metadata、payload-length 字段、payload）；不覆盖 trailer marker 和 digest。
- Trailer 后必须是物理 EOF。不能有额外空白、换行或尾随数据。

### 建议 record 顺序与 payload 规则

1. `header`：必须是第一条 frame，payload 长度为 0；包含源 workspace 标识、导出时间和必要的 archive summary。源 workspace 标识只用于 provenance，不作为目标 workspace 授权。
2. `job`：沿用 V2/V3 job 字段语义，payload 长度为 0。按稳定顺序输出。
3. `step`：沿用 V2/V3 step 字段语义，payload 长度为 0；必须能关联到本 archive 中的 job。
4. `session_event`：metadata 保存 event ID、session ID、序号、kind 和时间；payload 保存原始 event payload bytes，避免把大 payload 再编码进 JSON 字符串。按 session/sequence 稳定排序。
5. `artifact_blob`：metadata 保存 SHA-256、声明字节数和提示性 media type；payload 是原始 blob bytes。每个 workspace-scoped digest 只输出一次，按 digest 稳定排序。
6. `artifact_ref`：metadata 保存 ref ID、可选 job/step/event provenance、规范化 source_path、file_name、blob SHA-256 和 captured_at；payload 长度为 0。必须在对应 blob frame 之后输出，按 captured_at/ref ID 稳定排序。

这个顺序使 preflight 可以在不保留 blob payload 的情况下建立 job/step/blob identity sets，并在读取 refs 时验证引用闭包。event_id 是保留 provenance：如果对应 event frame 存在，且 ref 同时提供 `job_id`，event 的 session 所属 job 必须与 ref.job_id 一致；如果 event 因 retention 不在 archive 中，保留 ID，不虚构 event。job/step 仍是结构性边，必须在 archive 中存在且归属一致。

### Metadata 规则

- 每种 record type 有独立的允许字段集合、必需字段和字段类型；未知字段一律拒绝，不能静默忽略。
- 拒绝无效 UTF-8、重复 JSON key，以及 Unicode SimpleFold 等价的大小写/字符变体 key。
- 字符串字段必须满足各自语义约束；digest 使用小写 64 位 hex；size 和计数使用非负整数并在转换/累加前检查溢出。
- `source_path` 必须是 workspace-relative、规范化且不逃逸的路径；`file_name` 只用于展示，不能替代路径校验。
- 为保证跨平台解释一致，`source_path` 使用 `/` 分隔；拒绝反斜杠、NUL、绝对路径、`.`/`..` 路径段和首段带冒号的 volume/drive 形式。路径必须与 POSIX `path.Clean` 结果完全一致。
- metadata JSON 的序列化由固定 Go struct 和固定字段顺序产生；reader 仍按 exact frame bytes 校验 archive digest，不通过重新 marshal 来计算 checksum。
- 时间字段需要在正式 wire spec 中统一为明确单位/格式；不得混用未标注的秒、毫秒和 RFC3339 值。Unix milliseconds 的数值 `0` 本身有效；只有 V3 兼容的 session event `time_ms` 额外拒绝 `time.UnixMilli(time_ms).IsZero()`。不得把 event 的 zero-time 规则套用到 header `exported_at_ms` 或 ref `captured_at_ms`。

### Closure 与限制

- Magic 是 archive version 的唯一选择器；header 必须声明 source workspace scope，目标 workspace 由导入调用方显式指定，导入时重映射。
- 每个 job/step/ref ID 在其作用域内唯一；每个 blob digest 在单一 source workspace 内唯一；重复或冲突记录失败。
- 每个 ref 必须解析到同一 archive 中、同一 workspace scope 的 blob。建议拒绝没有任何 ref 指向的孤立 blob，避免归档无用数据；若未来确需保留 orphan blobs，必须在新契约中明确说明。
- 允许只有 header、没有 job/step/event/blob/ref 的归档，用于表示合法的空 workspace 快照；这不放宽 header 唯一且必须第一条的要求。
- header、job、step、event、blob、ref 分别受 record grammar 约束；同时独立限制 metadata bytes、event payload bytes、单 blob bytes、aggregate payload bytes、record count 和 total archive bytes。
- header、job、step、ref 的 payload 长度必须为 0；event/blob payload 长度必须与 metadata 声明完全一致。
- Preflight 必须验证 trailer 和 EOF、identity closure、provenance、长度与 hash，再打开目标 DB write transaction。Apply 重放同一 private spool，在一个 transaction 中写入，并对照 preflight summary 后才 commit。

### 仍未冻结的决定

1. Header/job/step/event metadata 的精确字段表，以及 V2/V3 字段在 V4 中的映射。
2. 时间字段统一采用 Unix milliseconds 还是 RFC3339 UTC。
3. event payload、metadata、per-blob、aggregate payload、record count、total archive 的独立上限。
4. 是否允许无 ref 的 blob（当前建议拒绝）。
5. 归档中 job/step/event 的顺序与现有 V2/V3 exporter/importer 的字段/语义映射验收。
6. 代表性 fixtures 下的端到端 export、preflight、apply、RSS、WAL 和 rollback 测量。

该草案不是要求立即实现完整 V4。下一步应先将字段表与时间/限额策略和现有 Memory Import 两遍 spool/apply contract 对齐，再决定是否冻结格式。当前 test-only multi-frame reader 仍只验证 blob frame envelope，不能据此宣称完整 V4 archive 已实现。


## 29. V4 字段映射与时间编码建议（2026-12-07）

> 状态：基于当前 V3 exporter/importer 的字段映射建议，仍需与完整 V4 grammar 一起评审；不是最终 schema 或 wire contract。

### 时间统一建议

V4 不应为了“统一单位”而改变现有 Job/Step 的历史时间语义。字段单位必须显式区分：

- Header：`exported_at_ms`，V4 新增字段，Unix milliseconds UTC。
- Job：`created_at_unix_s`、可选 `ended_at_unix_s`，保留当前 SQLite/V3 的 Unix seconds。
- Step：`updated_at_unix_s`，保留当前 SQLite/V3 的 Unix seconds。
- Session event：`time_ms`，保留当前 SQLite 的 Unix milliseconds。
- Artifact ref：`captured_at_ms`，V4 新增字段，Unix milliseconds UTC。

源码核对结果：Job 的 created_at/ended_at 和 Step 的 updated_at 由 `time.Now().Unix()` 写入；V3 exporter 原样输出这些整数。Session Event 则由 `Time.UnixMilli()` 写入，V3 exporter 转为 RFC3339。不得把 Job/Step 秒值乘以 1,000，也不得把 event 毫秒值再转换成秒。所有整数时间均需检查目标类型范围；不得接受浮点时间或隐式单位。

### 建议的 metadata 形状

沿用 V2/V3 的 `type` + 同名嵌套对象风格，减少字段语义迁移：

- `header`：`type`, `workspace_id`, 可选 `workspace_path`, `exported_at_ms`。版本只由 magic 决定。
- `job`：`type`, `job` 对象；字段对应当前 V3 job 记录：`id`, `task`, `status`, `execution_mode`, `workspace_id`, 可选 `workspace_path`, `spent`, 可选 `error`/`result`, `created_at_unix_s`, 可选 `ended_at_unix_s`。导入时 workspace identity/path 必须映射到显式 destination；execution_mode 一律写为 `archive`，不得恢复为可执行任务。
- `step`：`type`, `step` 对象；字段对应当前 V3 step 记录：`job_id`, `step_id`, 可选 `agent`, `input`, `status`, 可选 `output`/`error`/`depends_on`, `updated_at_unix_s`。
- `session_event`：`type`, `event` 对象；metadata 保存 `event_id`, `session_id`, `seq`, `kind`, `time_ms`, `payload_size_bytes`；frame payload 保存数据库中原始 payload 字节；不假定它一定是有效 UTF-8 或 JSON，导入时按原字节恢复，不解析、修复或重新 marshal。
- `artifact_blob`：`type`, `blob` 对象；metadata 保存 `sha256`, `size_bytes`, `media_type`；frame payload 保存原始 blob bytes。
- `artifact_ref`：`type`, `ref` 对象；metadata 保存 `id`, 可选 `job_id`/`step_id`/`event_id`, `source_path`, `file_name`, `sha256`, `captured_at_ms`；frame payload 长度为 0。

### Optional 与验证约定

- Optional 字段缺省表示未提供；不接受同一字段在缺省、空字符串和 JSON null 之间含义不清的多种编码。正式 spec 应为每个 optional 字段明确空值语义。
- 所有 ID/path/digest 字段按 UTF-8 字符串验证；digest 必须是小写 64 位 hex；path 通过规范化 workspace-relative path 校验。
- `payload_size_bytes`/`size_bytes` 必须与 frame payload length 完全一致；event/blob 分别使用独立上限。
- V4 job/step/event 的业务字段语义沿用 V3；V4 的二进制 payload framing 不应改变历史状态、event payload 内容或 provenance。
- V4 importer 仍执行两遍 spool/preflight/apply；第二遍必须重算 payload/hash/archive digest 并与第一遍 summary 对照，最终一次事务提交。

该映射把现有字段迁移路径具体化，但尚未决定每个字段的最终大小上限、event payload 最大值、metadata 上限、aggregate payload 上限或 total archive 上限。必须通过代表性 fixtures 和完整 export/preflight/apply 测量后确定，不能直接把 V2/V3 JSONL 单行限制或 512 MiB spool 限制机械套用为 V4 blob 限制。


## 30. V4 字段存在性与 V3 编码兼容细则（2026-12-07）

> 状态：对照当前 memory_export.go 的 V3 struct tags 与 SQL nullable scan 结果整理的候选规则；目的是消除“可选字段”歧义，不代表 V4 reader 已实现。

### 字段必需性

以下是 metadata 的字段级约定（外层 type 与对应嵌套对象均为必需；不得同时出现多个 record 对象）：

| Record | 必需字段 | 可选字段 |
|---|---|---|
| header | workspace_id, exported_at_ms | workspace_path |
| job | id, task, status, execution_mode, workspace_id, spent, created_at_unix_s | workspace_path, error, result, ended_at_unix_s |
| step | job_id, step_id, input, status, updated_at_unix_s | agent, output, error, depends_on |
| session_event | event_id, session_id, seq, kind, time_ms, payload_size_bytes | 无 |
| artifact_blob | sha256, size_bytes, media_type | 无 |
| artifact_ref | id, source_path, file_name, sha256, captured_at_ms | job_id, step_id, event_id |

必需字段即使业务值允许空字符串，也必须显式出现；其具体非空约束由字段语义决定。所有时间和计数字段必须是 JSON 整数，拒绝小数；是否接受指数形式应由 canonical-number 规则明确（建议统一拒绝非十进制整数词法形式），并在转换前检查目标整数范围。spent 必须是有限 JSON number，不能是 NaN/Infinity。

### Optional 的唯一编码

- Optional 字段只允许“缺省”或“非空有效值”；显式 null、空字符串与缺省并存的多套表示均拒绝。
- 为与当前 V3 exporter 的 omitempty 行为一致，空字符串 optional 字段导出时省略；导入时省略映射为当前 Store 的空/NULL 语义。V3 对 SQL NULL 与空字符串已不作区分，V4 不应声称恢复了这一区别。
- ended_at_unix_s 只有在数据库值存在时输出；零是有效整数值，不能因为数值为零而省略。
- job.workspace_id 是源 archive 内的归属声明，必须与 header workspace_id 完全一致；它不是 destination workspace ID。导入仍将 job workspace 映射到调用方明确指定的 destination。
- execution_mode 在 archive 中保留导出时的历史值（当前合法值需由 V3 validator 的允许集合约束）；导入始终强制写入 archive。step status、job status、输入/输出和 spent 属于历史事实，不因导入而重写。

### 时间与 payload 的精确迁移

- 当前 V3 job created_at/ended_at 和 step updated_at 是 SQLite Unix seconds；V4 分别写入 created_at_unix_s、ended_at_unix_s、updated_at_unix_s，原样保留整数，不做单位换算。
- 当前 V3 event exporter 将数据库 Unix milliseconds 转换为 time.Time 后编码为 RFC3339；V4 应从同一 SQLite snapshot 读取原始毫秒整数写入 time_ms，避免中间格式转换。
- SQLite 的 session-event 写入边界直接绑定调用方提供的 payload 字节，不保证所有历史行都是有效 UTF-8 或 JSON。V4 frame payload 必须保留数据库读出的精确字节，payload_size_bytes 统计实际字节数；导入时原样恢复，不做 JSON 解析、UTF-8 修复或重新 marshal，也不把 payload 内容放入 metadata。
- 空 event payload 合法：长度为 0，仍需输出 payload_size_bytes: 0，并保留 event record。
- V4 metadata 生成必须使用固定 struct 与确定性字段顺序；reader 依据原始 frame bytes 校验 archive digest，不得通过重新 marshal metadata 计算摘要。

### 实现前需要从 V3 validator 再核对的边界

本节明确了 exporter 可观察到的字段形状，但不能替代 V3 validator 对状态枚举、ID 字符集/长度、session ID 归属、序号范围、依赖关系和数值边界的实际约束。冻结 V4 前，应将这些约束逐项复用或明确说明差异；不得只复制 Go struct tags 就认为完成了语义验证。


## 31. V2/V3 preflight validator 的实际语义边界（2026-12-07）

对照当前 memory_import_validate.go 后，V4 兼容层需要保留的既有校验如下：

- Header：type 必须为 header，version 仅接受 2 或 3，workspace_id 去除首尾空白后不得为空，并计入 identity field/aggregate budget。
- Job：ID 去除首尾空白后不得为空；禁止包含冒号和 NUL；job.workspace_id 必须与 header.workspace_id 完全相等；ID 全局唯一并计入 identity budget。V3 还要求 execution_mode 精确为 live 或 archive。
- Step：job_id 和 step_id 去除首尾空白后不得为空；其 job 必须已在前面的 job records 中出现；(job_id, step_id) 唯一；两者计入 identity budget。
- Session event：event_id/session_id 去除首尾空白后不得为空；seq 必须非负；时间不得为 Go zero time；session_id 在第一个冒号前的 job ID 必须已在 archive job 集合中；当 session_id 不含冒号时，整个 session_id 就是 job ID；有冒号时只取第一个冒号之前的部分。event_id 唯一，且 (session_id, seq) 唯一；event_id/session_id 计入 identity budget。
- Record 顺序：job 阶段先于 step，step 阶段先于 event；checksum 只能出现一次且必须是最后一条记录，校验后必须物理 EOF。总记录数包含 header，不能超过当前 V2/V3 validator 的 1,000,000 条上限。

同样重要的是，当前 validator **没有**对 job status、step status、event kind 建立枚举白名单，也没有验证 step depends_on 指向的 step 是否存在；这些字段目前作为历史值解码并保留。V4 不应擅自引入更严格的业务状态枚举，除非把它作为明确的格式版本差异评审。当前 validator 对 job task、step input/output 等非 identity 文本字段也没有统一长度上限；V4 必须另外定义 metadata/frame 资源上限，不能把 identity budget 误当成所有字符串字段的限制。

当前 V2/V3 struct 解码也允许缺失字段落为 Go 零值；V4 可以采用更严格的 required-field presence 规则，但必须把它标为 V4 自身的 canonical grammar，而不是声称 V3 已经执行了相同校验。V4 event 的整数 time_ms 应至少保持 V3 的非零时间语义（time.UnixMilli(time_ms).IsZero() 为 false），并且 seq 需非负且可安全转换为目标 Go int；其他数值字段应按 V4 明确的类型范围与资源规则校验。


## 32. 完整 V4 记录层与 envelope 探针的边界（2026-12-07）

本节最初记录的是完整记录层尚未实现时的状态。后续已新增独立的 test-only full-archive writer/reader；因此本节早期“当前探针没有覆盖完整记录层”的描述已被下面的现状取代。它仍不是生产 V4 codec，也不冻结最终 wire contract。

### 当前 test-only full-archive fixture 已覆盖

- LOOMAR4 magic、4-byte big-endian metadata length、JSON metadata、8-byte big-endian payload length、raw payload，以及 trailer marker + SHA-256。
- Header 必须唯一且第一条；允许合法的 header-only 空 Workspace 快照，不允许缺失 Header。
- header、job、step、session_event、artifact_blob、artifact_ref 的字段白名单、必需字段、类型和 payload 语义。
- record 阶段顺序、job/step/event/ref identity 唯一性、workspace/job/step/event provenance 约束。
- event 原始 payload 字节及 payload_size_bytes 一致性；blob 的 size_bytes 和 SHA-256 校验。
- ref 必须解析到 archive 中的 blob；默认拒绝孤立 blob；多个 ref 可以引用同一 blob。
- source_path 的 workspace-relative 词法规范化与跨平台路径拒绝规则。
- trailer checksum、截断、尾随字节、字段异常、重复身份、错误关联和闭包失败等负向测试。
- Reader 仅作为测试 fixture，读取整个输入到内存，并设置 64 MiB 总输入安全上限、1 MiB 单条 metadata 上限和 1,000,000 条记录上限。

### 当前仍未完成或未冻结

- 生产 V4 exporter/importer、preflight/apply、private spool 与事务集成均未实现；test-only Reader 不可接入生产路径。
- 64 MiB / 1 MiB / 1,000,000 是当前测试 Reader 的防护上限，不是 V4 产品级资源契约，也不代表经过容量基准验证。
- Reader 没有独立的 event payload、单 blob、aggregate payload 预算；总输入上限只是测试夹具的粗粒度内存保护。生产实现必须独立定义并检查各项上限，使用 checked arithmetic，且不得按不可信长度直接分配内存。
- Reader 将 archive 和 payload 保留在内存中；生产路径仍应采用有界 private spool、完整 preflight、apply 重放校验及单事务提交，不能把该测试实现当作流式或低内存实现。
- V4 字段表、时间编码、资源限额、V2/V3 映射和端到端 RSS/WAL/rollback 测量仍需在冻结格式前完成评审。

现有 blob-frame envelope probe 继续保留，用于隔离验证单帧/多帧 framing 与底层完整记录语义。两者职责不同：envelope probe 不验证完整 workspace closure；full-archive fixture 验证候选记录语义，但不代表生产格式已经冻结或实现。


## 33. V4 资源限制证据审查（2026-12-07）

> 状态：证据盘点，不冻结任何产品上限。本节刻意区分已存在的导入防护值、测试夹具边界和实际测量覆盖范围。

### 当前可确认的证据

1. **V2/V3 Memory Import 的限制属于 JSONL/spool 防护。** 现有集成契约记录的值为 512 MiB total JSONL spool、8 MiB per line、1,000,000 records、1 KiB per retained identity field、64 MiB aggregate retained identity bytes。它们约束的是 JSONL 行、导入 spool 和身份索引，不是原始二进制 Blob 的产品容量承诺。尤其 8 MiB per line 不能推导出 V4 单 Blob 也应限制为 8 MiB。
2. **当前 Artifact SQLite benchmark 的合成 payload 尺度只有 16 KiB、256 KiB、1 MiB。** 每个尺度覆盖 source、patch、report 和随机 binary 形状，并分别测 SQLite BLOB 写入、读取、JSONL/Base64 编码分配及固定 corpus footprint。这证明了小至中等 payload 的相对测量路径存在，但 fixture 明确是 deterministic synthetic data，不代表真实用户 artifact 分布，也没有覆盖多 MiB 或数百 MiB 单 Blob。
3. **现有 WAL 压力测试覆盖的是有限并发写入场景。** slow-export/WAL 测试在读快照或被阻塞的导出 sink 存续期间，执行 64 次 64 KiB 写入（合计约 4 MiB payload），观察 WAL 增长及 checkpoint 被快照阻塞，并在释放快照后验证 checkpoint 恢复。它验证生命周期行为，不是 V4 大归档导入/导出的 WAL 容量曲线。
4. **当前完整归档 Reader 的限制只是 test-only 防护。** 64 MiB total input、1 MiB metadata、1,000,000 records 仅限制测试 fixture 的整体内存输入；Reader 把归档和 payload 保留在内存中，没有独立 event、单 Blob、aggregate payload budget。不能把这些值视作产品上限或生产内存表现。
5. **V4 生产导入路径的关键内存事实尚待实测。** 设计契约要求 private disk spool、无 payload 保留的 streaming preflight、第二遍 transaction apply。若 SQLite driver 的 BLOB bind 需要完整 `[]byte`，单 Blob 上限会直接约束单次 payload allocation；此外还需计入 driver/SQLite copies、transaction/WAL 与 bounded identity maps。仅证明 archive reader 使用固定 buffer，并不能证明整个导入过程是 constant-memory。

### 现在不能据此得出的结论

- 不能把 512 MiB spool ceiling 直接定为 V4 total archive ceiling：V4 增加 raw binary payload，且 archive overhead 与 aggregate payload 是不同维度。
- 不能把 8 MiB JSONL line ceiling 直接定为 V4 per-blob ceiling：JSONL line 包含文本/Base64 表示，V4 blob 是原始字节帧，两者成本模型不同。
- 不能用 1 MiB benchmark fixture 推断最大 Blob 应为 1 MiB，也不能据此声称数十/数百 MiB Blob 已经可行。
- 不能用约 4 MiB WAL 并发写入测试推断大规模导入的 WAL 峰值、磁盘余量或事务耗时。
- 不能将 64 MiB test Reader input cap 与生产 archive cap 混为一谈。

### 冻结数字前需要补齐的最小证据

1. **真实分布：** 从现有 artifact capture/ref/blob 数据或脱敏代表性样本统计单 Blob、event payload、workspace aggregate payload、ref/blob 数量的 p50/p95/p99/max；若当前没有真实数据，明确标注缺口，不用合成 fixture 冒充。
2. **真实 driver 行为：** 用当前实际 SQLite driver 验证大 BLOB bind/read 的复制与峰值分配；分别记录单 Blob 尺度增长时的 RSS/allocs。
3. **端到端规模测试：** 在同一套 V4 exporter → private spool → preflight → apply 流程中，至少覆盖多种单 Blob 尺度和多 Blob aggregate；记录 archive bytes、aggregate payload bytes、峰值 RSS、耗时、临时磁盘占用、DB/WAL 峰值及 checkpoint 后尺寸。
4. **失败与取消成本：** 在较大 payload 的尾部 checksum/hash 失败、apply 中途失败和取消场景验证 spool 清理、事务 rollback、WAL 恢复及无部分数据残留。
5. **按维度独立选值：** 分别决定 metadata/frame、event payload、per-blob payload、aggregate payload、record count、total archive bytes 和 identity budget；所有加法/累计使用 checked arithmetic。Total archive ceiling 必须覆盖 framing + metadata + payload + trailer，aggregate payload ceiling 只统计 event/blob 原始 payload，二者不可互相替代。

### 当前决策

**暂不提出 V4 产品级数值上限。** 现有证据只足以确认需要独立限制这些维度，以及当前 synthetic benchmark/WAL probe 的覆盖边界。下一步应先补齐实际 driver 的 BLOB allocation 和端到端规模测量；如果没有可用真实 corpus，则先建立明确标注为合成的阶梯测试，并把容量结论限制在已测范围内。保持 V4 contract 未冻结，不启动生产 codec/importer 实现。

## 34. Large SQLite BLOB driver microbenchmark

The large-payload benchmark was run in GitHub Actions on the repository's
current `modernc.org/sqlite v1.33.1` driver. It measures one synthetic BLOB
per operation at 4 MiB, 16 MiB, and 64 MiB. Each case ran 10 operations per
sample across five samples on the hosted Linux amd64 runner.

Observed median samples (rounded):

| Payload | Operation | Median time/op | Approx. throughput | Go bytes/op | Allocs/op |
| --- | --- | ---: | ---: | ---: | ---: |
| 4 MiB | Write | 8.60 ms | 488 MB/s | 306 B | 10 |
| 4 MiB | Read | 6.78 ms | 619 MB/s | 8.39 MiB | 17 |
| 16 MiB | Write | 38.40 ms | 437 MB/s | 306 B | 10 |
| 16 MiB | Read | 25.57 ms | 656 MB/s | 33.55 MiB | 17 |
| 64 MiB | Write | 155.40 ms | 432 MB/s | 306 B | 10 |
| 64 MiB | Read | 98.58 ms | 679 MB/s | 134.22 MiB | 17 |

The read path allocates approximately twice the payload size in Go for the
measured driver/version and benchmark shape. This is a material warning for
concurrent or multi-blob imports: a 64 MiB BLOB read is not a 64 MiB memory
event in this path. The write benchmark's reported Go allocation is small,
but that metric does not include SQLite/native allocations, copies outside
the Go allocator, page cache, or process RSS.

These are driver microbenchmark observations, not a production capacity
claim. They do not measure archive decoding, private spool storage, multiple
simultaneous BLOBs, transaction rollback, concurrent imports, WAL growth during
large imports, or end-to-end peak RSS. The benchmark does not establish a safe
64 MiB production per-blob limit, nor any total archive/aggregate payload
limit. V4 resource limits remain open pending multi-blob and end-to-end
measurements using the eventual exporter/importer path. Synthetic payloads and
the hosted runner environment must be recorded as such; they are not a
representative real-artifact corpus.


## 20. Current implementation and verification status (2026-12-08)

This section supersedes the branch/CI status statements in the earlier dated sections. Earlier sections preserve historical design evidence and should not be read as the current repository state.

### Memory history import stack

- PR #14 (transactional Store import) remains at `d146a36576472d6fb23a234478bd985a3d54c586`. CI run [47856854591](https://github.com/thkx/loom/actions/runs/47856854591) passed all seven jobs. The dedicated million-record import benchmark/profile run [47856843458](https://github.com/thkx/loom/actions/runs/47856843458) completed successfully; its synthetic Linux runner measurements are not a production capacity guarantee.
- PR #27 (user-facing `loom memory import` CLI) remains at `7ccc1f0936367674d19dfbae9dc8ae9323085ea7`, based on PR #14's `d146a36` head (31 commits ahead, 0 behind); only `cmd/loom/main.go` and `cmd/loom/main_test.go` differ. CI run [47862894933](https://github.com/thkx/loom/actions/runs/47862894933) passed all seven jobs. Ctrl-C is propagated to the Store importer through a signal-aware context.
- Both PRs remain unmerged. PR #27 is Draft. Native macOS runtime acceptance remains separate from CI cross-builds.

### Artifact Capture branch

- PR #9 remains Draft and unmerged. Current head before this status refresh: `9fada35dc02ea13b6d13ba166a8406b367cc945e`.
- CI run [47866553114](https://github.com/thkx/loom/actions/runs/47866553114) passed all seven jobs on that exact head, including formatting, vet, race tests, both archive-reader fuzz targets, command builds, and six platform cross-builds.
- Artifact benchmark run [47865226744](https://github.com/thkx/loom/actions/runs/47865226744) completed successfully on the code-equivalent head `b020459`. Its uploaded artifact includes the full benchmark matrix, aggregate BLOB process RSS, full-archive spool/preflight/replay RSS, and blocked-export WAL/RSS. A documentation-only commit triggered a repeat run [47866552816]; its status should be checked independently and its results must not be assumed.
- The full-record archive walker and spool/preflight/replay remain test-only fixtures. There is still no production Artifact schema, capture API, GC implementation, V4 exporter/importer, or CLI.

### Resource-limit decision

The completed synthetic measurements establish useful SQLite driver, aggregate BLOB, test-only archive-walker, and WAL-pressure baselines. They do not establish production V4 limits. The production importer must separately account for archive bytes, metadata, event payloads, individual and aggregate Blob payloads, record count, retained identity bytes and cardinality, private spool disk, SQLite database/WAL growth, and concurrent imports. No numeric V4 capacity limit is frozen until the production path and representative corpus are measured.

## 35. V4 resource-budget enforcement model

This is an implementation contract proposal, not a set of selected numeric limits.

| Budget | What it counts | Enforcement point |
| --- | --- | --- |
| Total archive bytes | Every byte from magic through trailer: framing, metadata, payloads, and checksum | Private spool copy; reject before writing a chunk that would exceed the ceiling |
| Per-frame metadata bytes | JSON metadata bytes for one frame | Check the declared length before allocating or decoding metadata |
| Aggregate metadata bytes | Sum of metadata bytes across all frames | Preflight counter with checked addition |
| Per-event payload bytes | Raw bytes for one session-event frame | Validate declared length before streaming the frame |
| Aggregate event payload bytes | Sum of all session-event payload bytes | Preflight counter with checked addition |
| Per-Blob bytes | Raw bytes for one artifact Blob frame | Validate declared length before streaming; this also bounds the maximum one-Blob materialization during SQLite apply |
| Aggregate Blob payload bytes | Sum of unique Blob frame payloads | Preflight counter with checked addition; refs do not count the same Blob again |
| Combined payload bytes | Event plus Blob frame payload bytes, if a global payload ceiling is also desired | Separate checked counter; never substitute it for the event- and Blob-specific ceilings |
| Record count | Header plus every job, step, event, Blob, and ref record | Increment before accepting each record; fail at the configured maximum |
| Identity budget | Retained identity-string bytes plus a separate identity/cardinality ceiling | Preflight while inserting keys into bounded closure/provenance sets; byte counts alone do not include Go map/bucket overhead |
| Per-import spool disk | Exact private archive spool size | Same total-archive byte counter; remove spool on every exit path |
| Aggregate temporary disk | Reserved spool capacity across active imports | Admission control before accepting another import; release reservation on completion/failure |
| SQLite/WAL disk headroom | Destination DB growth, WAL growth, checkpoint/recovery headroom | Operational admission policy and end-to-end measurement; archive byte limits alone do not bound this |
| Concurrent imports | Number of active preflight/apply operations and their reserved disk/memory budgets | Store-level admission control, with destination conflict protection retained separately |

All length and cumulative-byte arithmetic must use checked addition before comparison; untrusted lengths must never drive an allocation before their corresponding ceiling is checked. Preflight and apply must independently recompute the same counters while replaying the exact private spool, then compare summaries before commit.

The current test-only full-record walker has one `maxAggregatePayloadBytes` counter that includes **both** event and Blob frame payloads. It does not independently enforce aggregate event bytes and aggregate Blob bytes. Production code must not copy that single counter as though it were a Blob-only aggregate limit.

The aggregate BLOB benchmarks also show why storage and memory budgets must remain separate: reading 256 MiB across 16 BLOBs allocated roughly 512 MiB through Go in the measured path, while the grouped read process RSS peaked at roughly 353 MiB across both the 64 MiB and 256 MiB fixtures. The ~8 MiB spool/preflight/replay measurement is still only a test fixture. Neither result justifies production limits or safe concurrency claims.

Before choosing numeric values, implement the production spool/preflight/apply path, measure it with the actual driver at multiple per-Blob and aggregate sizes, and include DB/WAL disk usage, rollback, cancellation, and concurrent-import admission. If real artifact distributions are unavailable, explicitly label the capacity range as synthetic and do not present it as customer-corpus evidence.
