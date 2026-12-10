package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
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
              "context_refs": {"type": "array", "items": {"type": "string"}},
              "depends_on": {"type": "array", "items": {"type": "string"}},
              "budget_usd": {"type": "number", "minimum": 0}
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

// buildParentAgent gives only the top-level Agent an invocation-scoped delegation
// capability. Child Agents are built through buildAgent and never inherit this tool.
func (a *App) buildParentAgent(agentName, sessionID string) (*session.Agent, error) {
	if a.EventLog == nil {
		return a.buildAgent(agentName, sessionID)
	}
	if _, ok := a.Store.(delegation.RuntimeStore); !ok {
		return a.buildAgent(agentName, sessionID)
	}
	tool := &api.Tool{
		Name: "delegate_tasks",
		Description: "Delegate a dynamically sized set of dependent or independent tasks to registered child Agents. " +
			"Use only when delegation improves reliability or throughput; simple work should be done directly. " +
			"Wait for structured child reports and remain responsible for validating the overall goal.",
		Schema: delegateTasksSchema,
		Irreversible: true,
		Declared: true,
		DefaultAction: api.Allow,
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			return a.executeDelegationTool(ctx, args)
		},
	}
	return a.buildAgentWithExtraTools(agentName, sessionID, map[string]*api.Tool{
		"delegate_tasks": tool,
	})
}

func (a *App) delegationRuntime() (*delegation.Runtime, error) {
	store, ok := a.Store.(delegation.RuntimeStore)
	if !ok {
		return nil, fmt.Errorf("job store does not support durable delegation")
	}
	if a.EventLog == nil {
		return nil, fmt.Errorf("durable event log is required for delegation")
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
		Store: store,
		Children: delegatedChildExecutor{app: a},
		Policy: delegation.RuntimePolicy{MaxTasks: maxTasks, MaxConcurrent: maxConcurrent},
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

func (e delegatedChildExecutor) RecoverChild(_ context.Context, execution delegation.Execution) (delegation.Report, bool, error) {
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
		return delegation.Report{
			Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
			Status: delegation.ReportCompleted, Summary: output,
		}, true, nil
	case "failed":
		if errMsg == "process restarted" {
			return delegation.Report{}, false, nil
		}
		reportStatus := delegation.ReportFailed
		if strings.Contains(errMsg, session.ErrToolOutcomeUnknown.Error()) || strings.Contains(errMsg, "recovery blocked:") {
			reportStatus = delegation.ReportBlocked
		}
		return delegation.Report{
			Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
			Status: reportStatus, Summary: nonEmptySummary(errMsg, "child Job failed"),
		}, true, nil
	case "running":
		return delegation.Report{}, false, nil
	default:
		return delegation.Report{}, false, fmt.Errorf("child Job %s has unsupported status %q", execution.ChildJobID, status)
	}
}

func (e delegatedChildExecutor) RunChild(ctx context.Context, execution delegation.Execution, dependencies map[string]delegation.Report) (delegation.Report, error) {
	a := e.app
	if a.Sess == nil {
		return delegation.Report{}, fmt.Errorf("session registry is unavailable")
	}
	childCtx, sess := a.Sess.Start(ctx, execution.ChildJobID)
	childCtx = api.WithJobID(childCtx, execution.ChildJobID)
	defer a.Sess.Done(execution.ChildJobID)

	agent, err := a.buildAgent(execution.Task.Agent, execution.ChildJobID)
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
			return e.finishChild(execution, "", fmt.Errorf("recovery blocked: child session history is not replayable: %w", replayErr), delegation.ReportBlocked)
		}
		if len(replayed.UnknownToolAttempts) > 0 {
			return e.finishChild(execution, "", fmt.Errorf("%w: %d child tool attempt(s) require reconciliation", session.ErrToolOutcomeUnknown, len(replayed.UnknownToolAttempts)), delegation.ReportBlocked)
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
		status := delegation.ReportFailed
		if errors.Is(err, session.ErrToolOutcomeUnknown) {
			status = delegation.ReportBlocked
		}
		return e.finishChild(execution, "", err, status)
	}
	return e.finishChild(execution, output, nil, delegation.ReportCompleted)
}

func (e delegatedChildExecutor) finishChild(execution delegation.Execution, output string, executionErr error, status delegation.ReportStatus) (delegation.Report, error) {
	errMsg := ""
	jobStatus := "done"
	if executionErr != nil {
		errMsg = executionErr.Error()
		jobStatus = "failed"
	}
	if err := e.app.Store.JobEnd(execution.ChildJobID, jobStatus, e.app.sessionSpent(), output, errMsg); err != nil {
		return delegation.Report{}, fmt.Errorf("persist child JobEnd %s: %w", execution.ChildJobID, err)
	}
	summary := output
	if executionErr != nil {
		summary = executionErr.Error()
	}
	return delegation.Report{
		Version: delegation.ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: status, Summary: nonEmptySummary(summary, "child task finished without a summary"),
	}, nil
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
