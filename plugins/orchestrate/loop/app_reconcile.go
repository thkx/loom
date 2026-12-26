package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/orchestrate/dag"
)

// recoveryEventGeneration selects the EventLog generation that produced the unresolved
// outcome. A Steer can leave the current Step blocked because an older in-flight
// generation finished after the reset; those tool attempts live in the older session.
func recoveryEventGeneration(row dag.StepRow) int64 {
	message := strings.TrimPrefix(row.Error, "[recovery-blocked] ")
	if strings.HasPrefix(message, "previous generation ") {
		var generation int64
		if _, err := fmt.Sscanf(strings.TrimPrefix(message, "previous generation "), "%d", &generation); err == nil && generation >= 0 {
			return generation
		}
	}
	return row.Generation
}

// ListUnknownToolAttempts returns the tool calls that still require operator reconciliation.
func (a *App) ListUnknownToolAttempts(ctx context.Context, jobID, stepID string) ([]eventlog.UnknownToolAttempt, error) {
	mode, err := a.Store.JobExecutionMode(jobID)
	if err != nil {
		return nil, fmt.Errorf("read Job execution mode: %w", err)
	}
	if mode != "live" {
		return nil, fmt.Errorf("Job %s is read-only history (execution mode %q); tool reconciliation is unavailable", jobID, mode)
	}
	if a.EventLog == nil {
		return nil, fmt.Errorf("event log is unavailable")
	}
	workspaceID, workspacePath, err := a.Store.JobWorkspace(jobID)
	if err != nil {
		return nil, fmt.Errorf("read job workspace: %w", err)
	}
	if workspaceID != a.WorkspaceID {
		return nil, fmt.Errorf("job %s belongs to workspace %q, not current workspace %q", jobID, workspacePath, a.WorkspacePath)
	}
	rows, err := a.Store.LoadSteps(jobID)
	if err != nil {
		return nil, fmt.Errorf("load job steps: %w", err)
	}
	sessionID := jobID + ":" + stepID
	if stepID == "main" {
		if _, exists := rows[stepID]; !exists {
			lookup, ok := a.Store.(interface{ JobAgent(string) (string, error) })
			if !ok {
				return nil, fmt.Errorf("job store cannot identify single-Agent sessions")
			}
			if _, err := lookup.JobAgent(jobID); err != nil {
				return nil, fmt.Errorf("job %s is not a resumable single-Agent session: %w", jobID, err)
			}
			sessionID = jobID
		} else if !dag.IsRecoveryBlockedError(rows[stepID].Error) {
			return nil, fmt.Errorf("step %s is not recovery-blocked", stepID)
		} else {
			sessionID = dag.SessionIDForStep(jobID, stepID, rows[stepID].Generation)
		}
	} else {
		row, ok := rows[stepID]
		if !ok {
			return nil, fmt.Errorf("job %s has no step %s", jobID, stepID)
		}
		if !dag.IsRecoveryBlockedError(row.Error) {
			return nil, fmt.Errorf("step %s is not recovery-blocked", stepID)
		}
		sessionID = dag.SessionIDForStep(jobID, stepID, row.Generation)
	}
	if row, exists := rows[stepID]; exists && dag.IsRecoveryBlockedError(row.Error) {
		sessionID = dag.SessionIDForStep(jobID, stepID, recoveryEventGeneration(row))
	}
	events, err := (eventlog.StoreAdapter{Backend: a.EventLog}).Load(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("load session events: %w", err)
	}
	replay, err := eventlog.Replay(events)
	if err != nil {
		return nil, fmt.Errorf("event history cannot be safely inspected: %w", err)
	}
	return replay.UnknownToolAttempts, nil
}

