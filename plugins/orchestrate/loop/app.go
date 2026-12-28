// Package loop 提供 personal profile 的顶层编排（M3 版本）：
// 意图分档（Tier0 直答 / Tier1 单 Agent / Tier3 动态 DAG）、DAG 执行、
// 失败后 replan、进程重启后 resume、以及 Steer 触发的"受影响节点重跑"（文档第 4/5 节）。
//
// Store 字段类型是本包自己声明的 JobStore 接口，不是裸的 *sqlite.Store（见接口定义处的
// 注释）；JobLock 字段是 team profile 协调轴的 Seam（docs/TEAM_PROFILE.md 第2.3节），
// personal 默认是 kernel/coord.InProcessLock，distributed 场景换成跨进程实现时，这个包
// 不需要改一行代码，只是装配时传入不同的 Locker。
//
// Tier2（模板 DAG）在骨架版本里还没有模板存储和加载器，先把它当作 Tier3 处理——
// 两者共用同一个 Executor，符合文档第 5.2 节"双轨执行引擎用同一套结构"的设计，
// 后续补模板加载器时只需要多一个 Plan 来源，不用改 Executor。
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	mathrand "math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/orchestrate/planner"
	"github.com/thkx/loom/plugins/refine"
)

// JobStore 是 App 依赖的最小存储能力：开始/结束一个任务、查任务原始描述、读写 DAG 步骤状态
// （用于 resume）。方法签名原样照抄 *sqlite.Store 当前已有的方法——这是一次不改变行为的
// 接口提取（docs/TEAM_PROFILE.md 第2.1节落地顺序第①步），不是重新设计存储层：sqlite.Store
// 隐式满足这个接口（Go 不需要显式 implements 声明），personal profile 下继续是唯一实现。
//
// 命名和放置的位置延续了这个代码库已有的做法（dag.StepSaver、facts.Backend、
// bandit.StateStore 都是"消费者按自己需要定义小接口"，不是塞进一个大一统的 api.Store ——
// Store 的全部方法集[JobStart/JobEnd/RecordUsage/SaveStep/LoadSteps/JobTask/Put/Get/
// ListFacts/SaveState/LoadState/Close/Recover/WriteDecision/ReadDecisions/DecisionRoutes]
// 分散在好几个各自独立的小接口里，App 只声明自己真正用到的四个方法，不多要）。
// RecordUsage 没有被任何消费者调用过（已核实），不纳入这个接口；Recover 是 sqlite
// 专属的崩溃恢复语义，main.go 按具体类型调用，同样不纳入。
//
// SaveStep 这次补上——真实的 go build 报错发现 buildExecutor 把 a.Store 直接赋给
// dag.Executor.Saver（类型是 dag.StepSaver，要求 SaveStep+LoadSteps 两个方法），
// JobStore 当初只抄了四个"App 自己用到的方法"，没有核对 a.Store 在别的地方还会被
// 当作另一个接口使用——引入 JobStore 这一步静态审查没有抓到这个用法，是真实的
// 回归，不是设计上故意的取舍。
type JobStore interface {
	JobStart(id, task, workspaceID, workspacePath string) error
	JobEnd(id, status string, spent float64, result any, errMsg string) error
	JobTask(id string) (string, error)
	JobExecutionMode(id string) (string, error)
	JobWorkspace(id string) (workspaceID, workspacePath string, err error)
	LoadSteps(job string) (map[string]dag.StepRow, error)
	SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error
}

type App struct {
	WorkspaceID   string
	WorkspacePath string
	Host          *plugin.Host
	Router        *router.Router
	Store         JobStore
	Gate          *perm.Gate
	Sess          *session.Registry
	Classify      *intent.Classifier
	Plan          *planner.Planner
	Approver      *approval.Approver // 为 nil 时 Confirm 类工具会直接被拒绝（见 kernel/session.Agent.Approver）

	// MaxReplan 限制 replan 次数，避免无限循环（文档第 11.2 节 Level 2 的护栏）。
	MaxReplan int
	// Delegation budgets are runtime safety guards, not a fixed product-level Agent count.
	// Zero selects conservative defaults; callers may tune them for the available resources.
	MaxDelegationTasks    int
	MaxConcurrentChildren int
	// MaxConcurrentTools bounds parallel tool calls per Agent; zero uses the session default.
	MaxConcurrentTools int
	// ReviewedAgents 给某些 agent 配一个"生成→校验→修改"循环版本，DAG 的 Planner 可以把
	// 步骤的 agent 字段直接指成这个名字（比如 "coder_reviewed"），其余用法和普通 agent
	// 完全一样（文档第 5.2 节"双轨执行引擎用同一套结构"）。key 是暴露给 Planner 的 agent 名字。
	ReviewedAgents map[string]ReviewConfig

	// JobLock protects every durable Job execution entry point: newly-created parent Jobs,
	// parent Resume, delegated child execution, direct child Resume, and operator Reconcile.
	// Production CLI wiring uses one database-derived FileLock instance across these paths.
	JobLock coord.Locker

	// BuildChildTools allocates a durable Child execution root and returns fresh tools bound to it.
	// The host owns filesystem policy; the loop only binds the returned capabilities to the Child Agent.
	BuildChildTools func(context.Context, string, string, string) (map[string]*api.Tool, error)

	// Host-owned artifact handoff. References are collected per Child Job;
	// reads and acceptance are authorized against the current Parent Job.
	CollectChildArtifacts         func(context.Context, string) ([]delegation.Artifact, error)
	ReadChildArtifact             func(context.Context, string) (string, error)
	AcceptChildArtifact           func(context.Context, string, string) (string, error)
	RecordChildReview             func(context.Context, string, string, string, string, string) (string, error)
	RecordChildVerificationReview func(context.Context, string, string, string, string, string, string) (string, error)
	RunChildVerification          func(context.Context, string, string, string, string, []string) (string, error)
	RunChildVerificationSet       func(context.Context, string, []string, string, string, []string) (string, error)

	// EventLog 是会话事件日志的存储后端（docs/SESSION_LOG.md）。只要 Agent
	// 声明了工具，buildAgent 就要求此后端非 nil：工具调用前必须先持久化 attempt-start，
	// 否则崩溃恢复无法区分“未执行”和“副作用已发生但结果丢失”。无工具 Agent 不依赖它。
	// 类型是 eventlog.Backend 而不是 App.Store 复用的 JobStore——两者是同一个
	// *sqlite.Store 实例满足的两个不同的窄接口，分别覆盖各自消费者真正用到的方法，
	// 不合并成一个大接口（docs/TEAM_PROFILE.md 第2.1节的教训）。
	EventLog eventlog.Backend

	// runningDAGs 记录正在运行的 job -> *dag.DAG，供 Steer 定位当前执行计划。
	// replanningDAGs 标记初始持久化或 Replan 发布期间的短暂转换窗口；Steer 在此期间
	// 明确拒绝请求，避免操作尚未发布或已经过期的 DAG。两张表由 dagMu 共同保护。
	dagMu          sync.Mutex
	runningDAGs    map[string]*dag.DAG
	replanningDAGs map[string]bool
}

