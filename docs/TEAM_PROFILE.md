# Team Profile 设计：从 personal 单进程到多用户多进程

> 这是**设计文档**，不是实现记录。遵循项目约定（`PLAN.md`"先设计说明再动手"）：先把现状盘点清楚、
> 把升级范围和代价想明白、给出分阶段落地方案，再决定要不要真的开始写代码。设计文档第 12.3.1、
> 12.1.1 节已经定了方向性原则（按需升级、不为"好像应该有"的能力预先付费），本文档把方向落到
> 具体的接口形状和迁移步骤。

## 0. 先盘点现状：team profile 现在有多少是真的

在设计 team profile 之前，必须先诚实回答一个问题：现有代码里，"profile 分层"这件事现在落地
到什么程度？——答案是：**几乎为零，全是设计阶段的占位**。这一点和 `docs/SEAMS.md` 盘点
Slot 装配现状时发现的落差是同一类问题，这里按同样的方法再核实一遍：

| 设计文档提到的组件 | 现状 |
|---|---|
| `kernel/perm.IdentityScope{AuthMode, ApprovalScope}` | **纯数据结构，从未被读取**。`Gate.Decide` 不会根据 `identity` 字段做任何不同的判断；`PersonalIdentity()` 是唯一的构造函数；全代码库搜索 `.Identity()`/`ApprovalScope`/`AuthMode`，除了声明处没有第二处引用。这是一个"文档写了、类型占了位、逻辑没跟上"的典型例子。 |
| `store: sqlite` / `store: postgres` 的 Slot 化 | **没有 Store 接口**。`plugins/store/sqlite.Store` 是一个具体 struct（`type Store struct{ DB *sql.DB }`），`main.go` 和所有消费者（`loop.App`、`router.Router` 的决策日志等）直接依赖这个具体类型，不是某个 `api.Store` 接口。换存储后端现在意味着改每一处 `*sqlite.Store` 的引用，不是换一个实现。 |
| `event_bus: inmemory` / `event_bus: nats` | **这个组件在 Loom 里不存在**。设计文档的 YAML 示例写的是"现有 `internal/events.Bus` 原样用"，但 `events.Bus` 是 agentflow 里的东西，迁移到 Loom 时从未真正搬过来——Loom 现在没有一个独立的"事件总线"抽象。最接近的是 `kernel/hook.Bus`，但那是生命周期 Hook（给插件挂回调），不是"把事件广播给其他进程/实例"的事件总线，用途完全不同，不能直接复用。 |
| `job_lock: inprocess_mutex` / `job_lock: redis_lock` | **没有专门的 Job 锁抽象**。目前"同一时刻不会有两个 goroutine 冲突地改同一个 job"靠的是几处局部锁（`dag.DAG` 自己的 `sync.RWMutex`，`loop.App.dagMu` 保护 `runningDAGs` 这个 map），不是一个统一命名为 `job_lock` 的 Slot。 |
| `auth: none` / `auth: oauth` | **没有任何登录/鉴权代码**。所有入口（CLI、`plugins/frontend/ctl` 的 HTTP 控制端口）都没有身份校验，这和"personal profile 下 auth=none"是一致的，只是"一致"不是因为真的实现了 profile 切换，而是因为目前只写了 personal 这一种情况，没有 else 分支。 |

**结论**：现有代码处于"完全体现 personal profile 的行为，但不存在 profile 这个开关"的状态——
不是"personal 实现好了，team 分支缺实现"，而是整套代码从未分叉过，`IdentityScope` 是唯一一处
名义上的占位，且它本身是死代码。这意味着 team profile 不是"填缺实现"的工作量，而是要**从零引入
一层新的抽象边界**，同时不能破坏现有 personal 场景的行为和性能（单进程、无网络依赖、无额外运维
负担——这是设计文档反复强调的，personal 场景不该为 team 能力付出任何代价）。

## 1. 升级判断标准复查（照搬设计文档，不重新发明）

设计文档第 12.3.1 和 12.1.1 节已经给出判断标准，本设计不重新定义，只是提醒：**这是两条独立的
判断轴**，容易被混为一谈：

- **协调/存储轴**（12.3.1）：是否要多进程/多机、是否有真实并发写冲突、数据量是否超出 SQLite
  合理范围。满足任意一条 → 需要把 `Store`/协调原语换成支持多进程的实现。
- **身份/权限轴**（12.1.1）：是否真的给不同的人用、人与人之间是否需要互相看不到对方数据、
  审批权是否要和使用权分开。满足任意一条 → 需要启用用户表和角色。

一个部署完全可能只跨其中一条线：比如"一个人在家用笔记本和服务器两台机器跑任务"需要跨协调轴
升级（多机需要共享存储和锁），但不需要跨身份轴升级（还是一个人，`auth: none` 配合网络层访问
控制就够）。设计上必须允许**两条轴独立开关**，不能做成单一的 `profile: personal | team` 二选一
——否则会逼着"只是想多机跑"的用户也被迫启用用户表和 OAuth，这正是设计文档想避免的"纯负收益"。

因此本设计把原来的单一 `profile` 字段拆成两个独立配置：

```yaml
# loom.env 新增
LOOM_COORD_PROFILE=personal   # personal | distributed
LOOM_AUTH_PROFILE=personal     # personal | team
```

两者默认都是 `personal`，组合关系：

| COORD | AUTH | 场景 |
|---|---|---|
| personal | personal | 当前唯一支持的场景，不变 |
| distributed | personal | 一人多机/多进程，共享存储但仍是单一隐式身份 |
| personal | team | 单机但多人登录（理论场景，优先级低，本设计不展开） |
| distributed | team | 完整 team 部署：多机 + 多用户 + RBAC |

## 2. 协调轴：Store / 协调原语的 Slot 化

### 2.1 第一步必须是补 `Store` 接口，而不是先写 Postgres 实现（✅ 已实现，做法和最初设计不同）

当前最大的障碍不是"没有 Postgres 实现"，是"没有 `Store` 接口"——`sqlite.Store` 作为具体类型
散落在太多地方。在引入第二个实现之前，必须先做一次**不改变行为的接口提取**：

