package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/llm/budget"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/dag"
)

// fakeJobStore is a minimal in-memory JobStore used to exercise App.Resume's Store-reading
// path without a real sqlite database (docs/TEAM_PROFILE.md 第2.1节: this is exactly the kind
// of test the Store interface extraction is meant to enable).
type fakeJobStore struct {
	tasks          map[string]string
	workspaceIDs   map[string]string
	workspacePaths map[string]string
	statuses       map[string]string
	executionModes map[string]string
	loadStepsCalls int
	steps          map[string]map[string]dag.StepRow
	planCounts     map[string]int
	ended          []string // records "<id>:<status>" for JobEnd calls, for assertions
}

func newFakeJobStore() *fakeJobStore {
	return &fakeJobStore{tasks: map[string]string{}, workspaceIDs: map[string]string{}, workspacePaths: map[string]string{}, statuses: map[string]string{}, executionModes: map[string]string{}, steps: map[string]map[string]dag.StepRow{}, planCounts: map[string]int{}}
}

func (f *fakeJobStore) JobStart(id, task, workspaceID, workspacePath string) error {
	f.tasks[id] = task
	f.workspaceIDs[id] = workspaceID
	f.workspacePaths[id] = workspacePath
	f.statuses[id] = "running"
	return nil
}

func (f *fakeJobStore) JobEnd(id, status string, spent float64, result any, errMsg string) error {
	f.ended = append(f.ended, id+":"+status)
	return nil
}

func (f *fakeJobStore) JobTask(id string) (string, error) {
	task, ok := f.tasks[id]
	if !ok {
		return "", errNotFound{id}
	}
	return task, nil
}

func (f *fakeJobStore) JobExecutionMode(id string) (string, error) {
	mode := f.executionModes[id]
	if mode == "" {
		mode = "live"
	}
	return mode, nil
}

func (f *fakeJobStore) JobStatus(id string) (string, error) {
	if _, ok := f.tasks[id]; !ok {
		return "", errNotFound{id}
	}
	if status := f.statuses[id]; status != "" {
		return status, nil
	}
	return "failed", nil
}

func (f *fakeJobStore) JobWorkspace(id string) (string, string, error) {
	return f.workspaceIDs[id], f.workspacePaths[id], nil
}

func (f *fakeJobStore) LoadSteps(job string) (map[string]dag.StepRow, error) {
	f.loadStepsCalls++
	return f.steps[job], nil
}

func (f *fakeJobStore) ValidatePlan(job string, actualSteps int) error {
	expected, marked := f.planCounts[job]
	if marked && expected != actualSteps {
		return fmt.Errorf("incomplete DAG plan: expected %d steps, found %d", expected, actualSteps)
	}
	return nil
}

// SaveStep added alongside the real go build fix (JobStore now requires it to
// satisfy dag.StepSaver at the buildExecutor assignment site) — this fake needs
// it too or App{Store: newFakeJobStore()} stops compiling. Minimal implementation:
// just record the write, no test in this file currently asserts on it. dag.StepRow
// has no ID field (the id is the map key, not a struct field) — checked before writing this.
func (f *fakeJobStore) SaveStep(job, id, agent, input, status, output, errMsg string, dependsOn []string) error {
	if f.steps[job] == nil {
		f.steps[job] = map[string]dag.StepRow{}
	}
	generation := f.steps[job][id].Generation
	f.steps[job][id] = dag.StepRow{Agent: agent, Input: input, Status: status, Output: output, Error: errMsg, DependsOn: dependsOn, Generation: generation}
	return nil
}

func (f *fakeJobStore) SaveStepAtGeneration(job, id, agent, input, status, output, errMsg string, dependsOn []string, generation int64) error {
	if f.steps[job] == nil {
		f.steps[job] = map[string]dag.StepRow{}
	}
	row, exists := f.steps[job][id]
	if exists && row.Generation != generation {
		return fmt.Errorf("stale Step generation: current=%d expected=%d", row.Generation, generation)
	}
	f.steps[job][id] = dag.StepRow{Agent: agent, Input: input, Status: status, Output: output, Error: errMsg, DependsOn: dependsOn, Generation: generation}
	return nil
}

