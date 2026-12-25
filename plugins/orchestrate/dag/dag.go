// Package dag 实现文档第 5.2 节"双轨执行引擎"的共用结构：模板流程和动态规划
// 都生成同一个 DAG，交给这里统一校验、执行、落 Store、支持 resume 和 replan。
//
// 依赖说明（和这个包早先的设计有一处变化）：这个包原来刻意不 import kernel/api——
// 只通过 AgentRunner/StepSaver 两个接口和外界打交道，接口方法用的都是原始类型
// （string、[]string），不碰 api 包的任何具体类型。接入 resume 重放
// （docs/SESSION_LOG.md 第2.5节）之后这条约束被打破了：重放出来的历史是
// []api.Message，要通过 ctx 传给 AgentRunner 的具体实现（kernel/eventlog 提供
// 了 WithResumeHistory/ResumeHistoryFrom 这一层 ctx 传递），这个包因此不得不
// import kernel/api 来引用这个类型。这是一个真实的架构收紧，不是掩盖：以前"dag
// 包完全不认识 api 类型"这条性质现在不成立了，诚实记录在这里而不是不提。
//
// 并发安全：Executor.Run 按 Ready() 给出的批次并发跑同批次的步骤（它们之间本身没有
// 依赖关系），同时主 goroutine 还在用 Done()/Failed()/Ready() 轮询整体状态——这是两组
// goroutine 同时读写 *Step 字段（Status/Output/Error），即使"同批次步骤互不依赖"保证了
// 写者之间不会互相踩，主 goroutine 的读者和子 goroutine 的写者仍然是真实的数据竞争
// （go test -race 能检测到）。DAG 用一个 sync.RWMutex 保护所有 Step 字段的读写：
// 外部代码不应该再直接读写 Step 的字段，而是通过 DAG 的方法（Status()/SetRunning()/
// SetDone()/SetFailed() 等）——Step 的字段本身还是导出的（StepRow/resume 等场景需要
// 直接构造），但"正在执行中的 DAG"里的 Step 字段只应该被 DAG 自己的方法改。
//
// 持久化一致性：runOne 的成功路径先在内存里 SetDone，再调 Saver.SaveStep 落库——
// 如果落库失败，不能让内存状态继续停留在 Done（那样 Executor.Run 会认为这一步真的
// 完成了，可能带着整个任务一起"成功"，但数据库里这一步还是旧状态，resume 时会用过期
// 数据重建 DAG）。runOne 在这种情况下会把内存状态也降级成 Failed，让 d.Failed() 检查
// 能捕到它并停下整个任务；Executor.OnSaveError 把这类"持久化层出问题"和"agent 本身
// 报错"区分开报出来。
package dag

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/kernel/trace"
)

// Status 是一个步骤的执行状态，持久化到 Store，用于 resume 时判断要不要跳过。
// ErrRecoveryBlocked marks a failure whose external side-effect outcome is not safe to
// resolve by ordinary replanning. Callers must require explicit reconciliation first.
var ErrRecoveryBlocked = errors.New("DAG recovery blocked")
var ErrPersistenceBlocked = errors.New("DAG persistence blocked")

const (
	recoveryBlockedPrefix    = "[recovery-blocked] "
	persistenceBlockedPrefix = "[persistence-blocked] "
)

func IsRecoveryBlockedError(message string) bool {
	return strings.HasPrefix(message, recoveryBlockedPrefix)
}

func IsPersistenceBlockedError(message string) bool {
	return strings.HasPrefix(message, persistenceBlockedPrefix)
}

func stepFailureError(step *Step) error {
	if IsRecoveryBlockedError(step.Error) {
		return fmt.Errorf("%w: step %s: %s", ErrRecoveryBlocked, step.ID, strings.TrimPrefix(step.Error, recoveryBlockedPrefix))
	}
	if IsPersistenceBlockedError(step.Error) {
		return fmt.Errorf("%w: step %s: %s", ErrPersistenceBlocked, step.ID, strings.TrimPrefix(step.Error, persistenceBlockedPrefix))
	}
	return fmt.Errorf("步骤 %s 失败: %s", step.ID, step.Error)
}

type Status string

const (
	Pending Status = "pending"
	Running Status = "running"
	Done    Status = "done"
	Failed  Status = "failed"
)

// Step 是 DAG 里的一个节点：绑定一个 agent，依赖若干其他步骤的输出。
// ID/Agent/Input/DependsOn 在 New() 之后就不再变化，可以随时读取，不需要加锁；
// Status/Output/Error 在 DAG 运行期间会被并发读写，必须通过 DAG 的方法访问
// （见包注释），不要在拿到 *Step 之后直接读写这三个字段。
type Step struct {
	ID        string
	Agent     string
	Input     string // 任务描述；执行前会把上游输出拼进去
	DependsOn []string

	Status     Status
	Output     string
	Error      string
	Generation int64
}

