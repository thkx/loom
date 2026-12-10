// Package delegation defines the versioned contract exchanged between a parent
// Agent and its child tasks. It deliberately contains no runtime or persistence code.
package delegation

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const ContractVersion = 1

// Plan is the bounded set of child tasks requested by one parent Agent invocation.
// Parent identity and execution policy are supplied by the runtime, never by the model.
type Plan struct {
	Version int    `json:"version"`
	Tasks   []Task `json:"tasks"`
}

// Task is one independently executable unit of delegated work.
type Task struct {
	ID                 string   `json:"id"`
	Agent              string   `json:"agent"`
	Objective          string   `json:"objective"`
	AcceptanceCriteria []string `json:"acceptance_criteria,omitempty"`
	ContextRefs        []string `json:"context_refs,omitempty"`
	DependsOn          []string `json:"depends_on,omitempty"`
	BudgetUSD          float64  `json:"budget_usd,omitempty"`
}

// Validate checks structural constraints. Dependency cycle detection remains the
// DAG package's responsibility; this method checks the contract boundary only.
func (p Plan) Validate(maxTasks int) error {
	if p.Version != ContractVersion {
		return fmt.Errorf("unsupported delegation contract version %d", p.Version)
	}
	if maxTasks <= 0 {
		return fmt.Errorf("maxTasks must be positive")
	}
	if len(p.Tasks) == 0 {
		return fmt.Errorf("delegation plan must contain at least one task")
	}
	if len(p.Tasks) > maxTasks {
		return fmt.Errorf("delegation plan has %d tasks; limit is %d", len(p.Tasks), maxTasks)
	}

	byID := make(map[string]Task, len(p.Tasks))
	for _, task := range p.Tasks {
		if strings.TrimSpace(task.ID) == "" {
			return fmt.Errorf("delegation task ID is required")
		}
		if strings.TrimSpace(task.Agent) == "" {
			return fmt.Errorf("delegation task %q agent is required", task.ID)
		}
		if strings.TrimSpace(task.Objective) == "" {
			return fmt.Errorf("delegation task %q objective is required", task.ID)
		}
		if math.IsNaN(task.BudgetUSD) || math.IsInf(task.BudgetUSD, 0) || task.BudgetUSD < 0 {
			return fmt.Errorf("delegation task %q budget must be a finite non-negative amount", task.ID)
		}
		if task.BudgetUSD > 0 {
			return fmt.Errorf("delegation task %q specifies a budget, but per-task budget enforcement is not supported in V1", task.ID)
		}
		if len(task.ContextRefs) > 0 {
			return fmt.Errorf("delegation task %q specifies context references, but context resolution is not supported in V1", task.ID)
		}
		if _, exists := byID[task.ID]; exists {
			return fmt.Errorf("duplicate delegation task ID %q", task.ID)
		}
		byID[task.ID] = task
	}

	for _, task := range p.Tasks {
		seen := make(map[string]struct{}, len(task.DependsOn))
		for _, dependency := range task.DependsOn {
			if dependency == task.ID {
				return fmt.Errorf("delegation task %q cannot depend on itself", task.ID)
			}
			if _, exists := byID[dependency]; !exists {
				return fmt.Errorf("delegation task %q depends on unknown task %q", task.ID, dependency)
			}
			if _, exists := seen[dependency]; exists {
				return fmt.Errorf("delegation task %q repeats dependency %q", task.ID, dependency)
			}
			seen[dependency] = struct{}{}
		}
	}
	return nil
}

// ReportStatus is the terminal state reported by a child task.
type ReportStatus string

const (
	ReportCompleted ReportStatus = "completed"
	ReportFailed    ReportStatus = "failed"
	ReportBlocked   ReportStatus = "blocked"
	ReportCancelled ReportStatus = "cancelled"
)

// Report is the bounded handoff from a child Agent back to its parent.
type Report struct {
	Version      int          `json:"version"`
	TaskID       string       `json:"task_id"`
	Agent        string       `json:"agent"`
	Status       ReportStatus `json:"status"`
	Summary      string       `json:"summary"`
	Artifacts    []Artifact   `json:"artifacts,omitempty"`
	Verification []Evidence   `json:"verification,omitempty"`
	Unresolved   []string     `json:"unresolved,omitempty"`
	Retryable    bool         `json:"retryable,omitempty"`
}

// Artifact points to a durable deliverable; content is not copied into the report.
type Artifact struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// Evidence records what was checked and where the parent can inspect the evidence.
type Evidence struct {
	Check       string `json:"check"`
	Result      string `json:"result"`
	EvidenceRef string `json:"evidence_ref,omitempty"`
}

// Validate ensures a child report belongs to the expected task and has a recognized state.
// A completed report may still contain unresolved issues: the parent owns final acceptance.
func (r Report) Validate(task Task) error {
	if r.Version != ContractVersion {
		return fmt.Errorf("unsupported child report version %d", r.Version)
	}
	if r.TaskID != task.ID {
		return fmt.Errorf("child report task ID %q does not match %q", r.TaskID, task.ID)
	}
	if r.Agent != task.Agent {
		return fmt.Errorf("child report agent %q does not match assigned agent %q", r.Agent, task.Agent)
	}
	switch r.Status {
	case ReportCompleted, ReportFailed, ReportBlocked, ReportCancelled:
	default:
		return fmt.Errorf("unsupported child report status %q", r.Status)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return fmt.Errorf("child report summary is required")
	}
	for i, artifact := range r.Artifacts {
		if strings.TrimSpace(artifact.Kind) == "" || strings.TrimSpace(artifact.Ref) == "" {
			return fmt.Errorf("child report artifact %d requires kind and ref", i)
		}
	}
	for i, evidence := range r.Verification {
		if strings.TrimSpace(evidence.Check) == "" || strings.TrimSpace(evidence.Result) == "" {
			return fmt.Errorf("child report verification %d requires check and result", i)
		}
	}
	return nil
}

// ExecutionStatus is the durable lifecycle of one delegated child execution.
type ExecutionStatus string

const (
	ExecutionPlanned   ExecutionStatus = "planned"
	ExecutionRunning   ExecutionStatus = "running"
	ExecutionCompleted ExecutionStatus = "completed"
	ExecutionFailed    ExecutionStatus = "failed"
	ExecutionBlocked   ExecutionStatus = "blocked"
	ExecutionCancelled ExecutionStatus = "cancelled"
)

// Execution links a parent tool invocation to a durable child job. The child Agent
// instance may be ephemeral; this record and its report survive process restarts.
type Execution struct {
	ParentJobID string          `json:"parent_job_id"`
	ToolCallID  string          `json:"tool_call_id"`
	Task        Task            `json:"task"`
	ChildJobID  string          `json:"child_job_id"`
	Status      ExecutionStatus `json:"status"`
	Report      *Report         `json:"report,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}