// ResolveToolAttempt records an explicit operator reconciliation for one unknown tool outcome.
// "completed" means the external side effect was independently verified as complete;
// "not_executed" means the operator verified that no external side effect occurred.
func (a *App) ResolveToolAttempt(ctx context.Context, jobID, stepID, callID, resolution, detail string) (retErr error) {
	if a.JobLock == nil {
		return fmt.Errorf("job lock is unavailable; refusing concurrent tool reconciliation")
	}
	holder := processHolderID()
	ok, err := a.JobLock.Acquire(ctx, jobID, holder)
	if err != nil {
		return fmt.Errorf("reconcile %s: acquire job lock: %w", jobID, err)
	}
	if !ok {
		return fmt.Errorf("job %s is currently locked by another process", jobID)
	}
	defer func() {
		if releaseErr := a.JobLock.Release(context.Background(), jobID, holder); releaseErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("reconcile %s: release job lock: %w", jobID, releaseErr))
		}
	}()
	if resolution != "completed" && resolution != "not_executed" {
		return fmt.Errorf("unsupported resolution %q (use completed or not-executed)", resolution)
	}
	if strings.TrimSpace(detail) == "" {
		return fmt.Errorf("reconciliation detail is required")
	}
	mode, err := a.Store.JobExecutionMode(jobID)
	if err != nil {
		return fmt.Errorf("read Job execution mode before tool reconciliation: %w", err)
	}
	if mode != "live" {
		return fmt.Errorf("Job %s is read-only history (execution mode %q); refusing tool reconciliation", jobID, mode)
	}
	if a.EventLog == nil {
		return fmt.Errorf("event log is unavailable; cannot safely reconcile tool outcomes")
	}
	workspaceID, workspacePath, err := a.Store.JobWorkspace(jobID)
	if err != nil {
		return fmt.Errorf("read job workspace: %w", err)
	}
	if workspaceID != a.WorkspaceID {
		return fmt.Errorf("job %s belongs to workspace %q, not current workspace %q", jobID, workspacePath, a.WorkspacePath)
	}

	rows, err := a.Store.LoadSteps(jobID)
	if err != nil {
		return fmt.Errorf("load job steps: %w", err)
	}
	row, hasStep := rows[stepID]
	singleAgent := stepID == "main" && !hasStep
	// Reconciliation is a mutation of the durable execution history. A terminal
	// Job must remain immutable even if stale event data still contains an
	// unresolved attempt. Running is allowed only because the execution lock
	// above proves no active process currently owns this Job; failed Jobs may
	// represent a crash recovered before the operator reviewed its tool outcome.
	var jobStatus string
	if reader, ok := a.Store.(interface {
		JobResult(id string) (status string, result json.RawMessage, errMsg string, err error)
	}); ok {
		jobStatus, _, _, err = reader.JobResult(jobID)
	} else if reader, ok := a.Store.(interface {
		JobStatus(id string) (string, error)
	}); ok {
		// JobResult also validates the durable result payload, but lifecycle
		// authorization only needs the status. Keep compatible with narrow
		// JobStore implementations that expose JobStatus without JobResult.
		jobStatus, err = reader.JobStatus(jobID)
	} else {
		return fmt.Errorf("job store cannot verify Job lifecycle state; refusing tool reconciliation")
	}
	if err != nil {
		return fmt.Errorf("read Job status before tool reconciliation: %w", err)
	}
	if jobStatus != "running" && jobStatus != "failed" {
		return fmt.Errorf("Job %s is not recoverable (status %q); refusing tool reconciliation", jobID, jobStatus)
	}
	sessionID := jobID + ":" + stepID
	if singleAgent {
		lookup, ok := a.Store.(interface{ JobAgent(string) (string, error) })
		if !ok {
			return fmt.Errorf("job store cannot identify single-Agent sessions")
		}
		if _, err := lookup.JobAgent(jobID); err != nil {
			return fmt.Errorf("job %s is not a resumable single-Agent session: %w", jobID, err)
		}
		sessionID = jobID
	} else {
		if !hasStep {
			return fmt.Errorf("job %s has no step %s", jobID, stepID)
		}
		if dag.Status(row.Status) != dag.Failed || !dag.IsRecoveryBlockedError(row.Error) {
			return fmt.Errorf("step %s is not in a recovery-blocked state", stepID)
		}
		sessionID = dag.SessionIDForStep(jobID, stepID, recoveryEventGeneration(row))
	}
	loadEvents := func() ([]api.SessionEvent, error) {
		return (eventlog.StoreAdapter{Backend: a.EventLog}).Load(ctx, sessionID)
	}
	events, err := loadEvents()
	if err != nil {
		return fmt.Errorf("load session events: %w", err)
	}
	replay, err := eventlog.Replay(events)
	if err != nil {
		return fmt.Errorf("cannot reconcile an unreadable event history: %w", err)
	}
	foundUnknown := false
	for _, attempt := range replay.UnknownToolAttempts {
		if attempt.ID == callID {
			foundUnknown = true
			break
		}
	}
	alreadyResolved := false
	if foundUnknown {
		modelCallIndex, startIndex := -1, -1
		for i, event := range events {
			if event.Kind == api.EventModelCall {
				var payload struct {
					Response api.Response `json:"response"`
				}
				if err := json.Unmarshal(event.Payload, &payload); err != nil {
					return fmt.Errorf("decode model call while validating reconciliation target: %w", err)
				}
				for _, toolCall := range payload.Response.ToolCalls {
					if toolCall.ID == callID {
						modelCallIndex = i
					}
				}
			}
			if event.Kind == api.EventToolAttemptStarted {
				var attempt struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(event.Payload, &attempt); err != nil {
					return fmt.Errorf("decode tool attempt while validating reconciliation target: %w", err)
				}
				if attempt.ID == callID {
					startIndex = i
				}
			}
		}
		if modelCallIndex < 0 || startIndex <= modelCallIndex {
			return fmt.Errorf("tool call %s has no matching model call and durable attempt-start event; refusing reconciliation", callID)
		}
	}
	if !foundUnknown {
		for _, event := range events {
			if event.Kind != api.EventToolAttemptReconciled {
				continue
			}
			var previous struct {
				ID         string `json:"id"`
				Resolution string `json:"resolution"`
				Detail     string `json:"detail"`
			}
			if err := json.Unmarshal(event.Payload, &previous); err != nil {
				return fmt.Errorf("decode previous reconciliation event: %w", err)
			}
			if previous.ID == callID {
				if previous.Resolution != resolution || previous.Detail != detail {
					return fmt.Errorf("tool call %s was already reconciled with a different decision", callID)
				}
				alreadyResolved = true
			}
		}
		if !alreadyResolved {
			return fmt.Errorf("tool call %s is not an unresolved attempt in step %s", callID, stepID)
		}
	}
	if foundUnknown {
		maxSeq := -1
		for _, event := range events {
			if event.Seq > maxSeq {
				maxSeq = event.Seq
			}
		}
		payload, err := json.Marshal(struct {
			ID         string `json:"id"`
			Resolution string `json:"resolution"`
			Detail     string `json:"detail"`
			ResolvedBy string `json:"resolved_by"`
		}{ID: callID, Resolution: resolution, Detail: detail, ResolvedBy: "operator"})
		if err != nil {
			return fmt.Errorf("encode reconciliation event: %w", err)
		}
		if err := a.EventLog.AppendEvent(eventlog.Row{
			ID: session.NewID(), SessionID: sessionID, Seq: maxSeq + 1,
			TraceID: trace.TraceID(ctx), SpanID: trace.SpanID(ctx),
			Kind: string(api.EventToolAttemptReconciled), Time: time.Now(), Payload: string(payload),
		}); err != nil {
			return fmt.Errorf("persist reconciliation event: %w", err)
		}
		events, err = loadEvents()
		if err != nil {
			return fmt.Errorf("reload session events after reconciliation: %w", err)
		}
		replay, err = eventlog.Replay(events)
		if err != nil {
			return fmt.Errorf("replay session after reconciliation: %w", err)
		}
	}
	if len(replay.UnknownToolAttempts) > 0 {
		return fmt.Errorf("recorded reconciliation for %s; %d other tool attempt(s) still require operator review", callID, len(replay.UnknownToolAttempts))
	}
	if !singleAgent && recoveryEventGeneration(row) == row.Generation {
		// Resolving tool attempts in the current generation is sufficient to
		// reopen that Step. A prior generation may still have completed an
		// entire Agent run after Steer, including a final answer with no unknown
		// tool attempts. Clearing its tool-level uncertainty must never release
		// the current generation: stale execution needs its own reconciliation.
		// Steer intentionally does not take JobLock: it must be able to interrupt an
		// active execution. Therefore the JobLock above cannot protect this write
		// from a concurrent generation advance. Require the Store's generation CAS
		// so an operator reconciliation of old EventLog history cannot overwrite
		// a newer Steer or execution state.
		generationSaver, ok := a.Store.(interface {
			SaveStepAtGeneration(string, string, string, string, string, string, string, []string, int64) error
		})
		if !ok {
			return fmt.Errorf("reconciliation recorded, but Store does not support generation-fenced Step writes")
		}
		if err := generationSaver.SaveStepAtGeneration(jobID, stepID, row.Agent, row.Input, string(dag.Pending), "", "", row.DependsOn, row.Generation); err != nil {
			return fmt.Errorf("reconciliation recorded, but could not reopen step %s at generation %d: %w", stepID, row.Generation, err)
		}
	}
	return nil
}
