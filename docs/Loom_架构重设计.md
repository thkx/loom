
---

## 11. 自愈与回滚

现有机制（重试、KeyPool 换 key、refine 重新生成、replan、resume）都是"**失败后恢复**"，不是"**检测到异常状态后主动纠正**"。要做到安全的自愈，需要补三层，并新增一个 `selfheal` 插件把它们串起来。

### 11.1 现状盘点

| 场景 | 机制 | 安全性 |
|---|---|---|
| 工具报错 | 错误原样返回给模型，让它自己改参数重试 | 安全，错误当数据不当指令 |
| 步数用完 | 改成让模型总结进度，交给审查循环处理 | 安全，不会无限重试 |
| 模型调用失败 | KeyPool 换 key，Router 降级到下一个模型 | 安全，不涉及执行动作 |
| 审查不通过 | refine 循环重新生成，带着上一轮问题点 | 安全，有 max_rounds 上限 |
| 步骤失败 | replan 重新规划剩下的 DAG | **有风险**：重新规划的方案本身有问题会重复犯错 |
| 崩溃/中断 | resume 从检查点续跑 | 安全，前提是检查点粒度够细 |

接不住的情况：agent 把项目跑起来却没意识到不该做；代码写了一半处于不一致状态；陷入重复同一个错误动作的循环。

### 11.2 三层设计

**1）异常检测（感知层）** —— 不能只靠工具报错触发，要主动识别：

| 信号 | 检测方式 |
|---|---|
| 重复犯错 | 同一工具 + 相似参数连续失败 N 次 → 不再重试，转人工或换策略 |
| 偏离目标 | 每隔几步让 verifier 看一眼"当前动作是否还服务于原始任务" |
| 状态不一致 | 用工作区的 git diff / 测试结果作为"事实"校验，不只信模型自己的总结 |
| 资源异常 | 单步耗时、token 消耗突增 → 可能卡在死循环 |

实现为 `step.after` Hook，跑规则，异常时发 `anomaly.detected` 事件。

**2）安全的纠正动作（决策层）** —— 检测到异常后分级处理，级别越高动作越谨慎：

```
Level 0  忽略／记录          （偶发的小问题）
Level 1  原 agent 重试        （带上失败原因，限次数）
Level 2  replan              （重新规划剩余步骤，现有机制）
Level 3  回滚到上一个检查点    （丢弃这一步改动，换思路重来）
Level 4  升级模型／升级到 Tier3（现有的 escalate）
Level 5  暂停，人工介入        （Gate.Pause + Ask，现有机制）
```

**核心原则：纠正动作的危险程度不能超过原始任务被允许的权限。** 比如"回滚"执行 `git reset --hard` 本身是高危操作，要走正常 Policy 判定，不能因为是"自愈"就绕过审批——自愈循环本身不能成为越权的后门。

**3）回滚能力（恢复层）**：

- **工作区快照**：每个步骤开始前打一个 git commit（或 overlay 文件系统快照），失败能 `git reset` 回去，而不是让模型"手动改回去"（容易改错或改漏）。
- **幂等性要求**：工具尽量设计成可以安全重跑（`write_file` 整份覆盖优于 `append`）。
- **不可逆操作标记**：发邮件、调付费 API 等标记为 `irreversible: true`，这类动作失败后**不能自动重试**，必须人工确认——重试可能导致重复发送、重复扣款。

### 11.3 落地设计

新增 `selfheal` 插件，订阅 Hook，而不是散落在各处：

```go
// plugins/orchestrate/selfheal
Hooks:
  step.after       → 跑异常检测规则，发现问题发 anomaly.detected
  anomaly.detected → 根据规则选纠正级别，调用对应动作
                      （Level 3 回滚调用 workspace 的 Snapshot/Restore）
  tool.before      → 查 irreversible 标记，是的话强制 Confirm（哪怕 Policy 原本是 Allow）
```

```yaml
# 插件清单里新增字段
tools:
  send_email:
    irreversible: true     # 自愈循环不能自动重试这类工具
  write_file:
    idempotent: true       # 可以安全重跑
```

**和现有机制的关系**：`replan` 保留作为 Level 2；`refine` 的 verifier 除了看"输出对不对"，也要看一眼"过程有没有跑偏"；`control.Approver` 保留作为 Level 5 的唯一出口，自愈链路上的高危动作都从这里走，不新开一条审批路径。

---

## 12. 成熟度路线图

除了插件化和编排能力，一个成熟的 harness 还需要以下几类**跨模块的系统性能力**。按优先级排列：

### 12.1 安全与韧性（最紧迫）

