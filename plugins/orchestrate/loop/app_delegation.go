package loop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

const delegateTasksSchema = `{
  "type": "object",
  "properties": {
    "plan": {
      "type": "object",
      "properties": {
        "version": {"type": "integer", "const": 1},
        "tasks": {
          "type": "array",
          "items": {
            "type": "object",
            "properties": {
              "id": {"type": "string"},
              "agent": {"type": "string"},
              "objective": {"type": "string"},
              "acceptance_criteria": {"type": "array", "items": {"type": "string"}},
              "depends_on": {"type": "array", "items": {"type": "string"}}
            },
            "required": ["id", "agent", "objective"],
            "additionalProperties": false
          }
        }
      },
      "required": ["version", "tasks"],
      "additionalProperties": false
    }
  },
  "required": ["plan"],
  "additionalProperties": false
}`

const parentOrchestrationPolicy = `Parent responsibilities:
- Understand the requested outcome, constraints, available context, and observable completion criteria before acting. Distinguish known facts, assumptions, and missing information.
- Choose direct execution for small or cohesive tasks. Delegate only when specialization or parallelism materially improves quality or throughput.
- Before delegating, call list_agents. Select only registered Agents whose descriptions and registered allowlisted tools fit the assigned work. Never guess Agent names or assume unavailable tools exist. Capability metadata is descriptive; runtime permission checks remain authoritative.
- Decompose delegated work into the fewest meaningful, independently verifiable tasks. Give every task a concrete objective and acceptance criteria. Add dependency edges only for real prerequisites; keep independent tasks parallel.
- Keep tasks bounded, avoid duplicate work, and respect runtime task and concurrency budgets. Do not impose fixed role assignments or delegate recursively.
- Treat child reports as evidence, not acceptance. Inspect relevant artifacts, verify acceptance criteria, and use targeted follow-up delegation when a specific gap remains.
- When calling review_child_artifact or verify_child_artifact, copy the selected task's acceptance criterion exactly, byte-for-byte, from the persisted delegation plan. Do not paraphrase, translate, or invent a criterion.
- Integrate results, verify the overall user goal yourself, and report uncertainty or blockers honestly.
- Make ordinary planning, Agent selection, and technical decisions independently. Ask the user only for essential missing information or actions requiring explicit approval. Respond in the user's language.`

