// Package delegation defines the versioned contract between a parent task and a child Agent.
// It intentionally contains no runtime or persistence implementation.
package delegation

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const ContractVersion = 1

type TaskStatus string

const (
	StatusCompleted TaskStatus = "completed"
	StatusFailed    TaskStatus = "failed"
	StatusBlocked   TaskStatus = "blocked"
	StatusCancelled TaskStatus = "cancelled"
)

// TemporaryAgent is a task-scoped Agent configuration. Runtime-specific objects are excluded.
type TemporaryAgent struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Route       string   `json:"route,omitempty"`
	MaxSteps    int      `json:"max_steps"`
	BudgetUSD   float64  `json:"budget_usd,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	Approval    bool     `json:"approval,omitempty"`
	System      string   `json:"system,omitempty"`
	Temperature float32  `json:"temperature,omitempty"`
}

// AgentSelection chooses exactly one reusable definition or task-scoped definition.
type AgentSelection struct {
	Definition string          `json:"definition,omitempty"`
	Temporary  *TemporaryAgent `json:"temporary,omitempty"`
}

// ContextRef points to existing context; task contracts should not duplicate large histories.
type ContextRef struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Scope string `json:"scope"`
}

// Budget is the hard ceiling for the child execution. Runtime construction must clamp
// reusable or temporary Agent defaults to these limits; zero in an Agent definition must
// never be interpreted as permission to exceed this task budget.
type Budget struct {
	MaxSteps   int       `json:"max_steps"`
	MaxCostUSD float64   `json:"max_cost_usd"`
	Deadline   time.Time `json:"deadline"`
}

// Task is the bounded, explicit instruction passed from a parent task to one child execution.
type Task struct {
	Version              int            `json:"version"`
	ID                   string         `json:"id"`
	ParentTaskID         string         `json:"parent_task_id"`
	Objective            string         `json:"objective"`
	AcceptanceCriteria   []string       `json:"acceptance_criteria"`
	Context              []ContextRef   `json:"context,omitempty"`
	Constraints          []string       `json:"constraints,omitempty"`
	Agent                AgentSelection `json:"agent"`
	// AllowedTools is the effective task-level tool allowlist; an empty list grants no tools.
	AllowedTools         []string       `json:"allowed_tools,omitempty"`
	Budget               Budget         `json:"budget"`
	ExpectedDeliverables []string       `json:"expected_deliverables"`
}

// ArtifactRef identifies a child-produced artifact without embedding its contents.
type ArtifactRef struct {
	Kind        string `json:"kind"`
	Ref         string `json:"ref"`
	Description string `json:"description,omitempty"`
}

// VerificationEvidence records what the child actually checked. The parent remains responsible
// for deciding whether this evidence satisfies the task's acceptance criteria.
type VerificationEvidence struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref,omitempty"`
	Detail string `json:"detail"`
}

// Report is the structured handoff from a child to its parent.
type Report struct {
	Version          int                    `json:"version"`
	TaskID           string                 `json:"task_id"`
	Status           TaskStatus             `json:"status"`
	Summary          string                 `json:"summary"`
	Artifacts        []ArtifactRef          `json:"artifacts,omitempty"`
	Verification     []VerificationEvidence `json:"verification,omitempty"`
	UnresolvedIssues []string               `json:"unresolved_issues,omitempty"`
	Retryable        bool                   `json:"retryable,omitempty"`
}

