package loop

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

// ExecutionView is a read-only projection of one durable parent Job. Its fields
// are rebuilt from the Job row, parent session events, delegation records, and
// child Job snapshots; it is not a second source of execution state.
type ExecutionView struct {
	JobID       string                     `json:"job_id"`
	Task        string                     `json:"task"`
	Status      string                     `json:"status"`
	Error       string                     `json:"error,omitempty"`
	Events      []ExecutionEvent           `json:"events"`
	Delegations []DelegationInvocationView `json:"delegations"`
}

// ExecutionEvent deliberately excludes raw prompts, tool arguments, and tool
// outputs. Those may contain credentials or private workspace data. The view
// exposes ordering and execution facts without copying sensitive event payloads.
type ExecutionEvent struct {
	Seq        int       `json:"seq"`
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`
	Summary    string    `json:"summary"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	ToolName   string    `json:"tool_name,omitempty"`
	Outcome    string    `json:"outcome,omitempty"`
}

// DelegationInvocationView corresponds to one parent delegate_tasks tool call.
// An invocation with no records is explicitly reported as not_persisted; the
// projection does not guess whether it was never entered or interrupted earlier.
type DelegationInvocationView struct {
	ToolCallID string              `json:"tool_call_id"`
	Status     string              `json:"status"`
	Tasks      []DelegatedTaskView `json:"tasks"`
}

// DelegatedTaskView keeps the durable delegation status separate from the
// child Job status. They can temporarily differ during crash recovery.
type DelegatedTaskView struct {
	TaskID           string             `json:"task_id"`
	Agent            string             `json:"agent"`
	Objective        string             `json:"objective"`
	DependsOn        []string           `json:"depends_on,omitempty"`
	ChildJobID       string             `json:"child_job_id"`
	DelegationStatus string             `json:"delegation_status"`
	ChildJobStatus   string             `json:"child_job_status"`
	Error            string             `json:"error,omitempty"`
	Report           *delegation.Report `json:"report,omitempty"`
}

type executionViewJobReader interface {
	JobTask(id string) (string, error)
	JobResult(id string) (status string, result json.RawMessage, errMsg string, err error)
}

type executionViewDelegationReader interface {
	ListDelegationExecutions(parentJobID, toolCallID string) ([]delegation.Execution, error)
	HasDelegationPlan(parentJobID, toolCallID string) (bool, error)
}