// buildParentAgent gives only the top-level Agent an invocation-scoped delegation
// capability. Child Agents are built through buildAgent and never inherit this tool.
func (a *App) buildParentAgent(agentName, sessionID string) (*session.Agent, error) {
	if a.EventLog == nil {
		return a.buildAgent(agentName, sessionID)
	}
	if _, err := a.delegationRuntime(); err != nil {
		return a.buildAgent(agentName, sessionID)
	}
	if _, ok := a.Store.(interface{ SetJobAgent(string, string) error }); !ok {
		return a.buildAgent(agentName, sessionID)
	}
	tool := &api.Tool{
		Name: "delegate_tasks",
		Description: "Delegate a dynamically sized set of dependent or independent tasks to registered child Agents. " +
			"Use list_agents first to inspect registered Agent names and their allowlisted tools; never guess an Agent name. " +
			"Delegate only when it improves reliability or throughput; simple work should be done directly. " +
			"Wait for structured child reports and remain responsible for validating the overall goal.",
		Schema:        delegateTasksSchema,
		Irreversible:  true,
		Declared:      true,
		DefaultAction: api.Allow,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			return a.executeDelegationTool(ctx, args)
		},
	}
	extraTools := map[string]*api.Tool{
		"delegate_tasks": tool,
		"list_agents":    newListAgentsTool(a.Host, agentName),
	}
	if a.ReadChildArtifact != nil {
		extraTools["read_child_artifact"] = &api.Tool{
			Name:        "read_child_artifact",
			Description: "Read a bounded text artifact from a direct Child Job for review. This does not modify the Parent workspace.",
			Schema:      `{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"],"additionalProperties":false}`,
			Idempotent:  true, DefaultAction: api.Allow, Declared: true, ReadOnly: true,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var input struct {
					Ref string `json:"ref"`
				}
				if err := json.Unmarshal(args, &input); err != nil {
					return "", err
				}
				if strings.TrimSpace(input.Ref) == "" {
					return "", fmt.Errorf("artifact reference is required")
				}
				return a.ReadChildArtifact(ctx, input.Ref)
			},
		}
	}
	if a.AcceptChildArtifact != nil {
		extraTools["accept_child_artifact"] = &api.Tool{
			Name:        "accept_child_artifact",
			Description: "Explicitly accept one direct Child artifact into the Parent workspace under a new filename. Existing files are never overwritten.",
			Schema:      `{"type":"object","properties":{"ref":{"type":"string"},"target_name":{"type":"string"}},"required":["ref","target_name"],"additionalProperties":false}`,
			Idempotent:  false, Irreversible: true, DefaultAction: api.Confirm, Declared: true,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var input struct {
					Ref        string `json:"ref"`
					TargetName string `json:"target_name"`
				}
				if err := json.Unmarshal(args, &input); err != nil {
					return "", err
				}
				if strings.TrimSpace(input.Ref) == "" || strings.TrimSpace(input.TargetName) == "" {
					return "", fmt.Errorf("artifact reference and target name are required")
				}
				return a.AcceptChildArtifact(ctx, input.Ref, input.TargetName)
			},
		}
	}
	if a.RunChildVerification != nil || a.RunChildVerificationSet != nil {
		extraTools["verify_child_artifact"] = &api.Tool{
			Name:        "verify_child_artifact",
			Description: "Journal a verification attempt before executing a declared command in a fresh materialization of the Child Job's immutable source snapshot with the selected artifact set overlaid at their captured paths. Mutable Child workspace changes not included in those artifacts are excluded. The result is bound to the exact artifact manifest and snapshot digest. Interrupted attempts remain unresolved and are never retried automatically. Use refs (1-64 artifact references), a command and argument array (not a shell string). This command may have side effects, runs for at most 10 minutes, and the configured executor's isolation level is recorded honestly. A passing command is evidence, not automatic Parent acceptance.",
			Schema:      `{"type":"object","properties":{"task_id":{"type":"string"},"ref":{"type":"string"},"refs":{"type":"array","items":{"type":"string","maxLength":256},"minItems":1,"maxItems":64},"criterion":{"type":"string"},"command":{"type":"string","maxLength":1024},"args":{"type":"array","items":{"type":"string","maxLength":4096},"maxItems":64}},"required":["task_id","criterion","command"],"additionalProperties":false}`,
			Idempotent:  false, Irreversible: true, DefaultAction: api.Confirm, Declared: true,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var input struct {
					TaskID    string   `json:"task_id"`
					Ref       string   `json:"ref"`
					Refs      []string `json:"refs"`
					Criterion string   `json:"criterion"`
					Command   string   `json:"command"`
					Args      []string `json:"args"`
				}
				if err := json.Unmarshal(args, &input); err != nil {
					return "", err
				}
				refs := append([]string(nil), input.Refs...)
				if len(refs) == 0 && strings.TrimSpace(input.Ref) != "" {
					refs = []string{input.Ref}
				}
				if strings.TrimSpace(input.TaskID) == "" || len(refs) == 0 || len(refs) > 64 ||
					strings.TrimSpace(input.Criterion) == "" || strings.TrimSpace(input.Command) == "" {
					return "", fmt.Errorf("task_id, 1-64 artifact refs, criterion, and command are required")
				}
				seen := make(map[string]struct{}, len(refs))
				for _, ref := range refs {
					if strings.TrimSpace(ref) == "" || len(ref) > 256 {
						return "", fmt.Errorf("artifact references must be non-empty and at most 256 bytes")
					}
					if _, ok := seen[ref]; ok {
						return "", fmt.Errorf("artifact reference set contains a duplicate ref")
					}
					seen[ref] = struct{}{}
				}
				if len(input.Command) > 1024 || len(input.Args) > 64 {
					return "", fmt.Errorf("verification command or argument count exceeds the supported limit")
				}
				for _, arg := range input.Args {
					if len(arg) > 4096 {
						return "", fmt.Errorf("verification command argument exceeds 4096 bytes")
					}
				}
				if a.RunChildVerificationSet != nil {
					return a.RunChildVerificationSet(ctx, input.TaskID, refs, input.Criterion, strings.TrimSpace(input.Command), input.Args)
				}
				if len(refs) != 1 {
					return "", fmt.Errorf("this verifier supports one artifact; configure the artifact-set verifier for multiple refs")
				}
				return a.RunChildVerification(ctx, input.TaskID, refs[0], input.Criterion, strings.TrimSpace(input.Command), input.Args)
			},
		}
	}
	if (a.RecordChildReview != nil || a.RecordChildVerificationReview != nil) && a.ReadChildArtifact != nil {
		extraTools["review_child_artifact"] = &api.Tool{
			Name:        "review_child_artifact",
			Description: "Persist the Parent's explicit review of one direct Child artifact against one criterion copied exactly from that task's persisted acceptance_criteria. Read the artifact first. Do not paraphrase or translate the criterion. If the tool reports available criteria, retry with the exact listed value. Optionally provide verification_id to bind the decision to a completed verification attempt and its exact artifact-set manifest. This does not automatically complete the task or copy files.",
			Schema:      `{"type":"object","properties":{"task_id":{"type":"string"},"ref":{"type":"string"},"verification_id":{"type":"string"},"criterion":{"type":"string"},"outcome":{"type":"string","enum":["accepted","rejected","needs_work"]},"evidence":{"type":"string"}},"required":["task_id","ref","criterion","outcome","evidence"],"additionalProperties":false}`,
			Idempotent:  false, DefaultAction: api.Allow, Declared: true,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var input struct {
					TaskID         string `json:"task_id"`
					Ref            string `json:"ref"`
					VerificationID string `json:"verification_id"`
					Criterion      string `json:"criterion"`
					Outcome        string `json:"outcome"`
					Evidence       string `json:"evidence"`
				}
				if err := json.Unmarshal(args, &input); err != nil {
					return "", err
				}
				if strings.TrimSpace(input.TaskID) == "" || strings.TrimSpace(input.Ref) == "" ||
					strings.TrimSpace(input.Criterion) == "" || strings.TrimSpace(input.Evidence) == "" {
					return "", fmt.Errorf("task_id, artifact ref, criterion, and evidence are required")
				}
				if strings.TrimSpace(input.VerificationID) != "" {
					if a.RecordChildVerificationReview == nil {
						return "", fmt.Errorf("verification-linked review is not configured")
					}
					return a.RecordChildVerificationReview(ctx, input.TaskID, input.Ref, input.VerificationID, input.Criterion, input.Outcome, input.Evidence)
				}
				if a.RecordChildReview == nil {
					return "", fmt.Errorf("artifact-only review is not configured")
				}
				return a.RecordChildReview(ctx, input.TaskID, input.Ref, input.Criterion, input.Outcome, input.Evidence)
			},
		}
	}
	agent, err := a.buildAgentWithExtraTools(agentName, sessionID, extraTools)
	if err != nil {
		return nil, err
	}
	agent.Def.System = strings.TrimSpace(agent.Def.System + "\n\n" + parentOrchestrationPolicy)
	return agent, nil
}

