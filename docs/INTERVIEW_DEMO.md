# 面试演示：规划、审批、修复与验证

## 演示目标

在一个一次性 Go workspace 中，使用真实模型完成一次编码任务：

1. Loom 检查一个小型 Go module 及其失败测试。
2. 模型识别指数退避（exponential retry backoff）中的 off-by-one 错误。
3. Loom 在修改文件前请求审批。
4. Loom 在执行测试命令前请求审批。
5. 通过测试套件验证修复结果。
6. 任务状态和执行事件持久化到 SQLite。

该 fixture 被有意放在 `examples/interview-workspace` 下，并使用独立的 `go.mod`；因此它不会被根 module 的 `go test ./...` 纳入。

## 前置条件

- Go 1.27.3。
- 已配置 OpenAI-compatible 模型 endpoint 和 key。
- 从 Loom 仓库根目录运行。
- 只使用一次性 fixture workspace。不要将个人或生产仓库作为本演示的目标。
- 默认 `local` executor **不是沙箱**。审批是人工授权关卡，不是操作系统隔离。不要使用 local executor 运行不可信代码。

在仓库根目录创建一个不纳入版本控制的 `loom.env`：

```dotenv
LOOM_API_BASE=https://api.openai.com/v1
LOOM_API_KEY=replace-me
LOOM_MODEL=gpt-4o-mini
LOOM_PLAN_MODEL=gpt-4o
```

请使用当前 endpoint 支持的模型名称。确保该文件和数据库不会进入 Git。仓库的 `.gitignore` 已排除 `loom.env` 和 SQLite 数据库文件。

开始真实演示前，在仓库根目录运行可重复的本地检查：

```sh
bash scripts/interview-preflight.sh
```

该脚本会检查 Go 1.27.3 工具链、确认模型 key 已配置但不打印 key、验证配置文件已被 Git 忽略、运行 vet/race tests/build，并确认 fixture 会因预期的 `Backoff(1)` 断言而失败。它不会调用模型 API，也不能证明 Agent 端到端运行成功。

## 验证 fixture 的初始失败

```sh
cd examples/interview-workspace
go test ./...
cd ../..
```

attempt 1–3 的测试应因指数多增加了一步而失败。这是有意设置的演示初始状态，不是 Loom 测试失败。

## 启动 Loom

在 Loom 仓库根目录运行：

```sh
mkdir -p ../loom-interview-data
go run ./cmd/loom run \
  -env loom.env \
  -task "Inspect this Go module, diagnose the retry backoff defect, fix it with the smallest correct change, preserve the documented cap and non-positive behavior, and run the full test suite. Explain the root cause and the boundary cases verified." \
  -workdir ./examples/interview-workspace \
  -db ../loom-interview-data/loom.db \
  -ctl :8787
```

Planner 可能根据意图分类选择直接 Agent 路径，也可能选择多步骤 DAG。除非实际 trace/log 显示走了 DAG 路径，否则不要宣称本次任务使用了 DAG 执行。

## 处理审批

在第二个终端中，从 Loom 仓库根目录运行：

```sh
go run ./cmd/loom approve -ctl :8787 list
go run ./cmd/loom approve -ctl :8787 <request_id> yes
```

审批前先检查每条请求。预期的有副作用操作是写入修复内容和运行 `go test ./...`。拒绝意料之外的命令或操作。如果有多条待处理请求，重复 list/approve 流程。

## 验证结果

Loom 报告完成后运行：

```sh
cd examples/interview-workspace
go test ./...
cd ../..
```

人工检查 diff，确认变更仅涉及预期的 retry exponent，并且所有边界测试通过。

## 故障恢复演示

需要单独、有意地执行一次恢复演示：

1. 在同一个一次性 workspace 中启动一个耗时较长的任务，并使用 `-ctl :8787` 和专用数据库。
2. 记录 Loom 输出的 job ID。
3. 在任务执行期间，以受控方式中断 Loom 进程（首次演示不要直接使用 `kill -9`）。
4. 使用相同数据库、workspace、模型配置和相关运行时参数重新启动。
5. 执行 `go run ./cmd/loom resume -ctl :8787 -db ../loom-interview-data/loom.db -workdir ./examples/interview-workspace <job_id>`。
6. 检查持久化事件和 step 状态，确认哪些状态被复用、哪些工作被重新执行。

如果原任务使用了 MCP 服务器或 process 级插件，续跑时需要重新传入相同配置，例如重复使用 `-mcp name=command arg1 arg2` 和 `-plugin name=command arg1 arg2`。Resume 子命令支持这两类参数；HTTP MCP 服务器所需的鉴权头仍通过对应的 `LOOM_MCP_HTTP_HEADERS_<NAME>` 环境变量提供。 如果原任务关闭了 LinUCB，续跑时也要传入 `-no-linucb`，保持模型路由行为一致。

Resume 支持 `-budget` 设置续跑进程的预算上限，但预算使用量不会跨进程持久化；因此它是续跑进程的新额度，不是整个 Job 的累计预算保证。若原任务使用预算控制，必须把这一限制纳入风险判断，不能把新额度误认为剩余额度。

不要宣称工具副作用 exactly-once。恢复保证受持久化状态和工具实际副作用约束。Resume 还要求操作者重新提供相关启动参数；当前版本不会自动持久化完整运行时配置。

## 需要保留的证据

- 本次演示所用 Loom 的精确 commit SHA 和 CI Run。
- 初始失败测试输出。
- Loom 任务 transcript 与审批决策。
- 最终 diff 和通过的测试输出。
- 恢复演示的 job ID、中断方式、resume 命令，以及 event/step 状态证据。

本文档是操作手册，并不代表演示已经实际执行。只有完成真实运行后，才更新进度记录。
