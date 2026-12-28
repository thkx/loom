// Package api 定义内核对插件公开的稳定类型（v1）。
// 规则（见设计文档第 3 节）：kernel/ 不 import 任何 plugins/，
// 也不出现任何具体模型、工具、存储的名字；本文件里的类型是插件和内核之间的唯一契约。
package api

import (
	"context"
	"encoding/json"
	"time"
)

// ---------------- Job ID 透传 ----------------

// jobIDKey 是 ctx 里存放当前任务/会话 ID 的 key。工具的 Fn 可以用 JobIDFrom(ctx) 拿到它，
// 而不用自己另外设计一套"把 job id 塞进参数"的办法——文档第 13.3 节提到会话日志要作为
// 唯一事实源，job id 透传是迈向那个方向的最小一步：至少先让"这次调用属于哪个任务"
// 这件事本身是可追踪的。kernel/session.Agent.execTool 在调用每个工具前设置它。
type jobIDKeyType struct{}

var jobIDKey = jobIDKeyType{}

func WithJobID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, jobIDKey, id)
}

// JobIDFrom 取出当前任务 ID；没设置过就返回空字符串（调用方要能接受"没有 job 概念"的调用，
// 比如校验者的独立模型调用，或者脱离会话的直接测试）。
func JobIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(jobIDKey).(string)
	return id
}

// sessionIDKeyType stores the durable event-log session identity for the current tool invocation.
type sessionIDKeyType struct{}

// WithSessionID attaches the durable session identity to a tool context.
func WithSessionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionIDKeyType{}, id)
}

// SessionIDFrom returns the durable session identity, or an empty string when unavailable.
func SessionIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKeyType{}).(string)
	return id
}

// toolCallIDKeyType stores the model-issued identity of the current tool invocation.
type toolCallIDKeyType struct{}

func WithToolCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, toolCallIDKeyType{}, id)
}

// ToolCallIDFrom returns the current model-issued tool-call ID, or an empty string.
func ToolCallIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(toolCallIDKeyType{}).(string)
	return id
}

// ---------------- 模型消息（原 agentflow internal/llm.Message 等） ----------------

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolDef struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Request struct {
	Route       string    `json:"route"` // 逻辑路由名，由 model.router 插件解析成具体模型链
	Messages    []Message `json:"messages"`
	Tools       []ToolDef `json:"tools,omitempty"`
	Temperature float32   `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
}

type Usage struct {
	Prompt              int
	Completion          int
	TokenUsageAvailable bool

	// CacheHit and CacheMiss are subsets of Prompt, not additional tokens.
	// CacheUsageAvailable distinguishes unsupported/unreported cache metrics from zero.
	CacheHit                int
	CacheMiss               int
	CacheUsageAvailable     bool
	Reasoning               int
	ReasoningUsageAvailable bool
}

// UsageAccounting is the immutable billing projection attached to a provider response.
// It lets the durable session event recover a Usage row if the observer write was lost.
type UsageAccounting struct {
	CallID       string  `json:"call_id"`
	Route        string  `json:"route"`
	Model        string  `json:"model"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	CostKnown    bool    `json:"cost_known"`
	Estimated    bool    `json:"estimated"`
}

type Response struct {
	Accounting   *UsageAccounting
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
	Model        string // 实际使用的模型别名，用于追踪和缓存指纹
}

// ---------------- 工具 ----------------

