package delegation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/thkx/loom/kernel/coord"
)

// RuntimeStore is the narrow durable boundary needed by the delegation scheduler.
// The SQLite store satisfies this interface without becoming a dependency of this package.
type RuntimeStore interface {
	CreateDelegationPlan(parentJobID, toolCallID string, plan Plan, childJobIDs map[string]string) ([]Execution, error)
	ListDelegationExecutions(parentJobID, toolCallID string) ([]Execution, error)
	EnsureDelegatedJob(parentJobID, toolCallID, taskID string) (childJobID, jobStatus string, created bool, err error)
	UpdateDelegationExecution(parentJobID, toolCallID, taskID string, status ExecutionStatus, report *Report) error
}

// ChildExecutor owns the child Job lifecycle. RunChild must resume an existing stable
// child Job rather than creating a replacement; RecoverChild may reconstruct a terminal
// report from the durable JobResult when JobEnd succeeded but report persistence did not.
type ChildExecutor interface {
	RunChild(ctx context.Context, execution Execution, dependencies map[string]Report) (Report, error)
	RecoverChild(ctx context.Context, execution Execution) (report Report, recovered bool, err error)
}

// TerminalChildValidator checks a persisted terminal report against the child Job's
// durable lifecycle when that Job record is still available. Missing/compacted Jobs
// may be treated as unavailable evidence; a present contradictory Job must fail closed.
type TerminalChildValidator interface {
	ValidateTerminalChild(ctx context.Context, execution Execution, report Report) error
}

// RuntimePolicy contains resource guards, not a product-level Agent-count limit.
// MaxTasks bounds one invocation; MaxConcurrent bounds simultaneous child execution.
// Both are supplied by the host configuration and must be positive.
type RuntimePolicy struct {
	MaxTasks      int
	MaxConcurrent int
}

// Runtime coordinates one level of durable child delegation.
type Runtime struct {
	Store         RuntimeStore
	Children      ChildExecutor
	Policy        RuntimePolicy
	NewJobID      func() string
	ValidateAgent func(name string) error
	JobLock       coord.Locker
}

