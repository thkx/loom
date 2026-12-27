# 会话日志作为唯一事实源：设计

> 本文记录设计依据与实现边界。核心能力已落地：SQLite `session_events` 只追加存储、`kernel/eventlog.Logger` 记录会话事件，DAG resume 可重放未完成步骤的内部历史。本文保留原始设计推导，实际完成项以 `PLAN.md` 和当前代码为准。对应设计文档第 13.3 节吸收点第 1 条（吸收自 DeepSeek Harness/dsh："任何模型可见的内容必须先变成一条日志事件才存在，Fork、续读、回放全部从日志派生"）。

> 文档状态说明：本文件是按时间排列的设计/验收历史，不是当前待办清单。当前状态以
> [docs/CURRENT_STATUS_AUDIT.md](CURRENT_STATUS_AUDIT.md)、[TODO.md](../TODO.md) 和
> [PLAN.md](../PLAN.md) 为准；旧条目中的“尚未实现”“没有工具链”等判断只描述当时的时间点。

## 0. 先盘点现状：这次的落差比前几次更大

前几次设计（Seam 文档化、team profile）盘点后发现的是"有类型声明、没真正装配"。这次盘点后
发现的落差更彻底：**设计文档假设存在的东西，压根不存在**。

设计文档第 13.3 节的原话是"把 History 改成只追加的事件日志"——这句话的前提是"现在有一个
叫 History 的东西"。核实后发现这个前提是假的：

| 设计文档的假设 | 实际情况 |
|---|---|
| `kernel/session` 有一份 History，需要改造成日志 | **没有 History 这个概念**。`session.Agent.RunHistory` 的 `msgs []api.Message` 只是函数调用栈里的局部变量，`RunHistory` 返回后这份消息序列就不存在了，没有任何地方持久化它。 |
| `FactStore` 和 History 是两个分开管理、将来要合并的东西 | `FactStore`（`plugins/facts` 包着 `sqlite.Store` 的 `facts` 表）确实独立存在，但它从来没有和"History"产生过关系——因为后者不存在，谈不上"分开管理"。 |
| `Fork`、`resume`、回放可以从日志派生 | `resume` 已经存在，但派生自完全不同的东西：`plugins/orchestrate/dag` 的 `steps` 表（步骤级的状态快照：哪个步骤做完了、输出是什么），**不是消息级的对话历史**。`Fork`（从某个历史点分叉出一个新会话）**完全不存在**，全代码库没有这个方法。 |
| 有一张 `events` 表，可能是日志的雏形 | `sqlite.Store` 的 schema 里确实有 `CREATE TABLE IF NOT EXISTS events`，但**从未被写入或读取过**（已用 `ripgrep` 核实整个代码库没有一条 `INSERT INTO events`）。纯粹的死 schema，和 `kernel/api.SlotModelProvider` 等死 Slot 常量是同一类问题。 |

**还发现一个设计文档没提到的事实**：`plugins/refine.Loop` 自己维护了另一份完全独立的
`history []api.Message`（生成→校验→修改的多轮对话），和 `kernel/session.RunHistory` 的
`msgs` **互不相干**——现在已经有两份各自为政、都不持久化的"历史"，不是一份需要改造，
是两份需要统一考虑。

**结论**：这次不是"把现有的 X 改造成日志"，是**从零设计一个之前完全没有的能力**，范围
明显大于前几次（Seam 文档化是盘点存量、team profile 前三步是给已有分散状态包一层接口）。
这个设计文档因此会比前几次更谨慎地划定"这次做什么、不做什么"。

## 1. 要解决的真实问题，不是"因为设计文档这么说"

先问一遍最基本的问题：没有会话日志，现在有什么实际做不到？

1. **调试一次失败的任务，拿不到完整上下文**：知道哪个步骤失败了（`steps` 表），但不知道
   模型在那一步之前到底看到了什么消息、工具返回了什么——这些信息随着进程退出就丢了。
   `kernel/trace` 的 span 记录了"调用发生过"和耗时，不记录消息内容本身（这是故意的，
   trace 的设计目标是追踪链路和性能，不是留痕对话内容）。
2. **resume 之后，模型看不到之前的对话上下文**：当前 `Resume`（`loop.App.Resume`）靠
   `steps` 表恢复 DAG 的执行状态（哪些步骤做完了，输出是什么），但每个步骤真正跑起来时，
   `session.Agent.RunHistory` 还是从头拼一份新的 `msgs`（system+user 开场），**不会**
   把这个步骤在上次运行里积累的工具调用/模型往返历史接回来——如果一个步骤本身是个多轮
   ReAct 循环，中断后 resume 相当于这个步骤重新开始一次新的 ReAct，不是接着上次的进度走。