// Tool 是一个可被 Agent 调用的工具。Irreversible/Idempotent 供 selfheal、权限网关使用（见文档第 11 节）。
// DefaultAction 是这个工具"所属插件"的默认判定（文档第 3.4 节"工具所属的包先判定"）：
// 只读工具应该声明 Allow，写入/执行类工具应该声明 Confirm，不声明时权限网关按 Confirm 处理
// ——对应 agentflow 的教训（分析项目却被运行起来），默认偏保守而不是默认放行。
type Tool struct {
	Name          string
	Description   string
	Schema        string // JSON Schema
	Fn            func(ctx context.Context, args json.RawMessage) (string, error)
	Irreversible  bool   // true：不能被自愈/重试链路自动重跑，只能人工确认后再执行一次
	Idempotent    bool   // true：可以安全重跑（覆盖式写入等）
	DefaultAction Action // 所属插件对这个工具的默认判定；零值 Action(0)==Allow，所以显式判断要用下面的 Declared
	Declared      bool   // true 表示 DefaultAction 是插件主动声明的，false 表示没声明（网关按 Confirm 处理）
	// ReadOnly 标记这个工具本身完全没有副作用（不写文件、不执行命令、不改任何共享
	// 状态），供 Plan Mode 用（见 kernel/perm.Gate.Decide、docs/PLAN_MODE.md）。
	//
	// 故意不是用 DefaultAction == Allow 代替：那条规则回答的是"正常模式下需要人工
	// 确认吗"，不是"有没有副作用"——`plugins/pack/research.putFactTool` 就是一个
	// 真实反例，它会写入任务的共享 FactStore，却声明 DefaultAction: Allow（因为
	// 写自己任务的 scratch 黑板在正常模式下不需要用户确认）。如果 Plan Mode 复用
	// DefaultAction == Allow 当"只读"的判断依据，put_fact 会在 Plan Mode 下被
	// 允许执行，而 Plan Mode 的设计意图恰恰是"这段时间绝对不产生任何副作用"——
	// 这正是用户指出 Plan Mode 设计问题时隐含的风险类别，所以单独加一个字段，
	// 不跟 DefaultAction 的语义混在一起。
	//
	// 没有声明（零值 false）的工具默认被当成有副作用——和 DefaultAction 的
	// "不声明就从严"是同一个保守原则。
	ReadOnly bool
}

// Action 是权限网关对一次工具调用的判定
type Action int

const (
	Allow Action = iota
	Confirm
	Deny
)

// PolicyFunc 返回判定结果和原因
type PolicyFunc func(tool string, args json.RawMessage) (Action, string)

// ---------------- Agent 定义 ----------------

type AgentDef struct {
	Name        string
	Description string
	Route       string // 路由名，"auto" 表示由意图分档/分类器决定
	MaxSteps    int
	BudgetUSD   float64
	Tools       []string
	Approval    bool
	System      string
	Temp        float32 // 0 表示用模型默认值
}

// ---------------- Env：核心向插件提供的运行环境 ----------------

// Env 复用 agentflow 的 domain.Env 思路：字段可能为 nil（例如只取工具定义时），
// 使用者要自行判断。核心通过它把能力下发给场景包，而不是让场景包直接 import 具体实现。
type Env struct {
	Exec     Executor
	Asker    Asker
	Facts    FactStore
	Searcher Searcher
	Fetcher  Fetcher
}

type Executor interface {
	Run(ctx context.Context, dir, cmd string, args []string) (stdout, stderr string, err error)
	Isolated() bool
}

type Asker interface {
	Ask(ctx context.Context, job, agent, text string, options []string) (string, error)
}

// Approver 是审批确认的统一接口（见 plugins/approval 的实现）。kernel/session 只依赖这个接口，
// 不 import 具体的审批插件——这样审批 UI（CLI 阻塞等待 / Web 推送通知）都可以替换实现而不改内核。
type Approver interface {
	// Request 阻塞直到被批准、拒绝、超时或 ctx 取消；approved=false 且 err==nil 表示被明确拒绝。
	Request(ctx context.Context, job, agent, tool, args, reason string) (approved bool, note string, err error)
}

type Fact struct {
	Key     string          `json:"key"`
	Value   json.RawMessage `json:"value"`
	Source  string          `json:"source,omitempty"`
	Agent   string          `json:"agent,omitempty"`
	Version int             `json:"version"`
}

// FactStore 是任务内共享的带版本号黑板（原 domain.FactStore）。
// 第 13.3 节规划：未来会降级成会话日志之上的索引视图，而不是独立事实源；
// 现在先保留独立实现，接口不变，方便以后替换。
type FactStore interface {
	Put(ctx context.Context, job string, f Fact) (version int, err error)
	Get(ctx context.Context, job, key string) (Fact, bool, error)
	List(ctx context.Context, job, prefix string) ([]Fact, error)
}

type SearchResult struct {
	Title, URL, Snippet string
}

type Searcher interface {
	Search(ctx context.Context, query string, n int) ([]SearchResult, error)
}

