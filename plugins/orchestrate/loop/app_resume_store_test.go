package loop

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/dag"
)

// fakeJobStore is a minimal in-memory JobStore used to exercise App.Resume's Store-reading
// path without a real sqlite database (docs/TEAM_PROFILE.md 第2.1节: this is exactly the kind
// of test the Store interface extraction is meant to enable).
type fakeJobStore struct {
	tasks          map[string]string
	workspaceIDs   map[string]string
	workspacePaths map[string]string
	executionModes map[string]string
	steps          map[string]map[string]dag.StepRow
	loadStepsCalls int
	ended          []string // records "<id>:<status>" for JobEnd calls, for assertions
}

func newFakeJobStore() *fakeJobStore {
	return &fakeJobStore{tasks: map[string]string{}, workspaceIDs: map[string]string{}, workspacePaths: map[string]string{}, executionModes: map[string]string{}, steps: map[string]map[string]dag.StepRow{}}
}

func (f *fakeJobStore) JobStart(id, task, workspaceID, workspacePath string) error {
	f.tasks[id] = task
	f.workspaceIDs[id] = workspaceID
	f.workspacePaths[id] = workspacePath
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

func (f *fakeJobStore) JobWorkspace(id string) (string, string, error) {
	return f.workspaceIDs[id], f.workspacePaths[id], nil
}

func (f *fakeJobStore) LoadSteps(job string) (map[string]dag.StepRow, error) {
	f.loadStepsCalls++
	return f.steps[job], nil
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
	f.steps[job][id] = dag.StepRow{Agent: agent, Input: input, Status: status, Output: output, Error: errMsg, DependsOn: dependsOn}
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


func TestResumeReadsExecutionModeAfterAcquiringLock(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["job-race"] = "historical task"
	store.executionModes["job-race"] = "live"
	lock := &countingLock{
		allow: true,
		onAcquire: func() {
			// Simulate an archive transition serialized by the same job lock.
			store.executionModes["job-race"] = "archive"
		},
	}
	app := &App{Store: store, JobLock: lock}

	_, err := app.Resume(context.Background(), "job-race")
	if err == nil || !strings.Contains(err.Error(), "只读历史归档") {
		t.Fatalf("Resume must observe the mode after acquiring the lock, got %v", err)
	}
	if lock.acquireCalls != 1 || lock.releaseCalls != 1 {
		t.Fatalf("expected lock acquire/release around mode check, got acquire=%d release=%d",
			lock.acquireCalls, lock.releaseCalls)
	}
	if store.loadStepsCalls != 0 {
		t.Fatalf("archive transition must be observed before loading steps, calls=%d", store.loadStepsCalls)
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


func TestResumeRejectsArchiveBeforeLoadingSteps(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["archived"] = "historical task"
	store.executionModes["archived"] = "archive"
	store.steps["archived"] = map[string]dag.StepRow{
		"step": {Agent: "coder", Status: string(dag.Running)},
	}
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "archived")
	if err == nil || !strings.Contains(err.Error(), "只读历史归档") {
		t.Fatalf("expected archived job to be rejected, got %v", err)
	}
	if len(store.ended) != 0 {
		t.Fatalf("archive rejection must not mutate job status: %v", store.ended)
	}
	if store.loadStepsCalls != 0 {
		t.Fatalf("archive rejection must happen before loading steps; calls=%d", store.loadStepsCalls)
	}
}


func TestResumeFailsClosedOnUnknownExecutionMode(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["unknown-mode"] = "historical task"
	store.executionModes["unknown-mode"] = "unexpected"
	app := &App{Store: store}

	_, err := app.Resume(context.Background(), "unknown-mode")
	if err == nil || !strings.Contains(err.Error(), "不受支持") {
		t.Fatalf("expected unknown execution mode to be rejected, got %v", err)
	}
	if store.loadStepsCalls != 0 {
		t.Fatalf("unknown execution mode must be rejected before loading steps; calls=%d", store.loadStepsCalls)
	}
}

type resumeOrderingLock struct {
	onAcquire func()
	released  bool
}

func (l *resumeOrderingLock) Acquire(_ context.Context, _, _ string) (bool, error) {
	if l.onAcquire != nil {
		l.onAcquire()
	}
	return true, nil
}

func (l *resumeOrderingLock) Release(_ context.Context, _, _ string) error {
	l.released = true
	return nil
}

func (l *resumeOrderingLock) Renew(_ context.Context, _, _ string, _ time.Duration) error {
	return nil
}

func TestResumeReadsExecutionModeAfterAcquiringJobLock(t *testing.T) {
	store := newFakeJobStore()
	store.tasks["transitioning"] = "historical task"
	store.steps["transitioning"] = map[string]dag.StepRow{
		"step": {Agent: "coder", Status: string(dag.Pending)},
	}
	lock := &resumeOrderingLock{
		onAcquire: func() {
			// Simulate an importer/admin transition serialized by the same job lock.
			store.executionModes["transitioning"] = "archive"
		},
	}
	app := &App{Store: store, JobLock: lock}

	_, err := app.Resume(context.Background(), "transitioning")
	if err == nil || !strings.Contains(err.Error(), "只读历史归档") {
		t.Fatalf("expected archive transition under lock to be rejected, got %v", err)
	}
	if store.loadStepsCalls != 0 {
		t.Fatalf("resume must inspect execution mode before loading steps; calls=%d", store.loadStepsCalls)
	}
	if !lock.released {
		t.Fatal("resume must release the job lock after rejecting an archive")
	}
}
