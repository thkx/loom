# Loom 运行与运维

本文说明当前 personal profile 的可运行方式。它不是多人生产部署指南：team 身份认证和 PostgreSQL 后端尚未实现，控制 API 也不是面向公网的 Web 服务。

## 运行前提

- Go 1.27.3（与 go.mod 一致），或使用 GitHub Releases 中对应系统/架构的预编译二进制。
- 一个 OpenAI 兼容的模型 API。当前版本只配置一个 API base/key，并通过模型别名区分普通调用、规划和审查。
- SQLite 数据库文件由 Loom 自动创建；默认路径是当前目录下的 loom.db。
- 如需执行代码：建议在专门的项目工作区启动 Loom，并显式选择执行隔离方式。默认 local 不是沙箱。

## 配置模型 API

在启动目录创建 loom.env（不要提交到 Git）：

```dotenv
LOOM_API_BASE=https://api.openai.com/v1
LOOM_API_KEY=replace-with-your-key
LOOM_MODEL=gpt-4o-mini
# 可选：规划和审查使用独立模型
LOOM_PLAN_MODEL=gpt-4o
LOOM_REVIEW_MODEL=gpt-4o
```

配置文件只在对应环境变量尚未设置时写入，因此 shell 环境变量优先。也可以用 -env /path/to/file 指定配置文件；-env 可放在子命令前或后。

可选网页搜索配置：

- LOOM_SEARXNG_URL：SearXNG 实例地址。
- LOOM_SEARCH_API_KEY：Brave 或 Tavily API key。
- LOOM_SEARCH_PROVIDER：显式指定 searxng、brave 或 tavily。

LOOM_TRACE=stderr 将追踪 JSONL 写到标准错误；设置为文件路径则追加写入该文件。追踪默认关闭。

## 启动一个任务

在 Loom 项目目录执行。示例把数据库放在工作区目录之外，先创建该目录：

```sh
mkdir -p ../loom-data
go run ./cmd/loom run \
  -env loom.env \
  -task "检查当前仓库的构建和测试问题，并给出修复建议" \
  -workdir . \
  -db ../loom-data/loom.db \
  -ctl :8787
```

如果使用预编译二进制，将 go run ./cmd/loom 替换为 ./loom（Windows 使用 loom.exe）。

-workdir 是 Agent 可读写和执行命令的项目根目录。CLI 会把它解析为规范化绝对路径，并计算 workspace_id 写入每个任务；-db 是持久化任务、步骤、会话事件和学习状态的 SQLite 文件。resume 会校验 workspace_id，必须使用原工作区；移动目录会产生新的 workspace 身份，当前尚不支持迁移/重绑旧 workspace。建议把数据库放在工作区之外，避免 Agent 的项目文件操作误触运行数据。

### 持久化队列 Worker

启动队列 Worker（默认单 Job 串行执行）：

```sh
./loom worker \
  -db ../loom-data/loom.db \
  -workdir . \
  -job-timeout 30m
```

`-job-timeout` 为单个 Job 设置协作式取消期限，默认 30 分钟；设为 `0` 可关闭期限。到达期限后，Worker 会取消该 Job 的执行 context，并在执行器返回后将任务标记为 `failed`。执行器必须遵守 context 取消约定；如果某个执行器忽略取消并一直阻塞，Worker 无法强制终止它，优雅关闭也可能一直等待。

收到 SIGINT/SIGTERM 时，Worker 停止领取新任务，但会等待当前任务完成或响应自己的取消期限。超时不代表外部副作用一定没有发生，也不代表 Loom 能撤销已经发出的命令、写入或远端操作。执行器返回后应检查实际副作用；Loom 不会因为超时自动重试该 Job。确认副作用状态后，再由操作者决定是否恢复或重新提交。

Worker 启动后会打印本机 Workspace UI 地址，默认是 http://127.0.0.1:8788/。打开首页即可描述目标并提交；提交后任务先持久化进入队列，再跳转到执行详情页。/ui/jobs 查看最近任务，/ui/execution?job=<job_id> 查看单个任务。首页表单和 JSON POST /jobs 共用同一持久化提交逻辑；页面只提交目标，不要求用户预先选择 Agent 或 Workflow。Worker 必须保持运行，排队任务才会开始执行。