// MemoryEvidenceKind identifies the authoritative source behind a retrieval hit.
type MemoryEvidenceKind string

const (
	MemoryEvidenceSessionEvent MemoryEvidenceKind = "session_event"
	MemoryEvidenceArtifact     MemoryEvidenceKind = "artifact"
)

// ArtifactMemoryEvidence identifies an Artifact without pretending it is a SessionEvent.
// Content excerpts are added only by an explicitly enabled, policy-versioned projection.
type ArtifactMemoryEvidence struct {
	WorkspaceID string    `json:"workspace_id"`
	RefID       string    `json:"ref_id"`
	SHA256      string    `json:"sha256"`
	SourcePath  string    `json:"source_path"`
	FileName    string    `json:"file_name"`
	CapturedAt  time.Time `json:"captured_at"`
}

// MemoryHit is a workspace-scoped retrieval result. Payload is a redacted search
// projection, not the authoritative raw SessionEvent or Artifact content. Use the
// source identifiers to locate authoritative records through their owning APIs;
// never use a MemoryHit as replay input or as proof of execution.
type MemoryHit struct {
	EvidenceKind MemoryEvidenceKind      `json:"evidence_kind,omitempty"`
	SourceID     string                  `json:"source_id,omitempty"`
	Artifact     *ArtifactMemoryEvidence `json:"artifact,omitempty"`
	JobID        string                  `json:"job_id"`
	EventID      string                  `json:"event_id"`
	SessionID    string                  `json:"session_id"`
	Seq          int                     `json:"seq"`
	Kind         string                  `json:"kind"`
	Time         time.Time               `json:"time"`
	Payload      string                  `json:"payload"`
	Rank         float64                 `json:"rank"`
}

// MemorySearcher returns workspace-scoped, redacted retrieval projections.
// Implementations must enforce workspace isolation before returning any source record.
// Results are discovery/context evidence only, not authoritative replay data; callers
// must preserve the provenance fields and use the owning source API for raw records.
type MemorySearcher interface {
	Search(ctx context.Context, workspaceID, query string, limit int) ([]MemoryHit, error)
}

type Page struct {
	URL, FinalURL, Title, Text string
	Status                     int
	Truncated                  bool
}

type Fetcher interface {
	Fetch(ctx context.Context, url string) (Page, error)
}

// ---------------- 会话事件日志（docs/SESSION_LOG.md） ----------------

// SessionEventKind 区分一条会话事件记录的是什么（docs/SESSION_LOG.md 第2.1节）。
// 五种粒度（用户输入/模型调用/工具调用开始/工具调用结果/步数边界）对应当前已知的消费场景
// （调试、resume 恢复步骤内部历史）；更细的粒度（比如流式 token）目前没有消费者在等，
// 不提前做——这是 docs/TEAM_PROFILE.md 里 JobStore 教训的延续：先看真实需要什么。
type SessionEventKind string

const (
	EventUserInput                SessionEventKind = "user_input"                 // 用户/上游传入的消息（包括 Steer/Queue）
	EventModelCall                SessionEventKind = "model_call"                 // 一次模型请求+响应
	EventToolCall                 SessionEventKind = "tool_call"                  // 一次工具调用+结果（含被拒绝/被审批的情况）
	EventToolAttemptStarted       SessionEventKind = "tool_attempt_started"       // 工具函数调用前持久化的执行意图
	EventToolAttemptReconciled    SessionEventKind = "tool_attempt_reconciled"    // 操作员核对未知工具结果
	EventStaleExecutionReconciled SessionEventKind = "stale_execution_reconciled" // 操作员核对 Steer 前的整体执行结果
	EventStepBoundary             SessionEventKind = "step_boundary"              // ReAct 循环的步数边界，供回放时定位
)