**实现时发现最初这里的方案是错的，没有照做**：本节原计划是在 `kernel/api` 里加一个
涵盖 `sqlite.Store`全部方法的单一 `Store` 接口。动手前先盘点了谁真正调用这些方法
（`ripgrep` 核实调用点），发现代码库里早就有一个不同的、更合适的既有模式——
`dag.StepSaver`、`facts.Backend`、`bandit.StateStore`、`bandit.DecisionSink` 四个
小接口，各自只覆盖消费者真正用到的方法子集，分散定义在各自的消费者包里，不是塞进
一个大一统的 Store。核实后发现：

- 真正直接依赖"裸 `*sqlite.Store` 具体类型，没有任何接口包裹"的消费者，全代码库
  只有一处：`plugins/orchestrate/loop.App`（用到 `JobStart`/`JobEnd`/`JobTask`/
  `LoadSteps` 四个方法）。
- `RecordUsage` 方法**没有任何调用点**（已用 `ripgrep` 核实整个代码库），不是因为
  疏漏漏列了消费者，是这个方法本身目前是死代码——不纳入任何接口。
- `WriteDecision` 已经通过 `bandit.DecisionSink` 接口被 `router.Router` 间接依赖，
  `ReadDecisions`/`DecisionRoutes` 只在 `main.go`（`loom ope` 命令）里按具体类型
  `*sqlite.Store` 直接调用——`main.go` 本身是"知道具体实现"的装配层，不需要为它单独
  抽接口。

**实际做法**：延续既有模式，在 `plugins/orchestrate/loop` 包内定义一个 `JobStore`
接口，只覆盖这四个方法，`App.Store` 字段类型从 `*sqlite.Store` 改成 `JobStore`。
`sqlite.Store` 隐式满足这个接口（Go 结构化类型，不需要显式声明），`main.go` 继续传
`st`（`*sqlite.Store`）进去，不用改一行装配代码。这样比在 `kernel/api` 放一个大接口
更贴近代码库已有风格，也让这一步的改动面更小（只碰 `loop` 包和它的调用方，不碰
`kernel/api`）。

注意这个接口签名**原样照抄 `sqlite.Store` 当前的方法签名**，一个字段都不改——这一步的唯一目的
是把"能用的具体类型"包一层接口，所有消费者（`main.go`、`loop.App`、`bandit` 的决策日志等）
改成依赖 `api.Store` 而不是 `*sqlite.Store`。这一步做完后：

- 行为完全不变（`sqlite.Store` 仍是唯一实现，仍是唯一被使用的实现）。
- 这一步**没有**把 `docs/SEAMS.md` 里标为 🔴 的 `SlotStore` 常量升级——那个常量对应的是
  "`kernel/api` 层面的、所有存储后端通用的 Slot"，和这里做的"`loop` 包自己的小接口"是
  两件不同粒度的事，不要混为一谈。`SlotStore` 仍然是死代码，这一步刻意没有去动它
  （动了会让范围从"纯重构"变成"同时引入新的 Slot 装配机制"，违反这一步"不改变行为"
  的目标）。
- 可以独立完成、独立测试、独立提交，不依赖后面任何 Postgres 工作，是最低风险的第一步。

**`Recover()` 方法暂不纳入接口**：这个方法目前专用于 sqlite 的 WAL/崩溃恢复语义，Postgres
没有对应概念（Postgres 自己的 WAL 由数据库引擎管理，不需要应用层 `Recover`），先保留在
`*sqlite.Store` 的具体类型上，`main.go` 里用 `if s, ok := store.(*sqlite.Store); ok { s.Recover() }`
的方式按需调用，不污染接口。

这个 `if s, ok := store.(*sqlite.Store)` 的写法实际上也没用到——`main.go` 里本来就有
局部变量 `st *sqlite.Store`（`sqlite.Open` 的返回值），`st.Recover()`/`st.Close()` 直接
用这个变量调用，`app.Store` 字段只是另外保存了同一个值的一个窄接口视图。两处用的是
同一个底层对象，不是两份状态。

**用户在本地跑 `go build` 后报的真实编译错误（这一步的回归，不是别处的问题）**：
`cannot use a.Store (variable of interface type JobStore) as dag.StepSaver value in
struct literal: JobStore does not implement dag.StepSaver (missing method SaveStep)`。
根因：`JobStore` 当初核实"`App` 自己用到的方法"时只看了 `JobStart`/`JobEnd`/
`JobTask`/`LoadSteps` 四处直接调用，没有核对 `a.Store` 在 `buildExecutor` 里还会被
赋给 `dag.Executor.Saver`（类型是 `dag.StepSaver`，要求 `SaveStep`+`LoadSteps`）——
`*sqlite.Store` 本身一直都有 `SaveStep`（给 `dag.StepSaver` 用的，这个方法从来没有
问题），缺的是 `JobStore` 这个新接口的方法集没有把它也抄进来。静态审查（括号平衡、
导入循环检测）完全没有能力发现这类"接口方法集缺一个方法"的问题，这正是这个项目反复
强调"必须有真实编译器验证"的具体例子，不是说了却没遇到的抽象理由。
修复：`JobStore` 补上 `SaveStep(job, id, status, output, errMsg string, dependsOn
[]string) error`（签名照抄 `dag.StepSaver`/`*sqlite.Store` 已有的）。
`plugins/orchestrate/loop` 包里的测试替身 `fakeJobStore`（`app_resume_store_test.go`）
同样需要补这个方法才能继续满足 `var _ JobStore = (*fakeJobStore)(nil)` 这条编译期
断言——写这个方法时发现 `dag.StepRow` 没有 `ID` 字段（ID 是 map 的 key，不是结构体
字段），第一版写法里误加了 `ID: id`，核对 `dag.StepRow` 的真实定义后改正。

### 2.2 Postgres 实现的范围和取舍

`plugins/store/postgres` 实现 `api.Store`，表结构尽量对齐 `sqlite` 现有的表（Jobs/Usage/Facts/
Events/Decisions/PolicyState），但有两处必须不同，不能简单照抄 DDL：

1. **并发写**：SQLite 当前靠单文件 + 应用层基本不操心并发（agentflow/Loom 都是单进程），
   Postgres 要用真正的事务边界——尤其 `SaveState`/`LoadState`（LinUCB 状态持久化）和
   `Put`/`Get`（FactStore 版本号自增）这两类"读-改-写"操作，必须用 `SELECT ... FOR UPDATE`
   或 `INSERT ... ON CONFLICT DO UPDATE` 避免多进程下的版本号竞争——这是 SQLite 单进程场景
   不存在、但 Postgres 多进程场景会真实触发的问题，设计时必须显式决定每个方法的事务策略，
   不能假设"换个驱动就行"。