| 差什么 | 现状 | 差距 |
|---|---|---|
| 统一的异常检测与分级自愈 | 只有"失败后恢复" | 见第 11 节 |
| 工作区快照与回滚 | 没有，靠模型"自己改回去" | 步骤级快照 + 可靠 Restore |
| 不可逆操作标记 | 没有区分"可重试"和"绝不能自动重试" | 发邮件、扣款类工具缺 `irreversible` 标记 |
| 提示词注入防御 | 外部内容目前只是"口头"当数据处理 | 需要结构化隔离：不可信内容单独一个 Part/字段，而不是只靠提示词说"不要听它的" |
| 多租户/多用户权限 | 只有一个管理员密码 | 需要用户、角色、细粒度授权 |

### 12.2 可观测性与评测闭环

| 差什么 | 现状 | 差距 |
|---|---|---|
| 全链路追踪 | 有事件总线和 trace，偏调试日志 | 接 OpenTelemetry，每个 step/tool/model 调用是一个 span，能跨 job、跨 agent 关联 |
| 成本和质量仪表盘 | 有预算系统和离线评估 | 缺长期趋势视图：成本上涨的任务类型、失败率上升的 agent、模型切换后的效果变化 |
| 回归防护 | 有 eval/tasks，手动跑 | 接入 CI，改动自动跑全部 eval，分数倒退就卡住发布 |
| 生产事故复盘 | 有事件记录 | 缺"会话回放"：完整重演一次失败的 job（含模型版本、随机种子、工具返回） |

### 12.3 可扩展性（规模化后才会暴露）

| 差什么 | 现状 | 差距 |
|---|---|---|
| 多实例部署 | 事件总线、任务注册表、审批器、目录锁都在进程内存 | 见 12.3.1：不是所有场景都需要换成 Redis/NATS + Postgres，按 profile 分层 |
| 插件运行时加载 | 编译期静态注册 | 已在第 3 节规划（清单 + 三级隔离） |
| 跨会话长期记忆 | 只有任务内的 FactStore 黑板 | 需要跨 job 的长期记忆，比如记住用户一贯的代码风格偏好 |
| 速率与并发治理 | 预算按美元控制 | 还需按 QPS/并发度治理，避免单任务占满所有 worker |

### 12.3.1 部署 profile：个人用不等于要上 Redis/Postgres

存储、事件总线、KeyPool、任务协调这些都应该做成 Slot（第 3.2 节已规划），而不是写死某个实现。按部署规模区分两档 profile：

```yaml
# profile: personal（默认）—— 单进程、单用户
store:     sqlite              # 现有 internal/store 原样用
event_bus: inmemory             # 现有 internal/events.Bus 原样用
keypool:   inmemory
job_lock:  inprocess_mutex

# profile: team / multi-instance —— 多进程、多用户
store:     postgres
event_bus: nats                 # 或 redis streams
keypool:   redis
job_lock:  redis_lock            # 或 postgres advisory lock
```

**个人用场景下，Redis/NATS/Postgres 是纯负收益**：只多出 2-3 个要运维的服务（连接池、网络分区、备份），换不来任何好处——单进程内存状态（Bus、Registry、Gate）配合 goroutine 完全够用，即使同时并发跑多个任务也一样，只要都在同一个进程里。

**升级到 team profile 的判断标准**（满足任意一条才升级，而不是看"个人/多人"这个标签本身）：

1. 要跑多个进程/多台机器分担负载或做高可用——单进程内存状态不够用。
2. 多个人共享同一套部署，会产生真正的并发写冲突（比如两人同时触发同一工作区的任务）。
3. 数据量或保留期超出 SQLite 合理范围（长期保留几十万条 job 历史并做复杂查询）。

这跟 dsh 的 profile 思路（web/headless/sdk/acp 共用同一插件树，按场景裁剪）一致，也是第 3 节"Slot 可替换"在部署规模维度上的直接应用。

### 12.1.1 身份与权限同样按 profile 分层

第 12.1 节里"多租户/多用户权限：只有一个管理员密码"这条差距，严格说只在 **team profile** 下才成立——个人用场景下，用户表、角色、OAuth、细粒度授权都是纯负担：只有一个人用，没有"别人"需要被区分权限，所有 job 本来就归自己，所有审批请求本来就该自己批。额外做这些只会增加攻击面和维护成本（登录页、会话管理、权限中间件），换不来任何好处。

和 12.3.1 节的存储/协调分层是同一套思路，只是维度换成身份与权限：

```yaml
# profile: personal（默认）—— 单用户
auth:           none          # 不需要登录，启动进程本身就是信任边界
identity:       implicit       # 只有一个隐式用户，所有 job 都归它
approval_scope: self            # Approver 直接问本机这个人，不区分角色

# profile: team / multi-instance —— 多用户
auth:           oauth / password   # 需要登录
identity:       user_table          # 用户表 + 角色（管理员/审批人/普通用户）
approval_scope: rbac                 # 按角色决定谁能批准什么级别的操作
```

**升级到 team profile 的判断标准**（满足任意一条才升级）：

1. 这套部署真的要给不同的人用，而不是一个人在不同设备上用。
2. 不同人之间需要互相看不到对方的 job/数据。
3. 高危操作的审批权需要和使用权分开（比如允许同事触发任务，但只有自己能批准危险操作）。

