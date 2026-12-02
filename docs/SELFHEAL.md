# selfheal 异常检测规则引擎：设计

> 这是**设计文档**，不是实现记录。遵循项目约定（`PLAN.md`"先设计说明再动手"）：先盘点现状、
> 核实设计文档第 11 节设想的机制有没有真的具备运行所需的数据和装配，再决定怎么落地。

## 0. 先盘点现状：这次的落差和前几次是同一类问题，但更深

设计文档第 11.3 节的落地方案是"新增 `selfheal` 插件，订阅 Hook"——`step.after` 跑检测规则、
`anomaly.detected` 触发分级纠正、`tool.before` 查 `irreversible` 标记强制 Confirm。核实后
发现这个方案建立在三个假设上，全部不成立：

| 设计文档的假设 | 实际情况 |
|---|---|
| Hook 总线已经在用，挂一个新订阅者就能跑起来 | `kernel/hook.Bus` 的 `Emit` 实现是完整、正确的（忠实按优先级调用、`*Before` 事件支持 `Block()` 短路），但**全代码库零订阅者**（已用 `ripgrep` 核实，`docs/SEAMS.md` 第3.1节也记录过这一点）。selfheal 会是这条总线的第一个真正消费者，不是"挂上去就行"，是要第一次真正验证这条通路能不能用。 |
| `step.after`/`tool.after` 的 Hook payload 带着检测规则需要的数据 | 核实了 `kernel/session/loop.go` 里每个 `emitHook` 调用的 `Data` 字段：`step.after` 只有 `{"step": step}`；`tool.after` 只有 `{"tool": name, "ok": bool}`（没有错误信息、没有返回内容、没有耗时）；`tool.before` 只有 `{"tool": name, "args": args}`。设计文档想要的检测信号——"同一工具+相似参数连续失败 N 次""单步耗时/token 消耗突增"——**这些数据根本不在任何 Hook payload 里**，挂一个 `step.after` 订阅者看不到这些规则需要看的东西。 |
| 工具能声明 `irreversible: true`，`tool.before` 查这个标记就能强制 Confirm | `api.Tool.Irreversible` 字段确实存在，但**全代码库没有一个工具把它声明成 `true`**（唯一提到它的地方——`run_command`——显式写的是 `false`，注释里说"真正不可逆的操作应该是独立的、单独标 irreversible 的工具"，但那个独立工具从来没有被写出来）。`tool.before` 目前也没有任何逻辑读取这个字段。 |

**结论**：和会话日志那次的落差类似（"History"这个前提是假的），但这次更深一层——不仅
"selfheal 插件"不存在，连它要挂的那条总线的*使用方式*也从未被验证过，连它要读的工具元数据
也从未被任何工具填过。这次设计要先解决"Hook 总线能不能真的用来做这件事"，再谈规则本身。

## 1. 数据从哪来：Hook 总线负责触发，不负责携带数据

核实 Hook payload 和会话事件日志（`docs/SESSION_LOG.md`）之后发现一个更合适的分工：

- **`kernel/eventlog.SessionEvent`（已经存在、已经落地）携带的数据远比 Hook payload 丰富**：
  `model_call` 事件的 `Payload` 是完整的 `api.Request`/`api.Response`（包含 `Usage` 的
  token 计数），`tool_call` 事件带着 `name`/`args`/`result`/`action`，每条事件有精确的
  `Time` 字段可以算耗时。这些正是设计文档想要的检测信号的原始材料。
- **Hook 总线知道"现在是检测的好时机"，但不该被改造成携带这些数据**：把 `step.after` 的
  `Data` 塞满这些信息（为了让订阅者看到）是一种做法，但会让 `HookCtx.Data` 这个
  `map[string]any` 字段变成什么都往里塞的垃圾桶，污染这条总线给其他潜在订阅者（比如
  "发到事件总线做前端展示"这类设计文档提过的其他用途）的通用性。

**结论**：selfheal 规则引擎订阅 `step.after` Hook 作为"该检查一下了"的触发信号，但规则
真正要分析的数据从 `eventlog.Logger.LoadEvents`（或者更精确地，增量读最近几条，见第3节）
读，不是从 `HookCtx.Data` 读。这是对设计文档原方案的一处修正：**Hook 负责时机，事件日志
负责数据，两者不是一回事**。

## 2. 检测规则：只做日志里已经有数据支撑的，不做需要新采集点的

逐条核对设计文档 11.2 节表格里的四种信号，看现有数据能不能真的支撑：

