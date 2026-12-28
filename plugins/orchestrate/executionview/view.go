// Package executionview builds a read-only projection of one parent Job and
// its durable child delegations. It does not execute tools or mutate Job state.
package executionview

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

// Job is the durable, non-secret execution metadata needed by the view.
type Job struct {
	ID        string     `json:"id"`
	Task      string     `json:"task"`
	Agent     string     `json:"agent,omitempty"`
	Status    string     `json:"status"`
	Spent     float64    `json:"spent"`
	CostKnown bool       `json:"cost_known"`
	Error     string     `json:"error,omitempty"`
	Report    string     `json:"-"` // Final parent result; rendered only by the authenticated local UI.
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// Review is one immutable Parent decision bound to a Child artifact digest.
type Review struct {
	ID                string    `json:"id"`
	ParentJobID       string    `json:"parent_job_id"`
	ToolCallID        string    `json:"tool_call_id"`
	TaskID            string    `json:"task_id"`
	ChildJobID        string    `json:"child_job_id"`
	ArtifactRef       string    `json:"artifact_ref"`
	ArtifactSHA256    string    `json:"artifact_sha256"`
	VerificationID    string    `json:"verification_id,omitempty"`
	ArtifactSetSHA256 string    `json:"artifact_set_sha256,omitempty"`
	Criterion         string    `json:"criterion"`
	Outcome           string    `json:"outcome"`
	Evidence          string    `json:"evidence"`
	CreatedAt         time.Time `json:"created_at"`
}

// VerificationArtifactRef is the minimal identity needed to validate a review's
// membership in the immutable verification manifest. Paths are deliberately omitted.
type VerificationArtifactRef struct {
	Ref    string
	SHA256 string
}

// Reconciliation is an operator-authored assessment kept separate from the
// immutable executor result. It is intentionally excluded from public JSON views.
type Reconciliation struct {
	ID        string    `json:"-"`
	Outcome   string    `json:"-"`
	Actor     string    `json:"-"`
	Evidence  string    `json:"-"`
	CreatedAt time.Time `json:"-"`
}

// Verification is an immutable result produced by a Loom executor, not a
// Child Agent claim or Parent-authored review. Raw command output is not exposed
// through the read-only execution view; its digests remain auditable.
type Verification struct {
	ID                string                    `json:"id"`
	ParentJobID       string                    `json:"parent_job_id"`
	ToolCallID        string                    `json:"tool_call_id"`
	TaskID            string                    `json:"task_id"`
	ChildJobID        string                    `json:"child_job_id"`
	ArtifactRef       string                    `json:"artifact_ref"`
	ArtifactSHA256    string                    `json:"artifact_sha256"`
	ArtifactSetSHA256 string                    `json:"artifact_set_sha256,omitempty"`
	ArtifactCount     int                       `json:"artifact_count"`
	ArtifactRefs      []VerificationArtifactRef `json:"-"`
	Criterion         string                    `json:"criterion"`
	Command           string                    `json:"command"`
	Executor          string                    `json:"executor"`
	Isolated          bool                      `json:"isolated"`
	Status            string                    `json:"status"`
	ExitCode          int                       `json:"exit_code"`
	StdoutSHA256      string                    `json:"stdout_sha256"`
	StderrSHA256      string                    `json:"stderr_sha256"`
	StdoutTruncated   bool                      `json:"stdout_truncated"`
	StderrTruncated   bool                      `json:"stderr_truncated"`
	StartedAt         time.Time                 `json:"started_at"`
	FinishedAt        time.Time                 `json:"finished_at"`
	Reconciliations   []Reconciliation          `json:"-"`
}

// Invocation is one persisted delegate_tasks tool invocation.
type Invocation struct {
	ParentJobID   string                 `json:"parent_job_id"`
	ToolCallID    string                 `json:"tool_call_id"`
	PlanVersion   int                    `json:"plan_version"`
	TaskCount     int                    `json:"task_count"`
	CreatedAt     time.Time              `json:"created_at"`
	Executions    []delegation.Execution `json:"executions"`
	Reviews       []Review               `json:"reviews,omitempty"`
	Verifications []Verification         `json:"verifications,omitempty"`
}

// Store is the narrow read-only persistence boundary for this projection.
type Store interface {
	ExecutionJob(ctx context.Context, jobID string) (job Job, found bool, err error)
	ExecutionDelegations(ctx context.Context, parentJobID string) ([]Invocation, error)
}

// Event is a privacy-conscious summary. Raw prompts, arguments, tool output and
// model content are intentionally not copied into the projection.
type Event struct {
	SessionID  string               `json:"session_id"`
	TraceID    string               `json:"trace_id,omitempty"`
	SpanID     string               `json:"span_id,omitempty"`
	Seq        int                  `json:"seq"`
	Kind       api.SessionEventKind `json:"kind"`
	Time       time.Time            `json:"time"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
	ToolName   string               `json:"tool_name,omitempty"`
	Executed   *bool                `json:"executed,omitempty"`
	Completed  *bool                `json:"completed,omitempty"`
	Summary    string               `json:"summary"`
	Usage      api.Usage            `json:"usage,omitempty"`
}

// Child combines a delegated execution record with its durable Job and event history.
type UnresolvedToolAttempt struct {
	ToolCallID   string    `json:"tool_call_id"`
	ToolName     string    `json:"tool_name"`
	Idempotent   bool      `json:"idempotent"`
	Irreversible bool      `json:"irreversible"`
	StartedAt    time.Time `json:"started_at"`
}

type Child struct {
	Execution          delegation.Execution    `json:"execution"`
	Job                *Job                    `json:"job,omitempty"`
	Events             []Event                 `json:"events"`
	Reviews            []Review                `json:"reviews,omitempty"`
	Verifications      []Verification          `json:"verifications,omitempty"`
	UnresolvedAttempts []UnresolvedToolAttempt `json:"unresolved_tool_attempts,omitempty"`
}

// Delegation groups child executions under the exact parent tool-call identity.
type Delegation struct {
	ToolCallID string    `json:"tool_call_id"`
	CreatedAt  time.Time `json:"created_at"`
	EventSeq   *int      `json:"event_seq,omitempty"`
	Children   []Child   `json:"children"`
}

// AcceptedArtifact is a durable publication record, not a claim that the
// destination file still exists or retains these bytes at the time of viewing.
type AcceptedArtifact struct {
	ToolCallID  string    `json:"tool_call_id"`
	TaskID      string    `json:"task_id"`
	ChildJobID  string    `json:"child_job_id"`
	ArtifactRef string    `json:"artifact_ref"`
	SHA256      string    `json:"sha256"`
	TargetName  string    `json:"target_name"`
	Size        int64     `json:"size"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// AcceptedArtifactStore is an optional narrow read capability. It is kept
// separate from Store so execution-view consumers need not implement it.
type AcceptedArtifactStore interface {
	ExecutionAcceptedArtifacts(ctx context.Context, parentJobID string) ([]AcceptedArtifact, error)
}

// View is rebuilt from existing durable records on every read.
type View struct {
	Parent             Job                     `json:"parent"`
	Events             []Event                 `json:"events"`
	UnresolvedAttempts []UnresolvedToolAttempt `json:"unresolved_tool_attempts,omitempty"`
	Delegations        []Delegation            `json:"delegations"`
	AcceptedArtifacts  []AcceptedArtifact      `json:"accepted_artifacts,omitempty"`
	IntegrityIssues    []string                `json:"integrity_issues,omitempty"`
}

// Builder has no write-capable dependencies.
type Builder struct {
	Store Store
	Log   api.SessionLog
}

func (b Builder) Build(ctx context.Context, parentJobID string) (View, error) {
	if b.Store == nil || b.Log == nil {
		return View{}, fmt.Errorf("execution view requires a read store and session log")
	}
	if strings.TrimSpace(parentJobID) == "" {
		return View{}, fmt.Errorf("parent job ID is required")
	}
	parent, found, err := b.Store.ExecutionJob(ctx, parentJobID)
	if err != nil {
		return View{}, fmt.Errorf("load parent job %s: %w", parentJobID, err)
	}
	if !found {
		return View{}, fmt.Errorf("parent job %s not found", parentJobID)
	}
	if parent.ID != parentJobID {
		return View{}, fmt.Errorf("store returned job %q for requested parent %q", parent.ID, parentJobID)
	}
	parentEvents, parentUnknown, err := b.loadEvents(ctx, parentJobID)
	if err != nil {
		return View{}, fmt.Errorf("load parent session events: %w", err)
	}
	view := View{Parent: parent, Events: parentEvents, UnresolvedAttempts: parentUnknown, Delegations: []Delegation{}}
	eventSeq := make(map[string]int)
	for _, event := range parentEvents {
		if event.ToolCallID != "" {
			if _, exists := eventSeq[event.ToolCallID]; !exists {
				eventSeq[event.ToolCallID] = event.Seq
			}
		}
	}

	invocations, err := b.Store.ExecutionDelegations(ctx, parentJobID)
	if err != nil {
		return View{}, fmt.Errorf("load parent delegations: %w", err)
	}
	seenCalls := make(map[string]struct{}, len(invocations))
	for _, invocation := range invocations {
		if invocation.ParentJobID != parentJobID || strings.TrimSpace(invocation.ToolCallID) == "" {
			return View{}, fmt.Errorf("store returned delegation with invalid parent or tool-call identity")
		}
		if _, exists := seenCalls[invocation.ToolCallID]; exists {
			return View{}, fmt.Errorf("duplicate delegation invocation %q", invocation.ToolCallID)
		}
		seenCalls[invocation.ToolCallID] = struct{}{}
		if invocation.PlanVersion != delegation.ContractVersion {
			return View{}, fmt.Errorf("delegation %s has unsupported plan version %d", invocation.ToolCallID, invocation.PlanVersion)
		}
		if invocation.TaskCount <= 0 || invocation.TaskCount != len(invocation.Executions) {
			return View{}, fmt.Errorf("delegation %s is incomplete: plan declares %d task(s), found %d execution record(s)",
				invocation.ToolCallID, invocation.TaskCount, len(invocation.Executions))
		}
		delegationView := Delegation{
			ToolCallID: invocation.ToolCallID,
			CreatedAt:  invocation.CreatedAt,
			Children:   make([]Child, 0, len(invocation.Executions)),
		}
		if seq, ok := eventSeq[invocation.ToolCallID]; ok {
			seqCopy := seq
			delegationView.EventSeq = &seqCopy
		} else {
			view.IntegrityIssues = append(view.IntegrityIssues,
				fmt.Sprintf("delegation %s has no matching parent session event", invocation.ToolCallID))
		}
		verificationIDs := make(map[string]struct{}, len(invocation.Verifications))
		verificationTasks := make(map[string]string, len(invocation.Executions))
		for _, execution := range invocation.Executions {
			verificationTasks[execution.Task.ID] = execution.ChildJobID
		}
		for _, verification := range invocation.Verifications {
			if verification.ParentJobID != parentJobID || verification.ToolCallID != invocation.ToolCallID {
				return View{}, fmt.Errorf("delegation %s contains a verification with mismatched invocation identity", invocation.ToolCallID)
			}
			if strings.TrimSpace(verification.ID) == "" {
				return View{}, fmt.Errorf("delegation %s contains a verification without identity", invocation.ToolCallID)
			}
			if _, exists := verificationIDs[verification.ID]; exists {
				return View{}, fmt.Errorf("delegation %s contains duplicate verification %q", invocation.ToolCallID, verification.ID)
			}
			verificationIDs[verification.ID] = struct{}{}
			childJobID, exists := verificationTasks[verification.TaskID]
			if !exists || childJobID != verification.ChildJobID {
				return View{}, fmt.Errorf("delegation %s contains a verification with mismatched task/Child identity", invocation.ToolCallID)
			}
			if verification.ArtifactRef == "" || len(verification.ArtifactSHA256) != 64 {
				return View{}, fmt.Errorf("delegation %s contains an invalid verification artifact identity", invocation.ToolCallID)
			}
			if _, err := hex.DecodeString(verification.ArtifactSHA256); err != nil {
				return View{}, fmt.Errorf("delegation %s verification %q has a malformed artifact SHA-256", invocation.ToolCallID, verification.ID)
			}
			if verification.ArtifactSetSHA256 != "" {
				if len(verification.ArtifactSetSHA256) != 64 || verification.ArtifactCount != len(verification.ArtifactRefs) {
					return View{}, fmt.Errorf("delegation %s verification %q has an inconsistent artifact manifest", invocation.ToolCallID, verification.ID)
				}
				if _, err := hex.DecodeString(verification.ArtifactSetSHA256); err != nil {
					return View{}, fmt.Errorf("delegation %s verification %q has a malformed artifact-set SHA-256", invocation.ToolCallID, verification.ID)
				}
			}
			if strings.TrimSpace(verification.Command) == "" || strings.TrimSpace(verification.Executor) == "" ||
				(verification.Status != "running" && verification.Status != "unknown" && verification.Status != "passed" && verification.Status != "failed" && verification.Status != "error") {
				return View{}, fmt.Errorf("delegation %s contains an invalid verification record %q", invocation.ToolCallID, verification.ID)
			}
			if verification.StartedAt.IsZero() ||
				(verification.Status == "running" && (verification.ExitCode != -1 || !verification.FinishedAt.IsZero())) ||
				(verification.Status == "unknown" && (verification.ExitCode != -1 || verification.FinishedAt.IsZero())) ||
				(verification.Status == "passed" && (verification.ExitCode != 0 || verification.FinishedAt.IsZero())) ||
				(verification.Status == "failed" && (verification.ExitCode == 0 || verification.FinishedAt.IsZero())) ||
				(verification.Status == "error" && (verification.ExitCode != -1 || verification.FinishedAt.IsZero())) ||
				(!verification.FinishedAt.IsZero() && verification.FinishedAt.Before(verification.StartedAt)) {
				return View{}, fmt.Errorf("delegation %s contains an inconsistent verification result %q", invocation.ToolCallID, verification.ID)
			}
		}
		reviewIDs := make(map[string]struct{}, len(invocation.Reviews))
		reviewTasks := make(map[string]string, len(invocation.Executions))
		for _, execution := range invocation.Executions {
			reviewTasks[execution.Task.ID] = execution.ChildJobID
		}
		for _, review := range invocation.Reviews {
			if review.ParentJobID != parentJobID || review.ToolCallID != invocation.ToolCallID {
				return View{}, fmt.Errorf("delegation %s contains a review with mismatched invocation identity", invocation.ToolCallID)
			}
			if strings.TrimSpace(review.ID) == "" {
				return View{}, fmt.Errorf("delegation %s contains a review without identity", invocation.ToolCallID)
			}
			if _, exists := reviewIDs[review.ID]; exists {
				return View{}, fmt.Errorf("delegation %s contains duplicate review %q", invocation.ToolCallID, review.ID)
			}
			reviewIDs[review.ID] = struct{}{}
			childJobID, exists := reviewTasks[review.TaskID]
			if !exists || childJobID != review.ChildJobID {
				return View{}, fmt.Errorf("delegation %s contains a review with mismatched task/Child identity", invocation.ToolCallID)
			}
			if review.ArtifactRef == "" || len(review.ArtifactSHA256) != 64 ||
				(review.Outcome != "accepted" && review.Outcome != "rejected" && review.Outcome != "needs_work") {
				return View{}, fmt.Errorf("delegation %s contains an invalid review record %q", invocation.ToolCallID, review.ID)
			}
			if _, err := hex.DecodeString(review.ArtifactSHA256); err != nil {
				return View{}, fmt.Errorf("delegation %s review %q has a malformed artifact SHA-256", invocation.ToolCallID, review.ID)
			}
			if review.VerificationID == "" {
				if review.ArtifactSetSHA256 != "" {
					return View{}, fmt.Errorf("delegation %s artifact-only review %q unexpectedly references an artifact set", invocation.ToolCallID, review.ID)
				}
			} else {
				var linked *Verification
				for i := range invocation.Verifications {
					if invocation.Verifications[i].ID == review.VerificationID {
						linked = &invocation.Verifications[i]
						break
					}
				}
				if linked == nil || linked.TaskID != review.TaskID || linked.ChildJobID != review.ChildJobID ||
					linked.Criterion != review.Criterion || linked.ArtifactSetSHA256 == "" ||
					linked.ArtifactSetSHA256 != review.ArtifactSetSHA256 ||
					(linked.Status != "passed" && linked.Status != "failed" && linked.Status != "error") {
					return View{}, fmt.Errorf("delegation %s review %q is not bound to a matching completed verification", invocation.ToolCallID, review.ID)
				}
				member := false
				for _, artifact := range linked.ArtifactRefs {
					if artifact.Ref == review.ArtifactRef && artifact.SHA256 == review.ArtifactSHA256 {
						member = true
						break
					}
				}
				if !member {
					return View{}, fmt.Errorf("delegation %s review %q references an artifact outside its verification manifest", invocation.ToolCallID, review.ID)
				}
			}
		}
		for _, execution := range invocation.Executions {
			if execution.ParentJobID != parentJobID || execution.ToolCallID != invocation.ToolCallID {
				return View{}, fmt.Errorf("delegation %s contains a child with mismatched identity", invocation.ToolCallID)
			}
			if err := validateExecution(execution); err != nil {
				return View{}, err
			}
			child := Child{Execution: execution, Events: []Event{}}
			for _, verification := range invocation.Verifications {
				if verification.TaskID == execution.Task.ID {
					if verification.ChildJobID != execution.ChildJobID {
						return View{}, fmt.Errorf("delegation %s task %s contains a verification for a different Child Job", invocation.ToolCallID, execution.Task.ID)
					}
					child.Verifications = append(child.Verifications, verification)
				}
			}
			for _, review := range invocation.Reviews {
				if review.TaskID == execution.Task.ID {
					if review.ChildJobID != execution.ChildJobID {
						return View{}, fmt.Errorf("delegation %s task %s contains a review for a different Child Job", invocation.ToolCallID, execution.Task.ID)
					}
					child.Reviews = append(child.Reviews, review)
				}
			}
			job, exists, err := b.Store.ExecutionJob(ctx, execution.ChildJobID)
			if err != nil {
				return View{}, fmt.Errorf("load child job %s: %w", execution.ChildJobID, err)
			}
			if !exists {
				// A planned child has a reserved stable ID but is intentionally not
				// materialized until the scheduler claims it. Missing Jobs in later
				// states indicate broken durable linkage.
				if execution.Status != delegation.ExecutionPlanned {
					view.IntegrityIssues = append(view.IntegrityIssues,
						fmt.Sprintf("delegation %s task %s references missing child job %s",
							invocation.ToolCallID, execution.Task.ID, execution.ChildJobID))
				}
			} else {
				if job.ID != execution.ChildJobID {
					return View{}, fmt.Errorf("store returned child job %q for requested job %q", job.ID, execution.ChildJobID)
				}
				child.Job = &job
				child.Events, child.UnresolvedAttempts, err = b.loadEvents(ctx, execution.ChildJobID)
				if err != nil {
					return View{}, fmt.Errorf("load child session events %s: %w", execution.ChildJobID, err)
				}
			}
			delegationView.Children = append(delegationView.Children, child)
		}
		view.Delegations = append(view.Delegations, delegationView)
	}
	if artifactStore, ok := b.Store.(AcceptedArtifactStore); ok {
		view.AcceptedArtifacts, err = artifactStore.ExecutionAcceptedArtifacts(ctx, parentJobID)
		if err != nil {
			return View{}, fmt.Errorf("load accepted artifact publication records: %w", err)
		}
	}

	sort.SliceStable(view.Delegations, func(i, j int) bool {
		a, aOK := eventSeq[view.Delegations[i].ToolCallID]
		c, cOK := eventSeq[view.Delegations[j].ToolCallID]
		if aOK != cOK {
			return aOK
		}
		if aOK && a != c {
			return a < c
		}
		if !view.Delegations[i].CreatedAt.Equal(view.Delegations[j].CreatedAt) {
			return view.Delegations[i].CreatedAt.Before(view.Delegations[j].CreatedAt)
		}
		return view.Delegations[i].ToolCallID < view.Delegations[j].ToolCallID
	})
	sort.Strings(view.IntegrityIssues)
	return view, nil
}

func (b Builder) loadEvents(ctx context.Context, sessionID string) ([]Event, []UnresolvedToolAttempt, error) {
	raw, err := b.Log.Load(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	out := make([]Event, 0, len(raw))
	lastSeq := -1
	for _, event := range raw {
		if event.SessionID != sessionID {
			return nil, nil, fmt.Errorf("session log returned event for session %q while reading %q", event.SessionID, sessionID)
		}
		if event.Seq <= lastSeq {
			return nil, nil, fmt.Errorf("session %s events are not strictly ordered at sequence %d", sessionID, event.Seq)
		}
		lastSeq = event.Seq
		summary, err := summarizeEvent(event)
		if err != nil {
			return nil, nil, fmt.Errorf("decode session %s event %d (%s): %w", sessionID, event.Seq, event.Kind, err)
		}
		out = append(out, summary)
	}
	replay, err := eventlog.Replay(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("replay session %s for unresolved tool attempts: %w", sessionID, err)
	}
	unknown := make([]UnresolvedToolAttempt, 0, len(replay.UnknownToolAttempts))
	for _, attempt := range replay.UnknownToolAttempts {
		unknown = append(unknown, UnresolvedToolAttempt{
			ToolCallID: attempt.ID, ToolName: attempt.Name,
			Idempotent: attempt.Idempotent, Irreversible: attempt.Irreversible,
			StartedAt: attempt.StartedAt,
		})
	}
	return out, unknown, nil
}

func summarizeEvent(event api.SessionEvent) (Event, error) {
	out := Event{
		SessionID: event.SessionID, TraceID: event.TraceID, SpanID: event.SpanID,
		Seq: event.Seq, Kind: event.Kind, Time: event.Time,
	}
	switch event.Kind {
	case api.EventUserInput:
		out.Summary = "input received"
	case api.EventModelCall:
		var payload struct {
			Response api.Response `json:"response"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return Event{}, err
		}
		out.Summary = "model response"
		out.Usage = payload.Response.Usage
		if payload.Response.Model != "" {
			out.Summary += " from " + payload.Response.Model
		}
		if n := len(payload.Response.ToolCalls); n > 0 {
			out.Summary += fmt.Sprintf("; %d tool call(s) requested", n)
		}
	case api.EventToolAttemptStarted:
		var payload struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return Event{}, err
		}
		out.ToolCallID, out.ToolName = payload.ID, payload.Name
		out.Summary = "tool execution attempt started"
	case api.EventToolCall:
		var payload struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Executed  bool   `json:"executed"`
			Completed bool   `json:"completed"`
			Action    string `json:"action"`
			Approved  bool   `json:"approved"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return Event{}, err
		}
		out.ToolCallID, out.ToolName = payload.ID, payload.Name
		executed, completed := payload.Executed, payload.Completed
		out.Executed, out.Completed = &executed, &completed
		out.Summary = fmt.Sprintf("tool call outcome: action=%s approved=%t", payload.Action, payload.Approved)
	case api.EventToolAttemptReconciled:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return Event{}, err
		}
		out.ToolCallID = payload.ID
		// Reconciliation notes are operator/user-provided text. Keep them in the
		// private event log, but never copy them into the presentation projection.
		out.Summary = "tool attempt reconciled"
	case api.EventStepBoundary:
		out.Summary = "agent step boundary"
	default:
		out.Summary = "unrecognized event kind"
	}
	return out, nil
}

func validateExecution(execution delegation.Execution) error {
	if strings.TrimSpace(execution.ChildJobID) == "" || strings.TrimSpace(execution.Task.ID) == "" {
		return fmt.Errorf("delegation %s contains a child without stable task/job identity", execution.ToolCallID)
	}
	switch execution.Status {
	case delegation.ExecutionPlanned, delegation.ExecutionRunning,
		delegation.ExecutionCompleted, delegation.ExecutionFailed,
		delegation.ExecutionBlocked, delegation.ExecutionCancelled:
	default:
		return fmt.Errorf("delegation %s task %s has unknown status %q",
			execution.ToolCallID, execution.Task.ID, execution.Status)
	}
	expectedReport := map[delegation.ExecutionStatus]delegation.ReportStatus{
		delegation.ExecutionCompleted: delegation.ReportCompleted,
		delegation.ExecutionFailed:    delegation.ReportFailed,
		delegation.ExecutionBlocked:   delegation.ReportBlocked,
		delegation.ExecutionCancelled: delegation.ReportCancelled,
	}[execution.Status]
	if expectedReport == "" && execution.Report != nil {
		return fmt.Errorf("non-terminal delegation %s task %s unexpectedly has a final report",
			execution.ToolCallID, execution.Task.ID)
	}
	if expectedReport != "" {
		if execution.Report == nil {
			return fmt.Errorf("terminal delegation %s task %s is missing its final report",
				execution.ToolCallID, execution.Task.ID)
		}
		if err := execution.Report.Validate(execution.Task); err != nil {
			return fmt.Errorf("delegation %s task %s has invalid persisted report: %w",
				execution.ToolCallID, execution.Task.ID, err)
		}
		if execution.Report.Status != expectedReport {
			return fmt.Errorf("delegation %s task %s report status %q does not match execution status %q",
				execution.ToolCallID, execution.Task.ID, execution.Report.Status, execution.Status)
		}
	}
	return nil
}