type errNotFound struct{ id string }

func (e errNotFound) Error() string { return "job not found: " + e.id }

// Compile-time check: *fakeJobStore must satisfy JobStore (and therefore so does
// *sqlite.Store, whose method set this interface was extracted from unchanged).
var _ JobStore = (*fakeJobStore)(nil)

func TestResumeUnknownJobReturnsErrorWithoutPanicking(t *testing.T) {
	app := &App{Store: newFakeJobStore()}
	_, err := app.Resume(context.Background(), "job-does-not-exist")
	if err == nil {
		t.Fatal("expected an error for a job that was never started")
	}
}

func TestResumeValidatesDAGMarkerBeforeEmptyStepFallback(t *testing.T) {
	store := &recoveryTrackingStore{fakeJobStore: newFakeJobStore()}
	store.tasks["damaged-dag"] = "resume planned work"
	store.statuses["damaged-dag"] = "failed"
	// The durable marker says this Job had a two-step DAG, but all Step rows
	// are missing. Resume must reject the damaged plan rather than treating it
	// as a legacy single-Agent Job.
	store.planCounts["damaged-dag"] = 2
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "damaged-dag")
	if err == nil || !strings.Contains(err.Error(), "DAG 计划完整性校验失败") {
		t.Fatalf("expected damaged DAG plan to be rejected before single-Agent fallback, got %v", err)
	}
	if len(store.ended) != 0 {
		t.Fatalf("plan corruption must not be finalized as a new execution: %v", store.ended)
	}
}

func TestResumeFailsClosedWhenStoreCannotRecoverJob(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["unrecoverable-job"] = "resume task"
	store.statuses["unrecoverable-job"] = "claimed"
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "unrecoverable-job")
	if err == nil || !strings.Contains(err.Error(), "cannot recover Job lifecycle") {
		t.Fatalf("expected Resume to reject a Store without recovery support, got %v", err)
	}
	if len(store.ended) != 0 {
		t.Fatalf("Resume without durable recovery support must not change Job lifecycle: %v", store.ended)
	}
}

func TestResumeJobWithNoSavedStepsIsRejected(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["job1"] = "do something"
	// steps intentionally left empty for job1: not a DAG task.
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "job1")
	if err == nil {
		t.Fatal("expected Resume to reject a job with zero saved steps")
	}
}

func TestResumeAcquiresAndReleasesLockEvenOnEarlyStoreError(t *testing.T) {
	// Regression guard for the JobLock integration: even when Resume fails for a
	// Store-level reason (unknown job), the lock acquired at the top must still be
	// released -- it must not leak just because the rest of Resume returned early.
	lock := &countingLock{allow: true}
	app := &App{Store: newFakeJobStore(), JobLock: lock}

	_, err := app.Resume(context.Background(), "job-does-not-exist")
	if err == nil {
		t.Fatal("expected an error for an unknown job")
	}
	if lock.acquireCalls != 1 || lock.releaseCalls != 1 {
		t.Errorf("expected exactly one Acquire and one Release even on early failure, got acquire=%d release=%d",
			lock.acquireCalls, lock.releaseCalls)
	}
}

type countingLock struct {
	allow        bool
	acquireCalls int
	releaseCalls int
	onAcquire    func()
}

func (l *countingLock) Acquire(_ context.Context, _, _ string) (bool, error) {
	l.acquireCalls++
	if l.onAcquire != nil {
		l.onAcquire()
	}
	return l.allow, nil
}
func (l *countingLock) Release(_ context.Context, _, _ string) error {
	l.releaseCalls++
	return nil
}
func (l *countingLock) Renew(_ context.Context, _, _ string, _ time.Duration) error {
	return nil
}

type recoveryTrackingStore struct {
	*fakeJobStore
	recovered    []string
	workspaceErr error
}

func (s *recoveryTrackingStore) JobWorkspace(id string) (string, string, error) {
	if s.workspaceErr != nil {
		return "", "", s.workspaceErr
	}
	return s.fakeJobStore.JobWorkspace(id)
}