func (a *App) delegationRuntime() (*delegation.Runtime, error) {
	// Delegated child Jobs can also be resumed directly or reconciled by an
	// operator. Refuse to expose delegation when those entry points cannot share
	// the same Job lock; Runtime intentionally keeps its lock optional for
	// isolated/in-memory unit tests, but the App integration must fail closed.
	if a.JobLock == nil {
		return nil, fmt.Errorf("durable delegation requires a JobLock")
	}
	store, ok := a.Store.(delegation.RuntimeStore)
	if !ok {
		return nil, fmt.Errorf("job store does not support durable delegation")
	}
	if a.EventLog == nil {
		return nil, fmt.Errorf("durable event log is required for delegation")
	}
	if _, ok := a.Store.(interface {
		JobResult(id string) (status string, result json.RawMessage, errMsg string, err error)
	}); !ok {
		return nil, fmt.Errorf("job store does not expose durable JobResult snapshots")
	}
	maxTasks := a.MaxDelegationTasks
	if maxTasks <= 0 {
		maxTasks = 16
	}
	maxConcurrent := a.MaxConcurrentChildren
	if maxConcurrent <= 0 {
		maxConcurrent = 4
	}
	return &delegation.Runtime{
		Store:    store,
		Children: delegatedChildExecutor{app: a},
		JobLock:  a.JobLock,
		Policy:   delegation.RuntimePolicy{MaxTasks: maxTasks, MaxConcurrent: maxConcurrent},
		NewJobID: session.NewID,
		ValidateAgent: func(name string) error {
			if a.Host == nil {
				return fmt.Errorf("Agent registry is unavailable")
			}
			if _, exists := a.Host.Slots.Get(api.SlotAgentDef, name); !exists {
				return fmt.Errorf("no registered Agent definition")
			}
			return nil
		},
	}, nil
}