// SteerOptions 统一 Tier1（单 Agent）和 Tier3（DAG）两种任务的 Steer 参数。
// Text/Interrupt 对应 Tier1 的 Inbox（排队/转向/中断）；Step 对应 Tier3 的 Reset
// （重置某个步骤及其下游）。两者互斥：一个 jobID 在 Steer 时到底该走哪条路径，
// 由 App 内部查 runningDAGs 决定，调用方不需要、也不应该自己判断。
type SteerOptions struct {
	Text      string
	Interrupt bool
	Step      string
}

// ReviewConfig 描述一个"生成→校验"组合：Generator 是普通 agent 名字，
// Criteria 是校验标准提示词，Route 是校验用的模型路由（建议配和生成者不同的模型，
// 避免同一个模型自己审查自己）。
type ReviewConfig struct {
	Generator string
	Criteria  string
	Route     string
	MaxRounds int
	PassScore int
}

// RunTask 是顶层入口：先分档，再按档位走直答 / 单 Agent / DAG 三条路径。
func (a *App) RunTask(parent context.Context, agentName, task string) (string, error) {
	return a.runTask(parent, "", agentName, task, false)
}

// RunTaskWithID runs a new task under a caller-assigned Job ID. The execution
// path creates the durable Job row when execution begins.
func (a *App) RunTaskWithID(parent context.Context, jobID, agentName, task string) (string, error) {
	if strings.TrimSpace(jobID) == "" {
		return "", fmt.Errorf("job ID is required")
	}
	if strings.TrimSpace(task) == "" {
		return "", fmt.Errorf("task is required")
	}
	return a.runTask(parent, jobID, agentName, task, false)
}

// RunReservedTask executes a Job that has already been durably reserved and
// atomically claimed by a queue worker. The Job row must exist in running state;
// this method never inserts a second row. It is intentionally separate from
// RunTaskWithID so callers cannot accidentally treat an arbitrary ID as a
// pre-existing reservation.
func (a *App) RunReservedTask(parent context.Context, jobID, agentName, task string) (result string, retErr error) {
	if strings.TrimSpace(jobID) == "" {
		return "", fmt.Errorf("job ID is required")
	}
	if strings.TrimSpace(task) == "" {
		return "", fmt.Errorf("task is required")
	}
	releaseJobLock, err := a.acquireJobLock(parent, jobID, "run reserved")
	if err != nil {
		return "", err
	}
	defer func() {
		if err := releaseJobLock(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("run reserved %s: release Job lock: %w", jobID, err))
		}
	}()
	return a.runReservedTaskLocked(parent, jobID, agentName, task)
}

// RunReservedTaskWithLease starts a queue-reserved Job while the Worker retains
// the JobLock lease acquired before the durable queue claim. The caller owns
// releasing the lease after this method and all worker-side finalization return.
func (a *App) RunReservedTaskWithLease(parent context.Context, jobID, agentName, task string, lease *coord.JobLease) (string, error) {
	if !lease.ValidFor(jobID) {
		return "", fmt.Errorf("run reserved %s: caller does not hold a valid Job lock lease", jobID)
	}
	if strings.TrimSpace(task) == "" {
		return "", fmt.Errorf("task is required")
	}
	return a.runReservedTaskLocked(parent, jobID, agentName, task)
}

// runReservedTaskLocked assumes the caller already owns the JobLock.
func (a *App) runReservedTaskLocked(parent context.Context, jobID, agentName, task string) (string, error) {
	starter, ok := a.Store.(interface{ StartClaimedJob(string) error })
	if !ok {
		return "", fmt.Errorf("store cannot start a claimed Job")
	}
	if err := starter.StartClaimedJob(jobID); err != nil {
		return "", err
	}
	return a.runTask(parent, jobID, agentName, task, true)
}

func (a *App) runTask(parent context.Context, jobID, agentName, task string, reserved bool) (result string, retErr error) {
	// Keep classification and the resulting Job execution in one trace. The Job
	// span is created below, after classification chooses the execution path.
	parent, taskSpan := trace.Start(parent, "orchestrate.task", trace.Attr("job_id", jobID))
	defer taskSpan.End(retErr)

	tier := intent.Tier1Single
	var classificationTrace *intent.ClassificationTrace
	if a.Classify != nil {
		tier, classificationTrace = a.Classify.ClassifyWithTrace(parent, task)
	}
	// Classification may involve a model call. Do not start a Job after the
	// caller has cancelled while that call was in flight.
	if err := session.Checkpoint(parent); err != nil {
		if reserved && jobID != "" {
			return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
		}
		return "", err
	}
	switch tier {
	case intent.Tier0Direct:
		if jobID != "" {
			return a.runDirectWithIDMode(parent, jobID, task, classificationTrace, reserved)
		}
		return a.runDirect(parent, task)
	default:
		// The top-level Agent is the orchestrator: for complex tasks it decides
		// whether to delegate, how many tasks to create, and how to integrate them.
		// Keep the DAG executor available for explicit/internal workflows, but do not
		// let a separate one-shot Planner pre-empt the parent Agent's decision.
		if jobID != "" {
			return a.runSingleAgentWithTraceAndIDMode(parent, jobID, agentName, task, classificationTrace, reserved)
		}
		return a.runSingleAgentWithTrace(parent, agentName, task, classificationTrace)
	}
}

// runDirect：Tier0，不带工具、不规划，直接问模型。
func (a *App) runDirect(ctx context.Context, task string) (string, error) {
	resp, err := a.Router.Do(ctx, api.Request{Route: "default", Messages: []api.Message{
		{Role: "system", Content: "直接简洁地回答用户的问题，不需要使用任何工具。"},
		{Role: "user", Content: task},
	}})
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

// runDirectWithID gives Tier0 direct responses the same durable Job identity and
// terminal lifecycle as Agent-backed tasks when invoked through RunTaskWithID.
func (a *App) runDirectWithID(parent context.Context, jobID, task string, trace *intent.ClassificationTrace) (string, error) {
	return a.runDirectWithIDMode(parent, jobID, task, trace, false)
}

func (a *App) runDirectWithIDMode(parent context.Context, jobID, task string, trace *intent.ClassificationTrace, reserved bool) (result string, retErr error) {
	if !reserved {
		releaseJobLock, err := a.acquireJobLock(parent, jobID, "run direct")
		if err != nil {
			return "", err
		}
		defer func() {
			if err := releaseJobLock(); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("run direct %s: release Job lock: %w", jobID, err))
			}
		}()
	}

	if !reserved {
		if err := a.Store.JobStart(jobID, task, a.WorkspaceID, a.WorkspacePath); err != nil {
			return "", err
		}
	}
	ctx, span, err := a.startJobTrace(parent, jobID, "orchestrate.job.direct", false)
	if err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, err)
	}
	defer span.End(retErr)
	ctx = api.WithJobID(ctx, jobID)
	if setter, ok := a.Store.(interface{ SetJobAgent(string, string) error }); ok {
		if err := setter.SetJobAgent(jobID, "direct"); err != nil {
			return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("persist direct Agent identity: %w", err))
		}
	}
	if err := a.logClassificationTrace(ctx, jobID, trace); err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("persist classifier usage: %w", err))
	}
	req := api.Request{Route: "default", Messages: []api.Message{
		{Role: "system", Content: "直接简洁地回答用户的问题，不需要使用任何工具。"},
		{Role: "user", Content: task},
	}}
	resp, err := a.Router.Do(ctx, req)
	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	if resp == nil {
		return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("direct model call returned an empty response"))
	}
	checkpointErr := session.Checkpoint(ctx)
	if a.EventLog != nil {
		logger := eventlog.New(eventlog.StoreAdapter{Backend: a.EventLog}, jobID)
		if err := logger.LogModelCallWithAcceptance(ctx, req, *resp, checkpointErr == nil); err != nil {
			return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("persist direct model call: %w", err))
		}
	}
	// Preserve the provider response for diagnostics while preventing a cancelled
	// response from being treated as an accepted final answer during recovery.
	if checkpointErr != nil {
		return "", a.finishJob(jobID, terminalJobStatus(checkpointErr), 0, nil, checkpointErr)
	}
	if err := a.finishJob(jobID, "done", 0, resp.Content, nil); err != nil {
		return "", err
	}
	return resp.Content, nil
}

