# Interview Edition 进度记录

## 分支基线

- 分支：`release/interview-mvp`
- 基础分支：`main`
- 基线提交：`e3239da99c1c945ff3bfe64a32d4057bb9f6106f`
- 基线提交说明：`feat: separate redacted RAW-RAG search projection from raw events (#4)`
- 基线 CI：Run [47025807626](https://github.com/thkx/loom/actions/runs/47025807626)，结论为 `success`
- 分支创建时间：2026-12-09
- Draft PR：[ #41 — prepare Loom interview edition](https://github.com/thkx/loom/pull/41)，目标分支为 `main`；尚未合并。
- Interview 分支保持隔离；本工作不包含合并或重定向其他 Draft PR。

## 推进记录

| 阶段 | 状态 | 证据 |
|---|---|---|
| 仓库基线检查 | 已完成 | 已检查 main 上的 README、go.mod、PLAN.md、TODO.md |
| Interview 分支隔离 | 已完成 | 从上述精确 main SHA 创建 `release/interview-mvp` |
| 可运行路径与安全边界静态审查 | 已完成 | 已检查 `cmd/loom/main.go`、`docs/OPERATIONS.md`、`docs/RELEASING.md`、README |
| 面试任务 fixture 与演示手册 | 已添加 | 独立嵌套 Go module，包含故意设置的 retry backoff off-by-one 缺陷；演示手册覆盖配置、审批、验证和受控恢复 |
| 分支专属 CI workflow | 已添加并验证 | 包含 `go vet ./...`、`go test -race ./...`、命令构建和预期 fixture 失败断言 |
| 架构总览 | 已添加 | 说明实际组件边界、任务生命周期、安全/恢复限制和非目标 |
| 工程故事库 | 已添加 | 记录 Plan Mode、持久化失败、Replay 边界、RAW-RAG 和 Self-heal 的实现依据 |
| 本地 Preflight 脚本 | 已添加 | `scripts/interview-preflight.sh` 检查配置/key 文件是否被 Git 忽略且不打印密钥，检查 Go 1.27.3，运行 vet、race tests、构建，并确认故意设置的 fixture 缺陷仍能触发预期失败 |
| Preflight 演示手册集成 | 已添加 | 演示手册说明如何运行 `bash scripts/interview-preflight.sh` 及其验证边界 |
| CI 中的 Preflight shell 语法检查 | 已添加 | Interview workflow 会运行 `bash -n scripts/interview-preflight.sh` |
| 早期代码检查点 CI | 已通过 | `4500700a4e675f0e91b894fb9974d60bcdb215aa`：Interview push [48279573191](https://github.com/thkx/loom/actions/runs/48279573191)、Interview PR [48279583860](https://github.com/thkx/loom/actions/runs/48279583860)、仓库 CI [48279583864](https://github.com/thkx/loom/actions/runs/48279583864)，全部成功 |
| Preflight 前一代码检查点 CI | 已通过 | `54eecf1fb54e16c7401f232b94cb154e99b978f8`：Interview push [48282109635](https://github.com/thkx/loom/actions/runs/48282109635)、Interview PR [48282116220](https://github.com/thkx/loom/actions/runs/48282116220)、仓库 CI [48282116209](https://github.com/thkx/loom/actions/runs/48282116209)，全部成功 |
| Preflight 版本代码检查点 CI | 已通过 | `26abf4ec7db583a2b3768d887d41f7e966af1cf8`：Interview push [48286672421](https://github.com/thkx/loom/actions/runs/48286672421)、Interview PR [48286678810](https://github.com/thkx/loom/actions/runs/48286678810)、仓库 CI [48286678830](https://github.com/thkx/loom/actions/runs/48286678830)，三项均为 `success` |
| Interview Edition 文档中文化 | 已完成 | `INTERVIEW_EDITION_PLAN.md`、`INTERVIEW_PROGRESS.md`、`INTERVIEW_DEMO.md`、`INTERVIEW_ARCHITECTURE.md`、`INTERVIEW_STORY_BANK.md` 已统一中文化；代码、命令、路径和技术标识保留原样 |
| Resume 运行配置恢复参数 | 已修复，待 CI | 静态审查发现 `cmdResume` 缺少 MCP、LinUCB 和预算参数；已增加可重复的 `-mcp`、`-budget`、`-no-linucb` 参数，并将配置传入 `buildApp`。预算仅作用于续跑进程，不会跨进程累计恢复；CLI usage、架构说明和演示手册已同步更新 |
| 简历与面试摘要 | 已添加 | `docs/INTERVIEW_RESUME.md`，基于当前实现整理项目定位、技术栈、可验证的简历描述、工程决策、30 秒口述和必须主动说明的限制；明确标记真实模型 E2E/审批/恢复仍待本地验收 |
| MCP 配置解析回归测试 | 已添加，待 CI | `cmd/loom/main_test.go` 覆盖 stdio 与 HTTP MCP 配置、重复参数以及 HTTP 鉴权头解析 |
| Interview 文档中文化后的 CI | 待确认 | 翻译提交后需检查精确 HEAD 对应的 Interview push、Interview PR 和仓库 CI |
| 真实模型端到端任务 | 待完成 | 需要配置 OpenAI-compatible endpoint/key，并准备一次性本地 workspace |
| 真实运行中的审批行为 | 待完成 | 已有演示手册；仍需保留真实审批请求和决策记录 |
| 实际中断/恢复演示 | 待完成 | 已有演示手册；仍需保留 job/event/step 证据 |
| 可用于简历的最终项目总结 | 待完成 | Runtime 验收后生成，并区分已验证行为与计划能力 |

## 最新工程修复与验证状态

| 项目 | 状态 | 证据 |
|---|---|---|
| 通用 CI 格式检查失败定位与修复 | 已修复 | `48332546596` 的 Go checks 因 `cmd/loom/main.go` 多余空行未通过 gofmt；其余六个平台交叉编译成功。已在 `ad171b88300c39377897beda4b2ab87326d78caf` 删除多余空行 |
| Interview CI 格式检查补齐 | 已添加 | 增加 changed-Go-files gofmt 检查，并启用完整 Git 历史以比较 PR base / push before SHA |
| Interview CI 检查脚本格式修正 | 已修复 | 检查命令使用 `printf '%s\\n'` 逐行传递变更文件名；最终 workflow 仍需在 GitHub Actions 中执行确认 |
| 最新检查点 | 等待 CI | 后续应取得最新分支 HEAD 对应的 Interview push、Interview PR 和 Repository CI 结果，不能沿用旧 SHA 的绿灯 |

## 审查发现的运行时约束

- Go 工具链要求 Go 1.27.3（依据 `go.mod` 和运维指南）。
- 当前可运行路径配置一个 OpenAI-compatible API base/key；模型别名区分普通、Planning 和 Review 调用。
- `-ctl` 仅绑定 loopback，但当前 personal-profile control API 没有身份认证。不得通过反向代理、端口转发或公网接口暴露。
- 默认 `local` executor 不具备隔离能力，执行命令时继承 Loom 进程的 OS 权限。审批不等于 OS 级隔离。
- Docker/Podman、Linux bwrap 和 macOS Seatbelt 的隔离边界与主机前置条件不同；所选模式必须通过运行时自检。Seatbelt 没有 CPU/内存/进程数限制，并使用已弃用的 macOS 系统接口。
- Resume 要求使用相同数据库、workspace，以及相关 sandbox/plugin/self-heal 参数。完整启动配置不会自动持久化。
- CI 交叉编译不代表已经在每个目标操作系统上完成运行时验收。
- 无凭证 CI 无法证明真实模型验收。Secret 必须留在本地/未跟踪文件中，不得提交到 GitHub。

## 执行规则

- 绝不把未经验证的功能描述为已完成。
- 所有测试和 CI 声明必须记录精确 commit SHA。
- 未经用户明确批准，不合并本 PR、不合并其他 Draft PR，也不修改 `main`。
- 每完成一个有意义的里程碑，就更新本进度记录。