个人用即使从多台设备访问同一个部署，也不等于"多用户"——那只是同一个身份的多个接入点，`auth: none` 配合网络层访问控制（只在本机监听，或挂在 VPN 后面）就够了，不需要用户表和角色。

**落地**：`auth`/`identity`/`approval_scope` 本身也是 Slot，`perm.Gate`（第 3.4 节）在 personal profile 下退化成"永远是同一个隐式身份，批准请求直接问本机唯一用户"，在 team profile 下才真正启用角色判断。这样第 3 节"内核不出现任何具体模型、工具或存储名字"的原则，延伸到身份与权限维度也成立。

### 12.4 人机协作的精细度

| 差什么 | 现状 | 差距 |
|---|---|---|
| 分级信任 | Approval 是二元的（Allow/Confirm/Deny） | 需要"渐进授权"：同类高危操作批准几次后可申请自动过，但仍可撤销 |
| 可解释性 | 能看到步骤和工具调用 | 缺结构化解释（为什么选这个模型、为什么认为该重试），出问题时难定责 |
| agent 主动求助 | 有 `ask_user` 工具，但要不要用全靠模型自己判断 | 缺策略层面的"不确定度阈值"，而不是模型硬着头皮往下走 |

### 12.5 生态完整性

- **工具/插件市场**：发现、安装、更新第三方插件，而不是只能手写代码接入
- **多模型/多协议**：现在偏 OpenAI 兼容格式，原生 Anthropic（thinking、prompt caching）、本地模型还没接
- **新兴标准跟进**：MCP 已有，Browser Use / Computer Use 这类标准还没跟上
- **多语言 SDK**：目前只有 Go 内部用，缺外部开发者的 SDK/CLI 脚手架

### 12.6 优先级建议

现在最该补的三件事：

1. **工作区快照/回滚 + 不可逆操作标记**——没有这个，"自愈"和 replan 都可能在不知情的情况下重复造成真实世界的副作用（重复下单、重复发邮件），这是安全底线问题。
2. **结构化的不可信内容隔离**——现在只是口头约定"外部内容当数据"，接入更多外部工具（Browser Use/MCP）后，提示词注入风险会显著上升。
3. **接入 OpenTelemetry + CI 回归**——没有这个，前面所有改动（Hook、插件化、自愈）都没法验证有没有引入新问题，会越改越不敢动。

---

## 13. 同类项目对比

调研了两个方向相近的开源项目，和 Loom 的设计做一次对照。

### 13.1 概览

- **DeepSeek Harness (dsh)**：DeepSeek 官方开源，TypeScript/Node。底层是 Cordis 框架，核心理念"万物皆插件"——模型适配器、工具注册表、会话日志、Agent Loop 本身都是插件，没有需要打补丁的特权内核。
- **OpenHarness (oh / ohmo)**：Python 实现，提供工具调用、Skills、记忆、多 Agent 协调等基础设施；`ohmo` 是跑在它上面的"个人 Agent"产品，接 Feishu/Slack/Telegram/Discord，能长时间在后台写代码、跑测试、开 PR。

### 13.2 对比表

