package sqlite

import (
	"context"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

func TestOpenInitializesArtifactSchemaOnRuntimeStore(t *testing.T) {
	store := openArtifactTestStore(t)
	for _, table := range []string{"artifact_blobs", "artifact_refs"} {
		var name string
		if err := store.DB.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name); err != nil {
			t.Fatalf("artifact table %s was not initialized by Open: %v", table, err)
		}
	}
	if err := store.JobStart("job-artifact-schema", "schema migration fixture", "workspace-artifact-schema", "/workspace/artifact-schema"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveStep("job-artifact-schema", "step-schema", "agent", "", "pending", "", "", nil); err != nil {
		t.Fatal(err)
	}
	var executionMode, dependencyFormat string
	if err := store.DB.QueryRow("SELECT execution_mode FROM jobs WHERE id=?", "job-artifact-schema").Scan(&executionMode); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT depends_on_format FROM steps WHERE job=? AND id=?", "job-artifact-schema", "step-schema").Scan(&dependencyFormat); err != nil {
		t.Fatal(err)
	}
	if executionMode != "live" || dependencyFormat != stepDependencyFormatJSONArray {
		t.Fatalf("runtime write defaults = %q/%q, want live/%s", executionMode, dependencyFormat, stepDependencyFormatJSONArray)
	}
	var foreignKeys int
	if err := store.DB.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Fatalf("SQLite foreign_keys pragma = %d, want 1", foreignKeys)
	}
}

func TestSavePlanFailsClosedWhenReplanWouldDeleteArtifactReferencedStep(t *testing.T) {
	store := openArtifactTestStore(t)
	ctx := context.Background()
	const jobID = "job-artifact-plan-guard"
	const workspaceID = "workspace-artifact-plan-guard"
	if err := store.JobStart(jobID, "artifact plan guard", workspaceID, "/workspace/artifact-plan-guard"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := store.SaveStep(jobID, "old-step", "agent", "", "pending", "", "", nil); err != nil {
		t.Fatalf("create pending step: %v", err)
	}
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: workspaceID,
		RefID:       "artifact-ref-old-step",
		JobID:       jobID,
		StepID:      "old-step",
		SourcePath:  "src/main.go",
		FileName:    "main.go",
		Reader:      strings.NewReader("artifact bytes"),
		MaxBytes:    1024,
	}); err != nil {
		t.Fatalf("capture artifact for old step: %v", err)
	}

	err := store.SavePlan(jobID, []dag.PlanStep{{ID: "replacement-step", Agent: "agent"}})
	if err == nil {
		t.Fatal("SavePlan succeeded after attempting to delete an artifact-referenced Step")
	}

	var oldCount, replacementCount, refCount, planMarkerCount int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM steps WHERE job=? AND id='old-step'", jobID).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM steps WHERE job=? AND id='replacement-step'", jobID).Scan(&replacementCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE id='artifact-ref-old-step'").Scan(&refCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM dag_plans WHERE job=?", jobID).Scan(&planMarkerCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 1 || replacementCount != 0 || refCount != 1 || planMarkerCount != 0 {
		t.Fatalf("failed replan did not roll back atomically: old=%d replacement=%d refs=%d plan_markers=%d", oldCount, replacementCount, refCount, planMarkerCount)
	}
}

func TestSavePlanRoundTripsStructuredDependencyIDs(t *testing.T) {
	store := openArtifactTestStore(t)
	const jobID = "job-structured-dependencies"
	if err := store.JobStart(jobID, "structured dependencies", "workspace-structured-dependencies", "/workspace/structured-dependencies"); err != nil {
		t.Fatal(err)
	}
	plan := []dag.PlanStep{
		{ID: "dep,a", Agent: "agent"},
		{ID: "consumer", Agent: "agent", DependsOn: []string{"dep,a", "dep-b"}},
	}
	if err := store.SavePlan(jobID, plan); err != nil {
		t.Fatalf("save plan with opaque dependency IDs: %v", err)
	}
	if err := store.SaveStepAtGeneration(jobID, "consumer", "agent", "", string(dag.Pending), "", "", []string{"dep,a", "dep-b"}, 0); err != nil {
		t.Fatalf("generation-guarded Step update: %v", err)
	}
	steps, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load persisted plan: %v", err)
	}
	got := steps["consumer"].DependsOn
	if len(got) != 2 || got[0] != "dep,a" || got[1] != "dep-b" {
		t.Fatalf("structured dependency IDs changed during round trip: %#v", got)
	}
	var format string
	if err := store.DB.QueryRow("SELECT depends_on_format FROM steps WHERE job=? AND id='consumer'", jobID).Scan(&format); err != nil {
		t.Fatal(err)
	}
	if format != stepDependencyFormatJSONArray {
		t.Fatalf("new DAG plan dependency format = %q, want %q", format, stepDependencyFormatJSONArray)
	}
}

