package delegation

import (
	"strings"
	"testing"
)

func validPlan() Plan {
	return Plan{
		Version: ContractVersion,
		Tasks: []Task{
			{ID: "research", Agent: "researcher", Objective: "Find the relevant API behavior."},
			{ID: "review", Agent: "reviewer", Objective: "Independently check the proposed behavior."},
		},
	}
}

func TestPlanValidateAcceptsIndependentTasks(t *testing.T) {
	if err := validPlan().Validate(2); err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
}

func TestPlanValidateRejectsInvalidBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Plan)
		max     int
		wantErr string
	}{
		{
			name:   "unsupported version",
			mutate: func(p *Plan) { p.Version++ },
			max:    2, wantErr: "unsupported delegation contract version",
		},
		{
			name:   "empty task list",
			mutate: func(p *Plan) { p.Tasks = nil },
			max:    2, wantErr: "at least one task",
		},
		{
			name:   "task limit",
			mutate: func(p *Plan) { p.Tasks = append(p.Tasks, Task{ID: "third", Agent: "worker", Objective: "Do work"}) },
			max:    2, wantErr: "limit is 2",
		},
		{
			name:   "duplicate ID",
			mutate: func(p *Plan) { p.Tasks[1].ID = p.Tasks[0].ID },
			max:    2, wantErr: "duplicate delegation task ID",
		},
		{
			name:   "missing agent",
			mutate: func(p *Plan) { p.Tasks[0].Agent = " " },
			max:    2, wantErr: "agent is required",
		},
		{
			name:   "missing objective",
			mutate: func(p *Plan) { p.Tasks[0].Objective = " " },
			max:    2, wantErr: "objective is required",
		},
		{
			name:   "unknown dependency",
			mutate: func(p *Plan) { p.Tasks[0].DependsOn = []string{"missing"} },
			max:    2, wantErr: "depends on unknown task",
		},
		{
			name:   "self dependency",
			mutate: func(p *Plan) { p.Tasks[0].DependsOn = []string{"research"} },
			max:    2, wantErr: "cannot depend on itself",
		},
		{
			name:   "duplicate dependency",
			mutate: func(p *Plan) { p.Tasks[1].DependsOn = []string{"research", "research"} },
			max:    2, wantErr: "repeats dependency",
		},
		{
			name:   "negative budget",
			mutate: func(p *Plan) { p.Tasks[0].BudgetUSD = -0.1 },
			max:    2, wantErr: "finite non-negative",
		},
		{
			name:   "unsupported positive budget",
			mutate: func(p *Plan) { p.Tasks[0].BudgetUSD = 1 },
			max:    2, wantErr: "per-task budget enforcement is not supported in V1",
		},
		{
			name:   "unsupported context references",
			mutate: func(p *Plan) { p.Tasks[0].ContextRefs = []string{"workspace://notes/context.md"} },
			max:    2, wantErr: "context resolution is not supported in V1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validPlan()
			tt.mutate(&p)
			err := p.Validate(tt.max)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestReportValidateChecksAssignmentAndStructure(t *testing.T) {
	task := Task{ID: "research", Agent: "researcher"}
	report := Report{
		Version:      ContractVersion,
		TaskID:       "research",
		Agent:        "researcher",
		Status:       ReportCompleted,
		Summary:      "Found the required behavior.",
		Artifacts:    []Artifact{{Kind: "document", Ref: "workspace://reports/research.md"}},
		Verification: []Evidence{{Check: "source review", Result: "confirmed"}},
	}
	if err := report.Validate(task); err != nil {
		t.Fatalf("valid report rejected: %v", err)
	}

	report.Agent = "unassigned-agent"
	if err := report.Validate(task); err == nil || !strings.Contains(err.Error(), "does not match assigned agent") {
		t.Fatalf("expected agent assignment mismatch, got %v", err)
	}
}

func TestReportValidateRejectsUnknownStatusAndIncompleteEvidence(t *testing.T) {
	task := Task{ID: "review", Agent: "reviewer"}
	report := Report{Version: ContractVersion, TaskID: "review", Agent: "reviewer", Status: "success", Summary: "Done"}
	if err := report.Validate(task); err == nil || !strings.Contains(err.Error(), "unsupported child report status") {
		t.Fatalf("expected unknown status to be rejected, got %v", err)
	}

	report.Status = ReportCompleted
	report.Artifacts = []Artifact{{Kind: "file"}}
	if err := report.Validate(task); err == nil || !strings.Contains(err.Error(), "requires kind and ref") {
		t.Fatalf("expected incomplete artifact to be rejected, got %v", err)
	}
}