2. **连接池**：需要 `database/sql` 的 `SetMaxOpenConns`/`SetMaxIdleConns` 配置，默认值要
   保守（比如 10），避免一个 Loom 进程打开过多连接拖垮共享的 Postgres 实例——这是多进程
   部署下特有的运维考量，personal profile 用 sqlite 完全不需要操心。

### 2.2.1 深化：核对 sqlite 现有实现后发现的具体事务问题（设计深化，仍未写代码）

第2.2节只概括地说了"读-改-写要用事务"，这次逐个核对 `plugins/store/sqlite` 的真实实现，
找出哪几个方法在 Postgres 多进程场景下会真的出问题，不是泛泛而谈：

**`Put`（FactStore 的版本号自增）——真实存在竞争窗口**：

```go
// 当前 sqlite 实现（plugins/store/sqlite/store.go）
func (s *Store) Put(job, key string, value json.RawMessage, source, agent string) (int, error) {
    var ver int
    err := s.DB.QueryRow(`SELECT version FROM facts WHERE job=? AND key=?`, job, key).Scan(&ver)
    // ... ver++ ...
    _, err = s.DB.Exec(`INSERT INTO facts(...) VALUES(...) ON CONFLICT(job,key) DO UPDATE SET ...`)
    return ver, err
}
```

`SELECT` 和 `INSERT...ON CONFLICT` 是两条独立语句，中间没有事务包裹。SQLite 单进程场景
下这从来不是问题（同一个进程里的 goroutine 之间虽然也并发，但 `modernc.org/sqlite` 的
驱动本身对写操作是序列化的）。Postgres 多进程场景下，两个进程同时对同一个 `(job,key)`
调用 `Put`：都读到 `ver=5`，都算出 `ver++ == 6`，都执行 `ON CONFLICT DO UPDATE`——最后
写的那个"赢"，但 `version` 字段并没有真正反映"这是第几次写入"，而是两次写入都声称自己是
第 6 版。这不是假设的风险，是 `SELECT` 后 `INSERT` 这种形状在任何多写者场景下的标准竞争
模式。

**Postgres 实现必须包一层事务**（`database/sql` 的 `BeginTx`），把 `SELECT`+`UPSERT`
放进同一个事务，并且 `SELECT` 要用 `FOR UPDATE` 锁住这一行（没有命中行时 Postgres 的
`SELECT ... FOR UPDATE` 不会锁住"不存在的行"，所以第一次插入场景要么用
`INSERT ... ON CONFLICT (job,key) DO UPDATE SET version = facts.version + 1 RETURNING version`
——**这是比照抄 sqlite 做法更简单也更安全的方案，版本号自增这一步完全交给 SQL 自己算，
不在应用层读出来加一之后再写回去，天然没有竞争窗口**，连事务和 `FOR UPDATE` 都不需要）：

```sql
INSERT INTO facts(job, key, value, source, agent, version, updated_at)
VALUES ($1, $2, $3, $4, $5, 1, $6)
ON CONFLICT (job, key) DO UPDATE SET
  value = excluded.value, source = excluded.source, agent = excluded.agent,
  version = facts.version + 1, updated_at = excluded.updated_at
RETURNING version;
```

**`SaveState`/`LoadState`（LinUCB 状态持久化）——同样的模式，同样的修复**：

```go
func (s *Store) SaveState(name string, version int, v any) error {
    // INSERT ... ON CONFLICT(name) DO UPDATE SET version=excluded.version, ...
}
```

这里的 `version` 字段语义不同（设计文档原注释已经说明"是含义版本，不是乐观锁"——调用方
传入的 `version` 是代码里写死的、代表"这份状态的 schema 版本"，不是每次写入自增的计数），
所以这个方法本身不需要 `SELECT`+计算再写回：调用方已经知道要写哪个 `version` 值，直接
`ON CONFLICT DO UPDATE` 覆盖即可，Postgres 下这一条天然没有竞争问题（覆盖式写入，最后
一次写入赢，和 SQLite 行为一致）。**这是核对后发现"不是所有读-改-写模式都有同一个问题"
的具体例子**：第2.2节原来笼统地把 `Put`/`SaveState`/`LoadState` 归成一类"要小心处理"，
深化后发现只有 `Put` 真的需要改写 SQL 本身，`SaveState` 只是正常的幂等覆盖写，不需要
特殊处理。

**`LoadState` 读取后的使用方式**——`LinUCB.LoadFrom` 读到状态后在内存里继续用（`Arms`
这个 map），`SaveTo` 会重新序列化整个状态覆盖写回去（已在摘要2"发现并修复的并发bug"
里处理过内存层面的数据竞争，持锁深拷贝后再序列化）。这个内存层面的锁和 Postgres 事务
是两个独立的问题：内存锁保证同一进程内序列化前数据不被其它 goroutine 改掉，Postgres
事务保证多进程写回时不互相覆盖——`SaveTo` 整个方法执行期间不需要 Postgres 事务包裹
（它只是一次 `UPDATE`，不是"读出来改一下再写回"），现有的覆盖式写入已经足够。

**`JobStart`/`JobEnd`——没有竞争问题，但要留意 `ended_at`/`status` 的更新顺序**：两者
都是单条 `INSERT`/`UPDATE`，不涉及"先读再写"，Postgres 下不需要特殊处理。真正需要注意
的是**应用层调用顺序**（不是 SQL 本身的问题）：`loop.App.Resume` 如果和另一个进程的
`JobLock.Acquire` 失败路径有竞争（比如两个进程都认为自己拿到了锁，都调 `JobStart`
重复开始同一个 job），这是 `JobLock`（第2.3节）要解决的问题，不是 `Store` 这一层该管的，
两层职责边界保持第2.3节原有的划分不变。

### 2.2.2 深化：owner 过滤具体要改哪些查询（对应第3.4节，这次把"要改哪几条 SQL"列清楚）

第3.4节已经确定过滤机制是 `api.WithOwner(ctx, userID)`/`api.OwnerFrom(ctx)` 的 ctx 透传，
这里把 `postgres.Store` 真正要改的查询列出来（`sqlite.Store` 对应方法不变，忽略 owner）：

- `jobs` 表需要新增 `owner_id TEXT`列（当前 sqlite 的 `jobs` 表没有这一列，`JobStart`
  的方法签名要加一个 `ownerID string` 参数，从 ctx 读出来传进去——**这里必须改方法签名，
  不能只在 SQL 里加 WHERE**：`JobStart` 是写入时就要确定 owner 是谁，不是查询时再过滤，
  这和"查询按 owner 过滤"是两个不同阶段的事，容易混为一谈）。