3. **没有"回放"能力**：设计文档第 11 节想要的"完整重演一次失败的 job（含模型版本、
   随机种子、工具返回）"做不到，因为当时的消息序列没有留下来。
4. **没有 Fork**：想在某个历史节点"从这里开始走另一条路试试"（比如同一段对话问两种不同
   的后续问题，分别看模型怎么答）目前做不到，因为没有东西可以 Fork。

这四个问题里，**第 2 条最值得优先解决**——它不是"锦上添花的新能力"，是现有 `Resume`
命令名不副实的一个真实缺陷：用户以为 resume 是接着上次的对话继续，实际上单步骤内部是
从头开始。第 1、3 条是调试/运维能力，第 4 条目前没有具体场景在等它（没有任何插件或
命令行暴露"从历史某点分叉"的需求），优先级最低。

## 2. 设计：SessionEvent 日志

### 2.1 数据形状

```go
// kernel/api/types.go 新增
type SessionEventKind string

const (
    EventUserInput   SessionEventKind = "user_input"   // 用户/上游传入的消息（包括 Steer）
    EventModelCall   SessionEventKind = "model_call"    // 一次模型请求+响应
    EventToolCall          SessionEventKind = "tool_call"           // 一次工具调用+结果（含被拒绝/被审批的情况）
    EventToolAttemptStarted SessionEventKind = "tool_attempt_started" // 调用外部函数前的持久化执行意图
    EventStepBoundary       SessionEventKind = "step_boundary"         // ReAct 循环的步数边界，方便回放时定位
)

type SessionEvent struct {
    ID        string            // 单调递增或者按时间排序即可，不需要全局唯一性之外的语义
    SessionID string            // 对应 kernel/session.Session.ID（子会话用 "job:step" 这种复合 ID）
    Seq       int               // 同一 SessionID 内的序号，从 0 开始，回放时按它排序，不依赖时间戳精度
    Kind      SessionEventKind
    Time      time.Time
    Payload   json.RawMessage   // 按 Kind 决定具体结构，见下方
}
```

`Payload` 按 `Kind` 分别是：
- `user_input`：`{"text": "...", "mode": "queue|steer|interrupt"}`
- `model_call`：`{"request": api.Request, "response": api.Response, "accepted": true|false}`（完整请求和响应，
  包括工具定义列表；`accepted` 表示执行循环在检查取消信号后是否接受该响应。旧事件没有此字段，
  按历史语义视为已接受。若模型响应返回时任务已取消，仍可保存响应用于诊断，但标记
  `accepted: false`，回放不得将其当成最终答案或已接受的工具调用）
- `tool_attempt_started`：`{"id": "...", "name": "...", "args": "...", "idempotent": false, "irreversible": true}`。在调用外部工具函数之前持久化；存在此事件但没有对应的已完成 `tool_call` 时，外部副作用结果未知，恢复必须停止自动重试并要求核对。
- `tool_call`：`{"id": "...", "name": "...", "args": "...", "result": "...", "executed": true, "completed": true, "action": "allow|confirm|deny", "approved": true}`。新事件用 `executed` 表示是否进入过工具函数，用 `completed` 表示工具是否成功返回可用结果；工具返回错误或 panic 时 `completed=false`，结果按未知处理。旧事件没有 `completed` 字段，按旧语义兼容处理。`executed` 明确表示工具函数是否实际开始执行；即使成功结果是空字符串，也必须记录 `executed: true`。
- `step_boundary`：`{"step": 3}`（纯粹的标记，回放 UI 用它分段显示，不影响重放逻辑）

**为什么不是更细粒度的"每个字段单独一条事件"（dsh 的实际做法可能更细）**：Loom 现在的
消费场景（调试、resume 恢复、将来可能的回放）用"一次模型调用""一次工具调用"这个粒度
已经够用，更细的粒度（比如流式 token 级别）目前没有消费者在等，不提前做。

### 2.2 接口：`SessionLog`

```go
// kernel/api/types.go 新增，和 FactStore 放在一起（都是"任务相关的持久化状态"）
type SessionLog interface {
    Append(ctx context.Context, e SessionEvent) error
    // Load 按 SessionID 读出全部事件，按 Seq 升序——resume/回放都从这里重建状态，
    // 不需要范围查询（一个会话的事件量级不会大到需要分页，超大的话是另一个问题）。
    Load(ctx context.Context, sessionID string) ([]SessionEvent, error)
}
```