| 信号 | 设计文档的检测方式 | 现有数据够不够 | 这次设计的结论 |
|---|---|---|---|
| 重复犯错 | 同一工具+相似参数连续失败 N 次 | ✅ 够——`tool_call` 事件的 `name`/`args`/`action` 字段就是这个规则需要的全部数据，`action != "allow"` 或 `result` 为空表示这次调用没有成功执行 | **做**：`ConsecutiveToolFailure` 规则 |
| 资源异常 | 单步耗时、token 消耗突增 | ✅ 够——`model_call` 事件的 `Time` 字段能算耗时，`Response.Usage` 能算 token；需要一个"正常范围"的基线，但基线可以是"和同一会话前几次调用的简单滑动平均比"，不需要额外采集点 | **做**：`TokenSpike`/`SlowStep` 规则 |
| 偏离目标 | 每隔几步让 verifier 看一眼"当前动作是否还服务于原始任务" | ❌ 不够——这个检测方式本身要再调一次模型（verifier），不是"读现有数据就能判断"，是一个新的、有真实成本（延迟+费用）的动作。设计文档原话也承认这是"让 verifier 看一眼"，不是免费的规则匹配 | **这次不做**：标成需要决策的待办，见第4节 |
| 状态不一致 | 用工作区 git diff / 测试结果校验，不只信模型自己的总结 | ❌ 不够——`code` 包的 `write_file`/`run_command` 没有接入任何 git 操作（`plugins/exec/*` 的沙箱执行器也没有 git 相关的快照机制，见下一节），现在没有"工作区快照"这个概念可以拿来对比 | **这次不做**：依赖第3节讨论的快照能力，那部分本身也还没有，不能先做依赖一个不存在能力的规则 |

**这次设计范围收窄到两类纯粹基于日志数据的规则**（`ConsecutiveToolFailure`/
`TokenSpike`/`SlowStep`），这是和设计文档原方案不同的一处收窄：原方案四种信号一起提，
这次先做两种真正有数据支撑的，另外两种明确标成"需要先有其他能力才能做"，不是忘了，是
按"先做能独立验证的部分"的项目原则排出来的优先级。

## 3. 回滚能力：现状更糟，不只是"还没做"

设计文档第 11.2 节 Level 3（回滚到上一个检查点）依赖"工作区快照"：

> 每个步骤开始前打一个 git commit（或 overlay 文件系统快照），失败能 `git reset` 回去

核实 `plugins/exec/local`/`plugins/exec/docker`/`plugins/exec/bwrap`/`plugins/exec/seatbelt`
四个执行器实现，**没有一个有任何形式的快照/恢复机制**——`local.Executor.Run` 就是直接在
指定目录跑命令，不做任何 git 操作；Docker/bwrap/Seatbelt 三个沙箱执行器做的是"限制这次
执行能碰到什么"（挂载、网络、权限），不是"记录执行前的状态方便回滚"，两者是完全不同的
能力维度，不能指望沙箱隔离顺带提供快照能力。

**这次设计明确排除 Level 3（回滚）**：它依赖一个目前完全不存在、且涉及"要不要默认对
用户的工作目录做 git 操作"这类有产品决策含义的新能力（如果用户的目录本来就是一个 git
仓库，自动打 commit 合不合适？如果不是呢？），不应该被当成 selfheal 规则引擎这次设计的
一部分顺带做掉。

## 4. 这次设计做什么、不做什么

**做**：

1. `kernel/api` 新增 `AnomalyKind`/`AnomalySignal`（检测结果的数据形状）。
2. `plugins/selfheal` 新插件：
   - 规则接口 `Rule interface { Check(ctx, events []api.SessionEvent) (*AnomalySignal, error) }`，
     规则本身只读事件日志，不碰 Hook。
   - `ConsecutiveToolFailure`（同工具连续失败 N 次，N 可配置）。
   - `TokenSpike`/`SlowStep`（和会话内此前几次调用的滑动平均比，超过阈值倍数触发）。
   - 一个 `step.after` Hook 订阅者：收到触发信号后，调 `eventlog.Logger.LoadEvents` 读
     这个会话目前的全部事件，跑完所有规则，命中就 `Hooks.Emit` 一次 `anomaly.detected`
     （这是 selfheal 内部自己触发自己订阅的另一个事件，不是外部谁在等这个事件——目前
     没有其他订阅者在等 `anomaly.detected`，这次设计里 selfheal 包自己订阅自己发的事件，
     只是为了让"检测"和"决策"两段逻辑解耦成两个独立的 Hook 处理函数，不是为了对外广播）。