// Execute persists the complete plan before launching any child. Task count is dynamic
// up to the configured safety budget; concurrency only controls how many run at once.
func (r *Runtime) Execute(ctx context.Context, parentJobID, toolCallID string, plan Plan) ([]Report, error) {
	if r.Store == nil || r.Children == nil {
		return nil, fmt.Errorf("delegation runtime requires a store and child executor")
	}
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(toolCallID) == "" {
		return nil, fmt.Errorf("parent job ID and tool call ID are required")
	}
	if r.Policy.MaxTasks <= 0 || r.Policy.MaxConcurrent <= 0 {
		return nil, fmt.Errorf("delegation task and concurrency budgets must be positive")
	}
	if err := ValidateGraph(plan, r.Policy.MaxTasks); err != nil {
		return nil, err
	}
	if r.ValidateAgent == nil {
		return nil, fmt.Errorf("delegation runtime requires an Agent definition validator")
	}
	for _, task := range plan.Tasks {
		if err := r.ValidateAgent(task.Agent); err != nil {
			return nil, fmt.Errorf("task %s Agent %q is not allowed: %w", task.ID, task.Agent, err)
		}
	}
	if r.NewJobID == nil {
		return nil, fmt.Errorf("delegation runtime requires a child job ID generator")
	}
	// Do not create durable delegation state when the caller has already cancelled.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	childIDs := make(map[string]string, len(plan.Tasks))
	for _, task := range plan.Tasks {
		id := strings.TrimSpace(r.NewJobID())
		if id == "" {
			return nil, fmt.Errorf("child job ID generator returned an empty ID for task %q", task.ID)
		}
		childIDs[task.ID] = id
	}
	if _, err := r.Store.CreateDelegationPlan(parentJobID, toolCallID, plan, childIDs); err != nil {
		return nil, fmt.Errorf("persist delegation plan before execution: %w", err)
	}

	records, err := r.Store.ListDelegationExecutions(parentJobID, toolCallID)
	if err != nil {
		return nil, fmt.Errorf("load persisted delegation executions: %w", err)
	}
	byID := make(map[string]Execution, len(records))
	for _, record := range records {
		if record.ParentJobID != parentJobID || record.ToolCallID != toolCallID {
			return nil, fmt.Errorf("delegation store returned a record for a different invocation")
		}
		if err := record.Task.ValidateIdentity(plan); err != nil {
			return nil, err
		}
		if err := validateExecutionState(record); err != nil {
			return nil, fmt.Errorf("invalid persisted delegation state for task %s: %w", record.Task.ID, err)
		}
		byID[record.Task.ID] = record
	}
	if len(byID) != len(plan.Tasks) {
		return nil, fmt.Errorf("persisted delegation plan is incomplete: expected %d tasks, found %d", len(plan.Tasks), len(byID))
	}

	reports := make(map[string]Report, len(plan.Tasks))
	for len(reports) < len(plan.Tasks) {
		// A cancelled parent must not launch another scheduling wave. Child reports
		// from the previous wave are already durable; untouched tasks remain planned
		// and can be picked up when the same delegation invocation is resumed.
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		// First resolve dependency failures. A dependent task is terminally blocked
		// without creating a child Job if any prerequisite did not complete.
		// Propagate blocked dependencies to a fixed point before selecting ready work.
		// Plan order is model-authored and must not affect whether a transitive dependent
		// is incorrectly launched in the same scheduling wave.
		for {
			changed := false
			for _, task := range plan.Tasks {
				if _, done := reports[task.ID]; done {
					continue
				}
				for _, depID := range task.DependsOn {
					if dep, terminal := reports[depID]; terminal && dep.Status != ReportCompleted {
						report := Report{Version: ContractVersion, TaskID: task.ID, Agent: task.Agent,
							Status: ReportBlocked, Summary: "blocked because prerequisite task " + depID + " did not complete"}
						if err := r.Store.UpdateDelegationExecution(parentJobID, toolCallID, task.ID, ExecutionBlocked, &report); err != nil {
							return nil, fmt.Errorf("persist blocked task %s: %w", task.ID, err)
						}
						reports[task.ID] = report
						changed = true
						break
					}
				}
			}
			if !changed {
				break
			}
		}
		if len(reports) == len(plan.Tasks) {
			break
		}

		ready := make([]Execution, 0)
		for _, task := range plan.Tasks {
			if _, done := reports[task.ID]; done {
				continue
			}
			allDepsDone := true
			for _, depID := range task.DependsOn {
				if _, done := reports[depID]; !done {
					allDepsDone = false
					break
				}
			}
			if allDepsDone {
				ready = append(ready, byID[task.ID])
			}
		}
		if len(ready) == 0 {
			return nil, fmt.Errorf("delegation scheduler stalled with %d unfinished task(s)", len(plan.Tasks)-len(reports))
		}
		if len(ready) > r.Policy.MaxConcurrent {
			ready = ready[:r.Policy.MaxConcurrent]
		}

		type result struct {
			taskID string
			report Report
			err    error
		}
		results := make(chan result, len(ready))
		var wg sync.WaitGroup
		for _, execution := range ready {
			execution := execution
			wg.Add(1)
			go func() {
				defer wg.Done()
				report, runErr := r.executeOne(ctx, parentJobID, toolCallID, execution, reports)
				results <- result{taskID: execution.Task.ID, report: report, err: runErr}
			}()
		}
		wg.Wait()
		close(results)
		for item := range results {
			if item.err != nil {
				return nil, item.err
			}
			reports[item.taskID] = item.report
		}
	}

	out := make([]Report, 0, len(plan.Tasks))
	for _, task := range plan.Tasks {
		out = append(out, reports[task.ID])
	}
	return out, nil
}

// validateExecutionState rejects contradictory durable lifecycle snapshots before
// the scheduler can treat a task as complete or execute it again.
func validateExecutionState(execution Execution) error {
	var expected ReportStatus
	switch execution.Status {
	case ExecutionPlanned, ExecutionRunning:
		if execution.Report != nil {
			return fmt.Errorf("non-terminal status %q has a terminal report", execution.Status)
		}
		return nil
	case ExecutionCompleted:
		expected = ReportCompleted
	case ExecutionFailed:
		expected = ReportFailed
	case ExecutionBlocked:
		expected = ReportBlocked
	case ExecutionCancelled:
		expected = ReportCancelled
	default:
		return fmt.Errorf("unknown execution status %q", execution.Status)
	}
	if execution.Report == nil {
		return fmt.Errorf("terminal status %q has no report", execution.Status)
	}
	if execution.Report.Status != expected {
		return fmt.Errorf("execution status %q conflicts with report status %q", execution.Status, execution.Report.Status)
	}
	return execution.Report.Validate(execution.Task)
}