// SessionEvent 是会话日志里的一条记录。Payload 的具体结构由 Kind 决定（docs/SESSION_LOG.md
// 第2.1节列了六种 Kind 各自的字段），这里用 json.RawMessage 而不是针对每种 Kind 定义具体
// 结构体字段，是因为调用方（kernel/eventlog.Logger）负责按 Kind 组装/解析 Payload——
// SessionEvent 本身只是日志条目的壳，不需要在 kernel/api 里重复定义每种 Kind 的 payload 形状，
// 那样会让这个包膨胀，且每加一种 Kind 都要改 kernel/api。
type SessionEvent struct {
	ID        string
	SessionID string // 对应 kernel/session.Session.ID；子会话用 "job:step" 这种复合 ID
	TraceID   string // active execution trace; empty for untraced/legacy events
	SpanID    string // active execution span; empty for untraced/legacy events
	Seq       int    // 同一 SessionID 内的序号，从 0 开始；回放按它排序，不依赖时间戳精度
	Kind      SessionEventKind
	Time      time.Time
	Payload   json.RawMessage
}

// SessionLog 是会话事件日志的持久化接口（docs/SESSION_LOG.md 第2.2节）。只有 Append/Load
// 两个方法——先验证这两个方法够不够用，不提前设计范围查询/分页等暂时没有消费者的能力。
type SessionLog interface {
	Append(ctx context.Context, e SessionEvent) error
	// Load 按 SessionID 读出全部事件，按 Seq 升序。一个会话的事件量级不会大到需要分页；
	// 真的出现那种量级是另一个需要专门解决的问题，不是这个接口现在要考虑的。
	Load(ctx context.Context, sessionID string) ([]SessionEvent, error)
}

// ---------------- selfheal 异常检测（docs/SELFHEAL.md） ----------------

// AnomalyKind 标识一条检测规则命中的异常类型。三种取值对应 docs/SELFHEAL.md 第2节
// 核实后确认"有真实数据支撑"的三类规则——不是设计文档第11节原方案的全部四种信号，
// "偏离目标"和"状态不一致"那两种需要的数据/能力现在都不存在，这次没有为它们预留
// 占位的 Kind 常量（加了常量却没有规则会产生它，就是又一个"接口占位但逻辑没跟上"
// 的死代码，这个项目已经见过太多次这种模式，不重复犯）。
type AnomalyKind string

const (
	AnomalyConsecutiveToolFailure AnomalyKind = "consecutive_tool_failure"
	AnomalyTokenSpike             AnomalyKind = "token_spike"
	AnomalySlowStep               AnomalyKind = "slow_step"
)

// AnomalySignal 是一条检测规则命中时的结果。Description 是给人看的（selfheal 决策层
// 会把它拼进注入给模型的 Steer 消息里，见 docs/SELFHEAL.md 第4节），Evidence 是给
// 调试/日志用的结构化细节（比如连续失败的工具名和次数），两者分开是因为前者要读起来
// 像一句话，后者要能被程序进一步处理（比如以后真的要做分级决策，会从这里取数据，
// 不用重新解析 Description 的自然语言）。
type AnomalySignal struct {
	Kind        AnomalyKind
	SessionID   string
	Description string
	Evidence    map[string]any
}

// ---------------- 身份（docs/TEAM_PROFILE.md 第3.2节） ----------------

// User 是一个经过身份校验的用户。Role 这次只定义三个值（"admin"/"approver"/"member"），
// 不是枚举类型——和 api.Action 不同，这里故意用裸字符串：角色集合在 team 部署落地前
// 还会怎么演化不确定，用字符串比用 Go 常量更容易在不改接口签名的前提下扩展新角色。
type User struct {
	ID   string
	Name string
	Role string // "admin" | "approver" | "member"
}

// IdentityProvider 校验凭据、判断一个用户能不能批准某次操作。personal 实现见
// kernel/perm.ImplicitIdentity（永远返回同一个固定用户，不校验凭据——这是现有行为
// 的显式化，不是新行为）；team 实现（plugins/auth/basic 等）这次没有展开，见
// docs/TEAM_PROFILE.md 第2.2节"Postgres 存储实现本身因为需要新依赖而推迟"的同一个
// 理由——团队身份系统的持久化通常也需要一个真正的用户表，这次先把接口和 personal
// 实现落地，team 实现留给有 Postgres 的时候一起做。
type IdentityProvider interface {
	// Authenticate 校验凭据（具体方式由实现决定：password hash、OAuth token 校验等）。
	Authenticate(ctx context.Context, credential string) (User, error)
	// CanApprove 该用户能否批准某个工具/风险级别的操作。
	CanApprove(ctx context.Context, user User, tool string) (bool, error)
}