- `loop.JobStore` 接口（`JobStart`/`JobEnd`/`JobTask`/`LoadSteps`）中，只有 `JobStart`
  需要改签名（写入 owner）；`JobEnd`/`JobTask`/`LoadSteps` 按 job id 查询，只要
  `WHERE id=? AND (owner_id=$N OR owner_id IS NULL)` 就够（`owner_id IS NULL` 覆盖
  "系统自动触发、不归任何人"的任务，第3.4节已经提到这个边界情况）——**但这意味着
  `JobStore` 接口本身的方法签名要加 owner 参数**，`sqlite.Store` 实现里这个参数会被
  忽略（personal 场景永远传同一个固定值，或者接口整体加一个"owner 支持"的可选层，
  这次设计倾向后者：见下面"接口形状"的讨论）。
- `kernel/eventlog.Backend`（`AppendEvent`/`LoadEvents`）：`LoadEvents(sessionID)`
  本身按 `sessionID` 查，`sessionID` 和 `job` 是同一个概念域但不是同一个字符串
  （DAG 子步骤是 `"job:step"`），owner 过滤要通过"先查这个 session 对应的 job 的
  owner，再比较"而不是直接在 `session_events` 表加 `owner_id` 列——**这是这次深化
  发现的一个具体设计选择，和原先笼统说的"也要给事件日志过滤"不同**：不重复存储
  owner 信息（避免 `jobs.owner_id` 和 `session_events` 自己的 owner 字段不一致的
  风险），`postgres.Store.LoadEvents` 内部先用 session_id 的 job 部分
  （`strings.SplitN(sessionID, ":", 2)[0]`）查 `jobs.owner_id`，再和 ctx 里的
  owner 比较，不匹配就返回空（不是返回错误——"问了一个不该问的会话"和"这个会话
  不存在"从调用方视角应该是同一种不可区分的失败，避免给攻击者"这个 job 存在但你
  没权限"的信息）。

**接口形状的取舍**：要不要把 owner 参数做成 `JobStore`/`eventlog.Backend` 接口方法
签名的一部分，还是像 `WithJobID` 一样完全走 ctx？**深化后选择混合方案，不是单一模式**：

- **写入路径**（`JobStart`）：加显式参数。创建一个 job 时"这个 job 归谁"是一个必须
  被调用方明确决定的业务事实，不应该隐藏在 ctx 里不显式传——显式参数能让"忘记设置
  owner"在编译期就暴露（调用方必须传点什么，哪怕是空字符串），ctx 透传的话"忘了
  WithOwner"会在运行期悄悄退化成不过滤，更危险。
- **读取路径**（`JobTask`/`LoadSteps`/`LoadEvents` 等）：走 ctx 透传，不改方法签名。
  这几个方法的调用点分散在好几个包里（`loop.App`、`dag.Executor`、`eventlog.Logger`
  内部），如果都改签名加 `ownerID string` 参数，影响面会铺开到所有调用这些方法的
  代码，而 ctx 透传不需要改任何调用点的参数列表，只需要在最上层（`loop.App` 的
  `RunTask`/`Resume` 入口，和 `api.WithJobID` 当前的注入点一致）注入一次。

这个不对称本身是有意的：**创建数据时显式、读取数据时隐式**，对应两类完全不同的
错误代价——创建时漏设置 owner 是数据完整性问题（以后没法推断，必须当场决定），
读取时漏过滤是访问控制问题（但 ctx 这条路径从 `WithJobID` 开始就已经验证过"在正确的
顶层入口注入一次，下游全部拿到"这个模式是可靠的，不需要对读取路径重新发明一种显式
传参的保险）。

### 2.2.3 不在这次设计里做的事（明确排除，留给真正实现时）

- **具体选哪个 Postgres 驱动**（`lib/pq` vs `jackc/pgx`）：这次不比较选型——两者都是
  真正的新依赖，选型本身不需要代码环境，但没有计划在没有 Go 工具链的这次会话里把选型
  结论直接写死进设计文档当成已拍板的决定，避免"文档说用 A，真正实现时发现 A 在当前
  Go 版本下有兼容问题，不得不换 B"这种设计和实现脱节的情况。真正实现时现场决定。
- **owner_id 列加上之后，现有的 sqlite 部署要不要做 schema 迁移**：这次设计的 owner
  过滤只在 `postgres.Store` 里生效，`sqlite.Store` 的表结构不变（personal 场景不需要
  这一列）——不存在"现有 sqlite 用户需要迁移数据库"的问题，只有全新的 team 部署
  才会用到带 `owner_id` 的 schema，所以这次没有设计"迁移脚本"，因为它所对应的场景
  （已有 sqlite 用户要升级到支持 owner 过滤的 team 部署）目前还没有被任何人提出来，
  等真的有这个需求再设计迁移路径。
- **具体的连接池参数**：第2.2节已经给了"保守默认值（比如 10）"这个方向性结论，没有
  深化到更精确的数字——合适的连接池大小依赖真实部署的并发量、Postgres 实例本身的
  `max_connections` 配置，这次环境没有真实负载可以测，给一个假装精确的数字比给一个
  明确标注"需要按实际部署调"的方向性建议更容易误导人。

### 2.3 协调原语：Job 锁与"谁在跑哪个 job"（✅ personal 实现已完成，distributed 未做）

distributed 场景下新增一个真实问题：如果两个 Loom 进程都尝试 `resume` 同一个 job（比如一个
用户在两台机器上都敲了 `loom resume <job_id>`），需要防止两边同时跑。personal 场景不存在
这个问题（单进程内 `loop.App.dagMu` 保护的 `runningDAGs` map 已经够用，见 `docs/SEAMS.md`
第九节提到的并发安全修复）。

```go
// kernel/api/types.go 新增
type JobLock interface {
    // Acquire 尝试获取某 job 的执行锁；ok=false 表示已被其他进程持有
    Acquire(ctx context.Context, jobID, holder string) (ok bool, err error)
    // Release 释放锁；holder 必须和 Acquire 时一致，否则报错（避免误释放别的进程的锁）
    Release(ctx context.Context, jobID, holder string) error
    // Renew 续期（长任务需要定期续期，避免锁因为超时被别的进程误抢）
    Renew(ctx context.Context, jobID, holder string, ttl time.Duration) error
}
```