// runSingleAgent：Tier1，原 M2 的单 Agent 路径。agentName 命中 ReviewedAgents 时，
// 走生成-校验循环而不是普通的单轮 ReAct（两者对外都是 dag.AgentRunner / session 式接口，
// 调用方不需要关心内部走的是哪条路）。
func (a *App) runSingleAgent(parent context.Context, agentName, task string) (string, error) {
	return a.runSingleAgentWithTrace(parent, agentName, task, nil)
}

func (a *App) runSingleAgentWithTrace(parent context.Context, agentName, task string, classificationTrace *intent.ClassificationTrace) (string, error) {
	return a.runSingleAgentWithTraceAndID(parent, session.NewID(), agentName, task, classificationTrace)
}

func (a *App) runSingleAgentWithTraceAndID(parent context.Context, jobID, agentName, task string, classificationTrace *intent.ClassificationTrace) (string, error) {
	return a.runSingleAgentWithTraceAndIDMode(parent, jobID, agentName, task, classificationTrace, false)
}

func (a *App) runSingleAgentWithTraceAndIDMode(parent context.Context, jobID, agentName, task string, classificationTrace *intent.ClassificationTrace, reserved bool) (result string, retErr error) {
	if !reserved {
		releaseJobLock, lockErr := a.acquireJobLock(parent, jobID, "run")
		if lockErr != nil {
			return "", lockErr
		}
		defer func() {
			if err := releaseJobLock(); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("run %s: release Job lock: %w", jobID, err))
			}
		}()
	}
	if !reserved {
		if err := a.Store.JobStart(jobID, task, a.WorkspaceID, a.WorkspacePath); err != nil {
			return "", err
		}
	}
	ctx, span, err := a.startJobTrace(parent, jobID, "orchestrate.job", false)
	if err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, err)
	}
	defer span.End(retErr)
	ctx, sess, err := a.Sess.StartUnique(ctx, jobID)
	if err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("start Job Session %s: %w", jobID, err))
	}
	ctx = api.WithJobID(ctx, jobID) // 顶层任务 ID，facts 等共享状态按它隔离（见 kernel/session.Agent.execTool 的说明）
	defer a.Sess.DoneSession(sess)
	if setter, ok := a.Store.(interface{ SetJobAgent(string, string) error }); ok {
		if err := setter.SetJobAgent(jobID, agentName); err != nil {
			return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("persist parent Agent identity: %w", err))
		}
	}
	if err := a.logClassificationTrace(ctx, jobID, classificationTrace); err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("persist classifier usage: %w", err))
	}
	var ag dag.AgentRunner
	if cfg, ok := a.ReviewedAgents[agentName]; ok {
		ag, err = a.buildReviewedAgent(cfg, jobID)
	} else {
		ag, err = a.buildParentAgent(agentName, jobID)
	}
	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}

	start := time.Now()
	out, err := ag.Run(ctx, sess, task)
	spent := a.sessionSpent()
	_ = time.Since(start)

	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), spent, nil, err)
	}
	if err := session.Checkpoint(ctx); err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), spent, nil, err)
	}
	if err := a.finishJob(jobID, "done", spent, out, nil); err != nil {
		return "", err
	}
	return out, nil
}

func (a *App) logClassificationTrace(ctx context.Context, jobID string, trace *intent.ClassificationTrace) error {
	if trace == nil {
		return nil
	}

	// Intent classification runs before the execution path binds Job identity.
	// Its successful exchange is retained in ClassificationTrace and accounted
	// here, only after the Job's Agent identity is durably available.
	usageStore, recordsUsage := a.Store.(interface {
		RecordUsageWithCallID(string, string, string, string, string, int, int, float64, bool, bool) error
	})
	agentStore, resolvesAgent := a.Store.(interface {
		JobAgent(string) (string, error)
	})
	if recordsUsage && resolvesAgent && a.Router != nil {
		agent, err := agentStore.JobAgent(jobID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: cannot attribute intent-classifier usage (job=%q): %v\n", jobID, err)
		} else {
			usage := router.NormalizeUsage(trace.Request.Route, trace.Request, trace.Response, a.Router.Price(trace.Response.Model))
			usage.CostKnown = a.Router.HasPrice(trace.Response.Model)
			if accounting := trace.Response.Accounting; accounting != nil {
				// The response receipt is the canonical accounting snapshot. Do not
				// recompute against a potentially reloaded price table during logging.
				usage = router.UsageRecord{
					CallID: accounting.CallID, Route: accounting.Route, Model: accounting.Model,
					InputTokens: accounting.InputTokens, OutputTokens: accounting.OutputTokens,
					CostUSD: accounting.CostUSD, CostKnown: accounting.CostKnown, Estimated: accounting.Estimated,
				}
			}
			if err := usageStore.RecordUsageWithCallID(usage.CallID, jobID, agent, usage.Route, usage.Model, usage.InputTokens, usage.OutputTokens, usage.CostUSD, usage.CostKnown, usage.Estimated); err != nil {
				fmt.Fprintf(os.Stderr, "warning: intent-classifier usage persistence failed (job=%q): %v\n", jobID, err)
			}
		}
	}

	if a.EventLog == nil {
		return nil
	}
	logger := eventlog.New(eventlog.StoreAdapter{Backend: a.EventLog}, jobID)
	return logger.LogModelCallWithAcceptanceAndPurpose(ctx, trace.Request, trace.Response, true, "intent_classification")
}