和 `JobStore`（docs/TEAM_PROFILE.md 第2.1节）的教训一致：先看真实需要几个方法，不要
提前设计一个大而全的查询接口。`Append`+`Load` 两个方法就能支撑第1节列的四个问题里
最优先的第 2 条（resume 时重建步骤内部历史）和第 1 条（事后读出来看）。

### 2.3 落地位置：新增 `kernel/eventlog` 包，personal 实现用 sqlite

延续 `kernel/coord` 的模式（协调原语单独成包，不塞进已有的大包），新增 `kernel/eventlog`：

- `Logger` 结构体包一个 `SessionLog` 实现，提供更贴近调用方场景的便捷方法
  （`LogUserInput`/`LogModelCall`/`LogToolCall`/`LogStepBoundary`，内部拼好 `Payload`
  再调 `Append`），调用方不用自己拼 JSON。
- `plugins/store/sqlite` 新增 `session_events` 表和对应方法（`AppendEvent`/`LoadEvents`），
  延续"消费者按需定义小接口"的模式——不新增 `api.SessionLog` 作为 `sqlite.Store` 必须
  实现的契约，而是让 `kernel/eventlog.Logger` 依赖一个只含这两个方法的小接口，
  `sqlite.Store` 隐式满足它。

### 2.4 接入点：只接 `kernel/session`，不接 `refine.Loop`（这次）

`kernel/session.Agent.RunHistory`/`execTool` 在关键节点调 `Logger` 的方法：
- 循环开始时（如果 `sess` 非 nil）记一条 `user_input`（初始任务描述）
- 每次 `a.Call(...)` 成功后记一条 `model_call`
- 每次 `execTool` 结束（无论 allow/confirm/deny/error）记一条 `tool_call`
- Inbox 轮询到 Steer/Queue 时记一条 `user_input`（`mode` 字段区分）

`Agent` 新增 `Log *eventlog.Logger` 字段，为 nil 时完全不记日志（personal profile 下
默认值是否启用取决于 2.6 节的讨论，这里先只定义"为 nil 时零开销跳过"这个基本行为）。

**`plugins/refine.Loop` 这次不接入**：它自己的 `history []api.Message` 是生成→校验→
修改的内部多轮状态，不对应某个会话里用户能看到的交互——把它也塞进同一份 `SessionEvent`
日志会让"一个 SessionEvent 到底是不是用户可见的交互"这个语义变得模糊（dsh 的原则是
"模型可见的内容"，refine 内部的校验者调用模型可见，但不是会话层面用户在交互的那个模型），
需要先想清楚 refine 的多轮状态要不要单独建模，不应该为了"看起来统一"而囫囵放进去。
留在第 4 节"不做的事"里明确排除。

### 2.5 Resume 怎么用上这份日志（解决第1节最优先的问题）

现状：`loop.App.Resume` 读 `steps` 表知道每个步骤的完成状态，但重跑未完成步骤时，
`dag.Executor.runOne` 给这个步骤开一个全新的子会话（`job+":"+stepID`），
`session.Agent.RunHistory` 从 `{system, user}` 两条消息开始，不知道这个步骤在被中断前
已经进行到哪一步。

**改法**：`dag.Executor.runOne` 在开始跑一个步骤之前，先用 `Logger.Load(ctx, "job:step")`
查这个子会话有没有历史事件；如果有（说明这个步骤之前跑过、中断了、现在在 resume），
把 `model_call`/`tool_call` 事件重放成 `[]api.Message`，作为 `RunHistory` 的起点，而不是
从 `{system, user}` 重新开始。`tool_call` 事件里记录了工具是否实际执行以及执行结果，重放时不需要真的
再调一次已执行的工具——这是"回放"而不是"重新执行"，这正是会话日志这个设计要解决的核心问题。

**这一步的真实复杂度**：`RunHistory` 目前的签名是 `(ctx, sess, msgs []api.Message)`，
重放出来的历史可以直接作为 `msgs` 传进去，*接口层面*改动很小；真正的复杂度在于
"重放到哪一步该停下、从哪一步继续正常跑"的边界判断。

新事件使用两条事件表示工具执行边界：
- `tool_attempt_started` 在调用外部函数前持久化。若存在开始事件但没有对应的
  `tool_call.completed=true` 结果事件，工具可能已经产生外部副作用，必须报告
  outcome-unknown 并阻止自动重试；不能根据 `Idempotent` 标志自行猜测外部系统是否
  接受了幂等键。