type DAG struct {
	JobID string
	Steps []*Step

	mu       sync.RWMutex // protects Step state, the completion barrier, and index lookups
	index    map[string]*Step
	finished bool // once completion wins the transition lock, later Steer requests are rejected
}

func New(jobID string, steps []*Step) (*DAG, error) {
	// Session ownership uses "<job-id>:<step-id>" for DAG child sessions.
	// Keep runtime IDs inside the same domain accepted by memory archives:
	// job IDs cannot contain the delimiter, and neither identity may be empty
	// (or contain NUL, which breaks SQLite text/prefix semantics).
	if strings.TrimSpace(jobID) == "" || strings.ContainsAny(jobID, ":\x00") {
		return nil, fmt.Errorf("invalid DAG job ID %q", jobID)
	}
	d := &DAG{JobID: jobID, Steps: steps, index: map[string]*Step{}}
	for _, s := range steps {
		if strings.TrimSpace(s.ID) == "" || strings.ContainsRune(s.ID, '\x00') {
			return nil, fmt.Errorf("invalid DAG step ID %q", s.ID)
		}
		if _, dup := d.index[s.ID]; dup {
			return nil, fmt.Errorf("步骤 id 重复: %s", s.ID)
		}
		if s.Status == "" {
			s.Status = Pending
		}
		d.index[s.ID] = s
	}
	if err := d.validate(); err != nil {
		return nil, err
	}
	return d, nil
}

// validate 检查依赖是否存在、是否成环（原 agentflow orchestrator.validateDAG 思路）。
// 只在 New() 里调用一次，这时候 DAG 还没有交给任何其它 goroutine，不需要加锁。
func (d *DAG) validate() error {
	for _, s := range d.Steps {
		for _, dep := range s.DependsOn {
			if _, ok := d.index[dep]; !ok {
				return fmt.Errorf("步骤 %s 依赖了不存在的步骤 %s", s.ID, dep)
			}
		}
	}
	state := map[string]int{} // 0=未访问 1=在栈上 2=已完成
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("DAG 存在环，涉及步骤 %s", id)
		case 2:
			return nil
		}
		state[id] = 1
		for _, dep := range d.index[id].DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for _, s := range d.Steps {
		if err := visit(s.ID); err != nil {
			return err
		}
	}
	return nil
}

// Get 返回 *Step 本身，调用方可以读 ID/Agent/Input/DependsOn（运行期间不变），
// 但不应该直接读 Status/Output/Error——用 StepState() 读那三个字段的一致快照。
func (d *DAG) Get(id string) (*Step, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	s, ok := d.index[id]
	return s, ok
}

// StepState 是 Status/Output/Error 的一次性快照，替代直接读 *Step 的这三个字段。
type StepState struct {
	Status     Status
	Output     string
	Error      string
	Generation int64
}

// State 原子地读出一个步骤当前的 Status/Output/Error；步骤不存在时第二个返回值是 false。
func (d *DAG) State(id string) (StepState, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	s, ok := d.index[id]
	if !ok {
		return StepState{}, false
	}
	return StepState{Status: s.Status, Output: s.Output, Error: s.Error, Generation: s.Generation}, true
}

// SnapshotSteps returns a consistent, detached copy of every Step. Mutable execution
// state and dependency slices are copied while holding the DAG read lock.
func (d *DAG) SnapshotSteps() []Step {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]Step, 0, len(d.Steps))
	for _, step := range d.Steps {
		snapshot := *step
		snapshot.DependsOn = append([]string(nil), step.DependsOn...)
		out = append(out, snapshot)
	}
	return out
}

// SetGeneration applies the durable event-history generation loaded after an atomic
// plan save. It is used before execution starts, never while a step is running.
func (d *DAG) SetGeneration(id string, generation int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.index[id]
	if !ok {
		return fmt.Errorf("unknown DAG step %q", id)
	}
	if s.Status == Running {
		return fmt.Errorf("cannot change generation of running DAG step %q", id)
	}
	s.Generation = generation
	return nil
}

// SetRunning/SetDone/SetFailed 是 Step 状态转换的唯一入口（配合包注释），Executor 用它们
// 代替直接给 *Step 的字段赋值。
func (d *DAG) SetRunning(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.index[id]; ok {
		s.Status = Running
	}
}

// StartStep atomically claims a currently-ready Pending Step and returns the
// generation captured by this execution. A Steer reset after this point advances
// the generation and fences this execution's eventual result.
func (d *DAG) StartStep(id string) (StepState, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return StepState{}, false
	}
	s, ok := d.index[id]
	if !ok || s.Status != Pending {
		return StepState{}, false
	}
	for _, dep := range s.DependsOn {
		if d.index[dep].Status != Done {
			return StepState{}, false
		}
	}
	s.Status = Running
	return StepState{Status: s.Status, Output: s.Output, Error: s.Error, Generation: s.Generation}, true
}

