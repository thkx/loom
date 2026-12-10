package delegation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validTask() Task {
	return Task{
		Version:              ContractVersion,
		ID:                   "child-1",
		ParentTaskID:         "job-1",
		Objective:            "Review the implementation for correctness",
		AcceptanceCriteria:   []string{"Identify correctness risks", "Cite relevant files and tests"},
		Context:              []ContextRef{{Kind: "file", ID: "kernel/session/loop.go", Scope: "workspace"}},
		Constraints:          []string{"Do not modify source files"},
		Agent:                AgentSelection{Definition: "reviewer"},
		AllowedTools:         []string{"read_file", "search_code"},
		Budget:               Budget{MaxSteps: 8, MaxCostUSD: 0.25, Deadline: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)},
		ExpectedDeliverables: []string{"Structured review report"},
	}
}

func TestTaskValidateAcceptsReusableAgentContract(t *testing.T) {
	if err := validTask().Validate(); err != nil {
		t.Fatalf("valid reusable-agent task rejected: %v", err)
	}
}

func TestTaskValidateRequiresExactlyOneAgentSelection(t *testing.T) {
	task := validTask()
	task.Agent = AgentSelection{}
	if err := task.Validate(); err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("expected missing Agent selection to fail, got %v", err)
	}

	task = validTask()
	task.Agent.Temporary = &TemporaryAgent{Name: "temporary-reviewer", MaxSteps: 4}
	if err := task.Validate(); err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("expected conflicting Agent selections to fail, got %v", err)
	}
}

func TestTaskValidateEnforcesTemporaryAgentToolAllowlist(t *testing.T) {
	task := validTask()
	task.Agent = AgentSelection{Temporary: &TemporaryAgent{
		Name: "task:reviewer", MaxSteps: 4, Tools: []string{"read_file", "write_file"},
	}}
	if err := task.Validate(); err == nil || !strings.Contains(err.Error(), "not in the delegation allowlist") {
		t.Fatalf("expected temporary Agent tool outside allowlist to fail, got %v", err)
	}
}

func TestTaskValidateRequiresBoundedBudgetAndContextReferences(t *testing.T) {
	task := validTask()
	task.Budget.MaxSteps = 0
	if err := task.Validate(); err == nil {
		t.Fatal("expected zero step budget to fail")
	}

	task = validTask()
	task.Budget.MaxCostUSD = 0
	if err := task.Validate(); err == nil {
		t.Fatal("expected missing cost budget to fail")
	}

	task = validTask()
	task.Context[0].Scope = ""
	if err := task.Validate(); err == nil {
		t.Fatal("expected incomplete context reference to fail")
	}
}

func TestReportValidateAcceptsCompletedAndBlockedHandoffs(t *testing.T) {
	for _, report := range []Report{
		{
			Version: ContractVersion, TaskID: "child-1", Status: StatusCompleted,
			Summary: "Reviewed the patch; two issues need attention.",
			Artifacts: []ArtifactRef{{Kind: "report", Ref: "artifact://review-1", Description: "Review findings"}},
			Verification: []VerificationEvidence{{Kind: "test", Ref: "go test ./...", Detail: "Relevant package tests passed"}},
		},
		{
			Version: ContractVersion, TaskID: "child-2", Status: StatusBlocked,
			Summary: "Cannot inspect the remote service because credentials are unavailable.",
			UnresolvedIssues: []string{"External credentials are unavailable"},
		},
	} {
		if err := report.Validate(); err != nil {
			t.Fatalf("valid report rejected: %v", err)
		}
	}
}

func TestReportValidateRejectsUnknownStatusAndMissingSummary(t *testing.T) {
	report := Report{Version: ContractVersion, TaskID: "child-1", Status: "success"}
	if err := report.Validate(); err == nil {
		t.Fatal("expected unknown status to fail")
	}

	report = Report{Version: ContractVersion, TaskID: "child-1", Status: StatusCompleted}
	if err := report.Validate(); err == nil {
		t.Fatal("completed report without a summary must fail")
	}
}

func TestTaskValidateRejectsTemporaryAgentExceedingTaskBudget(t *testing.T) {
	task := validTask()
	task.Agent = AgentSelection{Temporary: &TemporaryAgent{
		Name: "task:reviewer", MaxSteps: 9, BudgetUSD: 0.5,
	}}
	if err := task.Validate(); err == nil {
		t.Fatal("temporary Agent limits cannot exceed the parent delegation budget")
	}
}

func TestTaskContractUsesStableJSONFieldNames(t *testing.T) {
	task := validTask()
	encoded, err := json.Marshal(task)
	if err != nil {
		t.Fatalf("marshal delegation task: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatalf("decode delegation task fields: %v", err)
	}
	if _, ok := fields["parent_task_id"]; !ok {
		t.Fatalf("wire contract is missing parent_task_id: %s", encoded)
	}
	if _, ok := fields["ParentTaskID"]; ok {
		t.Fatalf("wire contract must not expose Go field names: %s", encoded)
	}
	var decoded Task
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal delegation task: %v", err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("round-tripped delegation task is invalid: %v", err)
	}
}