- `tool_call.executed` 表示是否进入过工具函数，`completed` 表示函数是否正常返回。
  成功返回的空字符串仍是有效结果；工具返回错误、panic 或结果事件写入失败都不能被当成"未执行"。
- 没有开始事件的工具调用可以安全地重新考虑。并行工具轮次如果已有部分调用完成，
  回放必须保留已完成调用的结果，并为未执行调用提供占位工具消息，不能重放整个
  assistant 工具轮次，否则会重复已经成功的副作用。
- 旧事件没有 `completed` 字段，按旧语义将 `executed=true` 视为函数已返回；
  旧事件中空结果是否已执行仍无法从历史数据恢复。

如果事件日志无法读取或解析，也必须 fail closed：继续从头运行可能隐藏已经发生的
外部副作用。恢复阻断状态不能触发 Planner 自动 Replan；必须先由操作员核对并记录结果。

人工核对入口（CLI）：
- `loom reconcile -db loom.db -workdir . <job_id> <step_id> list` 列出未知工具调用的
  ID、名称、参数以及幂等/不可逆声明。
- `loom reconcile ... <tool_call_id> completed "核对结果"` 表示操作员独立确认副作用已完成；
  这段文字会作为该工具的历史结果交给模型。
- `loom reconcile ... -confirm-no-side-effect <job_id> <step_id> <tool_call_id> not-executed "核对依据"`
  只有在独立核实副作用确实没有发生时才允许使用；它会让模型在恢复时重新考虑该调用。
- 每次核对都会追加 `tool_attempt_reconciled` 审计事件。只有该步骤所有未知调用都已核对，
  才会将步骤重新置为 Pending；之后运行 `loom resume <job_id>` 继续任务。
- 必须在任务没有其他进程正在续跑时执行核对。不能仅凭超时、错误消息或工具的
  `Idempotent` 声明就选择 `not-executed`。
## 3. 不是这次要做的事（明确排除）

- **不实现 Fork**：第1节分析过，没有具体场景在等它。接口形状（`Load` 返回事件列表，
  调用方可以截取一部分作为新会话的起点）已经为未来实现 Fork 留了口子——`Fork` 可以是
  "读出前 N 条事件，当作一个新 SessionID 重新 Append"，不需要专门的 Fork 方法，
  但这次不实现调用这个能力的具体命令/接口。
- **不把 `FactStore` 降级成日志上的索引视图**：设计文档原话提到这个方向
  （"FactStore 降级为日志之上的一个索引视图，而不是独立的事实源"），但现状盘点后
  发现两者从来没有耦合过，现在强行合并需要把 `put_fact`/`get_fact` 的语义
  （带版本号的覆盖式写入，"最新值是什么"）映射成"从事件日志里找到最后一条相关事件"
  ——这是可以做的，但和"让会话日志存在"这个当前目标无关，会把这次改动的范围扩大到
  同时重做 FactStore 的存储方式。保留 `FactStore` 独立存在，以后如果有真实理由
  （比如发现两份存储不一致导致了 bug）再考虑合并。
- **不接入 `plugins/refine.Loop`**：第2.4节已说明理由。
- **不做真正的"回放执行"UI/命令**（比如 `loom replay <job_id>` 把整个任务重新演一遍
  给用户看）：这次只做到"数据被记下来、resume 能用上"，暴露一个单独的回放命令是
  在这个基础之上的增量工作，没有被当前任何需求驱动，留给以后。
- **不做跨会话的长期记忆**（设计文档第12.3节提到的"记住用户一贯的代码风格偏好"）：
  那是不同的能力（跨多个 job 聚合），这次的会话日志是单个 job/session 内的事件序列，
  两者不是一回事，不要混淆范围。

## 4. 落地顺序建议

1. **（✅ 已完成）** `kernel/api` 新增 `SessionEvent`/`SessionEventKind`/`SessionLog`
   类型——纯类型声明，不改变任何现有行为，风险最低。新增 `session_event_test.go`
   （用内存假实现验证接口可满足、JSON Payload 往返正确、Seq 顺序保留、不同 SessionID
   互不影响）。