func (t Task) Validate() error {
	if t.Version != ContractVersion {
		return fmt.Errorf("unsupported delegation task version %d", t.Version)
	}
	if strings.TrimSpace(t.ID) == "" || strings.TrimSpace(t.ParentTaskID) == "" {
		return fmt.Errorf("delegation task ID and parent task ID are required")
	}
	if strings.TrimSpace(t.Objective) == "" {
		return fmt.Errorf("delegation objective is required")
	}
	if len(t.AcceptanceCriteria) == 0 || !allNonBlank(t.AcceptanceCriteria) {
		return fmt.Errorf("delegation acceptance criteria must contain non-empty entries")
	}
	if len(t.ExpectedDeliverables) == 0 || !allNonBlank(t.ExpectedDeliverables) {
		return fmt.Errorf("expected deliverables must contain non-empty entries")
	}
	if (strings.TrimSpace(t.Agent.Definition) == "") == (t.Agent.Temporary == nil) {
		return fmt.Errorf("select exactly one reusable Agent definition or temporary Agent configuration")
	}
	if t.Budget.MaxSteps <= 0 {
		return fmt.Errorf("delegation budget requires a positive step limit")
	}
	if t.Budget.MaxCostUSD <= 0 || math.IsNaN(t.Budget.MaxCostUSD) || math.IsInf(t.Budget.MaxCostUSD, 0) {
		return fmt.Errorf("delegation budget requires a finite positive cost limit")
	}
	if t.Budget.Deadline.IsZero() {
		return fmt.Errorf("delegation deadline is required")
	}
	if t.Agent.Temporary != nil {
		def := t.Agent.Temporary
		if strings.TrimSpace(def.Name) == "" || def.MaxSteps <= 0 {
			return fmt.Errorf("temporary Agent requires a name and positive step limit")
		}
		if def.MaxSteps > t.Budget.MaxSteps {
			return fmt.Errorf("temporary Agent step limit exceeds delegation budget")
		}
		if def.BudgetUSD < 0 || math.IsNaN(def.BudgetUSD) || math.IsInf(def.BudgetUSD, 0) {
			return fmt.Errorf("temporary Agent budget must be finite and non-negative")
		}
		if def.BudgetUSD > t.Budget.MaxCostUSD {
			return fmt.Errorf("temporary Agent cost limit exceeds delegation budget")
		}
	}
	if len(t.AllowedTools) != 0 && !allNonBlank(t.AllowedTools) {
		return fmt.Errorf("allowed tool names must be non-empty")
	}
	if t.Agent.Temporary != nil {
		allowed := make(map[string]struct{}, len(t.AllowedTools))
		for _, name := range t.AllowedTools {
			allowed[name] = struct{}{}
		}
		for _, name := range t.Agent.Temporary.Tools {
			if _, ok := allowed[name]; !ok {
				return fmt.Errorf("temporary Agent tool %q is not in the delegation allowlist", name)
			}
		}
	}
	for i, ref := range t.Context {
		if strings.TrimSpace(ref.Kind) == "" || strings.TrimSpace(ref.ID) == "" || strings.TrimSpace(ref.Scope) == "" {
			return fmt.Errorf("context reference %d requires kind, ID, and scope", i)
		}
	}
	if !allNonBlank(t.Constraints) {
		return fmt.Errorf("delegation constraints must be non-empty when present")
	}
	return nil
}

func (r Report) Validate() error {
	if r.Version != ContractVersion {
		return fmt.Errorf("unsupported delegation report version %d", r.Version)
	}
	if strings.TrimSpace(r.TaskID) == "" {
		return fmt.Errorf("delegation report task ID is required")
	}
	switch r.Status {
	case StatusCompleted, StatusFailed, StatusBlocked, StatusCancelled:
	default:
		return fmt.Errorf("unsupported delegation report status %q", r.Status)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return fmt.Errorf("delegation report summary is required")
	}
	for i, artifact := range r.Artifacts {
		if strings.TrimSpace(artifact.Kind) == "" || strings.TrimSpace(artifact.Ref) == "" {
			return fmt.Errorf("artifact reference %d requires kind and ref", i)
		}
	}
	for i, evidence := range r.Verification {
		if strings.TrimSpace(evidence.Kind) == "" || strings.TrimSpace(evidence.Detail) == "" {
			return fmt.Errorf("verification evidence %d requires kind and detail", i)
		}
	}
	if !allNonBlank(r.UnresolvedIssues) {
		return fmt.Errorf("unresolved issues must be non-empty when present")
	}
	return nil
}

func allNonBlank(values []string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return false
		}
	}
	return true
}