- **personal 实现（已完成）**：`kernel/coord.InProcessLock`（接口命名为 `coord.Locker`，
  不是 `JobLock`——`JobLock` 是这个设计文档里的概念名，实现时发现"Locker"更符合 Go 的
  接口命名习惯）。**实现时发现和最初设想不同的一点**：没有把现有 `loop.App.dagMu`/
  `runningDAGs` 的逻辑搬进来复用——那张 map 解决的是"Steer 请求要不要查某个 jobID 当前
  是不是 DAG 任务"（进程内的路由问题），`JobLock` 解决的是"要不要允许这次 Resume 真的
  执行"（跨进程的互斥问题），两者语义不同，合并会有死锁风险（`Reset()` 持有 `dagMu` 时
  还要再去抢 `JobLock` 容易绕出环）。`InProcessLock` 是独立的新类型（`map[string]string`
  记录持有者 + `sync.Mutex`），只接入 `App.Resume`——`RunTask`/`runSingleAgent`/`runDAG`
  每次用 `session.NewID()` 生成全新 jobID，不存在"另一个进程已经在跑同一个 job"的可能性，
  没有加锁的理由，刻意没有接入。`App` 新增 `JobLock coord.Locker` 字段，为 nil 时完全
  不加锁（行为和这个字段出现之前一样），`main.go` 默认装配 `coord.NewInProcessLock()`。
- **distributed 实现**：`plugins/coord/postgres`，用 Postgres advisory lock
  （`pg_advisory_lock`/`pg_try_advisory_lock`，把 job ID 哈希成 bigint 做锁 key）——
  选它而不是 Redis，是因为如果已经引入 Postgres 作为 Store，复用同一个数据库做锁
  不用再运维第二个服务；设计文档里 Redis/NATS 是可选项，不是必选项，"能不加一个新服务
  就不加"是本设计贯穿的原则。
- **不做的事**：不实现基于 NATS/Redis Streams 的事件总线。设计文档 12.3.1 节的 YAML
  示例里 `event_bus` 这一项，在盘点后（见第0节）发现 Loom 里根本没有对应的"事件总线"
  概念需要替换——现有的进程间协调需求（防止重复执行同一个 job）用一个 `JobLock` 接口
  就能满足，不需要引入发布订阅语义。如果未来真的出现"多实例需要互相广播事件"的需求
  （比如 Web 看板要实时看到其他实例的任务进度），那是一个新能力，应该单独立项设计，
  不应该为了对齐设计文档旧 YAML 示例而无中生有造一个用不上的事件总线。

## 3. 身份轴：从隐式身份到用户表 + RBAC

### 3.1 先让 `IdentityScope` 从死代码变成真正被读取（✅ 已实现，范围比最初设想更保守）

这是性价比最高的第一步：不新增任何功能，只是让已经存在的字段真正产生效果。

**实现时确认的边界**：`Decide` 返回的是 `(api.Action, string)` 二元组，`Action` 只有
Allow/Confirm/Deny 三档，没有"角色"的概念；`api.Approver.Request` 的方法签名也没有角色
参数（改签名会牵连 `kernel/session.Agent`、`plugins/approval` 的 adapter、已有的
approval 测试，范围会远超"让一个死字段生效"）。所以实际做法是**只改 `reason` 字符串**，
不碰任何方法签名：

```go
// kernel/perm/gate.go 的 Decide 方法里，紧跟在"未登记所属插件"的默认 Confirm 判断之后：
if owner == nil && g.identity.ApprovalScope == "rbac" {
    reason = "未登记所属插件的工具，且当前为 team profile：需要具备审批角色的用户确认"
}
```

这个改动只在"工具没有声明自己的默认策略"（`owner == nil`）时生效——已经声明了
`Confirm` 并带自己理由的工具（比如 `write_file`），理由保持不变，不会被 rbac 文案覆盖。
`main.go` 目前只用 `perm.PersonalIdentity()` 构造 `Gate`（已用 `ripgrep` 核实，全代码库
只有这一处构造 `Gate`），所以这条分支目前在真实运行时永远不会触发——**这一步做的是让
`Decide` 具备"如果传入 rbac identity 就会有不同行为"的能力，并用测试验证这个能力真实存在
（`kernel/perm/gate_test.go`），不是现在就提供一个用户能切换到的开关**。真正能让用户
选择 `rbac` 需要先有一个会读 `LOOM_AUTH_PROFILE` 并据此构造不同 `IdentityScope` 的
`main.go` 改动，而那依赖第3.2节的 `IdentityProvider`（否则"需要审批角色"这句话指向一个
不存在的角色系统，等于谎报能力）——所以特意没有在这一步顺手加这个开关。

这一步范围很小，先打个底，暴露出 `IdentityScope` 真正需要哪些字段才够用，再决定要不要扩展
结构体——**先用最小改动验证"这个开关真的能影响行为"，再谈用户表**，避免一次性设计出一套
RBAC 系统但其实 `Gate.Decide` 根本用不上大部分字段。

**暴露出来的结论**：`IdentityScope` 现在只需要 `ApprovalScope` 这一个字段就能产生可观察
的行为差异；`AuthMode` 字段至今仍是纯粹的占位（`Decide` 完全不读它，第3.2节的
`IdentityProvider.Authenticate` 落地之后才会被真正用到）——这印证了设计时的预判
"先用最小改动验证需要哪些字段，再决定要不要扩展结构体"：结论是不需要扩展，现有两个字段
够用，只是其中一个（`AuthMode`）现在还没有消费者。

### 3.2 用户表与角色：新 Slot，不是改 `Gate`（✅ personal 实现 + HTTP 认证钩子已落地，team 实现未开始）

```go
// kernel/api/types.go 新增
type User struct {
    ID    string
    Name  string
    Role  string // "admin" | "approver" | "member"
}

type IdentityProvider interface {
    // Authenticate 校验凭据（具体方式由实现决定：password hash、OAuth token 校验等）
    Authenticate(ctx context.Context, credential string) (User, error)
    // CanApprove 该用户能否批准某个工具/风险级别的操作
    CanApprove(ctx context.Context, user User, tool string) (bool, error)
}
```

- **personal 实现**：`kernel/perm.ImplicitIdentity`，`Authenticate` 永远返回同一个固定用户
  （比如 `{ID:"local", Role:"admin"}`，不校验凭据），`CanApprove` 永远返回 `true`——这是
  现有行为的显式化，不是新行为。
