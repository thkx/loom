# D3：执行控制台 UI 设计基线

状态：D3 执行详情与 Home 首个可提交入口已实现；基于 D1 只读 ExecutionView 和 D2 GET /execution?job=<id>。Home 当前提供目标提交和最近任务入口，不代表完整的资源管理/配置/任务控制台已完成。

## 1. 产品目标

第一次接触 Loom 的用户应能理解：Loom 接收目标并自主组织执行；用户不需要预先选择 Agent 数量、模型或 Workflow。执行期间，用户能看懂目标进度、Agent 分工、阻塞原因和交付证据。

D3 的近期目标是让已有执行过程可观察，而不是提前实现完整的目标创建、资源管理或任务控制产品。

Agent 级可观测性是 Runtime 基础能力，覆盖持久化执行事实、父子 Trace、结构化决策摘要和可靠运行指标。现有 Session Event / `kernel/trace` / ExecutionView 应作为统一基础；完整审计和交付顺序见 [Agent Observability 基线](AGENT_OBSERVABILITY.md)。

## 2. 信息架构

### Home（首个可提交入口已实现）

- 首页 / 和 /ui 提供目标输入框，说明 Loom 会负责后续规划和 Agent 组织；用户不必先选择 Agent 或 Workflow。
- 提交通过浏览器表单 POST /jobs，复用现有持久化队列入口；成功后 303 跳转到对应执行详情。
- 首页展示当前 workspace 最近 10 个 Job，队列/运行中时每 10 秒刷新；/ui/jobs 保留最近任务列表。
- 当前入口依赖本机 Worker；首次使用可从首页进入 `/ui/settings` 配置 OpenAI-compatible Provider、Base URL、API Key 和 Model ID，并进行连接测试。工作区选择、预算设置、需要人工处理事项的聚合仍未实现。
- 目标创建先限定在 Worker 当前绑定的单一 workspace，不在首页伪造跨工作区选择能力。

### Execution（D3 核心）

页面按用户理解顺序组织：

1. **目标摘要**：目标描述、Job 状态、创建/更新时间（仅显示数据源实际提供的字段）。
2. **进度与状态**：展示真实持久化任务状态；不能用任务数量比例冒充百分比进度。若没有可靠百分比，显示状态分布和阶段说明。
3. **Agent 与任务**：按委派 invocation 分组展示任务、依赖、child Job 状态和报告。主 Agent 与子 Agent 的关系必须来自 ExecutionView，不从前端推断。
4. **活动时间线**：消费 ExecutionView 已提供的事件摘要，按持久化顺序展示；刷新不得在客户端重复追加事件。
5. **结果与完整性**：展示结构化报告、未解决问题和 integrity issues；不把缺失数据解释成成功。
6. **资源用量**：只有在模型调用 Usage 被可靠采集并持久化后才展示真实数据。D3 可以预留信息架构位置，但没有数据时不显示虚构的数字或 0%。

### Insights（后续阶段）

跨 Job 的 Token、缓存、模型、成本和质量趋势属于独立分析能力，不应混进 D3 的单个 Job 页面，也不应在 Usage 数据源尚未完整时展示。

## 3. 交互原则

- Go 服务端模板渲染，不引入 SPA 状态管理。
- 页面是 ExecutionView 的只读消费者；ExecutionView / Job / Event Log / delegation store 仍是事实来源。
- 当前首版在 queued/claimed/running 状态下使用 15 秒整页刷新；尚未实现 htmx 局部轮询或刷新失败时保留旧片段。后续若引入局部刷新，必须继续以服务端 ExecutionView 为唯一事实来源，并测试重复刷新不会造成事件重复或状态漂移。
- 当前整页刷新失败时由浏览器处理请求失败；更细致的更新时间/错误提示属于后续 UX 改进。不得把请求失败解释为“没有活动”。
- 不暴露原始 Prompt、内部模型调用正文、工具参数或工具原始输出；单独持久化的父 Job 最终交付结果可在认证后的本地执行页展示，不能从 SessionEvent 原文复制。
- 页面路由复用现有控制服务的 loopback 监听和认证边界。不得新增 wildcard/LAN 监听，不得绕过 IdentityProvider。
- 所有状态变更（审批、Steer、取消、恢复）暂不由 D3 只读页面实现，后续阶段逐项接入现有控制 API 和权限语义。

## 4. Token 与缓存统计原则

统一 Usage 统计未来以每次真实模型调用为基础记录，再按 Job、Agent、Provider、Model 聚合：

- input / output tokens；
- cache hit / cache miss tokens（属于 input 的细分，不重复计入 total）；
- reasoning tokens（Provider 支持时）；
- provider/model、Agent 和 Job 归属；
- usage source / availability，区分 Provider 返回、估算、不支持和缺失；
- 价格版本与费用计算依据（仅在可靠价格数据存在时）。

父 Agent 的聚合统计不能再次与子 Agent 统计相加；不能把未提供的 Usage 显示为 0。缓存命中率只在 hit 与 miss 数据均有效且分母大于零时计算。Provider 原始差异应保留，通用字段不可表达的内容放入受控扩展字段。

