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

// ResolveStaleExecution reconciles an entire prior Step generation after Steer.
// "completed" accepts its durable final answer as satisfying the current goal;
// "safe_to_retry" records that the operator verified re-execution will not
// duplicate relevant side effects. Unknown tool attempts must be resolved first.
func (a *App) ResolveStaleExecution(ctx context.Context, jobID, stepID string, previousGeneration int64, resolution, detail string) (retErr error) {
	if a.JobLock == nil {
		return fmt.Errorf("job lock is unavailable; refusing stale execution reconciliation")
	}
	holder := processHolderID()
	locked, err := a.JobLock.Acquire(ctx, jobID, holder)
	if err != nil {
		return fmt.Errorf("acquire Job lock for stale execution reconciliation: %w", err)
	}
	if !locked {
		return fmt.Errorf("job %s is currently locked by another process", jobID)
	}
	defer func() {
		if releaseErr := a.JobLock.Release(context.Background(), jobID, holder); releaseErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("release Job lock after stale execution reconciliation: %w", releaseErr))
		}
	}()

	if previousGeneration < 0 {
		return fmt.Errorf("previous generation must not be negative")
	}
	if resolution != "completed" && resolution != "safe_to_retry" {
		return fmt.Errorf("unsupported resolution %q (use completed or safe_to_retry)", resolution)
	}
	if strings.TrimSpace(detail) == "" {
		return fmt.Errorf("stale execution reconciliation detail is required")
	}
	if a.EventLog == nil {
		return fmt.Errorf("event log is unavailable; cannot inspect stale execution")
	}
	workspaceID, workspacePath, err := a.Store.JobWorkspace(jobID)
	if err != nil {
		return fmt.Errorf("read job workspace: %w", err)
	}
	if workspaceID != a.WorkspaceID {
		return fmt.Errorf("job %s belongs to workspace %q, not current workspace %q", jobID, workspacePath, a.WorkspaceID)
	}
	statusReader, ok := a.Store.(interface{ JobStatus(string) (string, error) })
	if !ok {
		return fmt.Errorf("job store cannot verify lifecycle state")
	}
	status, err := statusReader.JobStatus(jobID)
	if err != nil {
		return fmt.Errorf("read Job status: %w", err)
	}
	if status != "running" && status != "failed" {
		return fmt.Errorf("Job %s is not recoverable (status %q)", jobID, status)
	}

	rows, err := a.Store.LoadSteps(jobID)
	if err != nil {
		return fmt.Errorf("load job steps: %w", err)
	}
	row, exists := rows[stepID]
	if !exists {
		return fmt.Errorf("job %s has no step %s", jobID, stepID)
	}
	if previousGeneration >= row.Generation {
		return fmt.Errorf("previous generation %d is not older than current generation %d", previousGeneration, row.Generation)
	}

	sessionID := dag.SessionIDForStep(jobID, stepID, previousGeneration)
	events, err := (eventlog.StoreAdapter{Backend: a.EventLog}).Load(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("load prior-generation events: %w", err)
	}
	replay, err := eventlog.Replay(events)
	if err != nil {
		return fmt.Errorf("prior-generation event history cannot be safely inspected: %w", err)
	}
	if len(replay.UnknownToolAttempts) != 0 {
		return fmt.Errorf("prior generation still has %d unknown tool attempt(s); resolve them before stale execution reconciliation", len(replay.UnknownToolAttempts))
	}
	if resolution == "completed" && !replay.Complete {
		return fmt.Errorf("prior generation has no durable final answer; cannot accept it as completed")
	}

	decisionFound := false
	for _, event := range events {
		if event.Kind != api.EventStaleExecutionReconciled {
			continue
		}
		var decision struct {
			StepID             string `json:"step_id"`
			PreviousGeneration int64  `json:"previous_generation"`
			CurrentGeneration  int64  `json:"current_generation"`
			Resolution         string `json:"resolution"`
			Detail             string `json:"detail"`
		}
		if err := json.Unmarshal(event.Payload, &decision); err != nil {
			return fmt.Errorf("decode previous stale execution reconciliation: %w", err)
		}
		if decision.StepID == stepID && decision.PreviousGeneration == previousGeneration && decision.CurrentGeneration == row.Generation {
			if decision.Resolution != resolution || decision.Detail != detail {
				return fmt.Errorf("stale execution was already reconciled with a different decision")
			}
			decisionFound = true
		}
	}

	nextStatus, output := string(dag.Pending), ""
	if resolution == "completed" {
		nextStatus, output = string(dag.Done), replay.FinalAnswer
	}
	saver, ok := a.Store.(interface {
		SaveStepAtGeneration(job, id, agent, input, status, output, errMsg string, dependsOn []string, generation int64) error
	})
	if !ok {
		return fmt.Errorf("job store cannot persist generation-guarded reconciliation")
	}

	if decisionFound {
		// If the process crashed after appending the audit event but before the
		// generation-guarded Step write, the same decision may safely finish
		// while the Step is still blocked on that exact prior generation.
		if row.Status == nextStatus && row.Output == output && row.Error == "" {
			return nil
		}
		if dag.Status(row.Status) != dag.Failed || !dag.IsRecoveryBlockedError(row.Error) ||
			recoveryEventGeneration(row) != previousGeneration {
			return fmt.Errorf("stale execution decision was already applied, but step %s has since changed (status %q)", stepID, row.Status)
		}
	} else {
		if dag.Status(row.Status) != dag.Failed || !dag.IsRecoveryBlockedError(row.Error) ||
			recoveryEventGeneration(row) != previousGeneration {
			return fmt.Errorf("step %s is not blocked by prior generation %d", stepID, previousGeneration)
		}
		payload, err := json.Marshal(struct {
			StepID             string `json:"step_id"`
			PreviousGeneration int64  `json:"previous_generation"`
			CurrentGeneration  int64  `json:"current_generation"`
			Resolution         string `json:"resolution"`
			Detail             string `json:"detail"`
			ResolvedBy         string `json:"resolved_by"`
		}{stepID, previousGeneration, row.Generation, resolution, detail, "operator"})
		if err != nil {
			return fmt.Errorf("encode stale execution reconciliation: %w", err)
		}
		maxSeq := -1
		for _, event := range events {
			if event.Seq > maxSeq {
				maxSeq = event.Seq
			}
		}
		if err := a.EventLog.AppendEvent(eventlog.Row{
			ID: session.NewID(), SessionID: sessionID, Seq: maxSeq + 1,
			TraceID: trace.TraceID(ctx), SpanID: trace.SpanID(ctx),
			Kind: string(api.EventStaleExecutionReconciled), Time: time.Now(), Payload: string(payload),
		}); err != nil {
			return fmt.Errorf("persist stale execution reconciliation: %w", err)
		}
	}
	if err := saver.SaveStepAtGeneration(jobID, stepID, row.Agent, row.Input, nextStatus, output, "", row.DependsOn, row.Generation); err != nil {
		return fmt.Errorf("stale execution decision recorded, but current generation state was not updated: %w", err)
	}
	return nil
}