func (s *recoveryTrackingStore) RecoverJob(id string) (int64, error) {
	s.recovered = append(s.recovered, id)
	return 1, nil
}

func TestResumeRejectsForeignWorkspaceBeforeRecovery(t *testing.T) {
	store := &recoveryTrackingStore{fakeJobStore: newFakeJobStore()}
	store.tasks["foreign-job"] = "resume foreign task"
	store.workspaceIDs["foreign-job"] = "workspace-a"
	store.workspacePaths["foreign-job"] = "/work/a"
	app := &App{Store: store, WorkspaceID: "workspace-b", WorkspacePath: "/work/b"}

	_, err := app.Resume(context.Background(), "foreign-job")
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("expected workspace mismatch, got %v", err)
	}
	if len(store.recovered) != 0 {
		t.Fatalf("foreign Job was recovered before authorization: %v", store.recovered)
	}
}

func TestUnscopedResumeRejectsWorkspaceJobBeforeRecovery(t *testing.T) {
	store := &recoveryTrackingStore{fakeJobStore: newFakeJobStore()}
	store.tasks["workspace-job"] = "resume scoped task"
	store.workspaceIDs["workspace-job"] = "workspace-a"
	store.workspacePaths["workspace-job"] = "/work/a"
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "workspace-job")
	if err == nil || !strings.Contains(err.Error(), "未绑定 workspace") {
		t.Fatalf("expected unscoped App to reject workspace Job, got %v", err)
	}
	if len(store.recovered) != 0 {
		t.Fatalf("unscoped App recovered a workspace Job: %v", store.recovered)
	}
}

func TestResumeDoesNotRecoverWhenWorkspaceLookupFails(t *testing.T) {
	store := &recoveryTrackingStore{
		fakeJobStore: newFakeJobStore(),
		workspaceErr: errors.New("workspace metadata unavailable"),
	}
	store.tasks["job"] = "resume task"
	app := &App{Store: store, WorkspaceID: "workspace-a"}

	_, err := app.Resume(context.Background(), "job")
	if err == nil || !strings.Contains(err.Error(), "workspace 信息失败") {
		t.Fatalf("expected Workspace lookup failure, got %v", err)
	}
	if len(store.recovered) != 0 {
		t.Fatalf("Job recovery ran without verified Workspace metadata: %v", store.recovered)
	}
}

func TestResumeAuthorizesWorkspaceBeforeCallingRecovery(t *testing.T) {
	store := &recoveryTrackingStore{fakeJobStore: newFakeJobStore()}
	store.tasks["matching-job"] = "resume matching task"
	store.workspaceIDs["matching-job"] = "workspace-a"
	store.workspacePaths["matching-job"] = "/work/a"
	app := &App{Store: store, WorkspaceID: "workspace-a", WorkspacePath: "/work/a"}

	_, err := app.Resume(context.Background(), "matching-job")
	if err == nil {
		t.Fatal("expected resume to stop after recovery because no session registry is configured")
	}
	if len(store.recovered) != 1 || store.recovered[0] != "matching-job" {
		t.Fatalf("authorized Job was not recovered exactly once: %v", store.recovered)
	}
}

func TestUnscopedResumeAllowsLegacyJob(t *testing.T) {
	store := &recoveryTrackingStore{fakeJobStore: newFakeJobStore()}
	store.tasks["legacy-job"] = "resume legacy task"
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "legacy-job")
	if err == nil {
		t.Fatal("expected resume to stop after recovery because no session registry is configured")
	}
	if len(store.recovered) != 1 || store.recovered[0] != "legacy-job" {
		t.Fatalf("legacy Job should be recoverable by unscoped App: %v", store.recovered)
	}
}

func TestResumeRejectsWorkspaceMismatch(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["job-workspace"] = "continue task"
	store.workspaceIDs["job-workspace"] = "workspace-old"
	store.workspacePaths["job-workspace"] = "/work/old"
	app := &App{Store: store, WorkspaceID: "workspace-new", WorkspacePath: "/work/new"}

	_, err := app.Resume(context.Background(), "job-workspace")
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("expected workspace mismatch to be rejected, got %v", err)
	}
}