// TransitionAtGeneration persists and applies a Step transition under the same
// lock used by Steer. The persistence callback runs only if the generation still
// matches. A false applied result means the execution is stale and must be ignored.
func (d *DAG) TransitionAtGeneration(id string, generation int64, status Status, output, errMsg string, persist func() error) (applied bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.index[id]
	if !ok || d.finished || s.Generation != generation {
		return false, nil
	}
	if persist != nil {
		if err := persist(); err != nil {
			return false, err
		}
	}
	s.Status, s.Output, s.Error = status, output, errMsg
	return true, nil
}

func (d *DAG) SetDone(id, output string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.index[id]; ok {
		s.Status, s.Output, s.Error = Done, output, ""
	}
}

func (d *DAG) SetFailed(id, errMsg string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.index[id]; ok {
		s.Status, s.Error = Failed, errMsg
	}
}

// Ready 返回当前可以执行的步骤：所有依赖都 Done，且自身仍是 Pending。
func (d *DAG) Ready() []*Step {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []*Step
	for _, s := range d.Steps {
		if s.Status != Pending {
			continue
		}
		ok := true
		for _, dep := range s.DependsOn {
			if d.index[dep].Status != Done {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	return out
}

func (d *DAG) Done() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, s := range d.Steps {
		if s.Status != Done {
			return false
		}
	}
	return true
}

// Failed returns an unsafe blocked failure before ordinary failures. A DAG must
// never enter automatic replanning while any Step still requires explicit recovery.
func (d *DAG) Failed() *Step {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for pass := 0; pass < 2; pass++ {
		for _, s := range d.Steps {
			if s.Status != Failed {
				continue
			}
			blocked := IsRecoveryBlockedError(s.Error) || IsPersistenceBlockedError(s.Error)
			if (pass == 0 && !blocked) || (pass == 1 && blocked) {
				continue
			}
			snapshot := *s
			snapshot.DependsOn = append([]string(nil), s.DependsOn...)
			return &snapshot
		}
	}
	return nil
}

// Downstream 返回受某个步骤影响的所有下游步骤（含间接依赖），
// 供 Steer 影响范围重跑使用（文档第 4 节"只重跑受影响的节点"）。
// 只读 DependsOn（运行期间不变的字段），不需要加锁；保持无锁是因为 Reset 要在持锁状态下
// 调用它，加锁会自死锁——调用方如果单独调用 Downstream，这个方法本身仍然是并发安全的，
// 因为它不触碰会被并发修改的 Status/Output/Error 字段。
func (d *DAG) Downstream(id string) []*Step {
	affected := map[string]bool{id: true}
	changed := true
	for changed {
		changed = false
		for _, s := range d.Steps {
			if affected[s.ID] {
				continue
			}
			for _, dep := range s.DependsOn {
				if affected[dep] {
					affected[s.ID] = true
					changed = true
					break
				}
			}
		}
	}
	var out []*Step
	for _, s := range d.Steps {
		if affected[s.ID] && s.ID != id {
			out = append(out, s)
		}
	}
	return out
}

// GenerationStepResetter atomically advances durable Step generations and clears
// their current execution state. Implementations must leave all rows unchanged on error.
type GenerationStepResetter interface {
	ResetSteps(job string, ids []string) (map[string]int64, error)
}

type GenerationStepDefinitionResetter interface {
	ResetStepsWithDefinitions(job string, steps []PlanStep) (map[string]int64, error)
}

// ResetPersistently serializes Steer with DAG completion checks. The durable reset
// commits while the DAG state lock is held; memory is changed only after commit succeeds.
// This deliberately holds the lock across the SQLite transaction: Steer is infrequent,
// and observing a half-applied reset would be a correctness failure.
func (d *DAG) ResetPersistently(id string, resetter GenerationStepResetter) error {
	if resetter == nil {
		return fmt.Errorf("persistent Step resetter is required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return fmt.Errorf("DAG %s has already completed; Step reset is no longer accepted", d.JobID)
	}
	if _, ok := d.index[id]; !ok {
		return fmt.Errorf("unknown DAG step %q", id)
	}
	affected := []*Step{d.index[id]}
	affected = append(affected, d.downstreamLocked(id)...)
	for _, step := range affected {
		if step.Status == Running {
			return fmt.Errorf("cannot Steer job %s while affected step %s is running", d.JobID, step.ID)
		}
	}
	ids := make([]string, 0, len(affected))
	definitions := make([]PlanStep, 0, len(affected))
	for _, step := range affected {
		ids = append(ids, step.ID)
		definitions = append(definitions, PlanStep{ID: step.ID, Agent: step.Agent, Input: step.Input, DependsOn: append([]string(nil), step.DependsOn...)})
	}
	var generations map[string]int64
	var err error
	if checked, ok := resetter.(GenerationStepDefinitionResetter); ok {
		generations, err = checked.ResetStepsWithDefinitions(d.JobID, definitions)
	} else {
		generations, err = resetter.ResetSteps(d.JobID, ids)
	}
	if err != nil {
		return fmt.Errorf("persist Steer reset for job %s step %s: %w", d.JobID, id, err)
	}
	for _, step := range affected {
		generation, ok := generations[step.ID]
		if !ok {
			// The resetter contract requires a complete result. Treat a broken
			// implementation as a fatal consistency error rather than guessing.
			return fmt.Errorf("persistent reset omitted generation for step %s", step.ID)
		}
		step.Generation = generation
		step.Status, step.Output, step.Error = Pending, "", ""
	}
	return nil
}

// FinishIfDone is the completion side of the Steer/finish barrier. Exactly one
// transition wins: either Steer commits its reset first and this returns false,
// or completion is recorded first and subsequent Steer requests are rejected.
func (d *DAG) FinishIfDone() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return true
	}
	for _, step := range d.Steps {
		if step.Status != Done {
			return false
		}
	}
	d.finished = true
	return true
}

// Reset is retained for in-memory DAG construction/tests. Runtime Steer must use
// ResetPersistently so a process restart cannot resurrect the pre-Steer state.
func (d *DAG) Reset(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finished {
		return
	}
	if step, ok := d.index[id]; ok {
		step.Status, step.Output, step.Error = Pending, "", ""
	}
	for _, step := range d.downstreamLocked(id) {
		step.Status, step.Output, step.Error = Pending, "", ""
	}
}
func (d *DAG) downstreamLocked(id string) []*Step {
	affected := map[string]bool{id: true}
	changed := true
	for changed {
		changed = false
		for _, s := range d.Steps {
			if affected[s.ID] {
				continue
			}
			for _, dep := range s.DependsOn {
				if affected[dep] {
					affected[s.ID] = true
					changed = true
					break
				}
			}
		}
	}
	var out []*Step
	for _, s := range d.Steps {
		if affected[s.ID] && s.ID != id {
			out = append(out, s)
		}
	}
	return out
}

// AgentRunner 是执行一个步骤需要的能力：内核 session.Agent 的最小子集。
type AgentRunner interface {
	Run(ctx context.Context, sess *session.Session, input string) (string, error)
}

// StepRow 是 LoadSteps 返回的一条步骤状态，供 resume 时判断是否跳过（文档第 11.2 节）。
type StepRow struct {
	Agent, Input          string
	Status, Output, Error string
	DependsOn             []string
	Generation            int64
}

// StepSaver 由 store 插件实现，用于 resume。sqlite.Store 实现了这个接口。
type StepSaver interface {
	SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error
	LoadSteps(job string) (map[string]StepRow, error)
}

// GenerationStepSaver adds update-only compare-and-swap persistence for active execution attempts.
// The Step row must already exist (normally via AtomicPlanSaver.SavePlan); a missing row or
// mismatched generation is rejected so a stale execution cannot recreate a replanned Step.
type GenerationStepSaver interface {
	SaveStepAtGeneration(job, id, agent, input, status, output, errMsg string, dependsOn []string, generation int64) error
	ResetSteps(job string, ids []string) (map[string]int64, error)
}

// PlanStep is the immutable definition of one node in a persisted DAG plan.
type PlanStep struct {
	ID, Agent, Input string
	DependsOn        []string
}

// AtomicPlanSaver persists a complete plan as one transaction. Implementations must
// preserve existing execution state and reject conflicting step definitions.
type AtomicPlanSaver interface {
	SavePlan(job string, steps []PlanStep) error
}

// Executor 顺序/按依赖执行 DAG：没有依赖关系的步骤理论上可以并发，
// 同批次步骤真的并发执行；批次内的所有 Step 字段读写都通过 DAG 的方法（见包注释），
// 不直接触碰 *Step 的字段。
type Executor struct {
	Agents map[string]AgentRunner
	Saver  StepSaver
	Sess   *session.Registry
	// EventLog 是会话事件日志的存储后端（docs/SESSION_LOG.md 第2.5节）。为 nil 时
	// 完全不做重放检查，行为和这个字段出现之前一样——resume 的步骤仍然能正常重跑，
	// 只是从 {system, user} 重新开始，不会接上中断前的内部历史。这是对
	// kernel/eventlog.Backend 的依赖，不是对 api.SessionLog 的依赖：runOne 自己把
	// 读出的 eventlog.Row 转换成可用的历史，这一层转换的细节见 runOne 的实现。
	EventLog eventlog.Backend
	// OnStepDone 用于通知上层（比如把进度发到事件总线），可为 nil
	OnStepDone func(step *Step)
	// OnSaveError 在 StepSaver.SaveStep 写入失败时触发（比如记日志、告警），可为 nil。
	// 这不是"要不要失败"的开关——SaveStep 失败本身总是会让这一步在内存里被标记失败
	// （见 e.save 的说明），这个回调只是让调用方能知道"失败原因是持久化层出了问题，
	// 不是 agent 本身跑错了"，方便区分两类完全不同的故障去排查。
	OnSaveError func(job, stepID string, err error)
}

// Run 执行整张 DAG 直到全部完成或某一步失败。返回失败的步骤（如果有）。span 覆盖整次
// DAG 执行（可能跨多个批次），每个步骤的 runOne 会在它下面开一个子 span——parent 先被
// trace.Start 包过一层再往下传给 runOne，子 span 才能正确挂到这个顶层 span 下面。
// persistPlan writes every planned step before the first agent runs. A crash during
// execution must leave enough information to reconstruct pending steps after restart.
func (e *Executor) persistPlan(d *DAG) error {
	if e.Saver == nil {
		return nil
	}
	if saver, ok := e.Saver.(AtomicPlanSaver); ok {
		plan := make([]PlanStep, 0, len(d.Steps))
		for _, st := range d.Steps {
			plan = append(plan, PlanStep{ID: st.ID, Agent: st.Agent, Input: st.Input, DependsOn: append([]string(nil), st.DependsOn...)})
		}
		if err := saver.SavePlan(d.JobID, plan); err != nil {
			e.reportSaveError(d.JobID, "", err)
			return fmt.Errorf("persist complete DAG plan atomically: %w", err)
		}
		// Replan may construct fresh Step objects with the default generation.
		// Reload the durable rows after SavePlan so the next execution captures
		// the generation already advanced by a prior Steer.
		rows, err := e.Saver.LoadSteps(d.JobID)
		if err != nil {
			return fmt.Errorf("reload persisted Step generations after plan save: %w", err)
		}
		for _, st := range d.Steps {
			row, ok := rows[st.ID]
			if !ok {
				return fmt.Errorf("persisted DAG plan is missing Step %s after save", st.ID)
			}
			st.Generation = row.Generation
		}
		return nil
	}
	// Compatibility path for third-party/legacy StepSaver implementations.
	rows, err := e.Saver.LoadSteps(d.JobID)
	if err != nil {
		return fmt.Errorf("load persisted DAG steps: %w", err)
	}
	for _, st := range d.Steps {
		if _, exists := rows[st.ID]; exists {
			continue
		}
		if st.Generation != 0 {
			return fmt.Errorf("cannot seed missing legacy Step %s at generation %d", st.ID, st.Generation)
		}
		// SaveStep is the creation path for legacy savers. A generation-aware
		// saver may deliberately implement SaveStepAtGeneration as update-only.
		if err := e.Saver.SaveStep(d.JobID, st.ID, st.Agent, st.Input, string(Pending), "", "", st.DependsOn); err != nil {
			e.reportSaveError(d.JobID, st.ID, err)
			return fmt.Errorf("persist DAG plan step %s: %w", st.ID, err)
		}
	}
	return nil
}

// Prepare durably publishes the complete plan and loads its current generations.
// Callers that expose a DAG to concurrent Steer requests should prepare it first.
func (e *Executor) Prepare(d *DAG) error {
	return e.persistPlan(d)
}

// Run executes a DAG, preparing its durable plan before the first Step starts.
func (e *Executor) Run(parent context.Context, d *DAG) (*Step, error) {
	return e.run(parent, d, false)
}

// RunPrepared executes a DAG whose plan has already been durably prepared.
// The caller must not mutate the plan between Prepare and RunPrepared.
func (e *Executor) RunPrepared(parent context.Context, d *DAG) (*Step, error) {
	return e.run(parent, d, true)
}

func (e *Executor) run(parent context.Context, d *DAG, prepared bool) (failed *Step, err error) {
	ctx, span := trace.Start(parent, "dag.Executor.Run", trace.Attr("job", d.JobID), trace.Attr("steps", len(d.Steps)))
	defer func() { span.End(err) }()

	if !prepared {
		if err := e.persistPlan(d); err != nil {
			return nil, err
		}
	}

	for {
		if d.FinishIfDone() {
			return nil, nil
		}
		batch := d.Ready()
		if len(batch) == 0 {
			if f := d.Failed(); f != nil {
				failed, err = f, stepFailureError(f)
				return
			}
			err = fmt.Errorf("DAG 卡住：没有可执行的步骤，但也没有全部完成（可能存在未处理的失败）")
			return
		}
		var wg sync.WaitGroup
		for _, step := range batch {
			state, started := d.StartStep(step.ID)
			if !started {
				continue
			}
			wg.Add(1)
			go func(st *Step, generation int64) {
				defer wg.Done()
				e.runOne(ctx, d, st, generation)
			}(step, state.Generation)
		}
		wg.Wait()
		if f := d.Failed(); f != nil {
			failed, err = f, stepFailureError(f)
			return
		}
	}
}

func (e *Executor) runOne(ctx context.Context, d *DAG, st *Step, generations ...int64) {
	generation := st.Generation
	if len(generations) > 0 {
		generation = generations[0]
	} else if state, ok := d.State(st.ID); ok {
		generation = state.Generation
	}
	ctx, span := trace.Start(ctx, "dag.Step", trace.Attr("step", st.ID), trace.Attr("agent", st.Agent), trace.Attr("generation", generation))
	var stepErr error
	defer func() { span.End(stepErr) }()

	commit := func(status Status, output, errMsg string) (bool, error) {
		return d.TransitionAtGeneration(st.ID, generation, status, output, errMsg, func() error {
			return e.save(d.JobID, st, status, output, errMsg, generation)
		})
	}
	fail := func(errMsg string) {
		applied, err := commit(Failed, "", errMsg)
		if err != nil {
			blockedMsg := persistenceBlockedPrefix + fmt.Sprintf("步骤失败，但无法持久化失败状态；禁止自动重试: %s", err.Error())
			applied, _ = d.TransitionAtGeneration(st.ID, generation, Failed, "", blockedMsg, nil)
			e.reportSaveError(d.JobID, st.ID, err)
		}
		if !applied && err == nil {
			// Steer may advance the generation while an Agent is still in flight.
			// Any late error is ambiguous: a provider/model failure can happen after
			// an earlier tool call in the same Agent run already completed. Do not
			// limit this fence to ErrRecoveryBlocked, because that would leave the
			// new generation Pending and allow the same side effect to run again.
			if current, ok := d.State(st.ID); ok && current.Generation != generation && current.Status == Pending {
				detail := errMsg
				if IsRecoveryBlockedError(detail) {
					detail = strings.TrimPrefix(detail, recoveryBlockedPrefix)
				}
				blockedMsg := recoveryBlockedPrefix + fmt.Sprintf("previous generation %d returned an error after Steer; external side effects cannot be ruled out. Reconcile it before executing generation %d: %s", generation, current.Generation, detail)
				applied, err = d.TransitionAtGeneration(st.ID, current.Generation, Failed, "", blockedMsg, func() error {
					return e.save(d.JobID, st, Failed, "", blockedMsg, current.Generation)
				})
				if err != nil {
					e.reportSaveError(d.JobID, st.ID, err)
					applied, _ = d.TransitionAtGeneration(st.ID, current.Generation, Failed, "", persistenceBlockedPrefix+blockedMsg, nil)
				}
			}
		}
		if applied {
			e.notifyDone(d, st.ID)
		}
	}

	ag, ok := e.Agents[st.Agent]
	if !ok {
		errMsg := fmt.Sprintf("未知 agent %q", st.Agent)
		stepErr = errors.New(errMsg)
		fail(errMsg)
		return
	}
	input := st.Input
	for _, dep := range st.DependsOn {
		if depState, ok := d.State(dep); ok {
			input += fmt.Sprintf("\n\n[上游步骤 %s 的结果]\n%s", dep, depState.Output)
		}
	}
	_, sess, err := e.sessionFor(ctx, d.JobID, st.ID, generation)
	if err != nil {
		stepErr = err
		fail(err.Error())
		return
	}
	if sess != nil && e.Sess != nil {
		// A Step owns its process-local Session for exactly this run. Clean it up
		// on every return path, including replay-complete and recovery-blocked paths.
		defer e.Sess.DoneSession(sess)
	}
	if e.EventLog != nil {
		replayed, handled := e.tryReplay(ctx, d, st, generation)
		if handled {
			if state, ok := d.State(st.ID); ok && state.Generation == generation && state.Status == Failed {
				stepErr = errors.New(state.Error)
			}
			return
		}
		if replayed != nil {
			ctx = eventlog.WithResumeHistory(ctx, replayed)
		}
	}
	out, err := runAgentSafely(ctx, ag, sess, input)
	if err != nil {
		stepErr = err
		errMsg := err.Error()
		if errors.Is(err, session.ErrToolOutcomeUnknown) {
			errMsg = recoveryBlockedPrefix + errMsg
		}
		fail(errMsg)
		return
	}

	applied, saveErr := commit(Done, out, "")
	if saveErr == nil && !applied {
		// A successful stale generation may still have performed external side
		// effects. Its output cannot be committed to the new generation, and
		// silently leaving that generation Pending would allow an unsafe replay.
		// Require reconciliation before any new execution, even when the Agent
		// returned a successful result.
		if current, ok := d.State(st.ID); ok && current.Generation != generation && current.Status == Pending {
			blockedMsg := recoveryBlockedPrefix + fmt.Sprintf("previous generation %d completed after generation %d was steered; its external side effects must be reconciled before re-execution", generation, current.Generation)
			blocked, err := d.TransitionAtGeneration(st.ID, current.Generation, Failed, "", blockedMsg, func() error {
				return e.save(d.JobID, st, Failed, "", blockedMsg, current.Generation)
			})
			if err != nil {
				e.reportSaveError(d.JobID, st.ID, err)
				blocked, _ = d.TransitionAtGeneration(st.ID, current.Generation, Failed, "", persistenceBlockedPrefix+blockedMsg, nil)
			}
			if blocked {
				e.notifyDone(d, st.ID)
			}
		}
		return
	}
	if saveErr != nil {
		msg := persistenceBlockedPrefix + fmt.Sprintf("步骤执行成功，但保存结果失败；禁止自动重新规划或重试: %s", saveErr.Error())
		stepErr = fmt.Errorf("%w: save step after success: %v", ErrPersistenceBlocked, saveErr)
		// The same generation may still be current. Mark it blocked in memory,
		// then make a best-effort durable write. If Steer already won, both writes
		// are fenced and the new generation remains Pending.
		blocked, _ := d.TransitionAtGeneration(st.ID, generation, Failed, "", msg, nil)
		if blocked {
			if err := e.save(d.JobID, st, Failed, "", msg, generation); err != nil {
				e.reportSaveError(d.JobID, st.ID, err)
			}
			e.reportSaveError(d.JobID, st.ID, saveErr)
			e.notifyDone(d, st.ID)
		}
		return
	}
	if applied {
		e.notifyDone(d, st.ID)
	}
}

// runAgentSafely contains a panic at the AgentRunner boundary. A panic may occur
// after an external side effect has started, so it must be treated as an unknown
// outcome rather than an ordinary agent error that the planner may retry.
func runAgentSafely(ctx context.Context, agent AgentRunner, sess *session.Session, input string) (output string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%w: agent runner panicked; external side effects cannot be ruled out: %v", session.ErrToolOutcomeUnknown, recovered)
		}
	}()
	return agent.Run(ctx, sess, input)
}