### Workspace 中配置模型

首次启动且没有配置 API Key 时，首页会提示先完成模型配置，并禁用目标提交。打开 `/ui/settings` 可配置：

- Provider：当前支持 OpenAI-compatible。
- Base URL：OpenAI 兼容接口地址。
- API Key：密码输入框；保存后不再回显。留空表示保留现有密钥。
- Model ID：Provider 实际使用的模型标识。
- Input / Output price：USD / 1M tokens；两项都留空表示未知价格，明确填写 `0` 表示免费模型。单价会用于成本记录与预算估算。
- Test connection：向配置的接口发送一条最小测试请求；成功/失败状态会显示在页面中。

本地设置保存到操作系统用户配置目录下的 `loom/model.json`，不写入当前项目、SQLite Job、Session Event Log 或 HTML 响应。Unix-like 系统会将目录限制为 `0700`、文件限制为 `0600`；Windows 使用用户配置目录的继承 ACL。**API Key 当前以明文保存在该本地文件中，并未加密**，请保护该文件及其备份。

环境变量优先于 UI 本地配置：只要 `LOOM_API_KEY`、`LOOM_API_BASE`、`LOOM_MODEL`、`LOOM_PLAN_MODEL` 或 `LOOM_REVIEW_MODEL` 中有任一项显式设置，Settings 页面会显示环境配置来源并保持只读；请修改环境配置后重启 Worker。没有环境覆盖时，UI 保存会通过 Router 的原子配置替换立即作用于后续模型调用，无需重启 Worker；已经开始的模型请求会按开始时的配置完成。当前 UI 只管理一个 OpenAI-compatible Provider/Model 配置，不提供多 Provider 或多 Key 管理。

**价格与用量成本：** 单价按 USD / 1M tokens 配置。输入、输出价格必须同时填写或同时留空；空白表示未知，明确的 `0` 表示免费。旧配置兼容策略：未显式保存过价格的历史 `gpt-4o-mini` 配置继续使用历史默认价（输入 `$0.15`、输出 `$0.60`）；旧配置中的自定义模型不再继承默认价，视为未知。用户显式清空价格后会持久化“未知”选择，不会再回退到默认模型的历史价。启用 `-budget` 时，Router 对未知价格 fail closed；不启用预算时，调用仍可执行，但 Usage 记录会标记成本未知，不能将其当作 `$0`。旧数据库中的历史 Usage 行也会迁移为成本未知，因为旧单价来源无法可靠追溯。`JobUsageCost` 遇到未知价格记录会返回错误，而不是给出误导性的部分总额。

`loom run -budget` 仍不是精确的账单硬上限：Router 会先按估算输入 Token 数和固定的 2,000 个输出 Token 预留预算，再按 Provider 返回的 Token usage 结算；结果仍取决于 Token 估算和已配置单价。Provider 返回的 Token 数量与本地价格估算是两件事，成本估算不能当作 Provider 账单。真实 Provider 验收仍需分别记录 Token usage、配置单价和实际账单核对结果。

### 控制端口与人工审批

-ctl :8787 会把控制 API 绑定到本机 loopback（当前会规范化为 127.0.0.1:8787），不会监听公网或局域网接口。显式传入 0.0.0.0、局域网 IP 等非 loopback 地址会被拒绝。当前 personal profile 的控制 API 没有身份认证，不要通过反向代理或端口转发把它暴露到网络。

另开终端处理审批：

```sh
./loom approve -ctl :8787 list
./loom approve -ctl :8787 <request_id> yes
# 拒绝请求
./loom approve -ctl :8787 <request_id> no
# 查看 Agent 正在等待回答的问题
./loom ask -ctl :8787 list
./loom ask -ctl :8787 <question_id> "你的回答"
```

没有启用 -ctl 时，需要人工确认的写入/命令工具会立即拒绝，而不是等待一个不可达的审批请求。需要续跑时，必须为 resume 指定同一数据库、工作区和必要的运行配置：