| 维度 | DeepSeek Harness | OpenHarness (oh/ohmo) | Loom 设计 |
|---|---|---|---|
| 核心理念 | 万物皆插件，无特权内核 | 小而可审查的 harness + 个人 Agent 产品 | 微内核 + 插槽，部分模块已有雏形（agentflow） |
| 语言 | TypeScript/Node | Python | Go |
| 插件机制 | "服务+类型化事件+可逆副作用"统一模型，一切挂在共享上下文 ctx 上 | 兼容 Claude Code 插件格式（commands/hooks/agents），Skills 用 .md 懒加载 | 清单 + 三级隔离（内置/MCP-gRPC/WASM），还在规划阶段 |
| 扩展点粒度 | 很细：每种能力是独立的"seam"（服务定义+实现+消费者三件套） | 10 个子系统（engine/tools/skills/plugins/permissions/hooks/commands/mcp/memory/tasks/coordinator） | 规划的 Slot 列表思路接近 dsh 的 seam，尚未实现 |
| Loop 生命周期 | turn/step 两层模型，阶段都是具名事件，支持瀑布式监听器（必须调用 next() 才能继续） | 流式请求→工具调用→结果回填→循环，配 PreToolUse/PostToolUse 钩子 | 规划的 Hook 总线与 dsh 几乎同构，细粒度不如 dsh |
| 会话与上下文 | **会话日志是唯一事实源**：模型请求/响应、工具调用/结果按事件追加，Fork/续读/回放从日志派生 | MEMORY.md 持久记忆 + Auto-Compact 自动压缩 | 已实现 SQLite SessionEvent 日志与 DAG resume 历史重放；FactStore 仍是任务内黑板，跨 job 的 RAW-RAG 长期记忆尚未实现 |
| 中途插话/中断 | 有 Inbox 概念，注入的上下文等待一条唤醒消息才生效 | 支持 Session Resume，中途插话设计不如 dsh 明确 | 已设计 Inbox + Steer/Interrupt，思路与 dsh 吻合 |
| 多 Agent | Subagent 是可插拔 Provider，可以从"新建子 Agent"到"委托给另一产品"之间自由替换 | 内置 Agent/SendMessage/TeamCreate 等工具，支持团队协作和后台任务 | spawn_agent 工具 + DAG 节点插入思路类似，缺 dsh 那种"接口统一、实现可差异巨大"的强调 |
| 权限与安全 | 能力和策略挂在 seam 上，sandbox 是可替换 backend | 多级权限模式（Default/Auto/**Plan Mode**）+ 路径级规则 + 命令黑名单 | 插件清单声明权限 + 内核网关执行，缺 Plan Mode 这种"全阻断只读"模式 |
| 工具生态 | 不强调工具数量，重点是架构一致性 | 43+ 内置工具，兼容 anthropics/skills 和 claude-code 插件格式 | 规划了场景包（pack），尚未考虑兼容外部 Skills/插件格式 |
| 自愈/回滚 | 未见专门机制，"可逆副作用"一词暗示系统层面有考虑 | 未见专门设计 | 第 11 节系统化讨论了这个问题，三者中唯一 |
| 产品形态 | 一套框架支持 Web/Headless/SDK/ACP/Desktop 多种 profile，同一插件树按场景裁剪 | CLI (`oh`) + 个人 Agent 产品 (`ohmo`，带 IM 网关) | 目前只设计了 CLI/Web 两种前端插件 |
| 成熟度 | 架构最系统化、文档最完整（有专门的扩展点索引表） | 产品化程度最高（装好就能跑，带 IM 网关、安装脚本） | 设计阶段，代码基础是 [agentflow](kg://entity:02f1833e5435)（已有 MCP、模型路由、预算、沙箱） |

### 13.3 对 Loom 设计的四点吸收

1. **会话日志作为唯一事实源**。dsh 规定任何模型可见的内容必须先变成一条日志事件才存在，Fork、续读、回放全部从日志派生。Loom 已落地 `SessionEvent` 只追加日志：SQLite `session_events` 保存用户输入、完整模型请求/响应、工具调用/结果和步数边界；DAG resume 会重放未完成步骤的内部历史。当前还没有跨 job 的长期记忆检索。
   - 后续落地：按 [RAW-RAG 记忆设计](MEMORY_RAW_RAG.md) 保留原始记录作为事实源，检索索引和摘要均为可重建投影；`FactStore` 继续作为任务内共享黑板，不强行改造成长期记忆。

2. **Seam 三件套**：接口定义者（Service Definition）、实现者（Provider）、使用者（Consumer）三个角色分开，而不只是"注册一个实现"。
   - 落地：第 3.2 节的 Slot 表每一项补上"由谁定义接口"（内核）、"谁可以实现"（插件）、"谁消费"（Loop/其他插件），避免接口被某个插件悄悄绑死。

3. **Plan Mode（全阻断只读）**：会话级的只读开关，比 Allow/Confirm/Deny 三档策略更直接——整个会话期间禁止任何写入或执行类工具，只能读和规划。
   - 落地：加进第 3.4 节权限执行逻辑，作为 `perm.Gate` 的一个会话级开关，优先级高于插件清单里的单项策略。

4. **生态兼容**：若 Loom 的 Skills/插件格式能兼容 `anthropics/skills` 这类事实标准，能直接复用现有生态，省掉大量搭建成本。
   - 落地：第 8 节内容层的 Skills 格式对齐 `anthropics/skills` 的 frontmatter 约定，插件清单格式考虑提供从 Claude Code 插件格式到 `plugin.yaml` 的转换层。


> 新名字：**Loom（织机）**，把模型、工具、Agent、插件“织”成一个任务。模块路径 `github.com/thkx/loom`，CLI `loom`。
> 备选名：Weft、Shuttle、Conductor。

---

## 0. 现状评估（基于源码）

agentflow 的基础比预想的好，已经有不少插件化的雏形：

| 能力 | 现状 | 所在位置 |
|---|---|---|
| 领域包接口 | ✅ `domain.Pack`，核心不认识具体领域，`init()` 注册 | `internal/domain` |
| 权限合并 | ✅ 工具所属包先判定，其他包只能收紧、不能放宽 | `domain/set.go` |
| MCP 客户端 | ✅ 完整实现（transport、sampling、elicit、热更新） | `internal/mcp`、`packs/mcptools` |
| 模型层 | ✅ Router + KeyPool + LinUCB bandit + 预算 + 离线评估 | `internal/llm` |
| 编排 | ✅ Planner 生成 DAG、replan、resume、步骤指纹缓存 | `internal/orchestrator` |
| 审查循环 | ✅ generate → review → refine | `internal/refine` |
| 人工介入 | ✅ 取消、暂停（Gate/Checkpoint）、审批、规则、提问 | `internal/control` |
| 沙箱 | ✅ Docker / bwrap / Seatbelt | `internal/tools/exec_*` |
| 共享状态 | ✅ FactStore（带版本号的黑板） | `domain.Env.Facts` |
| 评测 | ✅ 任务集 + LLM 打分 | `internal/eval`、`eval/tasks` |

**主要问题**：

1. **包是编译期静态注册的**：新增一个包要改 `packs/all` 重新编译，没有清单、版本和动态加载。
2. **`Pack` 接口是一个大接口**：工具、策略、步骤类型、agent、提示、初始化都在一个接口里。
3. **扩展点分散**：Provider 在 `Router.Apply` 里写死，Executor 在 `buildExecutor` 里写死，各自登记方式不同。
4. **没有 Hook**：预算、Trace、审批都直接写在 `agent.RunWith` 里。
5. **缺少的能力**：会话中途 Steer、动态派发子 Agent、意图分档、Browser/Computer Use、Skills、只支持 OpenAI 兼容接口。

**结论**：不用推倒重写，做一次**微内核化重构**。大部分模块原样迁进插件。

---

## 1. 总体架构

```
┌──────────────────────── Frontends（插件）────────────────────────┐
│  CLI  │  Web 看板  │  HTTP/SSE API  │  （以后：IDE、桌面端）        │
└──────────────────────────────┬───────────────────────────────────┘
                               │ Session API（Submit / Steer / Interrupt）
┌────────────────────────── Loom Kernel ──────────────────────────┐
│  Plugin Host   Registry（Slots）   Hook Bus   Permission Gate    │
│  Session/Loop（最小 ReAct）        Event Bus   Config/Secrets     │
└──────────────────────────────┬───────────────────────────────────┘
                               │ 只通过 Slot 接口调用
┌──────────────────────── 插件（全部可替换）───────────────────────┐
│ 能力层: model.openai / model.anthropic / keypool / router.linucb │
│         exec.docker / exec.bwrap / exec.seatbelt / store.sqlite  │
│ 编排层: intent.tiered / planner.dag / refine / spawn_agent        │
│ 环境层: env.browser(chromedp) / env.desktop(VNC) / mcp.bridge    │
│ 场景包: pack.dev / pack.research / pack.travel / pack.general    │
│ 内容层: skills/*.md  agents/*.yaml  templates/*.yaml              │
└──────────────────────────────────────────────────────────────────┘
```

**内核规则**：`kernel/` 不 import 任何 `plugins/`，也不出现具体模型、工具或存储的名字。

---

## 2. 目录结构

```
loom/
├── cmd/loom/main.go              # 只 import kernel + plugins/builtin
├── kernel/
│   ├── plugin/      host.go manifest.go lifecycle.go   # 加载、依赖、版本
│   ├── slot/        slots.go registry.go               # 扩展点注册表
│   ├── hook/        bus.go events.go                   # 生命周期 Hook
│   ├── session/     session.go loop.go inbox.go        # Loop + Steer/Interrupt
│   ├── perm/        gate.go                            # 权限网关（从 domain.Set.Policy 迁来）
│   ├── event/       bus.go                             # 原 internal/events
│   └── api/         types.go                           # 对插件稳定的公共类型（v1）
├── sdk/                          # 插件作者用：PluginContext、helper、测试桩
├── plugins/
│   ├── builtin/all.go
│   ├── model/{openai,anthropic,ollama}/
│   ├── llm/{router,keypool,linucb,budget,ope}/         # 原 internal/llm 拆分
│   ├── exec/{docker,bwrap,seatbelt}/                   # 原 internal/tools/exec_*
│   ├── store/sqlite/                                   # 原 internal/store
│   ├── orchestrate/{intent,planner,replan,refine,spawn}/
│   ├── env/{browser,desktop}/
│   ├── mcp/                                            # 原 internal/mcp
│   ├── pack/{dev,research,travel,general,files}/       # 原 internal/packs
│   └── frontend/{cli,web}/                             # 原 internal/server + app
├── extensions/                   # 用户放的声明式扩展（skills/agents/templates/外部插件）
└── eval/
```

### 原模块到新位置的映射

| agentflow | Loom | 改动量 |
|---|---|---|
| `internal/domain` | `kernel/slot` + `kernel/perm` + `sdk` | 中：大接口拆成小接口 |
| `internal/llm` | `plugins/llm/*` + `plugins/model/openai` | 小：搬迁并实现 Slot |
| `internal/orchestrator` | `plugins/orchestrate/planner,replan` | 中：通过 Hook 和 Slot 调用 |
| `internal/agent` | `kernel/session/loop.go` | 中：加 Inbox 和 Hook |
| `internal/refine` | `plugins/orchestrate/refine`（注册为 StepKind） | 小 |
| `internal/control` | `kernel/session`（Checkpoint/Gate）+ `plugins/approval` | 小 |
| `internal/tools/exec_*` | `plugins/exec/*` | 小 |
| `internal/mcp` | `plugins/mcp`（同时作为外部插件协议） | 小 |
| `internal/packs/*` | `plugins/pack/*` + YAML 清单 | 中 |
| `internal/server` + `app` | `plugins/frontend/*` | 中 |
| `internal/store` | `plugins/store/sqlite`（实现 Store Slot） | 小 |

---

## 3. 内核设计

### 3.1 插件接口

```go
// kernel/api/plugin.go —— 对插件稳定的 v1 API
type Plugin interface {
    Manifest() Manifest
    Setup(ctx PluginContext) error   // 注册能力
    Teardown() error
}

type PluginContext interface {
    Provide(slot SlotName, name string, impl any) error  // 注册某个插槽的实现
    Hook(ev HookEvent, fn HookFunc, opt ...HookOpt)      // 订阅生命周期
    Get(slot SlotName, name string) (any, bool)          // 取其他插件提供的能力
    Config() Config                                       // 插件自己的配置段
    Secrets() SecretReader                                // 只能读清单里声明过的 secret
    Events() EventPublisher
    Logger() *slog.Logger
}
```

### 3.2 插槽（Slot）：把原来散落的扩展点统一起来

| Slot | 接口 | 原实现 |
|---|---|---|
| `model.provider` | `Chat` / `ChatStream`（复用 `llm.Provider`） | openai.go |
| `model.router` | `Do(ctx, RouteReq) (*Response, error)` | router.go + linucb |
| `model.keypool` | `Acquire` / `Report` / `Status` | keypool.go |
| `tool` | `Tool{Name, Schema, Fn, Meta}` | builtin.go、mcptools |
| `policy` | `Decide(call) (Action, reason)`，只能收紧 | `Pack.Policy` |
| `executor` | `tools.Executor` | exec_* |
| `store.*` | Jobs / Steps / Facts / History / Approvals | internal/store |
| `step_kind` | `domain.StepKind`（原样保留） | code_review、refine |
| `planner` | `Plan(ctx, task, Catalog) (DAG, error)` | orchestrator.plan |
| `intent` | `Classify(ctx, input) (Tier, Packs)` | 新增 |
| `environment` | `Observe` / `Act` / `Close` | 新增（browser/desktop） |
| `agent_def` | `settings.AgentDef` | `Pack.DefaultAgents` |
| `frontend` | `Serve(ctx, SessionAPI)` | server、CLI |

**`Pack` 大接口的去向**：拆成上面的小 Slot。一个场景包只是“同时注册了若干 Slot 的插件”，再加一份 YAML 清单。`Pack.PlannerHints` 改成清单里的 `planner_hints` 字段，`WorkspaceInit` 改成订阅 `workspace.created` Hook。

### 3.3 Hook 生命周期

```
session.start → intent.classified → plan.created → step.start
  → prompt.build → model.before → model.after
  → tool.before → tool.after → step.end → plan.replan
  → session.end            （另外有 error、steer.received）
```

```go
type HookFunc func(ctx context.Context, e *HookCtx) error
// e.Mutate(...)  可以修改 prompt、参数、结果
// e.Block(reason) 短路（只有 tool.before 和 model.before 允许）
// opt: Priority(n)、Before("plugin-x")、After("plugin-y")、Async()、Timeout(d)
```

现在写死在 `agent.RunWith` 里的逻辑迁到 Hook 插件：

| 现在的位置 | 迁成 |
|---|---|
| `llm.WithBudget` | `budget` 插件：`model.before` 检查，`model.after` 记账 |
| `llm.WithTrace` / `Emit` | `trace` 插件：所有事件都写入 OTel 或事件总线 |
| Policy + Approver | `perm.Gate`（内核）+ `approval` 插件（`tool.before`） |
| `control.Checkpoint` | 留在内核 Loop 里（安全相关，不能被插件跳过） |
| 步数上限后的总结 | Loop 内置，提示词由 `prompt.build` Hook 覆盖 |

### 3.4 插件清单与三级隔离

```yaml
# plugins/pack/dev/plugin.yaml
name: pack.dev
version: 1.0.0
api: ">=1.0 <2.0"
kind: inprocess            # inprocess | process(gRPC/MCP) | wasm
requires: [exec.*, store.facts]
provides:
  tools: [read_file, write_file, run, git_*]
  step_kinds: [code_review]
  agents: [coder, analyst]
permissions:
  fs: workspace:rw
  exec: true
  network: []
match:                     # 给意图路由用
  keywords: [代码, bug, 重构, 测试, repo]
  examples: ["给这个项目补单测", "修复登录接口 500"]
planner_hints: |
  修改代码用 coder + code_review；只做分析用 analyst（不运行项目）。
lazy: true
```

| 级别 | 实现 | 用途 |
|---|---|---|
| inprocess | Go `init()` 注册，编译进二进制 | 官方内置插件 |
| process | **MCP**（已有）+ hashicorp/go-plugin（gRPC） | 任意语言写的插件、需要崩溃隔离的插件 |
| wasm | wazero + Extism | 第三方插件市场，按能力授权 |

**权限执行**：插件声明的 `permissions` 由 `perm.Gate` 落到 Executor 参数上，比如 bwrap 挂载点、网络开关、Seatbelt 规则。超出声明范围的调用直接 Deny。这样“analyst 也能跑 `npm start`”这类问题会从结构上消失。

---

## 4. 会话层：Steer 与中断

在现有的 `control.Checkpoint`、`Gate` 基础上加一个 Inbox：

```go
type Session struct {
    ID     string
    Inbox  chan Input        // 中途插入的消息
    cancel context.CancelCauseFunc
    gate   *Gate             // 复用原有的暂停闸门
}

type Input struct {
    Mode InputMode           // Queue | Steer | Interrupt
    Text string
    Target string            // 可选：只发给某个步骤或子 agent
}
```

Loop 每一步开始时：
1. 调用 `Checkpoint`（处理取消和暂停，原有逻辑）。
2. 非阻塞地读一次 Inbox：
   - `Steer`：追加 user 消息，触发 `steer.received`。
   - `Interrupt`：用 `cancel(ErrInterrupted)` 取消当前模型调用和工具进程（Executor 已有进程组 kill）。给未完成的 tool_call 补上 `"cancelled by user"` 结果，再追加用户消息，然后继续。
   - `Queue`：放到本轮结束后执行。
3. **影响范围分析**：Steer 发到编排层时，交给 `replan` 插件判断哪些 DAG 节点受影响，比如预算变了只重跑 draft 和 check。重跑后用现有的**步骤指纹缓存**跳过没变的节点。

API：`POST /sessions/{id}/input {mode, text, target}`，看板上加一个输入框。

---

## 5. 编排层：分档 + 双轨 + 动态派发

### 5.1 意图分档（新增 `intent` 插件）

```
Tier0 直答       → fast 模型，不带工具
Tier1 单 Agent    → 命中场景包的默认 agent + 它的工具
Tier2 模板 DAG    → 场景包 templates/*.yaml
Tier3 动态规划    → 现有的 Planner + replan
```

- 分类方法：规则（清单里的 `match.keywords`）→ 嵌入相似度（`match.examples`）→ fast 模型兜底。可以直接复用现有 `llm/classifier.go` 的框架。
- **执行中升级**：Tier1 的 agent 可以调用 `escalate(reason)` 工具升级到 Tier3，已有的上下文会交给 Planner。
- 分档结果写进 `llm.Features`，LinUCB 就能按档位学习选哪个模型。

### 5.2 双轨执行引擎

模板和动态规划都生成同一个 `DAG` 结构，统一交给现有的 `runSteps` 执行（包括 validateDAG、缓存、resume、replan）：

```yaml
# plugins/pack/travel/templates/trip_plan.yaml
name: trip_plan
inputs: [city, days, budget]
steps:
  - id: gather
    agent: researcher
    fanout: [景点, 交通, 住宿, 美食]   # 展开成 4 个并行节点
  - id: draft
    agent: planner
    needs: [gather]
  - id: check
    kind: refine                       # 复用 refine 循环
    needs: [draft]
    params: { verifier: travel_check, max_rounds: 2 }
```

### 5.3 动态派发子 Agent（新增 `spawn` 插件）

```go
// 作为工具暴露给有 spawn 权限的 agent
spawn_agent{objective, agent?, tools?, context: "isolated|fork", budget_usd?, wait: bool}
// 返回 {id, status, summary, artifacts[]}
```

- 底层复用 orchestrator：在当前 job 的 DAG 里**动态插入一个节点**，这样缓存、看板、resume 都能直接用。
- 护栏：`max_depth`（默认 2）、`max_parallel`、子预算从父预算里扣（已有的 `NewBudget(parent)` 嵌套机制）。

### 5.4 上下文共享

| 级别 | 实现 |
|---|---|
| 隔离（默认） | 子 agent 只拿到 objective |
| Fork | 复制父 Session 的 History，可以截断或摘要 |
| 共享工作区 | 已有的 `workspace`，子 agent 共用 job 目录 |
| 黑板 | 已有的 `FactStore`（带版本号，用乐观锁） |
| 结果回传 | 统一的 `{summary, artifacts, status}`，外部内容打上 `untrusted` 标记 |

---

## 6. 模型层

`internal/llm` 已经是全项目最成熟的模块，只需要搬进插件，再补三项：

1. **多协议 Provider**：新增 `model.anthropic`（原生 tool_use、thinking、prompt caching）和 `model.ollama`。内部消息格式要扩展：

   ```go
   type Message struct {
       Role    string
       Parts   []Part      // text | image | tool_call | tool_result | thinking
       ...
   }
   ```

   由各 Provider 负责和自家协议互转。切换模型时，`thinking` 这类专有 Part 由 Router 按目标模型的能力剔除。
2. **能力匹配**：`ModelSpec` 加上 `Caps{Vision, ComputerUse, LongContext, Tools}`，Router 先按工具和环境要求的能力过滤，再交给 bandit 选。
3. **KeyPool 细化**：在 `RetryableError` 里区分 `RateLimited` / `QuotaExhausted` / `AuthFailed`，分别对应冷却、耗尽、禁用三种状态。加按会话的粘性路由（保住 prompt cache）。多实例部署时状态放进 Redis（实现 `keypool` Slot 即可替换）。

---

## 7. 环境层：Browser Use / Computer Use

```go
type Environment interface {
    Observe(ctx context.Context, mode ObsMode) (Observation, error) // AXTree | DOM | Screenshot
    Act(ctx context.Context, a Action) (Result, error)
    Handoff(ctx context.Context, reason string) error               // 交给人工（登录、验证码）
    Close() error
}
```

| 插件 | 实现 | 暴露的工具 |
|---|---|---|
| `env.browser` | chromedp（或 rod），profile 持久化 | `browse_open/click/type/extract/screenshot` |
| `env.desktop` | Docker（Xvfb + xdotool + noVNC） | 各模型原生的 computer use 协议，由 Provider 转换 |
| `mcp.bridge` | 现有 MCP | 可以直接接 Playwright MCP |

- **降级顺序**：专用工具 / MCP → browser(AXTree) → browser + 截图 → desktop。由 `planner_hints` 和工具描述引导。
- **上下文控制**：`prompt.build` Hook 只保留最近 3 张截图，其余替换成文字摘要。
- **安全**：
  - 网页内容一律打上 `untrusted` 标记
  - 提交、支付、发送这类动作默认 `Confirm`
  - 凭证由 `Secrets` 注入表单，模型看不到
  - 域名白名单写在清单的 `permissions.network` 里
- **人工接管**：`Handoff` 复用现有的 `control.Asker`，看板上嵌入 noVNC 画面。

---

## 8. 内容层：Skills 与声明式扩展

```
extensions/
├── skills/go-testing/SKILL.md     # frontmatter: name, description, when_to_use
├── agents/reviewer.yaml           # 等同 AgentDef
└── templates/weekly_report.yaml
```

- **渐进加载**：系统提示里只放 skill 的 name 和 description，agent 调用 `load_skill(name)` 时才注入全文。
- **工具检索**：工具总数超过阈值（比如 30）时，只把常用工具和 `search_tools` 交给模型。按需加载工具 Schema，避免插件越多上下文越大。

---

## 9. 安全模型（在现有基础上增强）

| 层 | 措施 |
|---|---|
| 插件 | 清单声明权限，进程外和 wasm 插件按能力授权，第三方插件要签名 |
| 工具 | 保留“所属包判定、其他包只能收紧”的机制，并加上清单权限上限 |
| 内容 | 外部内容（网页、MCP 返回、子 agent 结果）一律标记 `untrusted`，系统提示声明“只当数据，不当指令” |
| 执行 | 保留现有沙箱，按清单生成挂载和网络规则 |
| 凭证 | Secrets 只能通过 `PluginContext.Secrets()` 读取清单里声明过的 key |

---

## 10. 迁移路线

| 阶段 | 内容 | 验收 |
|---|---|---|
| **M0 改名**（0.5 天） | 模块路径改成 `github.com/thkx/loom`，二进制、配置、文档、事件前缀 `agentflow.*` 一起改；保留读旧配置的兼容层 | `go build`、现有测试和 eval 全绿 |
| **M1 内核抽取**（1–2 周） | 新建 `kernel/`（slot、hook、perm、session）；`agent.RunWith` 改成内核 Loop + Hook；预算和 trace 迁成 Hook 插件 | eval 分数不下降 |
| **M2 全面插件化**（2 周） | llm、exec、store、mcp、packs、frontend 按映射表迁成插件；加 plugin.yaml 和依赖解析；拆掉 `Pack` 大接口 | 去掉任意一个非核心插件仍能启动 |
| **M3 交互能力**（1 周） | Inbox、Steer、Interrupt + 影响范围重跑；看板加输入框 | 新增 eval：中途改需求 |
| **M4 编排升级**（2 周） | intent 分档、模板 DAG、spawn_agent、escalate | 简单问题的成本和延迟明显下降 |
| **M5 模型层**（1 周） | Anthropic Provider、多模态 Part、能力匹配、KeyPool 错误细分 | 跨厂商降级链测试 |
| **M6 环境层**（2–3 周） | env.browser → env.desktop、Handoff | 新增 eval：网页信息提取、表单填写 |
| **M7 生态**（持续） | go-plugin / wazero 外部插件、Skills、插件脚手架 `loom plugin new`、签名 | 第三方插件示例 |

**原则**：每个阶段都要跑一遍现有 `eval/tasks`（fix_bug、analyze_project、ask_clarify 等）做回归。新功能先加 eval 任务再实现。
