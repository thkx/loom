package ctl

import (
	"time"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

// executionViewResponse is the deliberately reduced public API shape. The
// internal ExecutionView contains task objectives and child reports needed by
// orchestration, but those contents must not cross the read-only HTTP boundary.
type executionViewResponse struct {
	Parent             executionJobResponse                  `json:"parent"`
	Events             []executionview.Event                 `json:"events"`
	UnresolvedAttempts []executionview.UnresolvedToolAttempt `json:"unresolved_tool_attempts,omitempty"`
	Delegations        []executionDelegationResponse         `json:"delegations"`
	IntegrityIssues    []string                              `json:"integrity_issues,omitempty"`
}

type executionJobResponse struct {
	ID        string     `json:"id"`
	Agent     string     `json:"agent,omitempty"`
	Status    string     `json:"status"`
	Spent     float64    `json:"spent"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type executionDelegationResponse struct {
	ToolCallID string                   `json:"tool_call_id"`
	CreatedAt  time.Time                `json:"created_at"`
	EventSeq   *int                     `json:"event_seq,omitempty"`
	Children   []executionChildResponse `json:"children"`
}

type executionChildResponse struct {
	TaskID             string                                `json:"task_id"`
	Agent              string                                `json:"agent"`
	DependsOn          []string                              `json:"depends_on,omitempty"`
	ChildJobID         string                                `json:"child_job_id"`
	Status             delegation.ExecutionStatus            `json:"status"`
	CreatedAt          time.Time                             `json:"created_at"`
	UpdatedAt          time.Time                             `json:"updated_at"`
	ReportStatus       delegation.ReportStatus               `json:"report_status,omitempty"`
	Job                *executionJobResponse                 `json:"job,omitempty"`
	Events             []executionview.Event                 `json:"events"`
	UnresolvedAttempts []executionview.UnresolvedToolAttempt `json:"unresolved_tool_attempts,omitempty"`
	Verifications      []executionview.Verification          `json:"verifications,omitempty"`
}

func publicExecutionJob(job executionview.Job) executionJobResponse {
	return executionJobResponse{
		ID: job.ID, Agent: job.Agent, Status: job.Status, Spent: job.Spent,
		StartedAt: job.StartedAt, EndedAt: job.EndedAt,
	}
}

func toExecutionViewResponse(view executionview.View) executionViewResponse {
	out := executionViewResponse{
		Parent:             publicExecutionJob(view.Parent),
		Events:             view.Events,
		UnresolvedAttempts: view.UnresolvedAttempts,
		IntegrityIssues:    view.IntegrityIssues,
		Delegations:        make([]executionDelegationResponse, 0, len(view.Delegations)),
	}
	for _, invocation := range view.Delegations {
		publicInvocation := executionDelegationResponse{
			ToolCallID: invocation.ToolCallID,
			CreatedAt:  invocation.CreatedAt,
			EventSeq:   invocation.EventSeq,
			Children:   make([]executionChildResponse, 0, len(invocation.Children)),
		}
		for _, child := range invocation.Children {
			publicChild := executionChildResponse{
				TaskID:             child.Execution.Task.ID,
				Agent:              child.Execution.Task.Agent,
				DependsOn:          child.Execution.Task.DependsOn,
				ChildJobID:         child.Execution.ChildJobID,
				Status:             child.Execution.Status,
				CreatedAt:          child.Execution.CreatedAt,
				UpdatedAt:          child.Execution.UpdatedAt,
				Events:             child.Events,
				UnresolvedAttempts: child.UnresolvedAttempts,
				Verifications:      child.Verifications,
			}
			if child.Execution.Report != nil {
				publicChild.ReportStatus = child.Execution.Report.Status
			}
			if child.Job != nil {
				job := publicExecutionJob(*child.Job)
				publicChild.Job = &job
			}
			publicInvocation.Children = append(publicInvocation.Children, publicChild)
		}
		out.Delegations = append(out.Delegations, publicInvocation)
	}
	return out
}