D3 不虚构 Usage 数据，也不为 UI 临时估算 Token。先审查并补齐模型调用链的采集与持久化，再显示统计。

## 5. 视觉与响应式布局

- 桌面：窄侧栏/顶部导航 + 主执行内容；资源与人工介入信息作为次级区域。
- 移动端：单列堆叠，任务卡片可展开；不依赖横向拖拽 DAG。
- 状态颜色只表达状态，不用装饰性图表制造精确感。
- Agent 数量和任务数量动态变化；不能以固定 Agent 卡片数作为布局前提。
- 空状态应解释如何开始；但在只读控制服务尚无目标创建能力时，提供清楚的入口说明，而不是伪造可提交表单。

## 6. 实施顺序与验收

### D3-A：页面服务与执行详情骨架

- 为现有 loopback 控制服务增加服务端渲染页面。
- 页面通过同一 App.ExecutionView 读取数据，不维护第二份状态。
- 测试路由、认证、错误状态、HTML 渲染和真实 SQLite-backed ExecutionView。

### D3-B：任务/Agent 与时间线

- 动态渲染多个 invocation 和任意数量任务。
- 正确表达依赖、运行状态、报告和完整性问题。
- 当前实现尚未使用 htmx 局部轮询；若后续实现局部刷新，必须覆盖重复刷新、事件去重和失败状态保留。

### D3-C：Usage 数据能力评估与展示接入

- 先验证 Provider 返回字段和现有持久化链路。
- 数据缺失时明确显示不可用；不推断、不重复计数。
- Cache hit/miss 是 input 的细分。

### D4-A：Autonomous Workspace 首页与目标提交（首版已实现）

- 在 Worker 的 loopback SubmissionServer 增加 / 和 /ui 首页。
- 浏览器表单与 JSON POST /jobs 共用同一校验和 durable reservation；表单成功后跳转到该 Job 的执行详情。
- 首页仅展示当前 workspace 最近 10 个任务，并在存在 queued/claimed/running Job 时刷新；不自行维护任务状态。
- 不让用户预选 Agent 数量、Agent 类型或 Workflow；不提供跨 workspace 选择。Provider/Model/API Key 本地设置已在独立 D4-B 切片实现，详见运维文档。
- 自动化覆盖首页路由、表单验证、队列持久化、跳转、workspace 隔离和刷新行为。

### D4-C：父 Job 最终交付结果展示（已实现）

- 只读取 jobs.result 中已持久化的父 Job 最终结果；仅接受 JSON string，不把未知结构直接序列化展示。
- 仅在认证后的 loopback 执行页展示，HTML 自动转义，长度限制 64 KiB。
- 不扩展公共 JSON Execution API，不暴露任务目标、内部事件模型正文、子任务报告或错误详情。
- 测试覆盖 SQLite 重启重建、HTML 转义、公共 API 脱敏和 Chromium 首次使用闭环。
- 当前执行页显示 Parent Job 的 Artifact publication ledger，并提供受限下载入口。下载只对 accepted 记录开放；请求需匹配 Parent、Tool Call、Task、Child、Artifact Ref 和目标路径的完整身份，重新验证 Workspace/Child 归属、Artifact SHA-256 与大小，限制单次下载 32 MiB，并使用 attachment、no-store 和 nosniff 响应。Ledger 是历史发布证据，不保证 Workspace 目标文件当前仍存在或未被修改。下载入口有路由和安全回归测试；浏览器目标提交到 Artifact 下载的完整单一 E2E 仍待实现与验收。

### D4-B：首次使用与本地 Provider/Model 设置（已实现于 PR #94）

- 首页检测 API Key 是否配置；未配置时引导到设置页并阻止浏览器提交目标。
- 设置页只支持 OpenAI-compatible Provider，提供 Base URL、API Key、Model ID、密钥保留和连接测试。
- 本地密钥存于 OS 用户配置目录，不进入工作区、Job/Event 或 HTML；环境变量覆盖时设置页只读。
- 保存后通过 `Router.Apply` 原子替换运行时路由，后续调用无需重启 Worker。
- 测试覆盖本地持久化、密钥脱敏、环境覆盖、连接测试和 same-origin 请求保护。

### 验收原则

1. 页面显示与只读 ExecutionView 一致，刷新和重启后不产生第二份状态。
2. 多次委派、动态任务数、部分完成、失败、取消和完整性问题都能正确呈现。
3. 认证和 loopback 安全边界不弱化。
4. 页面不暴露 D1 明确排除的原始模型/工具内容。
5. 无 Usage 时不显示伪造 Token、缓存命中率或费用。
6. 自动化测试覆盖模板、路由、刷新片段和 SQLite-backed 视图。

## 7. 明确不做

- 不在 D3 实现可视化 Workflow 编辑器。
- 不固定 Agent 数量或预设任务结构。
- 不把页面进度条百分比当成执行事实。
- 不新增前端状态数据库。
- 不在 D3 把 loopback 控制 API 暴露到局域网或公网。
- 不在 Usage 证据不足时显示估算成本或缓存命中率。