2. **（✅ 已完成）** `plugins/store/sqlite` 新增 `session_events` 表和
   `AppendEvent`/`LoadEvents` 方法——延续"新增表和方法不影响现有方法"的模式，和之前
   给 `policy_state`/`decisions` 加表的风险等级一样低。方法操作的是这个包自己定义的
   `SessionEventRow`（字符串 Kind、原始 JSON 文本），不直接用 `api.SessionEvent`——
   延续 `facts.Row`/`dag.StepRow` 的做法，`sqlite` 包不 import `kernel/api`。
   **和原方案的一处取舍**：没有复用已存在但从未使用过的 `events` 死表——那张表的列
   形状本来就不对（没有 seq、没有 kind），复用一个从未工作过的表的名字只会让人误以为
   它曾经被用过。新增 `session_events_test.go`，用真实的临时文件 sqlite 数据库测试
   （这个包之前完全没有测试，`AppendEvent` 故意不做 `ON CONFLICT` 覆盖——测试验证了
   重复 ID 会报错而不是静默覆盖，这是"只追加日志"这个设计原则的直接体现）。
3. **（✅ 已完成）** `kernel/eventlog.Logger` 包装层。**和原方案的一处取舍**：
   `sqlite.Store.AppendEvent`/`LoadEvents` 最初实现时定义了一个独立的
   `sqlite.SessionEventRow` 类型（模仿"sqlite 不 import kernel/api"的既有理解），
   但核实后发现 `sqlite` 包实际的既有模式是反过来——`ListFacts` 返回
   `facts.Row`、`LoadSteps` 返回 `dag.StepRow`，sqlite 包 import 消费者包并直接用
   它的行类型，不是消费者包反过来认识 sqlite 的类型。改成让 `sqlite.Store` 直接
   操作 `eventlog.Row`（sqlite import eventlog），删掉了一层没必要的类型转换代码。
   `kernel/eventlog` 新增 `Logger`（四个 `LogXxx` 便捷方法）+ `StoreAdapter`（把
   `eventlog.Backend` 适配成 `api.SessionLog`）。新增 `logger_test.go`/
   `store_adapter_test.go`。**修复的一个真实 bug**：最初的 `append` 没有给
   `SessionEvent.ID` 赋值，所有事件的 ID 都是空字符串——sqlite 的 `session_events`
   表以 ID 为主键，第二条事件就会因为主键冲突插入失败；补了 `newEventID()`（本地
   生成随机十六进制字符串，不复用 `kernel/session.NewID`——那样会 import
   kernel/session，形成 session → eventlog → session 的循环 import）。
4. **（✅ 已完成）** `kernel/session.Agent` 接入 `Log *eventlog.Logger` 字段，在四个
   节点记录：循环开始时记最后一条 user 消息、每次模型调用后记 `model_call`、每个
   ReAct 步骤结束记 `step_boundary`、`execTool` 的六个 return 分支统一用命名返回值
   + `defer` 记一次 `tool_call`（而不是在每个 return 前重复写）。`loop.App` 新增
   `EventLog eventlog.Backend` 字段，`buildAgent`/`buildReviewedAgent` 签名加
   `sessionID` 参数，四个调用点（`runSingleAgent`、`dagAgentRunner.Run` 的两个分支、
   `buildReviewedAgent` 内部）都已更新。`main.go` 默认把 `EventLog` 设成
   `st`（`*sqlite.Store`，隐式满足 `eventlog.Backend`）。新增
   `loop_eventlog_test.go`（`kernel/session`，覆盖 user_input/model_call 两件事且
   不触发 Gate 的路径，以及触发 Gate 的 allow/deny 两条 tool_call 路径）、
   `app_eventlog_test.go`（`loop` 包，验证 `buildAgent` 对 `EventLog` 的两种装配
   结果）。**修复时发现的一个工具操作事故**：给 `main.go` 的 `loop.App{}` 构造块
   加字段时，一次不准确的编辑把 `stopBackgroundSave()` 误截断成
   `stopBackg`——事后逐字核对了编辑结果才发现，已修复并重新核实整份文件的括号
   平衡，记录在这里提醒以后的编辑都要核对工具返回的实际内容，不能假设编辑一定
   按预期发生。