```sh
./loom resume -ctl :8787 -db ../loom-data/loom.db -workdir . <job_id>
```

若原任务使用了 Docker/Podman、MCP、process 插件或 -selfheal，续跑时也要传入相同的沙箱、插件和 -selfheal 配置。当前版本不会自动把这些启动参数完整记录为可恢复配置。旧版本创建的任务没有持久化 workspace 身份、Agent 名称和原始步骤输入，升级后无法安全恢复这类旧任务；新任务会完整保存 workspace 归属和 DAG 计划。

## 执行隔离

- -sandbox local：默认模式，不隔离；命令以 Loom 进程权限运行。
- -sandbox docker / podman：每条命令在一次性容器中执行，需要 -image 和本机容器运行时。默认断网，并尝试验证只读根文件系统与断网设置。
- -sandbox bwrap：仅 Linux，需要 bubblewrap 和可用的 user namespace；默认断网。
- -sandbox seatbelt：仅 macOS，使用系统 sandbox-exec；没有 CPU、内存、进程数限制，且该系统接口已被 Apple 标记为不推荐使用。

隔离模式启动时会先做实际自检；自检失败会退出，不会静默降级为本地非隔离执行。不同执行器的隔离边界不同，不应把它们视为等价的强安全边界。

文件工具（`read_file`、`write_file`、`list_dir`、`stat_path`）只接受工作区相对路径，并检查 `..` 路径穿越及已有符号链接是否会逃出工作区。这个路径约束不是操作系统级沙箱；`-sandbox local` 下的 `run_command` 仍以 Loom 进程权限运行，可以访问工作区之外的资源。执行不可信项目代码时应选择容器或系统沙箱，并理解各自的限制。

## 数据与备份