- **team 实现**：`plugins/auth/basic`（用户名+密码，密码用 `bcrypt` 哈希存在 Store 里，
  复用第 2 节已经 Slot 化的 `api.Store` 新增一张 `users` 表）或 `plugins/auth/oauth`
  （接第三方 OAuth provider）——两者都只需要实现同一个 `IdentityProvider` 接口，
  `kernel/session`/`plugins/approval` 只认接口。

**实现前核实现状发现的两处落差**（没有改设计方向，但补全了设计没覆盖到的真实缺口）：

1. **`approval.Verdict.By` 字段已经存在，但从来没有真正被赋值过有意义的内容**——
   核实发现 `Verdict` 结构体本来就有 `By string` 字段，`kernel/session.Agent.execTool`
   拿到 `Approver.Request` 的结果时完全不看这个字段（只看 `approved bool`/`note string`
   两个值）。唯一真正赋值的地方是 `plugins/frontend/ctl/server.go` 的 HTTP 处理器，
   硬编码成字符串 `"user"`（见 `handleApprove`）。这意味着"记录是谁批准的"这件事，
   接口形状上已经具备了（字段存在），只是从来没人往里填真实身份——`IdentityProvider`
   落地后，`By` 应该填 `User.ID` 或 `User.Name`，不需要给 `Verdict` 加新字段。
2. **`plugins/frontend/ctl` 的 HTTP 控制端口完全没有身份校验**——核实了全部五个路由
   （`/steer`、`/pending`、`/approve`、`/pending-questions`、`/answer`），没有一个
   检查请求方是谁。personal profile 下这是合理的（能连上这个端口本身就是信任边界，
   设计文档对 `auth: none` 的既有论证），但 team profile 下如果只在 Go 类型层面
   加了 `IdentityProvider`，HTTP 端口本身仍然对任何能连上的人一视同仁，"角色校验"
   就是一个有名无实的摆设——**这是原设计没有覆盖到的一个真实缺口，不是实现细节，
   必须在落地清单里显式列出**，否则会出现"代码里有 RBAC 逻辑，但从 HTTP 层面
   完全绕得过去"的真实安全漏洞。
   - 落地方式：team profile 下，`ctl.Server` 需要一个 `IdentityProvider` 字段，
     在每个处理器开头从请求里取凭据（最简单是 `Authorization: Bearer <token>`
     或 HTTP Basic，不需要话术上的创新，跟手搓一套新协议相比优先复用标准做法）
     调 `Authenticate`，拿到 `User` 之后才继续处理；`/approve` 额外调
     `CanApprove(user, tool)`。personal profile 下（`IdentityProvider` 为