func TestResumeRejectsLegacyJobWithoutWorkspaceIdentity(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["job-legacy"] = "continue legacy task"
	store.steps["job-legacy"] = map[string]dag.StepRow{
		"inspect": {Status: string(dag.Done), Output: "old output"},
	}
	app := &App{Store: store, WorkspaceID: "workspace-current", WorkspacePath: "/work/current"}

	_, err := app.Resume(context.Background(), "job-legacy")
	if err == nil || !strings.Contains(err.Error(), "workspace 身份记录") {
		t.Fatalf("expected unbound legacy job to be rejected, got %v", err)
	}
}

func TestResumeRejectsQueuedJobBeforeRecovery(t *testing.T) {
	store := &recoveryTrackingStore{fakeJobStore: newFakeJobStore()}
	store.tasks["queued-job"] = "queued task"
	store.statuses["queued-job"] = "queued"
	app := &App{Store: store}
	_, err := app.Resume(context.Background(), "queued-job")
	if err == nil || !strings.Contains(err.Error(), "still queued") {
		t.Fatalf("expected queued Job to remain under queue control, got %v", err)
	}
	if len(store.recovered) != 0 {
		t.Fatalf("queued Job was recovered: %v", store.recovered)
	}
}

func TestFinishResumedSingleAgentDoesNotCompleteAfterCancellation(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["cancelled-resume"] = "resume task"
	store.statuses["cancelled-resume"] = "failed"
	app := &App{
		Store: store, Sess: session.NewRegistry(),
		Router: &router.Router{Budget: budget.New("test", 0, nil)},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := app.finishResumedSingleAgent(ctx, "cancelled-resume", "must not be committed")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("finishResumedSingleAgent() error = %v, want context.Canceled", err)
	}
	if len(store.ended) != 1 || store.ended[0] != "cancelled-resume:cancelled" {
		t.Fatalf("cancelled resume terminal writes = %v, want one cancelled transition", store.ended)
	}
}


func TestResumeRejectsArchiveBeforeLoadingSteps(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["archived"] = "historical task"
	store.executionModes["archived"] = "archive"
	store.steps["archived"] = map[string]dag.StepRow{
		"step": {Agent: "coder", Status: string(dag.Running)},
	}
	app := &App{Store: store}
	if _, err := app.Resume(context.Background(), "archived"); err == nil || !strings.Contains(err.Error(), "只读历史归档") {
		t.Fatalf("expected archived job to be rejected, got %v", err)
	}
	if len(store.ended) != 0 || store.loadStepsCalls != 0 {
		t.Fatalf("archive rejection mutated or loaded history: ended=%v loadSteps=%d", store.ended, store.loadStepsCalls)
	}
}

func TestResumeFailsClosedOnUnknownExecutionMode(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["unknown-mode"] = "historical task"
	store.executionModes["unknown-mode"] = "unexpected"
	app := &App{Store: store}
	if _, err := app.Resume(context.Background(), "unknown-mode"); err == nil || !strings.Contains(err.Error(), "不受支持") {
		t.Fatalf("expected unknown execution mode to be rejected, got %v", err)
	}
	if store.loadStepsCalls != 0 {
		t.Fatalf("unknown mode must be rejected before loading steps; calls=%d", store.loadStepsCalls)
	}
}


func TestResumeReadsExecutionModeAfterAcquiringJobLock(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["transitioning"] = "historical task"
	lock := &countingLock{
		allow: true,
		onAcquire: func() {
			store.executionModes["transitioning"] = "archive"
		},
	}
	app := &App{Store: store, JobLock: lock}
	if _, err := app.Resume(context.Background(), "transitioning"); err == nil || !strings.Contains(err.Error(), "只读历史归档") {
		t.Fatalf("expected archive transition under lock to be rejected, got %v", err)
	}
	if lock.acquireCalls != 1 || lock.releaseCalls != 1 {
		t.Fatalf("lock acquire/release = %d/%d, want 1/1", lock.acquireCalls, lock.releaseCalls)
	}
	if store.loadStepsCalls != 0 {
		t.Fatalf("resume loaded steps before observing archive mode: %d", store.loadStepsCalls)
	}
}