// runDAG：Tier3，调用 Planner 生成 DAG，执行，失败就 replan，最多重试 MaxReplan 次。
func (a *App) runDAG(parent context.Context, task string) (result string, retErr error) {
	if a.Plan == nil {
		return "", fmt.Errorf("没有配置 planner，无法做动态规划（降级到单 Agent 处理）")
	}
	jobID := session.NewID()
	releaseJobLock, lockErr := a.acquireJobLock(parent, jobID, "run DAG")
	if lockErr != nil {
		return "", lockErr
	}
	defer func() {
		if err := releaseJobLock(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("run DAG %s: release Job lock: %w", jobID, err))
		}
	}()
	if err := a.Store.JobStart(jobID, task, a.WorkspaceID, a.WorkspacePath); err != nil {
		return "", err
	}
	// Planner model calls run with this Job's context, so persist an Agent
	// identity before the first call. The Router usage observer resolves the
	// Agent from the durable Job row and must not silently lose DAG usage.
	if setter, ok := a.Store.(interface{ SetJobAgent(string, string) error }); ok {
		if err := setter.SetJobAgent(jobID, "planner"); err != nil {
			return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("persist DAG Planner identity: %w", err))
		}
	}
	traceCtx, span, err := a.startJobTrace(parent, jobID, "orchestrate.job.dag", false)
	if err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, err)
	}
	defer span.End(retErr)
	ctx, sess, err := a.Sess.StartUnique(traceCtx, jobID)
	if err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, fmt.Errorf("start DAG Session %s: %w", jobID, err))
	}
	ctx = api.WithJobID(ctx, jobID) // 每个 DAG 步骤都跑在 "job:step" 子会话里，顶层任务 ID 要显式往下传
	defer a.Sess.DoneSession(sess)

	d, err := a.Plan.Plan(ctx, jobID, task)
	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	if err := session.Checkpoint(ctx); err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	a.trackDAGForPreparation(jobID, d)
	defer a.untrackDAG(jobID)
	exec := a.buildExecutor()
	if err := exec.Prepare(d); err != nil {
		// Keep Steer fenced until the deferred untrack runs after finishJob.
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	if err := a.finishDAGReplan(jobID, d, d, true); err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, err)
	}

	out, err := a.execWithReplan(ctx, d, task, exec)
	spent := a.sessionSpent()
	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), spent, nil, err)
	}
	if err := session.Checkpoint(ctx); err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), spent, nil, err)
	}
	if err := a.finishJob(jobID, "done", spent, out, nil); err != nil {
		return "", err
	}
	return out, nil
}

// execWithReplan 执行 DAG；失败时调用 Planner.Replan 重新规划剩余步骤，最多 MaxReplan 次
// （文档第 11.2 节 Level 2：纠正动作走和普通步骤一样的 agent/权限路径，不开特权后门）。
var errDAGReplanSuperseded = errors.New("DAG state changed before replanning could start")

func (a *App) execWithReplan(ctx context.Context, d *dag.DAG, task string, exec *dag.Executor) (string, error) {
	max := a.MaxReplan
	if max <= 0 {
		max = 2
	}
	for attempt := 0; ; attempt++ {
		failed, err := exec.RunPrepared(ctx, d)
		if err == nil {
			return lastOutput(d), nil
		}
		if errors.Is(err, dag.ErrRecoveryBlocked) || errors.Is(err, dag.ErrPersistenceBlocked) {
			return "", err
		}
		if failed == nil || attempt >= max {
			return "", err
		}
		if a.Plan == nil {
			return "", fmt.Errorf("%w; planner 未配置，无法自动重新规划", err)
		}
		originalErr := err
		tracked, beginErr := a.beginDAGReplan(d.JobID, d, failed)
		if errors.Is(beginErr, errDAGReplanSuperseded) {
			// Steer won after Run reported the failure but before Replan acquired
			// the transition. Execute the newly reset generation instead of
			// planning from an obsolete failure snapshot.
			attempt--
			continue
		}
		if beginErr != nil {
			return "", fmt.Errorf("replan 失败: %w（原始执行错误: %v）", beginErr, originalErr)
		}
		next, replanErr := a.Plan.Replan(ctx, d, failed, task)
		if replanErr != nil {
			// Keep Steer fenced until runDAG finishes the Job and untracks it.
			return "", fmt.Errorf("replan 失败: %w（原始执行错误: %v）", replanErr, originalErr)
		}
		if err := exec.Prepare(next); err != nil {
			// Keep Steer fenced until runDAG finishes the Job and untracks it.
			return "", fmt.Errorf("prepare replanned DAG: %w", err)
		}
		if err := a.finishDAGReplan(d.JobID, d, next, tracked); err != nil {
			return "", fmt.Errorf("publish replanned DAG: %w", err)
		}
		d = next
	}
}

// Steer 统一了 Tier1（单 Agent，走 Inbox 排队/转向/中断）和 Tier3（DAG，走 Reset 重置
// 某个步骤及其下游）两条路径——调用方只传 jobID，不需要先知道这个任务当初分到了哪个 Tier；
// App 自己查 runningDAGs 判断该走哪条路径：
//   - jobID 对应一个正在跑的 DAG：必须指定 opts.Step，走 Reset；不指定 Step 直接报错，
//     而不是像之前那样把 opts.Text "成功"塞进一个没有任何代码会去读的顶层 Inbox——
//     那是本次统一之前的一个真实缺陷：DAG 任务的顶层 session.Session 确实存在
//     （runDAG 用 a.Sess.Start 注册过），但它的 Inbox 从来没被轮询过（Executor.runOne
//     给每个步骤开的是独立的子会话，轮询的是子会话自己的 Inbox），调用方会收到
//     "发送成功"却什么也没发生。
//   - jobID 不对应任何正在跑的 DAG（Tier1 任务，或者 jobID 根本不存在）：指定了 opts.Step
//     直接报错（这不是一个能按步骤重置的任务）；否则走 Inbox，和原来的 Steer 行为一致。
func (a *App) Steer(jobID string, opts SteerOptions) error {
	// Step reset and conversational input are distinct control paths. Reject a
	// mixed request instead of silently discarding its text or interrupt intent.
	if opts.Step != "" && (opts.Text != "" || opts.Interrupt) {
		return fmt.Errorf("job %s: Step reset cannot be combined with text or Interrupt input", jobID)
	}
	// Keep registry lookup and the durable reset in one critical section. Replan
	// uses the same mutex to mark its transition, so it cannot snapshot a DAG while
	// Steer mutates it or publish a replacement while Steer targets the old pointer.
	a.dagMu.Lock()
	d, tracked := a.runningDAGs[jobID]
	if tracked {
		defer a.dagMu.Unlock()
		if a.replanningDAGs[jobID] {
			return fmt.Errorf("job %s is being replanned; retry Steer after the new plan is published", jobID)
		}
		if opts.Step == "" {
			return fmt.Errorf("job %s 是动态规划任务，Steer 必须指定要重置的步骤（-step）", jobID)
		}
		resetter, ok := a.Store.(dag.GenerationStepSaver)
		if !ok {
			return fmt.Errorf("job %s: store does not support durable Step generation resets", jobID)
		}
		return d.ResetPersistently(opts.Step, resetter)
	}
	a.dagMu.Unlock()
	if opts.Step != "" {
		return fmt.Errorf("job %s 不是动态规划任务，不能指定 -step", jobID)
	}
	mode := session.Steer
	if opts.Interrupt {
		mode = session.Interrupt
	}
	return a.Sess.Send(jobID, session.Input{Mode: mode, Text: opts.Text})
}

// SteerDAG 是 Steer 的瘦封装，保留给已经依赖这个方法名的调用方；新代码直接用 Steer。
func (a *App) SteerDAG(jobID, stepID string) error {
	return a.Steer(jobID, SteerOptions{Step: stepID})
}

// acquireJobLock obtains the same Job execution lock used by Resume and delegated children.
// The returned release function is safe to call with a cancelled caller context.
func (a *App) acquireJobLock(ctx context.Context, jobID, operation string) (func() error, error) {
	if a.JobLock == nil {
		return func() error { return nil }, nil
	}
	holder := processHolderID()
	ok, err := a.JobLock.Acquire(ctx, jobID, holder)
	if err != nil {
		return nil, fmt.Errorf("%s %s: acquire Job lock: %w", operation, jobID, err)
	}
	if !ok {
		return nil, fmt.Errorf("%s %s: Job is already owned by another execution", operation, jobID)
	}
	return func() error {
		return a.JobLock.Release(context.Background(), jobID, holder)
	}, nil
}