mplicitIdentity` 或字段为 nil）这一步完全跳过，行为不变。
   - **不在这次设计里做**：具体挑选 Bearer token 还是 Basic Auth、token 怎么发放
     轮换——这是"选哪种认证方式"的实现细节，不影响这次设计的架构性结论（"HTTP
     端口需要认证钩子，且要在 team profile 下才启用"），留给真正实现这一步时再定。

**落地结果（事后记录）**：`User`/`IdentityProvider` 加进了 `kernel/api`；
`kernel/perm.ImplicitIdentity` 是 personal 实现（`Authenticate` 不管传什么凭据
都返回同一个固定用户，`CanApprove` 永远放行）。选了 HTTP Basic（设计里说的"不需要
话术上的创新，优先复用标准做法"）：`plugins/frontend/ctl.Server` 新增
`Identity api.IdentityProvider` 字段，为 nil 时（`main.go` 目前的默认装配）完全
跳过身份校验，五个路由全部复用一个 `authenticate` 辅助方法。`/approve` 在
`authenticate` 通过之后还要再过一次 `CanApprove`——两次检查故意不合并（"认识这个人"
和"这个人够不够格"是两个独立判断，和第2.1节"`Store` 按消费者拆小接口"是同一个
原则的延伸）。`Verdict.By` 这次真正填了 `User.Name`（取不到就退回 `User.ID`），
不再硬编码成字符串 `"user"`——这是第3.2节一开始指出的第一处真实落差，这次补上。

**实现时发现的一处设计没覆盖到的细节**：`CanApprove(ctx, user, tool string)` 的第
三个参数设计写的是"工具名"，但 `handleApprove` 当时手上只有 `resolveReq.ID`（审批
请求的 ID，不是工具名）——`approval.Approver` 没有暴露"按 ID 查单条请求"的方法，
只有 `Pending()` 返回全部待审批请求。新增 `toolForPendingRequest` helper 遍历
`Pending()` 找到匹配的 `Request.Tool`，不改 `approval` 包的公开接口（审批本身
调用量低，线性查找的开销可以忽略）。

**`main.go` 没有接入 `Identity` 字段**：这是刻意的，不是遗漏——`ImplicitIdentity`
是唯一现有实现，它的 `Authenticate` 不检查凭据，如果 `main.go` 把它接到
`ctl.Server.Identity` 上，效果是"要求请求带 Basic Auth 头，但填什么用户名密码都能
通过"，这种半成品行为比完全不要求认证更容易误导人（让人以为开了真正的认证）。
personal profile 下 `Identity` 留空（默认行为），等 team 实现（`plugins/auth/basic`
等，依赖 Postgres，这次仍未开始）落地后，`main.go` 再按 `LOOM_AUTH_PROFILE` 选择
装配哪个 `IdentityProvider`。

**测试**：`kernel/perm/identity_test.go`（`ImplicitIdentity` 的三个方法）、
`plugins/frontend/ctl/server_test.go`（`authenticate` 在 `Identity` 为
nil/缺凭据/认证失败/认证成功四种场景下的行为，`handleApprove` 在 `CanApprove`
通过/拒绝两种路径下的行为，`Verdict.By` 是否真正填充，`toolForPendingRequest`
的查找逻辑）——这是 `ctl` 包第一次有测试覆盖（之前零测试）。全项目 116 个 `.go`
文件括号平衡、无导入循环，仍然没有真的跑过 `go build`/`go test`。

### 3.3 审批流程的改动面（深化设计，还没有开始实现）

当前 `plugins/approval.Approver.Request` 阻塞等待"有人"批准，不区分是谁。team 模式下要改成：

```go
// Approver.Request 增加 requireRole 参数（personal 模式下永远传空字符串，行为不变）
Request(ctx, job, agent, tool, args, reason string, requireRole string) (approved bool, approver User, note string, err error)
```

`Pending()`/`Resolve()` 这一对现有机制（摘要2第七节提到的"轮询确认请求真的进了 Pending 才能
去 Resolve"的测试方式）基本不用大改，只是 `Resolve` 时需要校验"这个人的角色够不够格批准
这一条"，不够格就拒绝这次 `Resolve` 调用（而不是静默接受）。

**深化：`Resolve` 签名要不要加参数，和"谁调 `Resolve`"这件事绑在一起考虑**。
`Resolve(id string, v Verdict) bool` 目前的调用方是 HTTP 处理器（`handleApprove`）——
如果按 3.2 节的方案在 HTTP 层做了身份校验，`handleApprove` 在调 `Resolve` 之前就已经
拿到了 `User`，那么两个选择：

- **方案 A**：`Resolve` 签名不变，校验逻辑留在调用方（`handleApprove`）里做——
  HTTP 处理器自己调 `CanApprove(user, req.Tool)`，不够格直接返回 403，够格才调
  `Resolve(id, Verdict{..., By: user.Name})`。`approval.Approver` 本身不需要认识
  `IdentityProvider`/`User` 这两个类型。
- **方案 B**：`Resolve` 签名加 `approver User` 参数，校验逻辑搬进 `Approver` 内部，
  `approval` 包需要 import `kernel/api`（`User`/`IdentityProvider` 定义在那）。

**选方案 A**：校验"这个人够不够格批准"是一个业务规则判断，不是"审批请求的生命周期
管理"（`Approver` 现在管的是 pending map、超时、ctx 取消——纯粹的并发原语），把两者
混在一个类型里会让 `Approver` 的职责变得模糊。`approval` 包因此不需要认识
`IdentityProvider`，`kernel/perm`/`kernel/api` 定义的身份类型只在"更上层"的调用方
（`ctl.Server`）流动，`Approver` 继续只认 `Verdict`（里面的 `By` 从外面填好传进来）。
这和第2.1节"`Store` 接口按消费者拆成小接口"是同一个原则的延伸——不要把一个类型的
职责堆成"既管生命周期又管权限校验"。

**`requireRole` 参数的取舍**：原草案想在 `Approver.Request` 加 `requireRole` 参数，
深化后发现这个信息其实应该来自 `Gate.Decide` 而不是硬编码在调用 `Request` 的地方——
`kernel/session.Agent.execTool` 现在从 `Gate.Decide` 拿到的 `reason` 字符串已经在
rbac 模式下写明"需要具备审批角色的用户确认"（docs/TEAM_PROFILE.md 第3.1节的落地
记录），但这只是人类可读的文本，不是机器可判断的角色名。真要做"按角色过滤谁能批准
这一条"，`api.PolicyFunc` 的返回值需要在 `string`（reason）之外再带一个机器可读的
角色要求——这触及 `api.Action`/`PolicyFunc` 的签名，影响面比 `Approver.Resolve` 本身
大得多，这次设计不展开，留一个清晰的待办：**"按角色过滤批准权限"需要先给
`PolicyFunc`/`Gate.Decide` 补一个结构化的角色要求
更底层、范围更大的前置工作，不应该被当成 `Approver` 的局部改动**。

### 3.4 "看不到对方数据"意味着 Store 查询要按用户过滤（深化设计，更新了一处过时表述）

12.1.1 节判断标准第二条（"不同人之间需要互相看不到对方的 job/数据"）如果要落地，需要增加
一个隐式的 "owner" 过滤维度。**这一节原来写的是"改 `api.Store` 接口"，现在要更正**：
第2.1节落地时已经证实代码库里没有一个叫 `api.Store` 的大接口，真实存在的是好几个各自
覆盖消费者自己方法子集的小接口（`loop.JobStore`、`kernel/eventlog.Backend`、
`plugins/facts.Backend`、`plugins/orchestrate/dag.StepSaver`、`plugins/llm/bandit.StateStore`/
`DecisionSink`）——owner 过滤要触及的不是"一个接口"，是"全部这些小接口背后共享的同一个
`*postgres.Store` 实例的查询方法"，影响面比最初设想的更分散：

- `loop.JobStore`（`JobStart`/`JobEnd`/`JobTask`/`LoadSteps`）：job 本身归谁，这是最
  直观的 owner 维度。
- `kernel/eventlog.Backend`（`AppendEvent`/`LoadEvents`）：会话事件日志理论上也该按
  job 的 owner 隔离——一个人不该能读到别人任务的会话日志细节（可能包含工具调用参数、
  模型回复原文，比任务结果本身更敏感）。这是**原设计完全没提到的一个真实缺口**：
  第3.4节最初只想着"job 本身"，没想到 resume 重放用的事件日志是另一张需要同样过滤
  的表，遗漏它会让 owner 隔离出现一个绕得过去的后门（通过读会话日志照样能看到别人
  任务的全部细节）。
- `facts.Backend`/`dag.StepSaver`/`bandit.StateStore`/`DecisionSink`：facts 和 steps
  本来就按 job 分表（`job` 是已有的查询维度之一），顺着 job 的 owner 一起过滤不需要
  额外设计；`bandit` 的决策日志/学习状态是全局的、不属于某个具体用户（LinUCB 的路由
  策略本来就该在所有用户之间共享学习，不应该按 owner 拆分），这两类不需要 owner 过滤，
  明确排除在外，不要为了"看起来统一"而给不需要隔离的数据也加过滤维度。

取舍如下（这部分和原设计一致，没有变化）：

- **不在 `Store` 接口方法签名里加 `ownerID` 参数**：这会污染 personal 场景下的每一次调用
  （永远传同一个值），且 personal 实现完全不需要这个概念。
- **改成 ctx 透传**，和现有 `api.WithJobID`/`api.JobIDFrom` 的模式完全一致：新增
  `api.WithOwner(ctx, userID)`/`api.OwnerFrom(ctx)`。`sqlite.Store` 的实现忽略它（personal
  场景不过滤）；`postgres.Store` 的实现在 `WHERE` 子句里加 `AND owner_id = $N`（owner 为空
  时退化成不过滤，兼容"team 部署但这条 job 不归任何人"的边界情况，比如系统自动触发的任务）。
- 这和 `docs/SEAMS.md` 里已经验证过的 job id 透传模式（`kernel/session.Agent.execTool`
  在调用工具前注入）是同一套手法，不新增一种上下文传递方式，保持一致性。

## 4. 不做的事（明确排除，避免范围蔓延）

- **不实现 NATS/Redis 事件总线**：第 2.3 节已说明理由——现有协调需求用 `JobLock` 即可满足，
  没有真实存在的"多实例广播"需求驱动这个组件。
  - 如果以后出现这个需求，应该先补一份独立的设计文档说明具体场景，而不是现在预先造轮子。
- **不实现细粒度权限（比如"能批准 A 类操作但不能批准 B 类"的权限矩阵）**：12.4 节的
  "渐进授权"是独立的差距项，和 team profile 本身是两件事，混在一起会让这次设计发散。
  `User.Role` 目前只分三档（admin/approver/member），够用即止。
- **不做 team profile 下的多租户数据隔离之外的"组织"概念**（比如一个部署里有多个互相
  不认识的团队）——这超出了"升级判断标准"列出的场景（"一套部署给不同的人用"隐含的是
  同一个团队内部的多用户，不是 SaaS 多租户）。真要支持多租户是一次独立的、范围更大的设计。
- **不在这次设计里实现 OAuth 的具体 provider 接入代码**（Google/GitHub/企业 SSO 等）——
  `IdentityProvider` 接口定义好之后，具体接哪个 OAuth provider 是独立的小任务，不阻塞
  这次的架构性工作。
- **不在这次设计里选定 `plugins/frontend/ctl` 具体用哪种 HTTP 认证方式**（Bearer token
  还是 Basic Auth、token 怎么发放/轮换）——第3.2节深化部分已经指出"HTTP 控制端口需要
  认证钩子"是一个必须补的真实缺口，但"选哪种认证机制"是实现细节，不影响这次设计的
  架构性结论，留给真正实现这一步时再定。

## 5. 落地顺序建议

和前面几个阶段一致的原则："先改动范围小、能独立验证的部分，再做依赖它的后续工作"：

1. **`Store` 接口提取**（第2.1节，✅ 已完成）——实际做法和最初设想不同：没有在
   `kernel/api` 放一个大接口，改成延续既有的小接口模式，在 `loop` 包内定义只覆盖
   四个真实用到方法的 `JobStore` 接口（详见第2.1节的更新记录）。`kernel/coord` 新增
   `lock.go`/`lock_test.go`，`loop/app.go` 新增 `JobStore` 接口和五个单元测试
   （`app_resume_store_test.go`）。
2. **`JobLock` 接口 + personal 实现**（第2.3节，✅ 已完成）——同样和最初设想不同：
   没有复用 `loop.App.dagMu`/`runningDAGs`（两者语义不同，合并有死锁风险，见第2.3节
   更新记录），做成独立的 `coord.InProcessLock` 新类型，只接入 `App.Resume`。新增
   `app_joblock_test.go` 覆盖加锁拒绝/错误传播/nil 时跳过三种路径。
3. **`IdentityScope` 真正生效**（第3.1节，✅ 已完成）——和最初设想不同：没有改
   `api.Approver` 的方法签名加角色参数（那会牵连 `kernel/session`/`plugins/approval`/
   已有测试，范围过大），改成只让 `Gate.Decide` 在 `ApprovalScope == "rbac"` 且工具
   未声明策略时返回不同的 `reason` 字符串。新增 `kernel/perm/gate_test.go`（这个包之前
   零测试覆盖）。`main.go` 目前只构造 `PersonalIdentity()`，没有暴露切到 rbac 的开关
   ——没有 `IdentityProvider` 之前加这个开关只是摆设，详见第3.1节更新记录。
4. 以上三步做完、本地验证通过之后，才考虑引入 Postgres 依赖（第2.2节）——这一步需要
   Go 工具链能跑 `go get`，在当前开发环境做不到（和 OpenTelemetry 那次的限制一样），
   如果用户要继续这部分，需要在有 Go 工具链的环境里进行，这里只能准备好接口和设计。
5. **（设计已深化，代码未开始）** `IdentityProvider` 的 team 实现（第3.2节）和审批
   流程改动（第3.3节）依赖 Postgres 的 `users` 表，所以排在第 4 步之后。深化时发现
   两处原设计没覆盖的真实缺口：① `approval.Verdict.By` 字段已经存在但从来没被真正
   赋值过身份（目前硬编码成字符串 `"user"`），`IdentityProvider` 落地后应该填进去，
   不需要加新字段；② `plugins/frontend/ctl` 的 HTTP 控制端口完全没有身份校验，
   仅在 Go 类型层面加 `IdentityProvider` 不会真正生效，必须同时在 HTTP 处理器里加
   认证钩子，否则 RBAC 逻辑从 HTTP 层面就能被绕过。`Approver.Resolve` 的角色校验
   选择放在调用方（`ctl.Server`）而不是改 `Approver` 自己的签名，避免把"请求生命周期
   管理"和"权限校验"两种职责混进同一个类型。
6. **（设计已深化，代码未开始）** owner 过滤（第3.4节）是最后一步，依赖前面所有组件
   都到位。深化时发现影响面比最初设想的更分散——不是改一个 `Store` 接口，是
   `loop.JobStore`/`kernel/eventlog.Backend`/`facts.Backend` 等好几个小接口背后
   共享的同一个 `*postgres.Store` 实例；`eventlog.Backend`（会话事件日志）是原设计
   完全没提到的一个真实缺口——日志可能包含比任务结果本身更敏感的工具调用参数/模型
   回复原文，遗漏它会让 owner 隔离出现一个绕得过去的后门。`bandit` 的决策日志/学习
   状态明确排除在过滤范围外（本来就该在用户间共享学习，不属于某个具体用户）。

前三步都已经完成并通过静态验证（括号平衡、导入依赖图、接口签名核对——环境里没有 Go
工具链，无法跑 `go build`/`go test` 真实验证，按项目约定如实标注）。协调轴
（`LOOM_COORD_PROFILE`）和身份轴（`LOOM_AUTH_PROFILE`）两个环境变量本身**还没有接入
`main.go`**——目前两条轴的"开关"只存在于代码接口能力里，没有命令行/环境变量能真的拨动
它们，这是第 4 步之后才会做的事（需要 `IdentityProvider` 落地才有实际意义）。第 4 步起需要真实的
Postgres 环境和 Go 工具链才能验证，按用户环境情况决定什么时候做。