- SQLite 数据库是任务/步骤状态、会话事件、事实和模型路由学习状态的持久化载体。Unix-like 系统上主数据库文件会收紧为 owner-only（0600）；Windows 由文件 ACL 控制。数据库内容仍未加密。
- **不要只依赖主数据库文件的 0600 权限。** SQLite 运行期间会创建 `-wal` / `-shm` sidecar；当前 Loom 不会在每次创建 sidecar 后替它们设置 owner-only 权限，其文件 mode 受启动进程的 umask 影响。若 umask 为常见的 022，sidecar 可能是 0644。敏感数据部署必须把数据库放在仅当前用户可访问的私有目录中；建议 Unix-like 系统目录权限为 0700，并在启动 Loom 前设置 `umask 077`。systemd 等服务管理器应配置等效的 UMask=0077 和受限目录权限。**目录权限是 sidecar 的主要保护边界，不是静态加密。**
- 示例：`mkdir -m 700 -p ../loom-data`，然后在同一 shell 中执行 `umask 077` 再启动 Loom。若目录已存在，先确认其中没有其他用户需要访问的文件；不要为了 Loom 直接修改共享目录权限。不要把敏感数据库放在权限为 0755 的项目目录或共享目录中。
- 数据库、WAL/SHM、Memory 导出和备份都可能包含原始任务描述、模型交互、工具参数/输出或代码；数据库内容仍未加密，备份文件也应按敏感数据保护。模型配置文件 `loom/model.json` 目前也以明文保存 API Key，应单独限制其目录和备份访问。
- 正常停止进程后再复制数据库文件，是最简单的冷备份方式。
- 运行期间不要只用普通文件复制来制作 SQLite 备份；请使用 SQLite Online Backup API 或 sqlite3 .backup，以获得一致快照。
- SQLite Store 现在提供 Go API `(*Store).BackupTo(ctx, destinationPath)`。它使用当前 modernc SQLite driver 的 Online Backup API，按 128 页批次复制到目标目录中的临时文件；完成后执行 `PRAGMA integrity_check` 与 `PRAGMA foreign_key_check`，同步文件，再以同文件系统硬链接进行原子且不覆盖已有目标的发布。目标目录必须预先存在；目标文件必须不存在；不支持硬链接的文件系统会安全失败，而不是退化为非原子复制。
- Unix-like 系统上临时备份文件由 `os.CreateTemp` 创建，权限为 owner-only（0600）；Windows 使用目录/父目录继承的 ACL。备份内容未加密，仍应放在仅当前用户可访问的私有目录中。
- 如果 API 在发布目标文件之后报告临时链接清理或目录同步错误，错误信息会明确指出备份目标路径；此时目标文件可能已经存在。调用方应先检查该路径和备份完整性，再决定是否重试，不能把这类错误理解为“肯定没有生成备份”。
- 备份操作会在每个页面批次之间检查 context 取消；SQLite 当前批次调用本身不能被 context 强制中断。取消后临时文件会被清理。
- Memory JSONL 与 Artifact V4 导出为了保持单一一致快照，会在逐行/逐帧写入输出的整个过程中持有只读 SQLite 事务。输出目标如果是慢速管道、网络 Writer 或长期阻塞的消费者，读事务也会持续更久；在持续写入期间，这可能阻碍 WAL 完全 checkpoint，并使 `-wal` 文件暂时增长。优先导出到本机速度可控的文件，再单独传输归档；不要把长时间网络传输直接放在数据库快照事务里。
- 导出循环会在记录边界检查 context，但无法强制打断一个已经阻塞的底层 `io.Writer.Write`。需要可取消的输出时，调用方应提供具备自身超时/取消机制的 Writer。取消/写入失败不会生成有效的完整归档 trailer。
- 排查 WAL 增长时，先观察数据库旁的 `loom.db-wal` 文件大小和导出是否仍在运行。可在确认数据库路径后执行 `sqlite3 loom.db 'PRAGMA wal_checkpoint(PASSIVE);'` 做一次非等待式的尽力 checkpoint；该命令会实际推进可完成的 checkpoint，并返回 busy、WAL frame 与 checkpointed frame 计数，不是纯只读查询。若长读事务仍在使用旧快照，checkpoint 可能只能部分完成。不要在 Loom 运行期间随意执行 `RESTART` / `TRUNCATE` checkpoint，也不要为了压低文件大小牺牲正在运行的快照。
- 该 API 目前是 Store 层能力，**尚无备份 CLI、自动计划/保留策略或自动恢复命令**。备份通过完整性检查不等于已经验证了整个部署恢复流程。
- 同时备份项目工作区和数据库。数据库记录任务状态，但并不包含工作区的全部文件内容。
- 恢复前停止 Loom，并先在隔离位置验证备份和对应工作区；不要把一个数据库快照和另一个时间点的工作区混用。当前版本没有自动化的生产库替换/回滚流程。
- **恢复需要保留原工作区的规范化绝对路径，才能继续使用原 Workspace identity。** 当前 Workspace ID 由规范化工作区路径派生；把文件恢复到不同绝对路径会得到不同 Workspace ID，已有 Job 不会自动迁移或重新绑定。若无法恢复到原路径，应把它视为新的工作区/历史数据检查场景，不要手工改写数据库中的 Workspace ID 或路径来强行续跑。

## RAW-RAG 工作区归档与恢复

Memory JSONL 是**历史迁移格式**，不是完整数据库备份。导出当前工作区的 Jobs、DAG Steps 和原始 SessionEvents：

```sh
loom memory export -db loom.db -workdir . -out loom-memory.jsonl
```

- 当前导出格式为 V3；导入仍兼容 V2。V3 额外保留 Job 的 source execution mode provenance。
- 导出只包含由当前规范化 workspace identity 归属的记录，不会合并其他工作区。
- 导出文件以原始 SessionEvent payload 为内容，可能含提示词、模型请求/响应、工具参数/结果、代码或误写入日志的凭据。SHA-256 trailer 用于发现意外损坏/截断，不提供加密或来源真实性验证。
- 命令拒绝覆盖已有目标文件；Unix-like 系统新建导出文件权限为 0600。仍应将导出文件放在私有目录中并单独保护。
- FTS/projection 是派生数据，不导出；导入时会从 raw events 重建脱敏检索 projection。
- V2/V3 Memory JSONL **不包含** Artifact blobs/refs、Facts、Usage、Decisions、Delegation 状态、工作区文件、模型/API secrets 或外部依赖；不能用它替代 SQLite + workspace 的一致备份。