// Resume 对应文档第 11.2 节"崩溃/中断"：从 Store 读回一个失败任务已完成的步骤，
// 跳过它们，只重跑 pending/failed 的部分。要求任务当初是走 Tier3 DAG 路径。
func (a *App) Resume(parent context.Context, jobID string) (result string, retErr error) {
	// Preserve the public API's existing optional-lock behavior. Internal automatic
	// recovery uses ResumeWithLease so it never attempts to reacquire a held lock.
	if a.JobLock != nil {
		holder := processHolderID()
		ok, err := a.JobLock.Acquire(parent, jobID, holder)
		if err != nil {
			return "", fmt.Errorf("resume %s: 获取任务锁失败: %w", jobID, err)
		}
		if !ok {
			return "", fmt.Errorf("任务 %s 当前正被另一个进程 resume，拒绝并发执行", jobID)
		}
		defer func() {
			if err := a.JobLock.Release(context.Background(), jobID, holder); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("resume %s: 释放任务锁失败: %w", jobID, err))
			}
		}()
	}
	return a.resumeLocked(parent, jobID)
}

// ResumeWithLease resumes a Job while reusing a lease already acquired by its caller.
// The lease must remain held for the entire call.
func (a *App) ResumeWithLease(parent context.Context, jobID string, lease *coord.JobLease) (string, error) {
	if lease == nil || !lease.ValidFor(jobID) {
		return "", fmt.Errorf("resume %s: a valid Job lease is required", jobID)
	}
	return a.resumeLocked(parent, jobID)
}

func (a *App) resumeLocked(parent context.Context, jobID string) (result string, retErr error) {
	// The caller already holds the Job lock (directly or through a valid lease).
	// Read execution mode under that lock so imported history cannot race into
	// the live resume path. Unknown modes fail closed.
	mode, err := a.Store.JobExecutionMode(jobID)
	if err != nil {
		return "", fmt.Errorf("读取任务 %s 的执行模式失败: %w", jobID, err)
	}
	switch mode {
	case "live":
		// Continue with normal workspace authorization and recovery.
	case "archive":
		return "", fmt.Errorf("任务 %s 是只读历史归档，不能 resume", jobID)
	default:
		return "", fmt.Errorf("任务 %s 的执行模式 %q 不受支持，拒绝 resume", jobID, mode)
	}

	// Resolve the Job and authorize its Workspace before any recovery write.
	// Even an unscoped App may only resume legacy Jobs with no Workspace identity.
	task, err := a.Store.JobTask(jobID)
	if err != nil {
		return "", fmt.Errorf("找不到任务 %s: %w", jobID, err)
	}
	workspaceID, workspacePath, err := a.Store.JobWorkspace(jobID)
	if err != nil {
		return "", fmt.Errorf("读取任务 %s 的 workspace 信息失败: %w", jobID, err)
	}
	if a.WorkspaceID == "" {
		if workspaceID != "" {
			return "", fmt.Errorf("任务 %s 属于 workspace %q；未绑定 workspace 的 App 只能恢复 legacy/unscoped 任务", jobID, workspacePath)
		}
	} else {
		if workspaceID == "" {
			return "", fmt.Errorf("任务 %s 没有 workspace 身份记录，无法安全恢复旧任务", jobID)
		}
		if workspaceID != a.WorkspaceID {
			return "", fmt.Errorf("任务 %s 属于 workspace %q，不是当前 workspace %q；请使用原工作区运行 resume", jobID, workspacePath, a.WorkspacePath)
		}
	}

	// A queued Job has not been claimed and must remain under queue control.
	// A claimed Job may be recovered only because this Resume call already owns
	// the same JobLock that a worker must acquire before starting execution.
	statusReader, ok := a.Store.(interface{ JobStatus(string) (string, error) })
	if !ok {
		return "", fmt.Errorf("resume %s: store cannot verify Job lifecycle state", jobID)
	}
	status, err := statusReader.JobStatus(jobID)
	if err != nil {
		return "", fmt.Errorf("resume %s: read Job lifecycle state: %w", jobID, err)
	}
	switch status {
	case "done":
		reader, ok := a.Store.(interface {
			JobResult(string) (string, json.RawMessage, string, error)
		})
		if !ok {
			return "", fmt.Errorf("resume %s: store cannot read the durable terminal result", jobID)
		}
		_, raw, _, err := reader.JobResult(jobID)
		if err != nil {
			return "", fmt.Errorf("resume %s: read durable terminal result: %w", jobID, err)
		}
		if len(raw) == 0 || string(raw) == "null" {
			return "", nil
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", fmt.Errorf("resume %s: decode durable terminal result: %w", jobID, err)
		}
		return value, nil
	case "running", "claimed", "failed":
		// Running may be a crashed execution; claimed has not started side effects.
	case "cancelled":
		return "", fmt.Errorf("任务 %s 已被取消，不能重新启动", jobID)
	case "queued":
		return "", fmt.Errorf("resume %s: Job is still queued; let the queue worker claim it first", jobID)
	default:
		return "", fmt.Errorf("resume %s: Job is terminal (%s) and cannot be resumed", jobID, status)
	}
	recovery, ok := a.Store.(interface {
		RecoverJob(string) (int64, error)
	})
	if !ok {
		return "", fmt.Errorf("resume %s: store cannot recover Job lifecycle and Step state safely", jobID)
	}

	traceCtx, traceSpan, err := a.startJobTrace(parent, jobID, "orchestrate.job.resume", true)
	if err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, err)
	}
	defer traceSpan.End(retErr)
	// Cancellation must be observed before recovery mutates durable Step state.
	if err := session.Checkpoint(parent); err != nil {
		return "", err
	}
	// Recovery is scoped to this Job and happens only after both the execution
	// lock and Workspace authorization have succeeded.
	if _, err := recovery.RecoverJob(jobID); err != nil {
		return "", fmt.Errorf("resume %s: 恢复任务状态失败: %w", jobID, err)
	}
	rows, err := a.Store.LoadSteps(jobID)
	if err != nil {
		return "", err
	}
	// Validate the durable plan marker before interpreting an empty step set as
	// a legacy single-Agent Job. Otherwise deleting every row from a marked DAG
	// would bypass the completeness check and resume through the wrong executor.
	if validator, ok := a.Store.(interface{ ValidatePlan(string, int) error }); ok {
		if err := validator.ValidatePlan(jobID, len(rows)); err != nil {
			return "", fmt.Errorf("任务 %s 的 DAG 计划完整性校验失败: %w", jobID, err)
		}
	}
	if len(rows) == 0 {
		return a.resumeSingleAgent(traceCtx, jobID, task)
	}
	var steps []*dag.Step
	for id, row := range rows {
		if strings.TrimSpace(row.Agent) == "" {
			return "", fmt.Errorf("任务 %s 的步骤 %s 缺少 Agent 信息，无法安全恢复；该任务可能由旧版本创建", jobID, id)
		}
		st := &dag.Step{ID: id, Agent: row.Agent, Input: row.Input, Status: dag.Status(row.Status), Output: row.Output,
			Error: row.Error, DependsOn: row.DependsOn, Generation: row.Generation}
		if st.Status == dag.Running { // 悬空的 running 状态在 Recover() 里已经退回 pending，这里兜底
			st.Status = dag.Pending
		}
		steps = append(steps, st)
	}
	d, err := dag.New(jobID, steps)
	if err != nil {
		return "", err
	}
	ctx, sess, err := a.Sess.StartUnique(traceCtx, jobID)
	if err != nil {
		return "", fmt.Errorf("start resumed DAG Session %s: %w", jobID, err)
	}
	ctx = api.WithJobID(ctx, jobID)
	defer a.Sess.DoneSession(sess)
	a.trackDAGForPreparation(jobID, d)
	defer a.untrackDAG(jobID)
	exec := a.buildExecutor()
	if err := exec.Prepare(d); err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	if err := a.finishDAGReplan(jobID, d, d, true); err != nil {
		return "", a.finishJob(jobID, "failed", 0, nil, err)
	}

	out, err := a.execWithReplan(ctx, d, task, exec)
	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	if err := session.Checkpoint(ctx); err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), 0, nil, err)
	}
	if err := a.finishJob(jobID, "done", 0, out, nil); err != nil {
		return "", err
	}
	return out, nil
}