5. **（✅ 已完成）** `dag.Executor.runOne` 接入"重放未完成步骤的历史"。**修复了一个
   前置 bug**：实现前发现 `eventlog.Logger.LogToolCall` 从来没有记录原始
   `api.ToolCall.ID`——没有这个 ID，回放时没法把"assistant 发起调用"和"tool 返回
   结果"两条消息正确配对（模型 API 本身靠这个字段配对，不是只是信息不全，是格式
   错误）。补了 `id` 参数，`kernel/session.execTool` 的调用点传 `tc.ID`，更新了
   六处既有测试调用。

   新增 `kernel/eventlog.Replay(events) (ReplayResult, error)`：核心边界判断——
   一个带 `ToolCalls` 的 `model_call` 事件，只有它的每一个 `tool_call` 都有
   `Result`（已执行完）时，对应的 assistant 消息才会被纳入回放结果；中断发生在
   "决定调用工具，但工具还没跑完"的中间状态时，连同这条 assistant 消息一起丢弃，
   回放到上一个完整状态为止（工具没有真的执行过，重新发起这次模型调用不会产生
   第二次副作用）。`ReplayResult.Complete` 标记日志是否已经跑到最终答案——这种
   情况不重放，直接用日志里的答案当结果，不再调用 agent（否则模型会把自己已经
   给出的答案当成历史继续对话）。

   **和原方案不同的一处架构取舍**：`dag` 包原来刻意不 import `kernel/api`（只通过
   `AgentRunner`/`StepSaver` 接口和原始类型跟外界打交道）。重放出来的历史是
   `[]api.Message`，要通过 ctx 传给 `AgentRunner` 的具体实现，这条约束被打破了
   ——`dag.go` 现在 import `kernel/api`，包头注释里如实记录了这个变化，不是回避。
   `kernel/eventlog` 新增 `WithResumeHistory`/`ResumeHistoryFrom` 这一层 ctx 传递
   （放在 `eventlog` 不是 `dag`，正是为了不让 `dag` 反过来认识 `session` 包之外
   的更多类型）。`dag.Executor` 新增 `EventLog eventlog.Backend` 字段（为 nil 时
   完全跳过重放检查，行为不变）。

   `plugins/orchestrate/loop.dagAgentRunner.Run` 取出 ctx 里的重放历史，自己补一条
   system 消息（`Replay` 不会、也不能从日志里找到 system prompt——日志从来不记
   它，只记"循环开始时的最后一条 user 消息"）后调 `RunHistory` 而不是 `Run`。
   **故意只接入这条路径**：`r.review != nil`（生成-校验循环）分支不接入，它走的是
   `refine.Runner` 自己的多轮状态机，设计文档第3节本来就明确排除了接入
   `plugins/refine.Loop`。

   新增 `kernel/eventlog/replay_test.go`（覆盖完整/不完整工具轮次、乱序到达的多个
   工具结果、最终答案截断、孤立 tool_call 事件、格式错误的 payload 等场景）、
   `plugins/orchestrate/dag/resume_replay_test.go`（验证 `runOne` 在
   `EventLog` 为 nil/无历史/有部分历史/已有最终答案/日志格式错误五种情况下的行为）。
6. **（✅ 已完成，第④步就做了）** 是否默认开启：`main.go` 默认传 `EventLog: st`，
   和 `JobLock`、`kernel/trace` 的默认策略不同——`trace` 默认是 `NoopExporter`
   （因为追踪是选择性开启的可观测性功能），但会话日志从第5步开始承担"resume 恢复
   步骤内部历史"这个核心功能，默认关闭会让 resume 的恢复能力随机取决于用户要不要记得
   开一个 flag，这不该是默认关闭的可选项。

全部五步目前只做了静态审查（括号平衡、导入依赖图、接口签名核对），**没有真的跑过
`go build`/`go test`**（环境没有 Go 工具链）——`session_events_test.go` 依赖真实的
`modernc.org/sqlite` 执行 SQL，这一步的静态审查尤其不能替代真实编译和运行。


## 5. Resume 输入事件去重（2026-12-16）

发现一个恢复窗口中的日志一致性问题：如果进程在用户输入已经写入 `session_events`、但第一条模型响应尚未写入时退出，Replay 会得到只含该用户消息的历史。Resume 随后将这段历史交给 `RunHistory`；旧逻辑又把历史末尾的 user 消息当成一次新输入追加，导致同一输入重复记账。重复中断可能累积重复提示，污染后续重放。

修复限定在输入记账边界：`RunHistory` 通过 `eventlog.ResumeHistoryFrom(ctx)` 区分新运行与恢复运行；只有新运行才追加初始 `user_input`。恢复历史仍照常参与模型请求，Steer/Queue 在运行期间新收到的输入仍按原路径单独记账。没有改变 Replay 格式、事件 schema 或工具副作用恢复策略。

回归测试 `TestRunHistoryDoesNotDuplicatePersistedResumeInput` 预置一条已持久化用户输入，将同一消息作为 Resume history 传入，执行一次模型调用后断言事件序列仍是单条 `user_input` 加单条 `model_call`。这是日志去重测试，不代表真实 Provider/多 Agent 恢复验收已经完成。