3. 决策层目前只做 **Level 0（记录）和 Level 1（原 agent 重试，带上失败原因）**——
   `anomaly.detected` 的处理函数把 `AnomalySignal` 的描述拼成一条 `user` 消息注入
   （复用 `kernel/session` 已有的 Inbox/Steer 机制，不新开一条注入路径：selfheal 调
   `session.Registry.Send(sessionID, session.Input{Mode: session.Steer, Text: ...})`，
   和 `loom steer` 命令触发的是同一条路径，agent 下一步循环时会在 Inbox 里看到它）。
   Level 2（replan）/Level 4（升级模型）/Level 5（暂停人工介入）这次不接——它们已经是
   现有机制（`replan`/`escalate`/`Gate.Pause`+`Ask`），设计文档本身说的是"自愈链路
   不新开一条路径，复用现有机制"，这次的 selfheal 包目前没有调用这些现有机制的代码，
   是因为先把"检测"这一半做实、做对，再接到"决策"的现有机制上——接错了比不接更糟
  （比如把一个误报的"异常"升级成了真的 replan，浪费一次规划）。
4. `main.go` 新增一个开关（比如 `-selfheal`，默认关闭）——**默认关闭是刻意的**：
   这是第一次真正启用 Hook 总线、第一次真正读事件日志做决策的新能力，静态审查无法
   验证规则的实际误报率，默认关闭让现有用户的行为不受影响，需要的人显式打开。

**不做（明确排除）**：

- Level 3 回滚 / 工作区快照（第3节已说明：依赖一个完全不存在、且有产品决策含量的新能力）。
- "偏离目标"检测（第2节已说明：需要额外调用模型，不是免费的规则匹配，和这次"只做有数据
  支撑的规则"的范围定义冲突）。
- "状态不一致"检测（依赖第3节排除的快照能力做对比，没有快照就没有"之前的状态"可比较）。
- `api.Tool.Irreversible` 字段的消费逻辑（"`tool.before` 查 irreversible 强制 Confirm"）：
  这其实是一个独立于"检测规则引擎"的权限网关改动（`kernel/perm.Gate.Decide` 要新增一条
  判断），和 selfheal 的"异常检测→纠正"主线是两件不同的事，不应该为了对齐设计文档的
  完整描述而混进这次范围——它值得有自己的一次小设计（在 `perm.Gate` 里的影响面，
  和 `ReadOnly`/rbac 两次已经做过的 `Decide` 分支扩展是同一类工作）。

## 5. 落地顺序建议

1. `kernel/api` 新增 `AnomalyKind`/`AnomalySignal` 类型——纯类型声明。
2. `plugins/selfheal` 新增 `Rule` 接口 + 三个规则实现——纯函数，输入事件列表输出信号，
   不涉及 Hook/会话，最容易独立写测试的一步。
3. `plugins/selfheal` 的 Hook 订阅者（`step.after` 触发检测，`anomaly.detected` 触发
   Level 0/1 决策）——这一步第一次真正验证 Hook 总线的 `On`/`Emit` 机制在真实调用链路
   里能不能正常工作，是这次设计里风险最高的一步（不是因为逻辑复杂，是因为这条通路
   从来没有被真正跑过）。
4. `main.go` 接入开关，默认关闭。

前三步不需要新依赖，可以在当前环境静态验证；第3步涉及 Hook 总线的真实行为，比前两次
"静态审查+单元测试"更需要一次真实的 `go test` 运行去确认 `Bus.Emit` 真的会调用到新注册
的订阅者（单元测试能覆盖这一点，但这是第一次有真实业务逻辑跑在这条路径上，比之前纯粹
的 Hook 机制单测意义更大）。

## 6. 落地结果（事后记录）

四步全部完成。第④步接入 `cmd/loom/main.go`：`buildApp` 新增 `enableSelfheal bool`
参数，`run`/`resume` 两个子命令都加了 `-selfheal` 标志（默认 `false`），续跑一个
开着 `-selfheal` 跑起来的任务时需要在 `resume` 也传同一个值——这不是自动延续的，
没有任何状态记录"这个任务当初是不是开着检测跑的"，由调用方自己保证一致。

`selfheal.Plugin.Log` 字段要求 `api.SessionLog`，`main.go` 用
`eventlog.StoreAdapter{Backend: st}` 包一层既有的 `*sqlite.Store`（它已经满足
`eventlog.Backend`，和 `loop.App.EventLog` 字段用的是同一个 `st` 实例，不是新开一份
存储）。注册发生在 `host.Boot()` 之前（和其它场景包一样的时机），`Plugin.Sess` 直接
传 `sess`（`buildApp` 一开始就建好的那个 `*session.Registry`，`loop.App.Sess` 字段
用的也是它）。这条路径本身没有新增测试——`cmd/loom` 包此前没有任何测试，`buildApp`
依赖真实文件 I/O（SQLite）和环境变量，补一个和既有测试密度不匹配的测试价值有限，
仍然只经过静态审查（括号平衡 + 全项目无导入循环）。