func (r *Runtime) executeOne(ctx context.Context, parentJobID, toolCallID string, execution Execution, allReports map[string]Report) (result Report, retErr error) {
	// A previously persisted terminal report is authoritative. Do not reconstruct or
	// rewrite it: the child Job may have been compacted or its result snapshot expired.
	if execution.Report != nil {
		if err := execution.Report.Validate(execution.Task); err != nil {
			return Report{}, fmt.Errorf("validate persisted report for task %s: %w", execution.Task.ID, err)
		}
		if validator, ok := r.Children.(TerminalChildValidator); ok {
			if err := validator.ValidateTerminalChild(ctx, execution, *execution.Report); err != nil {
				return Report{}, fmt.Errorf("validate terminal child Job for task %s: %w", execution.Task.ID, err)
			}
		}
		return *execution.Report, nil
	}

	// The child Job ID is already durable in the delegation plan. Acquire its
	// execution lock before creating/exposing the Job in the Job store, otherwise a
	// concurrent direct Resume could discover and claim it in the gap between
	// EnsureDelegatedJob and Acquire.
	childID := strings.TrimSpace(execution.ChildJobID)
	if childID == "" {
		return Report{}, fmt.Errorf("persisted child Job ID is missing for task %s", execution.Task.ID)
	}
	if r.JobLock != nil {
		holder := fmt.Sprintf("delegation:%p", r)
		ok, err := r.JobLock.Acquire(ctx, childID, holder)
		if err != nil {
			return Report{}, fmt.Errorf("acquire child Job lock %s: %w", childID, err)
		}
		if !ok {
			return Report{}, fmt.Errorf("child Job %s is already owned by another execution", childID)
		}
		defer func() {
			if err := r.JobLock.Release(context.Background(), childID, holder); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("release child Job lock %s: %w", childID, err))
			}
		}()
	}

	ensuredChildID, _, _, err := r.Store.EnsureDelegatedJob(parentJobID, toolCallID, execution.Task.ID)
	if err != nil {
		return Report{}, fmt.Errorf("ensure child job for task %s: %w", execution.Task.ID, err)
	}
	if ensuredChildID != childID {
		return Report{}, fmt.Errorf("persisted child Job ID changed for task %s: plan has %s, Job store returned %s", execution.Task.ID, childID, ensuredChildID)
	}
	execution.ChildJobID = childID
	if execution.Status == ExecutionPlanned {
		execution.Status = ExecutionRunning
	}
	dependencies := make(map[string]Report, len(execution.Task.DependsOn))
	for _, depID := range execution.Task.DependsOn {
		dependencies[depID] = allReports[depID]
	}
	if recovered, ok, err := r.Children.RecoverChild(ctx, execution); err != nil {
		return Report{}, fmt.Errorf("recover child task %s: %w", execution.Task.ID, err)
	} else if ok {
		if err := recovered.Validate(execution.Task); err != nil {
			return Report{}, fmt.Errorf("validate recovered report for task %s: %w", execution.Task.ID, err)
		}
		if err := r.persistReport(parentJobID, toolCallID, execution.Task.ID, recovered); err != nil {
			return Report{}, err
		}
		return recovered, nil
	}

	// Recovery may involve storage or reconciliation work that does not promptly
	// observe context cancellation. Re-check before starting a new child execution:
	// cancellation during recovery must not turn into a fresh run.
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}

	report, runErr := r.Children.RunChild(ctx, execution, dependencies)
	if runErr != nil {
		// Infrastructure and persistence errors are not child task outcomes. Do not
		// fabricate a terminal report or make dependent tasks believe the child failed.
		return Report{}, fmt.Errorf("run child task %s: %w", execution.Task.ID, runErr)
	}
	if err := report.Validate(execution.Task); err != nil {
		return Report{}, fmt.Errorf("validate child report for task %s: %w", execution.Task.ID, err)
	}
	if err := r.persistReport(parentJobID, toolCallID, execution.Task.ID, report); err != nil {
		return Report{}, err
	}
	return report, nil
}

func (r *Runtime) persistReport(parentJobID, toolCallID, taskID string, report Report) error {
	status := map[ReportStatus]ExecutionStatus{
		ReportCompleted: ExecutionCompleted,
		ReportFailed:    ExecutionFailed,
		ReportBlocked:   ExecutionBlocked,
		ReportCancelled: ExecutionCancelled,
	}[report.Status]
	if status == "" {
		return fmt.Errorf("unsupported child report status %q", report.Status)
	}
	if err := r.Store.UpdateDelegationExecution(parentJobID, toolCallID, taskID, status, &report); err != nil {
		return fmt.Errorf("persist terminal report for task %s: %w", taskID, err)
	}
	return nil
}

// ValidateIdentity ensures a persisted task belongs to the submitted plan.
// Compare the JSON representation because tasks cross a JSON persistence
// boundary: omitempty fields may decode as nil even when the submitted
// in-memory value was an empty slice.
func (t Task) ValidateIdentity(plan Plan) error {
	for _, expected := range plan.Tasks {
		if expected.ID != t.ID {
			continue
		}

		expectedJSON, err := json.Marshal(expected)
		if err != nil {
			return fmt.Errorf("marshal submitted task %q: %w", t.ID, err)
		}

		persistedJSON, err := json.Marshal(t)
		if err != nil {
			return fmt.Errorf("marshal persisted task %q: %w", t.ID, err)
		}

		if !bytes.Equal(expectedJSON, persistedJSON) {
			return fmt.Errorf("persisted task %q does not match submitted plan", t.ID)
		}
		return nil
	}

	return fmt.Errorf("delegation store returned unknown task %q", t.ID)
}