func (a *App) executeDelegationTool(ctx context.Context, args json.RawMessage) (string, error) {
	parentJobID := api.JobIDFrom(ctx)
	toolCallID := api.ToolCallIDFrom(ctx)
	if parentJobID == "" || toolCallID == "" {
		return "", fmt.Errorf("delegation requires trusted parent JobID and ToolCallID context")
	}
	var input struct {
		Plan delegation.Plan `json:"plan"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("decode delegation plan: %w", err)
	}
	runtime, err := a.delegationRuntime()
	if err != nil {
		return "", err
	}
	reports, err := runtime.Execute(ctx, parentJobID, toolCallID, input.Plan)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(reports)
	if err != nil {
		return "", fmt.Errorf("encode child reports: %w", err)
	}
	return string(encoded), nil
}

type delegatedChildExecutor struct {
	app *App
}

// ValidateTerminalChild cross-checks an immutable delegation report against the
// child Job lifecycle whenever the durable Job row is still present. The report
// remains authoritative if the Job row has been compacted or removed.
func (e delegatedChildExecutor) ValidateTerminalChild(ctx context.Context, execution delegation.Execution, report delegation.Report) error {
	if report.Status == delegation.ReportBlocked {
		// Dependency-blocked tasks never materialize a child Job.
		return nil
	}
	reader, ok := e.app.Store.(interface {
		JobResult(id string) (status string, result json.RawMessage, errMsg string, err error)
	})
	if !ok {
		return fmt.Errorf("job store does not expose durable JobResult snapshots")
	}
	status, _, _, err := reader.JobResult(execution.ChildJobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read child JobResult %s: %w", execution.ChildJobID, err)
	}
	expected := map[delegation.ReportStatus]string{
		delegation.ReportCompleted: "done",
		delegation.ReportFailed:    "failed",
		delegation.ReportCancelled: "cancelled",
	}[report.Status]
	if expected == "" {
		return fmt.Errorf("unsupported terminal report status %q", report.Status)
	}
	if status != expected {
		return fmt.Errorf("delegation report status %q conflicts with child Job status %q (expected %q)", report.Status, status, expected)
	}
	return nil
}

func (e delegatedChildExecutor) RecoverChild(ctx context.Context, execution delegation.Execution) (delegation.Report, bool, error) {
	reader, ok := e.app.Store.(interface {
		JobResult(id string) (status string, result json.RawMessage, errMsg string, err error)
	})
	if !ok {
		return delegation.Report{}, false, fmt.Errorf("job store does not expose durable JobResult snapshots")
	}
	status, result, errMsg, err := reader.JobResult(execution.ChildJobID)
	if err != nil {
		return delegation.Report{}, false, fmt.Errorf("read child JobResult %s: %w", execution.ChildJobID, err)
	}
	switch status {
	case "done":
		var output string
		if err := json.Unmarshal(result, &output); err != nil {
			return delegation.Report{}, false, fmt.Errorf("decode child JobResult %s: %w", execution.ChildJobID, err)
		}
		artifacts, err := e.childArtifacts(ctx, execution.ChildJobID)
		if err != nil {
			return delegation.Report{}, false, err
		}
		return delegation.Report{
			Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
			Status: delegation.ReportCompleted, Summary: output, Artifacts: artifacts,
		}, true, nil
	case "failed":
		if errMsg == "process restarted" {
			return delegation.Report{}, false, nil
		}
		if strings.Contains(errMsg, session.ErrToolOutcomeUnknown.Error()) || strings.Contains(errMsg, "recovery blocked:") {
			if e.app.EventLog == nil {
				return delegation.Report{}, false, fmt.Errorf("child Job %s has an unresolved outcome but no event log is available", execution.ChildJobID)
			}
			events, loadErr := (eventlog.StoreAdapter{Backend: e.app.EventLog}).Load(ctx, execution.ChildJobID)
			if loadErr != nil {
				return delegation.Report{}, false, fmt.Errorf("load child Job %s for recovery: %w", execution.ChildJobID, loadErr)
			}
			replayed, replayErr := eventlog.Replay(events)
			if replayErr != nil {
				return delegation.Report{}, false, fmt.Errorf("child Job %s history is not safely replayable: %w", execution.ChildJobID, replayErr)
			}
			if len(replayed.UnknownToolAttempts) > 0 {
				return delegation.Report{}, false, fmt.Errorf("%w: child Job %s has %d unresolved tool attempt(s)", session.ErrToolOutcomeUnknown, execution.ChildJobID, len(replayed.UnknownToolAttempts))
			}
			// The operator reconciled the event log after the failed JobEnd. Resume
			// the same stable child Job instead of freezing the old failure.
			return delegation.Report{}, false, nil
		}
		artifacts, err := e.childArtifacts(ctx, execution.ChildJobID)
		if err != nil {
			return delegation.Report{}, false, err
		}
		return delegation.Report{
			Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
			Status: delegation.ReportFailed, Summary: nonEmptySummary(errMsg, "child Job failed"), Artifacts: artifacts,
		}, true, nil
	case "cancelled":
		artifacts, err := e.childArtifacts(ctx, execution.ChildJobID)
		if err != nil {
			return delegation.Report{}, false, err
		}
		return delegation.Report{
			Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
			Status: delegation.ReportCancelled, Summary: nonEmptySummary(errMsg, "child Job was cancelled"), Artifacts: artifacts,
		}, true, nil
	case "running":
		return delegation.Report{}, false, nil
	default:
		return delegation.Report{}, false, fmt.Errorf("child Job %s has unsupported status %q", execution.ChildJobID, status)
	}
}

func (e delegatedChildExecutor) RunChild(ctx context.Context, execution delegation.Execution, dependencies map[string]delegation.Report) (report delegation.Report, retErr error) {
	a := e.app
	if a.Sess == nil {
		return delegation.Report{}, fmt.Errorf("session registry is unavailable")
	}
	traceCtx, span, err := a.startJobTrace(ctx, execution.ChildJobID, "orchestrate.job.child", false)
	if err != nil {
		return delegation.Report{}, a.finishJob(execution.ChildJobID, "failed", 0, nil, err)
	}
	defer span.End(retErr)
	childCtx, sess, err := a.Sess.StartUnique(traceCtx, execution.ChildJobID)
	if err != nil {
		return delegation.Report{}, fmt.Errorf("start child Session %s: %w", execution.ChildJobID, err)
	}
	childCtx = api.WithJobID(childCtx, execution.ChildJobID)
	defer a.Sess.DoneSession(sess)
	setter, ok := a.Store.(interface{ SetJobAgent(string, string) error })
	if !ok {
		return delegation.Report{}, fmt.Errorf("job store cannot persist child Agent identity")
	}
	if err := setter.SetJobAgent(execution.ChildJobID, execution.Task.Agent); err != nil {
		return delegation.Report{}, fmt.Errorf("persist child Agent identity: %w", err)
	}

	var agent *session.Agent
	if a.BuildChildTools != nil {
		_, parentWorkspaceRoot, err := a.Store.JobWorkspace(execution.ChildJobID)
		if err != nil {
			return delegation.Report{}, fmt.Errorf("load Child parent workspace identity: %w", err)
		}
		extraTools, err := a.BuildChildTools(childCtx, execution.ChildJobID, execution.Task.Agent, parentWorkspaceRoot)
		if err != nil {
			return delegation.Report{}, fmt.Errorf("allocate Child execution tools: %w", err)
		}
		agent, err = a.buildAgentWithExtraTools(execution.Task.Agent, execution.ChildJobID, extraTools)
	} else {
		// A delegated Child must never fall back to the Parent's globally rooted
		// tools. Without a Job-scoped factory, fail closed before model execution.
		return delegation.Report{}, fmt.Errorf("Child Job-scoped tool factory is required")
	}
	if err != nil {
		return delegation.Report{}, err
	}
	input := delegatedTaskInput(execution.Task, dependencies)

	var output string
	if a.EventLog != nil {
		events, loadErr := (eventlog.StoreAdapter{Backend: a.EventLog}).Load(childCtx, execution.ChildJobID)
		if loadErr != nil {
			return delegation.Report{}, fmt.Errorf("load child session history: %w", loadErr)
		}
		replayed, replayErr := eventlog.Replay(events)
		if replayErr != nil {
			// A malformed history cannot prove whether an earlier tool side effect
			// completed. Keep the Job non-terminal for inspection/reconciliation;
			// persisting a blocked report here would make that uncertainty immutable.
			return delegation.Report{}, fmt.Errorf("recovery blocked: child session history is not replayable: %w", replayErr)
		}
		if len(replayed.UnknownToolAttempts) > 0 {
			// Do not persist a terminal blocked report here. The operator may reconcile
			// this child Job's own session log, after which the same stable Job can resume.
			return delegation.Report{}, fmt.Errorf("%w: child Job %s has %d tool attempt(s) requiring reconciliation", session.ErrToolOutcomeUnknown, execution.ChildJobID, len(replayed.UnknownToolAttempts))
		}
		switch {
		case replayed.Complete:
			output = replayed.FinalAnswer
		case len(replayed.Messages) > 0:
			messages := append([]api.Message{{Role: "system", Content: agent.Def.System}}, replayed.Messages...)
			output, err = agent.RunHistory(childCtx, sess, messages)
		default:
			output, err = agent.Run(childCtx, sess, input)
		}
	} else {
		return delegation.Report{}, fmt.Errorf("durable event log is unavailable")
	}
	if err != nil {
		if errors.Is(err, session.ErrToolOutcomeUnknown) {
			// An interrupted tool may have produced an external side effect. Keep it
			// unresolved until explicit reconciliation rather than recording cancellation.
			return delegation.Report{}, err
		}
		return e.finishChild(childCtx, execution, "", err, childFailureStatus(err))
	}
	return e.finishChild(childCtx, execution, output, nil, delegation.ReportCompleted)
}

// childFailureStatus keeps confirmed cancellation distinct from ordinary failures.
// Unknown tool outcomes are handled before this classifier and must remain unresolved.
func childFailureStatus(err error) delegation.ReportStatus {
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, session.ErrCanceledByUser) ||
		errors.Is(err, session.ErrInterrupted) {
		return delegation.ReportCancelled
	}
	return delegation.ReportFailed
}

func (e delegatedChildExecutor) finishChild(ctx context.Context, execution delegation.Execution, output string, executionErr error, status delegation.ReportStatus) (delegation.Report, error) {
	errMsg := ""
	jobStatus := "done"
	if executionErr != nil {
		// Child Jobs must use the same durable error privacy boundary as
		// top-level Jobs. Provider/tool errors may contain response bodies,
		// credentials, or user data; never persist or report their raw text.
		errMsg = trace.SafeErrorClass(executionErr)
		if status == delegation.ReportCancelled {
			// Preserve the canonical cancellation reason without persisting arbitrary
			// error text from the execution path.
			switch {
			case errors.Is(executionErr, session.ErrCanceledByUser):
				errMsg = session.ErrCanceledByUser.Error()
			case errors.Is(executionErr, session.ErrInterrupted):
				errMsg = session.ErrInterrupted.Error()
			case errors.Is(executionErr, context.Canceled):
				errMsg = context.Canceled.Error()
			}
		}
		jobStatus = "failed"
	}
	if status == delegation.ReportCancelled {
		jobStatus = "cancelled"
	}
	spent := e.app.sessionSpent()
	if reconciler, ok := e.app.Store.(interface{ ReconcileJobUsageFromEvents(string) (int, error) }); ok {
		if _, err := reconciler.ReconcileJobUsageFromEvents(execution.ChildJobID); err != nil {
			return delegation.Report{}, fmt.Errorf("reconcile persisted usage for child Job %s: %w", execution.ChildJobID, err)
		}
	}
	// A shared Router budget is not a Child Job cost. Use only usage rows carrying
	// this Child's durable Job ID when the store exposes the accounting projection.
	if usageStore, ok := e.app.Store.(interface {
		JobUsageCostForCompletion(string) (float64, bool, error)
	}); ok {
		var err error
		spent, _, err = usageStore.JobUsageCostForCompletion(execution.ChildJobID)
		if err != nil {
			return delegation.Report{}, fmt.Errorf("summarize persisted usage for child Job %s: %w", execution.ChildJobID, err)
		}
		// Unknown-priced calls remain explicitly marked in the durable usage
		// ledger. Persist the known subtotal without blocking Child JobEnd.
	}
	if err := e.app.Store.JobEnd(execution.ChildJobID, jobStatus, spent, output, errMsg); err != nil {
		return delegation.Report{}, fmt.Errorf("persist child JobEnd %s: %w", execution.ChildJobID, err)
	}
	summary := output
	if executionErr != nil {
		summary = errMsg
	}
	artifactCtx, cancelArtifacts := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelArtifacts()
	artifacts, err := e.childArtifacts(artifactCtx, execution.ChildJobID)
	if err != nil {
		return delegation.Report{}, err
	}
	return delegation.Report{
		Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: status, Summary: nonEmptySummary(summary, "child task finished without a summary"), Artifacts: artifacts,
	}, nil
}

func (e delegatedChildExecutor) childArtifacts(ctx context.Context, childJobID string) ([]delegation.Artifact, error) {
	if e.app.CollectChildArtifacts == nil {
		return nil, nil
	}
	artifacts, err := e.app.CollectChildArtifacts(ctx, childJobID)
	if err != nil {
		return nil, fmt.Errorf("collect artifacts for child Job %s: %w", childJobID, err)
	}
	return artifacts, nil
}

func delegatedTaskInput(task delegation.Task, dependencies map[string]delegation.Report) string {
	var b strings.Builder
	b.WriteString(task.Objective)
	if len(task.AcceptanceCriteria) > 0 {
		b.WriteString("\n\nAcceptance criteria:\n")
		for _, criterion := range task.AcceptanceCriteria {
			b.WriteString("- " + criterion + "\n")
		}
	}
	if len(dependencies) > 0 {
		b.WriteString("\n\nCompleted prerequisite reports:\n")
		for _, dependencyID := range task.DependsOn {
			report := dependencies[dependencyID]
			b.WriteString("- " + dependencyID + " (" + string(report.Status) + "): " + report.Summary + "\n")
		}
	}
	return b.String()
}

func nonEmptySummary(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// resumeSingleAgent resumes a durable parent conversation. Delegation attempts are
// reconciled from their persisted plan and child Jobs before generic event replay.
func (a *App) resumeSingleAgent(parent context.Context, jobID, task string) (string, error) {
	if a.Sess == nil {
		return "", fmt.Errorf("session registry is unavailable")
	}
	if reader, ok := a.Store.(interface {
		JobResult(id string) (status string, result json.RawMessage, errMsg string, err error)
	}); ok {
		status, result, _, err := reader.JobResult(jobID)
		if err != nil {
			return "", fmt.Errorf("read parent JobResult %s: %w", jobID, err)
		}
		if status == "done" {
			var output string
			if err := json.Unmarshal(result, &output); err != nil {
				return "", fmt.Errorf("decode parent JobResult %s: %w", jobID, err)
			}
			return output, nil
		}
	}

	ctx, sess, err := a.Sess.StartUnique(parent, jobID)
	if err != nil {
		return "", fmt.Errorf("start resumed Session %s: %w", jobID, err)
	}
	ctx = api.WithJobID(ctx, jobID)
	defer a.Sess.DoneSession(sess)

	agent, err := a.buildParentAgentFromJob(ctx, jobID)
	if err != nil {
		return "", err
	}
	var replayed eventlog.ReplayResult
	if a.EventLog != nil {
		events, err := (eventlog.StoreAdapter{Backend: a.EventLog}).Load(ctx, jobID)
		if err != nil {
			return "", fmt.Errorf("load parent session history: %w", err)
		}
		events, err = a.reconcileDelegationAttempts(ctx, jobID, events)
		if err != nil {
			return "", fmt.Errorf("recover parent delegation: %w", err)
		}
		replayed, err = eventlog.Replay(events)
		if err != nil {
			return "", fmt.Errorf("replay parent session: %w", err)
		}
		if len(replayed.UnknownToolAttempts) > 0 {
			return "", fmt.Errorf("%w: %d parent tool attempt(s) still require reconciliation", session.ErrToolOutcomeUnknown, len(replayed.UnknownToolAttempts))
		}
	}

	var output string
	switch {
	case replayed.Complete:
		output = replayed.FinalAnswer
	case len(replayed.Messages) > 0:
		messages := append([]api.Message{{Role: "system", Content: agent.Def.System}}, replayed.Messages...)
		output, err = agent.RunHistory(ctx, sess, messages)
	default:
		output, err = agent.Run(ctx, sess, task)
	}
	if err != nil {
		return "", a.finishJob(jobID, terminalJobStatus(err), a.sessionSpent(), nil, err)
	}
	if err := a.finishResumedSingleAgent(ctx, jobID, output); err != nil {
		return "", err
	}
	return output, nil
}

func (a *App) finishResumedSingleAgent(ctx context.Context, jobID, output string) error {
	if err := session.Checkpoint(ctx); err != nil {
		return a.finishJob(jobID, terminalJobStatus(err), a.sessionSpent(), nil, err)
	}
	return a.finishJob(jobID, "done", a.sessionSpent(), output, nil)
}

// buildParentAgentFromJob is deliberately separate from the normal constructor so
// resume uses exactly the same invocation-scoped delegation capability as initial run.
func (a *App) buildChildAgentFromJob(ctx context.Context, jobID, agentName string) (*session.Agent, error) {
	if a.BuildChildTools == nil {
		return nil, fmt.Errorf("Child Job %s cannot resume: Job-scoped workspace tools are not configured", jobID)
	}
	pathReader, ok := a.Store.(interface{ JobExecutionPath(string) (string, error) })
	if !ok {
		return nil, fmt.Errorf("Child Job %s cannot resume: store cannot read its execution path", jobID)
	}
	executionPath, err := pathReader.JobExecutionPath(jobID)
	if err != nil {
		return nil, fmt.Errorf("read Child Job %s execution path: %w", jobID, err)
	}
	if strings.TrimSpace(executionPath) == "" {
		return nil, fmt.Errorf("Child Job %s has no persisted Job-scoped workspace; refusing to resume against the shared parent workspace", jobID)
	}
	_, parentWorkspaceRoot, err := a.Store.JobWorkspace(jobID)
	if err != nil {
		return nil, fmt.Errorf("load Child Job %s parent workspace identity: %w", jobID, err)
	}
	extraTools, err := a.BuildChildTools(ctx, jobID, agentName, parentWorkspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("recover Child Job %s workspace tools: %w", jobID, err)
	}
	return a.buildAgentWithExtraTools(agentName, jobID, extraTools)
}

func (a *App) buildParentAgentFromJob(ctx context.Context, jobID string) (*session.Agent, error) {
	taskAgent := ""
	if lookup, ok := a.Store.(interface {
		JobAgent(id string) (string, error)
	}); ok {
		name, err := lookup.JobAgent(jobID)
		if err != nil {
			return nil, fmt.Errorf("load parent Agent identity: %w", err)
		}
		taskAgent = name
	}
	if taskAgent == "" {
		return nil, fmt.Errorf("parent Agent identity is not persisted for job %s; refusing to resume with an arbitrary Agent", jobID)
	}
	if _, delegationEnabled := a.Store.(delegation.RuntimeStore); delegationEnabled {
		checker, ok := a.Store.(interface{ IsDelegatedChildJob(string) (bool, error) })
		if !ok {
			return nil, fmt.Errorf("job store cannot determine whether Job %s is a delegated child; refusing to grant parent-only tools", jobID)
		}
		isChild, err := checker.IsDelegatedChildJob(jobID)
		if err != nil {
			return nil, fmt.Errorf("identify parent/child role for job %s: %w", jobID, err)
		}
		if isChild {
			return a.buildChildAgentFromJob(ctx, jobID, taskAgent)
		}
	}
	if _, ok := a.ReviewedAgents[taskAgent]; ok {
		return nil, fmt.Errorf("reviewed Agent job %s does not yet support single-Agent history resume", jobID)
	}
	return a.buildParentAgent(taskAgent, jobID)
}

// reconcileDelegationAttempts closes the crash window between child execution and the
// parent tool-result event. Only delegate_tasks receives this evidence-based recovery;
// unknown outcomes for all other tools remain fail-closed.
func (a *App) reconcileDelegationAttempts(ctx context.Context, jobID string, events []api.SessionEvent) ([]api.SessionEvent, error) {
	if a.EventLog == nil {
		return events, nil
	}
	for {
		replayed, err := eventlog.Replay(events)
		if err != nil {
			return nil, err
		}
		var unresolved *eventlog.UnknownToolAttempt
		for i := range replayed.UnknownToolAttempts {
			if replayed.UnknownToolAttempts[i].Name == "delegate_tasks" {
				unresolved = &replayed.UnknownToolAttempts[i]
				break
			}
		}
		if unresolved == nil {
			return events, nil
		}

		var input struct {
			Plan delegation.Plan `json:"plan"`
		}
		if err := json.Unmarshal([]byte(unresolved.Args), &input); err != nil {
			return nil, fmt.Errorf("decode unresolved delegate_tasks call %s: %w", unresolved.ID, err)
		}
		runtime, err := a.delegationRuntime()
		if err != nil {
			return nil, err
		}
		// The attempt-start event is written before the tool function is invoked.
		// If no durable plan exists, the crash happened before delegation was
		// accepted by the runtime. Reconcile as not-executed; never launch children
		// during recovery for a call that has no durable execution evidence.
		executions, err := runtime.Store.ListDelegationExecutions(jobID, unresolved.ID)
		if err != nil {
			return nil, fmt.Errorf("inspect persisted delegation invocation %s: %w", unresolved.ID, err)
		}
		resolution := "completed"
		var detail string
		if len(executions) == 0 {
			resolution = "not_executed"
			detail = "no durable delegation plan exists; the delegate_tasks function was not accepted by the runtime"
		} else {
			reports, err := runtime.Execute(ctx, jobID, unresolved.ID, input.Plan)
			if err != nil {
				return nil, fmt.Errorf("resume delegated invocation %s: %w", unresolved.ID, err)
			}
			encoded, err := json.Marshal(reports)
			if err != nil {
				return nil, fmt.Errorf("encode recovered delegation reports: %w", err)
			}
			detail = string(encoded)
		}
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
		}{
			ID: unresolved.ID, Resolution: resolution, Detail: detail, ResolvedBy: "delegation_runtime",
		})
		if err != nil {
			return nil, fmt.Errorf("encode delegation reconciliation event: %w", err)
		}
		if err := a.EventLog.AppendEvent(eventlog.Row{
			ID: session.NewID(), SessionID: jobID, Seq: maxSeq + 1,
			TraceID: trace.TraceID(ctx), SpanID: trace.SpanID(ctx),
			Kind: string(api.EventToolAttemptReconciled), Time: time.Now(), Payload: string(payload),
		}); err != nil {
			return nil, fmt.Errorf("persist delegation reconciliation event: %w", err)
		}
		events, err = (eventlog.StoreAdapter{Backend: a.EventLog}).Load(ctx, jobID)
		if err != nil {
			return nil, fmt.Errorf("reload parent session after delegation reconciliation: %w", err)
		}
	}
}