// saveOrWarn 用于"这一步本来就已经判定失败"的三个分支（未知 agent/session 错误/
// agent 本身报错）：这些分支下内存状态已经是 Failed，SaveStep 再失败不会造成"内存说
// 成功、数据库说别的"这种致命的不一致——两边都是失败，只是数据库那条记录没更新成最新的
// 失败原因。仍然要报出来（OnSaveError），因为 resume 时少了这条记录会影响进度重建，
// 只是不需要像成功路径那样做"降级"处理（本来就是 Failed，没有更差的状态可以降级到）。
func (e *Executor) saveOrWarn(job string, st *Step, status Status, output, errMsg string) {
	if err := e.save(job, st, status, output, errMsg, st.Generation); err != nil {
		e.reportSaveError(job, st.ID, err)
	}
}

func (e *Executor) reportSaveError(job, id string, err error) {
	if e.OnSaveError != nil {
		e.OnSaveError(job, id, err)
	}
}
func (e *Executor) sessionFor(ctx context.Context, job, stepID string, generation int64) (context.Context, *session.Session, error) {
	if e.Sess == nil {
		return ctx, nil, nil
	}
	sessionID := stepSessionID(job, stepID, generation)
	c, s, err := e.Sess.StartUnique(ctx, sessionID)
	if err != nil {
		return ctx, nil, fmt.Errorf("start DAG Step Session %s: %w", sessionID, err)
	}
	return c, s, nil
}