// startJobTrace persists a Job-level trace identity before execution. A normal child
// inherits its active parent trace; a resumed Job starts a new root segment with the
// persisted identity because its previous process-local parent span no longer exists.
func (a *App) startJobTrace(parent context.Context, jobID, name string, resumed bool) (context.Context, *trace.Span, error) {
	store, ok := a.Store.(interface {
		GetOrCreateJobTraceID(string, string) (string, error)
	})
	if !ok {
		if resumed {
			ctx, span := trace.StartWithTraceID(parent, trace.NewTraceID(), name, trace.Attr("job_id", jobID), trace.Attr("resumed", true), trace.Attr("trace_identity_persisted", false))
			return ctx, span, nil
		}
		ctx, span := trace.Start(parent, name, trace.Attr("job_id", jobID), trace.Attr("trace_identity_persisted", false))
		return ctx, span, nil
	}
	candidate := ""
	if !resumed {
		candidate = trace.TraceID(parent)
	}
	if candidate == "" {
		candidate = trace.NewTraceID()
	}
	traceID, err := store.GetOrCreateJobTraceID(jobID, candidate)
	if err != nil {
		return nil, nil, fmt.Errorf("persist Job trace identity: %w", err)
	}
	if !resumed && trace.TraceID(parent) == traceID {
		ctx, span := trace.Start(parent, name, trace.Attr("job_id", jobID), trace.Attr("trace_identity_persisted", true))
		return ctx, span, nil
	}
	ctx, span := trace.StartWithTraceID(parent, traceID, name, trace.Attr("job_id", jobID), trace.Attr("resumed", resumed), trace.Attr("trace_identity_persisted", true))
	return ctx, span, nil
}

// terminalJobStatus distinguishes confirmed cancellation from ordinary execution failure.
// Deadlines remain failures: only explicit cancellation/interruption is terminally cancelled.
func terminalJobStatus(err error) string {
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, session.ErrCanceledByUser) ||
		errors.Is(err, session.ErrInterrupted) {
		return "cancelled"
	}
	return "failed"
}

// finishJob persists a terminal job state and never hides a persistence failure.
// When execution and persistence both fail, errors.Join preserves both causes for callers.
func (a *App) finishJob(jobID, status string, spent float64, result any, executionErr error) error {
	// Repair observer-write gaps from the durable model-call event log before
	// calculating the terminal cost projection. Call-ID uniqueness makes this safe
	// after retries or process recovery.
	if reconciler, ok := a.Store.(interface{ ReconcileJobUsageFromEvents(string) (int, error) }); ok {
		if _, err := reconciler.ReconcileJobUsageFromEvents(jobID); err != nil {
			return fmt.Errorf("reconcile persisted usage for Job %s: %w", jobID, err)
		}
	}
	// Prefer the durable per-Job usage projection when the backing store supports it.
	// The Router budget is process-wide and must never be copied into each Job row.
	if usageStore, ok := a.Store.(interface {
		JobUsageCostForCompletion(string) (float64, bool, error)
	}); ok {
		// Persist the known-cost subtotal even when one or more model calls have
		// unknown pricing. The usage ledger retains those rows and the execution
		// view exposes cost_known=false; accounting uncertainty must not strand a
		// completed Job in the running state.
		persistedSpent, _, err := usageStore.JobUsageCostForCompletion(jobID)
		if err != nil {
			usageErr := fmt.Errorf("summarize persisted usage for Job %s: %w", jobID, err)
			if executionErr != nil {
				return errors.Join(executionErr, usageErr)
			}
			return usageErr
		}
		spent = persistedSpent
	}
	errMsg := ""
	if executionErr != nil {
		// Persist only a stable error category. Provider and tool error strings may
		// contain response bodies, credentials, request data, or local paths.
		errMsg = trace.SafeErrorClass(executionErr)
	}
	if persistErr := a.Store.JobEnd(jobID, status, spent, result, errMsg); persistErr != nil {
		persistErr = fmt.Errorf("persist job %s terminal status %q: %w", jobID, status, persistErr)
		if executionErr != nil {
			return errors.Join(executionErr, persistErr)
		}
		return persistErr
	}
	return executionErr
}

// ---------------- 内部辅助 ----------------

// buildAgent 构造一个可运行的 session.Agent。sessionID 用来给这个 Agent 配一个
// 绑定了对应会话的 eventlog.Logger（docs/SESSION_LOG.md 第2.4节）；传空字符串时
// a.EventLog 非 nil 也会构造一个 Logger（SessionID 为空字符串），不是什么都不做——
// 调用方永远应该传真实的 session/job ID，传空字符串目前没有调用方会这么做，这里
// 不加一层"空字符串就跳过"的特判，让没传 ID 的 bug 在日志里一看就能发现（一堆
// SessionID 是空字符串的事件），而不是悄悄被吞掉。
func (a *App) buildAgent(agentName, sessionID string) (*session.Agent, error) {
	return a.buildAgentWithExtraTools(agentName, sessionID, nil)
}