同轮检查还确认：`MemorySearcher` 返回的是脱敏检索投影而非原始事实记录；该边界已在 `kernel/api` 和 Memory context 注释中明确。Artifact Memory revoke 路径已有 projection 删除和 policy/version 检查及对应测试，本轮未发现需要扩大修改的运行时缺陷。


## 6. Runtime 恢复一致性审查补充（2026-12-16）

本轮沿 P1 检查 Logger、Replay、Resume、SQLite Job/Step 恢复和 Parent/Child Delegation：

- Logger 在同一实例内通过 mutex 串行分配序号；首次写入时从已有事件续号。多个 Logger 实例争用同一 Session 时，后端唯一约束冲突会触发序号刷新，调用方可重试。对应 `TestLoggerConcurrentWritesHaveUniqueSequentialIDs`、`TestLoggerResumesSequenceFromExistingEvents`、`TestLoggerRefreshesSequenceAfterConcurrentAppendConflict`。
- Replay 要求事件序号连续；未知 attempt-start 保留为 `UnknownToolAttempts`，不能被当成未执行；并行轮次中已完成的工具结果会保留，未知结果未 reconcile 前不会提交不完整轮次。人工 reconcile 要求存在匹配的 pending model_call、未决 attempt 和非空验证细节。
- Resume 在 JobLock 内读取执行模式、校验 Workspace 和 Job 生命周期，再调用 `RecoverJob`。SQLite `RecoverJob` 在单一事务中标记中断 Job 并重置其 running Steps；失败会回滚，且不会修改其他 Job。跨进程 Resume 测试覆盖等待原执行者释放锁后再恢复，以及 claimed Job 的交接窗口。
- Parent/Child 恢复使用持久化 Child Job ID 和 JobResult。Child 已结束但报告未落盘时可以重建报告；未知工具副作用在跨进程恢复后仍 fail-closed。父任务只对 `delegate_tasks` 使用有持久化 Delegation Plan 作为依据的专门 reconcile，其他工具未知结果仍须显式处理。

本轮代码审查未发现足以支持新的生产代码改动的确定性缺陷，因此没有扩大运行时改动。**P1 不标记为完成**：现有测试虽然覆盖多进程协调和崩溃窗口，但尚未等同于真实 Provider + 真实外部副作用下的强杀/恢复端到端验收。后续验收需明确验证“副作用已发生但结果未落日志”时不会重复执行，并验证操作员 reconcile 后能安全继续。


## 7. Memory / Artifact 生命周期审查（P2 部分，2026-12-16）

本轮开始 P2 审查，覆盖 Artifact Memory policy、检索投影、Artifact ref/blob 删除、workspace purge 和 Session Event retention：

- Artifact Memory 默认不启用，必须对 workspace-scoped Artifact ref 显式 opt-in。policy 变更会在事务中删除旧 projection；检索还会重新验证 policy enabled/version、Artifact SHA、source path 和 file name，避免使用过期投影。
- `artifact_memory_search_projection` 通过外键引用 Artifact ref，删除 ref 时级联清理 policy/projection；projection 的 FTS delete trigger 同步删除全文索引项。Blob 按 workspace + digest 隔离，只在同一 workspace 已无其他 ref 时回收。
- Workspace purge 使用 immediate transaction 固定待删除 Job ID 集合，先删除 Artifact refs/blobs，再清理 Steps、Session Events、Delegation 和 Jobs；现有测试覆盖其他 workspace 和无法归属 workspace 的 orphan 数据不被误删。
- Session Event retention 只删除可由 Job 归属证明属于指定 workspace 的记录，并保护 active/resumable live Job 和未完成 DAG Step；Session Event 删除触发器负责同步清理 redacted projection 与 FTS。

本轮在上述路径未发现明确的生产逻辑缺陷，暂不修改代码。P2 仍是部分完成：下一步需审查 Artifact V4 import/export、retention 后 provenance 的可恢复边界，以及 workspace purge preview/apply 在并发和故障注入下的一致性。不能把本轮局部审查描述成完整生命周期验收。

## 8. Artifact V4 retention provenance ownership guard（2026-12-16）

继续审查 V4 导出/导入与 retention 后 provenance：正常路径会将仍存在的 SessionEvent 作为原始事件导出；若原始事件已被 retention 清理，则仅导出 `event_provenance` 元数据。Importer 的 preflight 将该元数据用于验证 Artifact ref 的 EventID/JobID 归属，apply 阶段忽略该 record，不重建原始 SessionEvent，也不生成检索 projection。该边界保持不变。