将历史归档导入一个**已存在且为空的目标工作区**：

```sh
mkdir -p /path/to/target-workspace
loom memory import -db loom.db \
  -workdir /path/to/target-workspace \
  -in loom-memory.jsonl
```

- `-workdir` 必须显式指定，目录必须已存在；目标 Workspace 必须没有现存 Jobs。导入会把 Job 归属映射到目标 workspace，不沿用归档源 workspace ID。
- 所有导入 Job 强制标记为 `execution_mode=archive`。这是历史迁移，不是恢复可执行任务；不要尝试 Resume 导入的 Job。
- 导入前会校验归档结构、身份、引用、资源上限和 checksum，再在一个 SQLite transaction 中应用；失败时整体回滚。
- 导入不覆盖已有数据；目标历史范围冲突会拒绝导入。不要为了绕过冲突手工修改 SQLite 身份字段。
- 当前 CLI 没有 Artifact V4 导出/导入子命令。Artifact V4 是独立的 Store/API 归档合同，不等于 Memory JSONL，也不是完整部署备份。

### 保留与删除

只清理超过截止时间且可安全归属的 SessionEvents（默认 dry-run）：

```sh
loom memory prune-events -db loom.db -workdir . -before 2026-01-01T00:00:00Z
loom memory prune-events -db loom.db -workdir . -before 2026-01-01T00:00:00Z -apply
```

这只删除符合条件的 raw SessionEvents 及其派生检索索引，不删除 Jobs、Steps、Facts、Usage、Artifacts、Delegation 或外部归档。

预览并按 Workspace 删除所有可安全归属的本地记录（默认 dry-run）：

```sh
loom memory purge-workspace -db loom.db -workdir .
loom memory purge-workspace -db loom.db -workdir . -apply
```

Purge 会在事务中删除可归属的 Job/Step/Fact/Usage/Decision/Event/SessionEvent/Delegation/Artifact 数据；无法确认归属的 orphan/NULL 记录会保留。执行前核对 Workspace ID、路径、各类数量和不可归属计数。**Purge 不会删除用户复制的数据库、WAL/SHM 副本、Memory JSONL、Artifact V4 归档、冷备份、云同步副本或其他外部副本；恢复旧备份可能重新引入已删除的数据。** SQLite 行删除也不等于存储介质上的安全擦除。

### Artifact 命令

```sh
loom artifact capture -workdir . -path path/to/report.md
loom artifact search -workdir . -query report
loom artifact read -workdir . -ref <artifact-ref>
loom artifact memory enable -workdir . -ref <artifact-ref>
loom artifact memory disable -workdir . -ref <artifact-ref>
loom artifact memory search -workdir . -query "test failure"
```

Capture 默认不授权 Memory 索引；只有显式 enable 才建立脱敏检索 projection。Read 会把有大小上限的原始 Artifact 内容写到标准输出，应注意终端记录和管道目标的敏感性。当前 Artifact V4 归档没有对应的 CLI export/import 命令。

## 检查与升级

源码构建与测试：

```sh
go vet ./...
go test -race ./...
go build ./cmd/loom ./cmd/plugin-demo
```

跨平台 CI 会对 Linux/macOS/Windows 的 amd64/arm64 构建命令做交叉编译。交叉编译通过不等于目标系统的运行时验收通过。

发布流程见 RELEASING.md。当前 release workflow 由维护者推送 v* tag 触发；不会自动部署服务或创建 tag。

## 当前不支持的生产部署能力

- team profile 的身份认证、租户隔离和 PostgreSQL 存储尚未完成。
- 没有内建 TLS、远程控制 API 认证或反向代理部署方案。
- 没有服务管理器集成、自动迁移回滚或完整的在线备份命令。
- 续跑时的完整启动配置尚未持久化，需要操作者重新提供一致参数。