// buildAgentWithExtraTools adds invocation-scoped capabilities without publishing them globally.
// Extra tools are available only to this Agent instance and are not inherited by child Agents.
func (a *App) buildAgentWithExtraTools(agentName, sessionID string, extraTools map[string]*api.Tool) (*session.Agent, error) {
	defRaw, ok := a.Host.Slots.Get(api.SlotAgentDef, agentName)
	if !ok {
		return nil, fmt.Errorf("unknown agent %q", agentName)
	}
	def := defRaw.(api.AgentDef)
	// AgentDef is stored in the shared plugin registry. Clone its allowlist before
	// adding invocation-only tools so append cannot mutate the registry's backing array.
	def.Tools = append([]string(nil), def.Tools...)
	if (len(def.Tools) > 0 || len(extraTools) > 0) && a.EventLog == nil {
		return nil, fmt.Errorf("agent %q declares tools but the durable event log is unavailable; refusing tool execution", agentName)
	}
	tools := map[string]*api.Tool{}
	for _, name := range def.Tools {
		raw, ok := a.Host.Slots.Get(api.SlotTool, name)
		if !ok {
			continue
		}
		t := raw.(*api.Tool)
		tools[name] = t
		a.registerToolOwner(t)
	}
	for name, tool := range extraTools {
		if strings.TrimSpace(name) == "" || tool == nil {
			return nil, fmt.Errorf("invocation-scoped tool name and implementation are required")
		}
		if tool.Name != name {
			return nil, fmt.Errorf("invocation-scoped tool key %q does not match implementation name %q", name, tool.Name)
		}
		if globalRaw, exists := a.Host.Slots.Get(api.SlotTool, name); exists {
			global := globalRaw.(*api.Tool)
			if _, assigned := tools[name]; !assigned {
				return nil, fmt.Errorf("invocation-scoped tool %q conflicts with a globally registered tool not allowlisted for Agent %q", name, agentName)
			}
			if !sameToolSecurityContract(global, tool) {
				return nil, fmt.Errorf("invocation-scoped tool %q changes the security contract of its globally registered implementation", name)
			}
			// Only replace an explicitly allowlisted implementation while keeping
			// its schema and execution policy unchanged. Job-scoped packs can then
			// bind a different workspace without changing the Agent's authority.
			tools[name] = tool
		} else {
			if _, exists := tools[name]; exists {
				return nil, fmt.Errorf("invocation-scoped tool %q conflicts with an AgentDef tool", name)
			}
			tools[name] = tool
			if !containsToolName(def.Tools, name) {
				def.Tools = append(def.Tools, name)
			}
		}
		a.registerToolOwner(tool)
	}
	var approver api.Approver
	if a.Approver != nil {
		approver = a.Approver.AsAPI()
	}
	var log *eventlog.Logger
	if a.EventLog != nil {
		log = eventlog.New(eventlog.StoreAdapter{Backend: a.EventLog}, sessionID)
	}
	return &session.Agent{Def: def, Call: a.Router.Do, Tools: tools, Gate: a.Gate, Hooks: a.Host.Hooks,
		Approver: approver, Log: log, MaxConcurrentTools: a.MaxConcurrentTools}, nil
}

func containsToolName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}

// sameToolSecurityContract prevents a Job-scoped implementation from changing
// the authority or replay semantics of a globally registered, allowlisted tool.
func sameToolSecurityContract(a, b *api.Tool) bool {
	return a != nil && b != nil &&
		a.Name == b.Name &&
		a.Description == b.Description &&
		a.Schema == b.Schema &&
		a.Irreversible == b.Irreversible &&
		a.Idempotent == b.Idempotent &&
		a.DefaultAction == b.DefaultAction &&
		a.Declared == b.Declared &&
		a.ReadOnly == b.ReadOnly
}

// registerToolOwner 把工具自己声明的默认策略注册进权限网关（文档第 3.4 节"工具所属的包先判定"）。
// 没有声明（Declared==false）的工具按 Confirm 处理，而不是默认放行
// ——对应 agentflow 的教训（分析项目却被运行起来），宁可多问一句，也不要默默执行有副作用的操作。
// registerToolOwner 注册一个工具自己声明的默认策略和只读能力标记（见
// kernel/perm.Gate.RegisterOwner/RegisterReadOnly、api.Tool.ReadOnly 的注释——
// Plan Mode 按工具能力分类判定，不是对所有工具一刀切）。
func (a *App) registerToolOwner(t *api.Tool) {
	act, reason := api.Confirm, "工具未声明默认策略，出于安全考虑需要确认"
	if t.Declared {
		act, reason = t.DefaultAction, ""
	}
	a.Gate.RegisterOwner(t.Name, func(tool string, args json.RawMessage) (api.Action, string) {
		return act, reason
	})
	a.Gate.RegisterReadOnly(t.Name, t.ReadOnly)
}

// dagAgentRunner 把 buildAgent（或 buildReviewedAgent）包成 dag.AgentRunner，
// 供 Executor 按 Step.Agent 调用；review 非 nil 时走生成-校验循环。
type dagAgentRunner struct {
	app    *App
	name   string
	review *ReviewConfig
}

func (r *dagAgentRunner) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	// sess 由 dag.Executor.sessionFor 保证非 nil（见该函数的调用点：出错会在调用
	// ag.Run 之前就返回），所以这里直接用 sess.ID 不需要先判断 sess == nil。
	//
	// resume 重放（docs/SESSION_LOG.md 第2.5节）故意只接入这条普通路径，不接入
	// r.review 非 nil 的生成-校验循环分支——那条分支走的是 refine.Runner 自己的
	// 多轮状态机，不是 session.Agent.RunHistory 的 ReAct 循环，重放语义完全不同，
	// 设计文档本身也明确排除了接入 refine.Loop（见 docs/SESSION_LOG.md 第3节）。
	if r.review != nil {
		ag, err := r.app.buildReviewedAgent(*r.review, sess.ID)
		if err != nil {
			return "", err
		}
		return ag.Run(ctx, sess, input)
	}
	ag, err := r.app.buildAgent(r.name, sess.ID)
	if err != nil {
		return "", err
	}
	// 如果 dag.Executor.runOne 发现这个子会话有可重放的部分历史，会把它放进 ctx
	// （eventlog.WithResumeHistory）——取出来就直接走 RunHistory 接着跑，不走
	// Run（Run 会从 {system, user} 重新拼一遍，丢掉重放出来的进度）。没有重放
	// 历史（ok==false）就是原来的行为，调 Run 不变。
	//
	// 重放出来的历史不包含 system 消息（eventlog.Replay 的说明：日志从来不记
	// system prompt，只记"循环开始时的最后一条 user 消息"），这里要自己补一条，
	// 不能直接把 history 原样传给 RunHistory——那样模型会看不到系统提示词。
	if history, ok := eventlog.ResumeHistoryFrom(ctx); ok {
		msgs := append([]api.Message{{Role: "system", Content: ag.Def.System}}, history...)
		return ag.RunHistory(ctx, sess, msgs)
	}
	return ag.Run(ctx, sess, input)
}

func (a *App) buildExecutor() *dag.Executor {
	agents := map[string]dag.AgentRunner{}
	for _, name := range a.Host.Slots.Names(api.SlotAgentDef) {
		agents[name] = &dagAgentRunner{app: a, name: name}
	}
	for name, cfg := range a.ReviewedAgents {
		agents[name] = &dagAgentRunner{app: a, name: name, review: &cfg}
	}
	return &dag.Executor{Agents: agents, Saver: a.Store, Sess: a.Sess,
		// EventLog 让 runOne 能在 resume 时重放步骤内部历史（docs/SESSION_LOG.md
		// 第2.5节）。a.EventLog 为 nil 时这里也是 nil，runOne 完全跳过重放检查，
		// 行为和这个字段出现之前一样。
		EventLog: a.EventLog,
		// OnSaveError 把持久化失败的步骤报到 stderr（用户报告的真实缺陷修复的一部分：
		// dag.Executor.runOne 现在会在 SaveStep 失败时把内存状态也降级成 Failed，
		// 但"任务失败了"这件事本身不说明原因是 agent 出错还是存储层出了问题，这里
		// 把具体原因打出来，不然运维看到任务失败只会去查 agent 逻辑，查不到真正原因）。
		OnSaveError: func(job, stepID string, err error) {
			fmt.Fprintf(os.Stderr, "[dag] 警告：任务 %s 步骤 %s 保存失败：%v\n", job, stepID, err)
		}}
}