// ExecutionView returns a read-only, rebuildable view of a parent Job.
// It performs no model calls, tool execution, recovery, reconciliation, or writes.
func (a *App) ExecutionView(ctx context.Context, jobID string) (ExecutionView, error) {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return ExecutionView{}, fmt.Errorf("job ID is required")
	}
	if a.Store == nil {
		return ExecutionView{}, fmt.Errorf("job store is unavailable")
	}
	jobs, ok := a.Store.(executionViewJobReader)
	if !ok {
		return ExecutionView{}, fmt.Errorf("job store does not expose durable JobTask and JobResult reads")
	}
	delegations, ok := a.Store.(executionViewDelegationReader)
	if !ok {
		return ExecutionView{}, fmt.Errorf("job store does not expose durable delegation reads")
	}
	if a.EventLog == nil {
		return ExecutionView{}, fmt.Errorf("durable session event log is unavailable")
	}

	task, err := jobs.JobTask(jobID)
	if err != nil {
		return ExecutionView{}, fmt.Errorf("read parent Job task %s: %w", jobID, err)
	}
	status, _, errMsg, err := jobs.JobResult(jobID)
	if err != nil {
		return ExecutionView{}, fmt.Errorf("read parent Job result %s: %w", jobID, err)
	}
	events, err := (eventlog.StoreAdapter{Backend: a.EventLog}).Load(ctx, jobID)
	if err != nil {
		return ExecutionView{}, fmt.Errorf("load parent session events %s: %w", jobID, err)
	}

	view := ExecutionView{
		JobID: jobID, Task: task, Status: status, Error: errMsg,
		Events:      make([]ExecutionEvent, 0, len(events)),
		Delegations: make([]DelegationInvocationView, 0),
	}
	seenDelegations := make(map[string]struct{})
	for _, event := range events {
		summary := ExecutionEvent{
			Seq: event.Seq, Time: event.Time, Kind: string(event.Kind),
		}
		switch event.Kind {
		case api.EventUserInput:
			summary.Summary = "用户输入"
		case api.EventModelCall:
			summary.Summary = "模型调用"
			var payload struct {
				Response api.Response
			}
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return ExecutionView{}, fmt.Errorf("decode model-call event %d: %w", event.Seq, err)
			}
			for _, call := range payload.Response.ToolCalls {
				if call.Function.Name != "delegate_tasks" || call.ID == "" {
					continue
				}
				if _, exists := seenDelegations[call.ID]; exists {
					continue
				}
				seenDelegations[call.ID] = struct{}{}
				invocation, err := a.loadDelegationInvocation(jobs, delegations, jobID, call.ID)
				if err != nil {
					return ExecutionView{}, fmt.Errorf("load delegation invocation %s: %w", call.ID, err)
				}
				view.Delegations = append(view.Delegations, invocation)
			}
		case api.EventToolAttemptStarted:
			var payload struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return ExecutionView{}, fmt.Errorf("decode tool-attempt event %d: %w", event.Seq, err)
			}
			summary.Summary = "工具执行已开始"
			summary.ToolCallID, summary.ToolName = payload.ID, payload.Name
			summary.Outcome = "pending"
		case api.EventToolCall:
			var payload struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Result    string `json:"result"`
				Executed  *bool  `json:"executed"`
				Completed *bool  `json:"completed"`
				Action    string `json:"action"`
				Approved  *bool  `json:"approved"`
			}
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return ExecutionView{}, fmt.Errorf("decode tool-call event %d: %w", event.Seq, err)
			}
			if strings.TrimSpace(payload.ID) == "" || strings.TrimSpace(payload.Name) == "" {
				return ExecutionView{}, fmt.Errorf("tool-call event %d is missing its identity", event.Seq)
			}
			executed := payload.Result != ""
			if payload.Executed != nil {
				executed = *payload.Executed
			}
			completed := executed
			if payload.Completed != nil {
				completed = *payload.Completed
			}
			summary.Summary = "工具调用结果"
			summary.ToolCallID, summary.ToolName = payload.ID, payload.Name
			switch {
			case executed && !completed:
				summary.Outcome = "unknown"
			case executed:
				summary.Outcome = "completed"
			case payload.Action == "deny" || (payload.Action == "confirm" && payload.Approved != nil && !*payload.Approved):
				summary.Outcome = "denied"
			default:
				summary.Outcome = "not_executed"
			}
		case api.EventToolAttemptReconciled:
			var payload struct {
				ID         string `json:"id"`
				Resolution string `json:"resolution"`
			}
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return ExecutionView{}, fmt.Errorf("decode tool-reconciliation event %d: %w", event.Seq, err)
			}
			summary.Summary = "工具结果已人工核对"
			summary.ToolCallID, summary.Outcome = payload.ID, payload.Resolution
		case api.EventStepBoundary:
			summary.Summary = "执行步骤边界"
		default:
			summary.Summary = "未知事件类型"
		}
		view.Events = append(view.Events, summary)
	}
	return view, nil
}

func (a *App) loadDelegationInvocation(
	jobs executionViewJobReader,
	store executionViewDelegationReader,
	parentJobID, toolCallID string,
) (DelegationInvocationView, error) {
	exists, err := store.HasDelegationPlan(parentJobID, toolCallID)
	if err != nil {
		return DelegationInvocationView{}, err
	}
	records, err := store.ListDelegationExecutions(parentJobID, toolCallID)
	if err != nil {
		return DelegationInvocationView{}, err
	}
	view := DelegationInvocationView{
		ToolCallID: toolCallID,
		Status:     "persisted",
		Tasks:      make([]DelegatedTaskView, 0, len(records)),
	}
	if !exists {
		if len(records) != 0 {
			return DelegationInvocationView{}, fmt.Errorf("delegation executions exist without a persisted plan")
		}
		view.Status = "not_persisted"
		return view, nil
	}
	if len(records) == 0 {
		return DelegationInvocationView{}, fmt.Errorf("persisted delegation plan has no child execution records")
	}
	for _, record := range records {
		child := DelegatedTaskView{
			TaskID: record.Task.ID, Agent: record.Task.Agent,
			Objective:        record.Task.Objective,
			DependsOn:        append([]string(nil), record.Task.DependsOn...),
			ChildJobID:       record.ChildJobID,
			DelegationStatus: string(record.Status),
			ChildJobStatus:   "not_created",
			Report:           record.Report,
		}
		childStatus, _, childErr, err := jobs.JobResult(record.ChildJobID)
		if err != nil && err != sql.ErrNoRows {
			return DelegationInvocationView{}, fmt.Errorf("read child Job %s: %w", record.ChildJobID, err)
		}
		if err == nil {
			child.ChildJobStatus = childStatus
			child.Error = childErr
		}
		view.Tasks = append(view.Tasks, child)
	}
	return view, nil
}