func TestLoadStepsKeepsLegacyCSVDependencyCompatibility(t *testing.T) {
	store := openArtifactTestStore(t)
	const jobID = "job-legacy-csv-dependencies"
	if err := store.JobStart(jobID, "legacy dependency compatibility", "workspace-legacy-dependencies", "/workspace/legacy-dependencies"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO steps(
		job,id,agent,input,status,depends_on,depends_on_format,updated_at
	) VALUES(?,?,?,?,?,?,?,?)`,
		jobID, "consumer", "agent", "", string(dag.Pending), "dep-a,dep-b", stepDependencyFormatLegacyCSV, 1); err != nil {
		t.Fatalf("insert legacy dependency row: %v", err)
	}
	steps, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load legacy dependency row: %v", err)
	}
	got := steps["consumer"].DependsOn
	if len(got) != 2 || got[0] != "dep-a" || got[1] != "dep-b" {
		t.Fatalf("legacy CSV dependencies changed during read: %#v", got)
	}
}

func TestSavePlanRetainsArtifactLogicalSlotAcrossGenerationChange(t *testing.T) {
	store := openArtifactTestStore(t)
	ctx := context.Background()
	const jobID = "job-artifact-stable-slot"
	const workspaceID = "workspace-artifact-stable-slot"
	if err := store.JobStart(jobID, "artifact stable slot", workspaceID, "/workspace/artifact-stable-slot"); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePlan(jobID, []dag.PlanStep{{ID: "stable-slot", Agent: "agent", Input: "v1"}}); err != nil {
		t.Fatalf("save initial plan: %v", err)
	}
	if _, err := store.CaptureArtifact(ctx, ArtifactCapture{
		WorkspaceID: workspaceID, RefID: "artifact-stable-slot", JobID: jobID,
		StepID: "stable-slot", SourcePath: "src/main.go", FileName: "main.go",
		Reader: strings.NewReader("captured from generation zero"), MaxBytes: 1024,
	}); err != nil {
		t.Fatalf("capture logical-slot artifact: %v", err)
	}
	if err := store.SavePlan(jobID, []dag.PlanStep{{ID: "stable-slot", Agent: "agent", Input: "v2"}}); err != nil {
		t.Fatalf("replan changed logical slot in place: %v", err)
	}
	steps, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load replanned steps: %v", err)
	}
	step := steps["stable-slot"]
	if step.Input != "v2" || step.Generation != 1 {
		t.Fatalf("replanned logical slot = input %q generation %d, want v2/1", step.Input, step.Generation)
	}
	var refs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=? AND id=? AND job_id=? AND step_id=?",
		workspaceID, "artifact-stable-slot", jobID, "stable-slot").Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if refs != 1 {
		t.Fatalf("logical-slot artifact provenance was lost across generation change: refs=%d", refs)
	}
}

func TestResetStepsWithDefinitionsUsesStructuredDependencyEncoding(t *testing.T) {
	store := openArtifactTestStore(t)
	const jobID = "job-reset-structured-dependencies"
	if err := store.JobStart(jobID, "reset structured dependencies", "workspace-reset-structured", "/workspace/reset-structured"); err != nil {
		t.Fatal(err)
	}
	plan := []dag.PlanStep{
		{ID: "dep,a", Agent: "agent"},
		{ID: "consumer", Agent: "agent", DependsOn: []string{"dep,a", "dep-b"}},
	}
	if err := store.SavePlan(jobID, plan); err != nil {
		t.Fatalf("save structured plan: %v", err)
	}
	generations, err := store.ResetStepsWithDefinitions(jobID, plan)
	if err != nil {
		t.Fatalf("reset against structured definitions: %v", err)
	}
	if generations["consumer"] != 1 {
		t.Fatalf("consumer reset generation = %d, want 1", generations["consumer"])
	}
	steps, err := store.LoadSteps(jobID)
	if err != nil {
		t.Fatalf("load reset steps: %v", err)
	}
	got := steps["consumer"].DependsOn
	if len(got) != 2 || got[0] != "dep,a" || got[1] != "dep-b" {
		t.Fatalf("structured dependencies changed after definition-checked reset: %#v", got)
	}
}