// tryReplay 检查这个步骤的子会话有没有可重放的历史（docs/SESSION_LOG.md 第2.5节）。
// 返回值：
//   - handled==true 表示这个步骤已经在日志里有最终答案（上次跑到了终点，只是没来得及
//     标记完成就中断了，或者纯粹是被重复调度）——这个函数已经自己完成了 SetDone/save/
//     notifyDone 之外的状态收尾（调用方只需要再 notifyDone 一次就返回，不要再调
//     ag.Run），不需要调用方再做别的。
//   - handled==false 时，返回的 []api.Message 非 nil 表示有部分历史可以接着跑
//     （调用方应该把它放进 ctx 再调 ag.Run）；为 nil 表示没有历史（全新步骤，或者
//     日志为空），调用方按原来的路径从 {system, user} 开始。
//
// 事件日志读取或解析失败时必须 fail closed：日志可能包含已经开始但结果未知的工具副作用，
// 把它当成没有历史从头运行可能重复外部操作。只有明确读取成功且日志为空时才按新步骤运行。
func (e *Executor) tryReplay(ctx context.Context, d *DAG, st *Step, generation int64) (history []api.Message, handled bool) {
	sessionID := stepSessionID(d.JobID, st.ID, generation)
	events, err := (eventlog.StoreAdapter{Backend: e.EventLog}).Load(ctx, sessionID)
	commit := func(status Status, output, errMsg string) (bool, error) {
		return d.TransitionAtGeneration(st.ID, generation, status, output, errMsg, func() error {
			return e.save(d.JobID, st, status, output, errMsg, generation)
		})
	}
	failReplay := func(message string) {
		applied, saveErr := commit(Failed, "", message)
		if saveErr != nil {
			blocked := persistenceBlockedPrefix + "事件日志恢复失败，且失败状态无法持久化；禁止自动重试: " + saveErr.Error()
			applied, _ = d.TransitionAtGeneration(st.ID, generation, Failed, "", blocked, nil)
			e.reportSaveError(d.JobID, st.ID, saveErr)
		}
		if !applied && saveErr == nil && IsRecoveryBlockedError(message) {
			if current, ok := d.State(st.ID); ok && current.Generation != generation && current.Status == Pending {
				blocked := recoveryBlockedPrefix + fmt.Sprintf("previous generation %d has an unresolved EventLog outcome; reconcile it before executing generation %d: %s", generation, current.Generation, strings.TrimPrefix(message, recoveryBlockedPrefix))
				applied, saveErr = d.TransitionAtGeneration(st.ID, current.Generation, Failed, "", blocked, func() error {
					return e.save(d.JobID, st, Failed, "", blocked, current.Generation)
				})
				if saveErr != nil {
					e.reportSaveError(d.JobID, st.ID, saveErr)
					applied, _ = d.TransitionAtGeneration(st.ID, current.Generation, Failed, "", persistenceBlockedPrefix+blocked, nil)
				}
			}
		}
		if applied {
			e.notifyDone(d, st.ID)
		}
	}
	if err != nil {
		msg := recoveryBlockedPrefix + "unable to read prior session events; refusing automatic replay because prior tool side effects cannot be ruled out: " + err.Error()
		failReplay(msg)
		return nil, true
	}
	if len(events) == 0 {
		return nil, false
	}
	result, err := eventlog.Replay(events)
	if err != nil {
		msg := recoveryBlockedPrefix + "prior session event log is malformed; refusing automatic replay because prior tool side effects cannot be ruled out: " + err.Error()
		failReplay(msg)
		return nil, true
	}
	if result.Complete {
		applied, saveErr := commit(Done, result.FinalAnswer, "")
		if saveErr != nil {
			msg := persistenceBlockedPrefix + fmt.Sprintf("步骤已从事件日志恢复完成，但保存结果失败；禁止自动重新规划或重试: %s", saveErr.Error())
			blocked, _ := d.TransitionAtGeneration(st.ID, generation, Failed, "", msg, nil)
			if blocked {
				if err := e.save(d.JobID, st, Failed, "", msg, generation); err != nil {
					e.reportSaveError(d.JobID, st.ID, err)
				}
				e.reportSaveError(d.JobID, st.ID, saveErr)
			}
		}
		if applied {
			e.notifyDone(d, st.ID)
		}
		return nil, true
	}
	if len(result.UnknownToolAttempts) > 0 {
		var details []string
		for _, attempt := range result.UnknownToolAttempts {
			policy := "not declared idempotent"
			if attempt.Idempotent {
				policy = "declared idempotent"
			}
			if attempt.Irreversible {
				policy += ", irreversible"
			}
			details = append(details, fmt.Sprintf("%s (%s; %s)", attempt.Name, attempt.ID, policy))
		}
		msg := recoveryBlockedPrefix + "tool outcome unknown; automatic replay is blocked pending reconciliation: " + strings.Join(details, "; ")
		failReplay(msg)
		return nil, true
	}
	return result.Messages, false
}