// buildReviewedAgent 把 cfg.Generator 包成一个 refine.Runner（生成→校验→修改循环）。
// 生成者保留它自己声明的全部工具（写代码的 agent 当然要能继续用 write_file/run_command）；
// 校验者是独立的一次模型调用，不经过任何 agent/工具，只输出打分 JSON
// （refine.LLMVerifier 直接调 Router，不需要、也不应该复用或修改 gen）。
//
// OnRound 把每轮的校验分数喂给 Router.Feedback，让 LinUCB（如果配置了）能学到
// "这个生成者的路由在这类任务上表现如何"——这是 refine 和 bandit 之间唯一的耦合点，
// refine 包本身不 import router/bandit（见 refine.Loop.OnRound 的注释）。
func (a *App) buildReviewedAgent(cfg ReviewConfig, sessionID string) (dag.AgentRunner, error) {
	gen, err := a.buildAgent(cfg.Generator, sessionID)
	if err != nil {
		return nil, err
	}
	route := cfg.Route
	if route == "" {
		route = "default"
	}
	genRoute := gen.Def.Route
	if genRoute == "" {
		genRoute = "default"
	}
	verifier := refine.LLMVerifier{Caller: a.Router.Do, Log: gen.Log, Route: route, Criteria: cfg.Criteria}
	maxRounds, passScore := cfg.MaxRounds, cfg.PassScore
	if maxRounds <= 0 {
		maxRounds = 3
	}
	if passScore <= 0 {
		passScore = 80
	}
	l := &refine.Loop{Params: refine.Params{MaxRounds: maxRounds, PassScore: passScore},
		Generator: gen, Verifier: verifier,
		OnRound: func(round, score int, approved bool, model string) {
			if model == "" {
				return // 生成调用没成功过，没有可归因的模型别名
			}
			quality := float64(score) / 100
			weight := 1.0
			if round > 1 {
				weight = 0.7 // 重试轮的权重略低，和 agentflow Loop.learn 一致
			}
			a.Router.Feedback(context.Background(), genRoute, model, quality, 0, weight)
		}}
	return &refine.Runner{Loop: l}, nil
}

func (a *App) trackDAG(jobID string, d *dag.DAG) {
	a.dagMu.Lock()
	defer a.dagMu.Unlock()
	if a.runningDAGs == nil {
		a.runningDAGs = map[string]*dag.DAG{}
	}
	a.runningDAGs[jobID] = d
	delete(a.replanningDAGs, jobID)
}

func (a *App) trackDAGForPreparation(jobID string, d *dag.DAG) {
	a.dagMu.Lock()
	defer a.dagMu.Unlock()
	if a.runningDAGs == nil {
		a.runningDAGs = make(map[string]*dag.DAG)
	}
	if a.replanningDAGs == nil {
		a.replanningDAGs = make(map[string]bool)
	}
	a.runningDAGs[jobID] = d
	a.replanningDAGs[jobID] = true
}

func (a *App) beginDAGReplan(jobID string, current *dag.DAG, failed *dag.Step) (bool, error) {
	a.dagMu.Lock()
	defer a.dagMu.Unlock()
	registered, ok := a.runningDAGs[jobID]
	if ok && registered != current {
		return false, fmt.Errorf("running DAG for job %s changed before replan", jobID)
	}
	if a.replanningDAGs[jobID] {
		return false, fmt.Errorf("job %s is already being replanned", jobID)
	}
	if failed != nil {
		state, exists := current.State(failed.ID)
		if !exists || state.Status != dag.Failed || state.Generation != failed.Generation || state.Error != failed.Error {
			return false, errDAGReplanSuperseded
		}
	}
	if !ok {
		return false, nil
	}
	if a.replanningDAGs == nil {
		a.replanningDAGs = make(map[string]bool)
	}
	a.replanningDAGs[jobID] = true
	return true, nil
}

// finishDAGReplan atomically publishes the replacement DAG and re-enables Steer.
// A nil replacement clears the transition marker when planning failed.
func (a *App) finishDAGReplan(jobID string, previous, next *dag.DAG, tracked bool) error {
	if !tracked {
		return nil
	}
	a.dagMu.Lock()
	defer a.dagMu.Unlock()
	if a.runningDAGs[jobID] != previous || !a.replanningDAGs[jobID] {
		return fmt.Errorf("running DAG registration changed during replan for job %s", jobID)
	}
	if next != nil {
		a.runningDAGs[jobID] = next
	}
	delete(a.replanningDAGs, jobID)
	return nil
}

// processHolderID 生成这个进程在 JobLock 里用的持有者标识：主机名 + PID + 一个随机数后缀
// （同一台机器上短时间内重启的两个进程 PID 可能被操作系统重用，加随机数避免极端情况下的
// 误判——这不是加密用途，crypto/rand 没有必要，math/rand 够用）。只在第一次用到时生成一次，
// 同一进程内的多次 Resume 调用共享同一个持有者 ID。
var processHolder = sync.OnceValue(func() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown-host"
	}
	return fmt.Sprintf("%s-%d-%d", host, os.Getpid(), mathrand.Intn(1_000_000))
})

func processHolderID() string { return processHolder() }

func (a *App) untrackDAG(jobID string) {
	a.dagMu.Lock()
	defer a.dagMu.Unlock()
	delete(a.runningDAGs, jobID)
	delete(a.replanningDAGs, jobID)
}

// dagFor 查一个 jobID 当前有没有在跑动态规划流程；ok=false 表示没有（可能是 Tier1 任务，
// 也可能这个 jobID 根本不存在——Steer 不区分这两种情况，都当作"不是 DAG，走 Inbox"处理，
// Inbox 路径自己会在 jobID 不存在时报错）。
func (a *App) dagFor(jobID string) (*dag.DAG, bool) {
	a.dagMu.Lock()
	defer a.dagMu.Unlock()
	d, ok := a.runningDAGs[jobID]
	return d, ok
}

func (a *App) sessionSpent() float64 {
	if a.Router == nil || a.Router.Budget == nil {
		return 0
	}
	return a.Router.Budget.Spent()
}

// lastOutput 返回 DAG 里"没有被其它步骤依赖"的终端步骤的输出，当作整个任务的结果；
// 有多个终端步骤时拼接返回（骨架版本的简化处理）。
func lastOutput(d *dag.DAG) string {
	depended := map[string]bool{}
	for _, s := range d.Steps {
		for _, dep := range s.DependsOn {
			depended[dep] = true
		}
	}
	// Resume reconstructs DAG steps from a map, whose iteration order is not
	// stable. Sort terminal steps by their durable IDs so the same completed
	// Step outputs always produce the same Job result before and after resume.
	terminal := make([]*dag.Step, 0, len(d.Steps))
	for _, s := range d.Steps {
		if !depended[s.ID] {
			terminal = append(terminal, s)
		}
	}
	sort.Slice(terminal, func(i, j int) bool {
		return terminal[i].ID < terminal[j].ID
	})
	var out []string
	for _, s := range terminal {
		out = append(out, s.Output)
	}
	return strings.Join(out, "\n\n")
}