发现一个异常数据库状态可使导出产生不可导入归档：同一个已清理 EventID 可以被同一 workspace 内两个不同 Job 的 Artifact refs 声明（捕获时原始事件已不存在，无法再核对归属）；旧 exporter 按 EventID 去重，只写入排序后的首个 JobID，随后另一个 ref 在 importer preflight 中因 owner 不匹配而被拒绝。

修复在 exporter 开始写 archive 前查询仍有 Artifact ref 引用、但原始 SessionEvent 已不存在的 EventID，按 EventID 分组检查是否存在多个不同 JobID；若存在则明确拒绝导出，不再生成结构上无法自洽的 archive。新增 `TestExportArtifactArchiveRejectsConflictingPrunedEventProvenance` 覆盖两个 Job 共用已清理 EventID 的情况。没有改变合法单一 Job provenance 的导出格式，也没有把历史 EventID 伪装成可 replay 的 SessionEvent。

本次修改已写入 PR #126 分支；当前仅完成远程文件回读确认，尚未获得该新 HEAD 的 CI/Host Runtime 结果，也没有本地 Go 工具链测试结果可报告。P2 仍未关闭，后续继续检查 purge preview/apply 的并发与故障注入边界。

## 9. Artifact provenance regression fixture correction and purge snapshot audit（2026-12-16）

第一次运行新增 provenance 回归测试时，测试在调用第二个 Job 的 `CaptureArtifact` 时即被既有校验拒绝（`artifact event ... does not belong to job ...`），说明公开捕获 API 已阻止正常路径写入这种跨 Job EventID 归属。原测试夹具并未真正抵达 exporter 的防御逻辑。随后修正夹具：两个 refs 先合法地绑定到事件所属 Job；删除原始 SessionEvent 后，直接更新其中一个 ref 的 job_id，模拟历史/外部数据库损坏状态。Exporter 必须在写 archive header 前识别同一 pruned EventID 的多个 Job owner 并拒绝导出。修正后的测试随提交 `32107cde` 进入 PR #126。

继续审查 Workspace purge：Preview 使用只读 SQL transaction，所有计数与不可归属数据诊断共享同一读快照；Apply 使用 `BEGIN IMMEDIATE`，在取得 SQLite writer reservation 后捕获准确 Job ID 集合，并在同一事务内完成计数和删除。因此 Preview 内部不会因并发写入形成混合快照；Preview 与稍后 Apply 的数量不同是预期行为，因为 Apply 必须基于执行时的新快照，且绝不把 Preview 数字当作删除授权。已有故障注入测试验证中途删除失败会整体回滚；已有隔离测试验证其他 workspace 和无法证明归属的 orphan 数据不被误删。本轮没有发现需要新增 purge 生产代码改动的确定性缺陷。

提交 `32107cde` 的 Standard CI 正在运行：截至本记录更新时，gofmt、go vet、merge-tree audit 和所有已完成的交叉编译均通过；race detector 测试、浏览器 E2E 仍在运行。Linux Bubblewrap Host Runtime 已通过，macOS Seatbelt 尚在队列。尚未将本轮变更标记为完整验收通过。

## 10. 非对话模型调用与真实 Provider Resume 验收（2026-12-27）

意图分类器也会产生一次 `model_call`，但它不是 Agent 对话的一部分。如果把它直接放进同一 Session 的普通回放流，进程在分类完成后中断时，`Replay` 可能把 `direct`、`single_agent` 或 `dynamic_plan` 当作最终答案，导致 Resume 提前结束。

现在分类器事件仍然保留在 `session_events`，用于 usage、ExecutionView 和审计，但 payload 带有 `purpose: "intent_classification"`。`eventlog.Replay` 会跳过这类非对话事件，不把它们当作 `Complete` 或对话消息。普通 Agent `model_call` 的格式和回放语义没有改变；新增回归测试覆盖分类器事件不会污染 Resume。

在真实 OpenAI-compatible Provider、临时 Git workspace 和独立 SQLite 数据库上完成了验证：Parent/Child 委派、真实 `read_file`、Artifact 采集、Job/Tool/Event/Trace 持久化和进程中断后的 Resume 均实际运行。真实模型曾生成与持久化 delegation task 不一致的 review criterion；系统按 fail-closed 规则拒绝该 review。随后增强 Parent prompt 和工具错误反馈，要求 criterion 从持久化 acceptance criteria 原文复制，并继续保留精确匹配校验。修复后的真实委派任务最终完成，未发生未经批准的写入。