func stepSessionID(jobID, stepID string, generation int64) string {
	if generation == 0 {
		// Preserve the original session identity for pre-generation event history.
		return jobID + ":" + stepID
	}
	return fmt.Sprintf("%s:%s:generation:%d", jobID, stepID, generation)
}

// SessionIDForStep exposes the durable EventLog identity used by the Executor so
// recovery and reconciliation code can inspect the exact generation that ran.
func SessionIDForStep(jobID, stepID string, generation int64) string {
	return stepSessionID(jobID, stepID, generation)
}

// save 返回 SaveStep 的错误（而不是像之前那样直接丢弃），调用方（runOne）必须检查
// 这个返回值——持久化失败时内存状态和落盘状态就已经不一致了，不能假装什么都没发生。
func (e *Executor) save(job string, st *Step, status Status, output, errMsg string, generation int64) error {
	if e.Saver == nil {
		return nil
	}
	if saver, ok := e.Saver.(interface {
		SaveStepAtGeneration(string, string, string, string, string, string, string, []string, int64) error
	}); ok {
		return saver.SaveStepAtGeneration(job, st.ID, st.Agent, st.Input, string(status), output, errMsg, st.DependsOn, generation)
	}
	if generation != 0 {
		return fmt.Errorf("Step saver does not support generation-fenced writes")
	}
	return e.Saver.SaveStep(job, st.ID, st.Agent, st.Input, string(status), output, errMsg, st.DependsOn)
}

// notifyDone 把完成通知读出的 Step 快照传给 OnStepDone——调用方（main.go/事件总线）可能
// 会在回调里读 Status/Output/Error，所以传一份读好的快照副本，而不是原始 *Step 指针，
// 避免回调执行期间 DAG 继续并发修改导致回调里看到的值和触发那一刻不一致。
func (e *Executor) notifyDone(d *DAG, id string) {
	if e.OnStepDone == nil {
		return
	}
	st, ok := d.Get(id)
	if !ok {
		return
	}
	state, _ := d.State(id)
	snapshot := &Step{ID: st.ID, Agent: st.Agent, Input: st.Input, DependsOn: st.DependsOn,
		Status: state.Status, Output: state.Output, Error: state.Error, Generation: state.Generation}
	e.OnStepDone(snapshot)
}
