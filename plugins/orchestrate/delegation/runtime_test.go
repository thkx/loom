package delegation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/coord"
)

type memoryRuntimeStore struct {
	mu      sync.Mutex
	records map[string]Execution
	plans   map[string]Plan
}

func newMemoryRuntimeStore() *memoryRuntimeStore {
	return &memoryRuntimeStore{records: map[string]Execution{}, plans: map[string]Plan{}}
}

func invocationKey(parent, call string) string {
	return parent + "/" + call
}

func taskKey(parent, call, task string) string {
	return invocationKey(parent, call) + "/" + task
}

func (s *memoryRuntimeStore) CreateDelegationPlan(parent, call string, plan Plan, ids map[string]string) ([]Execution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := invocationKey(parent, call)
	if _, ok := s.plans[key]; !ok {
		s.plans[key] = plan
		for _, task := range plan.Tasks {
			s.records[taskKey(parent, call, task.ID)] = Execution{
				ParentJobID: parent,
				ToolCallID:  call,
				Task:        task,
				ChildJobID:  ids[task.ID],
				Status:      ExecutionPlanned,
			}
		}
	}
	return s.listLocked(parent, call), nil
}

func (s *memoryRuntimeStore) ListDelegationExecutions(parent, call string) ([]Execution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked(parent, call), nil
}

func (s *memoryRuntimeStore) listLocked(parent, call string) []Execution {
	var out []Execution
	for _, task := range s.plans[invocationKey(parent, call)].Tasks {
		out = append(out, s.records[taskKey(parent, call, task.ID)])
	}
	return out
}

func (s *memoryRuntimeStore) EnsureDelegatedJob(parent, call, task string) (string, string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[taskKey(parent, call, task)]
	if record.ChildJobID == "" {
		return "", "", false, fmt.Errorf("missing child")
	}
	return record.ChildJobID, "running", false, nil
}

func (s *memoryRuntimeStore) UpdateDelegationExecution(parent, call, task string, status ExecutionStatus, report *Report) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := taskKey(parent, call, task)
	record := s.records[key]
	record.Status, record.Report = status, report
	s.records[key] = record
	return nil
}

type fakeChildren struct {
	mu                sync.Mutex
	runs              map[string]int
	active, maxActive int
}

func (f *fakeChildren) RecoverChild(context.Context, Execution) (Report, bool, error) {
	return Report{}, false, nil
}

func (f *fakeChildren) RunChild(ctx context.Context, execution Execution, deps map[string]Report) (Report, error) {
	f.mu.Lock()
	f.runs[execution.Task.ID]++
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	for _, dep := range execution.Task.DependsOn {
		if deps[dep].Status != ReportCompleted {
			return Report{}, fmt.Errorf("dependency %s missing", dep)
		}
	}
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCompleted, Summary: "ok",
	}, nil
}

func TestRuntimeRejectsInconsistentPersistedExecutionState(t *testing.T) {
	cases := []struct {
		name   string
		status ExecutionStatus
		report *Report
	}{
		{name: "terminal without report", status: ExecutionCompleted},
		{name: "running with terminal report", status: ExecutionRunning, report: &Report{
			Version: ContractVersion, TaskID: "task", Agent: "worker",
			Status: ReportCompleted, Summary: "must not be accepted",
		}},
		{name: "terminal status conflicts with report", status: ExecutionFailed, report: &Report{
			Version: ContractVersion, TaskID: "task", Agent: "worker",
			Status: ReportCompleted, Summary: "must not be accepted",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newMemoryRuntimeStore()
			plan := Plan{Version: ContractVersion, Tasks: []Task{
				{ID: "task", Agent: "worker", Objective: "execute safely"},
			}}
			if _, err := store.CreateDelegationPlan("parent", "call", plan, map[string]string{"task": "child"}); err != nil {
				t.Fatal(err)
			}
			store.mu.Lock()
			record := store.records[taskKey("parent", "call", "task")]
			record.Status, record.Report = tc.status, tc.report
			store.records[taskKey("parent", "call", "task")] = record
			store.mu.Unlock()

			children := &fakeChildren{runs: map[string]int{}}
			runtime := Runtime{
				Store: store, Children: children,
				Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
				ValidateAgent: func(string) error { return nil },
				NewJobID:      func() string { return "replacement-must-not-be-used" },
			}
			if _, err := runtime.Execute(context.Background(), "parent", "call", plan); err == nil {
				t.Fatal("Execute accepted inconsistent persisted state")
			}
			if len(children.runs) != 0 {
				t.Fatalf("inconsistent persisted state launched child work: %#v", children.runs)
			}
		})
	}
}

func TestRuntimeSchedulesDynamicPlanWithinConcurrencyBudget(t *testing.T) {
	store := newMemoryRuntimeStore()
	children := &fakeChildren{runs: map[string]int{}}
	next := 0
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 8, MaxConcurrent: 2},
		ValidateAgent: func(name string) error { return nil },
		NewJobID: func() string {
			next++
			return fmt.Sprintf("child-%d", next)
		},
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "a", Agent: "researcher", Objective: "research"},
		{ID: "b", Agent: "coder", Objective: "implement"},
		{ID: "c", Agent: "reviewer", Objective: "review", DependsOn: []string{"a", "b"}},
		{ID: "d", Agent: "writer", Objective: "summarize", DependsOn: []string{"c"}},
	}}
	reports, err := runtime.Execute(context.Background(), "parent", "call-1", plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 4 {
		t.Fatalf("got %d reports", len(reports))
	}
	if children.maxActive > 2 {
		t.Fatalf("concurrency budget exceeded: %d", children.maxActive)
	}
	for _, report := range reports {
		if report.Status != ReportCompleted {
			t.Fatalf("task %s status %s", report.TaskID, report.Status)
		}
	}
}

func TestRuntimeRejectsUnknownAgentBeforePersistenceOrLaunch(t *testing.T) {
	store := newMemoryRuntimeStore()
	children := &fakeChildren{runs: map[string]int{}}
	runtime := Runtime{
		Store: store, Children: children,
		Policy: RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(name string) error {
			if name != "registered-worker" {
				return fmt.Errorf("no registered Agent definition")
			}
			return nil
		},
		NewJobID: func() string { return "must-not-be-created" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "task", Agent: "unregistered-worker", Objective: "must fail closed"},
	}}
	if _, err := runtime.Execute(context.Background(), "parent", "call", plan); err == nil {
		t.Fatal("delegation accepted an unregistered Agent")
	}
	if len(store.plans) != 0 {
		t.Fatal("unknown Agent plan was persisted")
	}
	if len(children.runs) != 0 {
		t.Fatal("unknown Agent launched child work")
	}
}

func TestRuntimeRejectsOverBudgetBeforePersistenceOrLaunch(t *testing.T) {
	store := newMemoryRuntimeStore()
	children := &fakeChildren{runs: map[string]int{}}
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(name string) error { return nil },
		NewJobID:      func() string { return "child" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "a", Agent: "a", Objective: "one"},
		{ID: "b", Agent: "b", Objective: "two"},
	}}
	if _, err := runtime.Execute(context.Background(), "parent", "call", plan); err == nil {
		t.Fatal("expected task budget rejection")
	}
	if len(store.plans) != 0 {
		t.Fatal("over-budget plan was persisted")
	}
	if len(children.runs) != 0 {
		t.Fatal("over-budget plan launched a child")
	}
}

func TestRuntimeBlocksDependentsAfterFailure(t *testing.T) {
	store := newMemoryRuntimeStore()
	children := &fakeChildren{runs: map[string]int{}}
	runtime := Runtime{
		Store: store, Children: failingChildren{fakeChildren: children},
		Policy:        RuntimePolicy{MaxTasks: 4, MaxConcurrent: 2},
		ValidateAgent: func(name string) error { return nil },
		NewJobID:      func() string { return "child" },
	}
	// Put dependents before their prerequisites to prove propagation is independent
	// of the model-authored task order.
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "c", Agent: "worker", Objective: "transitive dependent", DependsOn: []string{"b"}},
		{ID: "b", Agent: "worker", Objective: "depends", DependsOn: []string{"a"}},
		{ID: "a", Agent: "worker", Objective: "fail"},
	}}
	reports, err := runtime.Execute(context.Background(), "parent", "call", plan)
	if err != nil {
		t.Fatal(err)
	}
	if reports[0].Status != ReportBlocked || reports[1].Status != ReportBlocked || reports[2].Status != ReportFailed {
		t.Fatalf("unexpected reports: %#v", reports)
	}
	if children.runs["b"] != 0 || children.runs["c"] != 0 {
		t.Fatal("dependent task ran despite a failed transitive prerequisite")
	}
}

type failingChildren struct {
	*fakeChildren
}

func (f failingChildren) RunChild(ctx context.Context, execution Execution, deps map[string]Report) (Report, error) {
	if execution.Task.ID == "a" {
		return Report{
			Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
			Status: ReportFailed, Summary: "simulated child failure",
		}, nil
	}
	return f.fakeChildren.RunChild(ctx, execution, deps)
}

func TestRuntimeReusesPersistedTerminalReportWithoutRerunningChild(t *testing.T) {
	store := newMemoryRuntimeStore()
	children := &fakeChildren{runs: map[string]int{}}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "a", Agent: "worker", Objective: "already completed"},
	}}
	if _, err := store.CreateDelegationPlan("parent", "call", plan, map[string]string{"a": "child-a"}); err != nil {
		t.Fatalf("persist initial plan: %v", err)
	}
	report := &Report{
		Version: ContractVersion, TaskID: "a", Agent: "worker",
		Status: ReportCompleted, Summary: "durable result",
	}
	if err := store.UpdateDelegationExecution("parent", "call", "a", ExecutionCompleted, report); err != nil {
		t.Fatalf("persist terminal report: %v", err)
	}
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 4, MaxConcurrent: 2},
		ValidateAgent: func(name string) error { return nil },
		NewJobID:      func() string { return "unused-child-id" },
	}
	reports, err := runtime.Execute(context.Background(), "parent", "call", plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports[0].Summary != "durable result" {
		t.Fatalf("reports = %#v, want persisted terminal report", reports)
	}
	if children.runs["a"] != 0 {
		t.Fatal("terminal child was rerun despite an immutable persisted report")
	}
}

func TestTaskValidateIdentityChecksCompleteTaskDefinition(t *testing.T) {
	plan := Plan{Version: ContractVersion, Tasks: []Task{{
		ID: "review", Agent: "reviewer", Objective: "review implementation",
		AcceptanceCriteria: []string{"check tests"}, ContextRefs: []string{"artifact:diff"},
		DependsOn: []string{"implement"},
	}}}
	changed := plan.Tasks[0]
	changed.DependsOn = nil
	if err := changed.ValidateIdentity(plan); err == nil {
		t.Fatal("changed dependency graph must not match the persisted task identity")
	}
}

type partialWaveChildren struct {
	mu        sync.Mutex
	runs      map[string]int
	failedB   bool
	active    int
	maxActive int
	started   chan struct{}
	release   chan struct{}
}

func (f *partialWaveChildren) RecoverChild(context.Context, Execution) (Report, bool, error) {
	return Report{}, false, nil
}

func (f *partialWaveChildren) RunChild(_ context.Context, execution Execution, _ map[string]Report) (Report, error) {
	f.mu.Lock()
	f.runs[execution.Task.ID]++
	fail := execution.Task.ID == "b" && !f.failedB
	if fail {
		f.failedB = true
	}
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	if f.started != nil {
		f.started <- struct{}{}
		<-f.release
	}
	if fail {
		return Report{}, fmt.Errorf("temporary child infrastructure failure")
	}
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCompleted, Summary: "completed " + execution.Task.ID,
	}, nil
}

func TestRuntimeResumesPartiallyCompletedParallelWave(t *testing.T) {
	store := newMemoryRuntimeStore()
	children := &partialWaveChildren{
		runs: map[string]int{}, started: make(chan struct{}, 2), release: make(chan struct{}),
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "a", Agent: "worker", Objective: "parallel task A"},
		{ID: "b", Agent: "worker", Objective: "parallel task B"},
	}}
	nextJobID := 0
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 4, MaxConcurrent: 2},
		ValidateAgent: func(string) error { return nil },
		NewJobID: func() string {
			nextJobID++
			return fmt.Sprintf("stable-child-%d", nextJobID)
		},
	}

	firstRun := make(chan error, 1)
	go func() {
		_, err := runtime.Execute(context.Background(), "parent", "parallel-call", plan)
		firstRun <- err
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-children.started:
		case <-time.After(3 * time.Second):
			close(children.release)
			<-firstRun
			t.Fatal("scheduler did not start both independent children concurrently")
		}
	}
	close(children.release)
	if err := <-firstRun; err == nil {
		t.Fatal("expected one child infrastructure failure")
	}
	children.mu.Lock()
	maxActive := children.maxActive
	children.mu.Unlock()
	if maxActive != 2 {
		t.Fatalf("maximum concurrent children=%d, want 2", maxActive)
	}
	firstWave, err := store.ListDelegationExecutions("parent", "parallel-call")
	if err != nil {
		t.Fatalf("load first-wave executions: %v", err)
	}
	completed := 0
	for _, execution := range firstWave {
		if execution.Report != nil && execution.Report.Status == ReportCompleted {
			completed++
		}
	}
	if completed != 1 {
		t.Fatalf("first attempt persisted %d completed reports, want exactly 1: %+v", completed, firstWave)
	}

	reports, err := runtime.Execute(context.Background(), "parent", "parallel-call", plan)
	if err != nil {
		t.Fatalf("resume partially completed wave: %v", err)
	}
	if len(reports) != 2 || reports[0].Status != ReportCompleted || reports[1].Status != ReportCompleted {
		t.Fatalf("resumed reports = %+v, want both completed", reports)
	}
	children.mu.Lock()
	defer children.mu.Unlock()
	if children.runs["a"] != 1 {
		t.Fatalf("completed task A ran %d times, want no rerun", children.runs["a"])
	}
	if children.runs["b"] != 2 {
		t.Fatalf("failed task B ran %d times, want one retry", children.runs["b"])
	}
}

type lockObservingRuntimeStore struct {
	*memoryRuntimeStore
	contender        *coord.FileLock
	lockHeldAtEnsure bool
}

func (s *lockObservingRuntimeStore) EnsureDelegatedJob(parent, call, task string) (string, string, bool, error) {
	records, err := s.ListDelegationExecutions(parent, call)
	if err != nil {
		return "", "", false, err
	}
	var childID string
	for _, record := range records {
		if record.Task.ID == task {
			childID = record.ChildJobID
			break
		}
	}
	if childID == "" {
		return "", "", false, fmt.Errorf("missing planned child Job ID for %s", task)
	}
	ok, err := s.contender.Acquire(context.Background(), childID, "ensure-observer")
	if err != nil {
		return "", "", false, err
	}
	s.lockHeldAtEnsure = !ok
	if ok {
		if err := s.contender.Release(context.Background(), childID, "ensure-observer"); err != nil {
			return "", "", false, err
		}
	}
	return s.memoryRuntimeStore.EnsureDelegatedJob(parent, call, task)
}

type blockingChildExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingChildExecutor) RecoverChild(context.Context, Execution) (Report, bool, error) {
	return Report{}, false, nil
}

func (b *blockingChildExecutor) RunChild(ctx context.Context, execution Execution, _ map[string]Report) (Report, error) {
	close(b.started)
	select {
	case <-b.release:
	case <-ctx.Done():
		return Report{}, ctx.Err()
	}
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCompleted, Summary: "child completed",
	}, nil
}

func TestRuntimeChildLockExcludesDirectResumeUntilReportIsPersisted(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	if err := os.WriteFile(dbPath, []byte("sqlite placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	delegationLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	resumeLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	store := &lockObservingRuntimeStore{
		memoryRuntimeStore: newMemoryRuntimeStore(),
		contender:          resumeLock,
	}
	children := &blockingChildExecutor{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	runtime := Runtime{
		Store:         store,
		Children:      children,
		JobLock:       delegationLock,
		Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID:      func() string { return "stable-child-job" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "child-task", Agent: "worker", Objective: "perform child work"},
	}}
	runResult := make(chan error, 1)
	go func() {
		_, runErr := runtime.Execute(context.Background(), "parent-job", "delegate-call", plan)
		runResult <- runErr
	}()

	select {
	case <-children.started:
	case <-time.After(3 * time.Second):
		close(children.release)
		<-runResult
		t.Fatal("delegated child did not enter execution")
	}

	// A separate FileLock instance is used by a direct child Resume process.
	// It must be excluded for the entire delegated child lifecycle.
	ok, err := resumeLock.Acquire(context.Background(), "stable-child-job", "direct-resume")
	if err != nil {
		close(children.release)
		<-runResult
		t.Fatalf("direct Resume lock acquisition returned error: %v", err)
	}
	if ok {
		_ = resumeLock.Release(context.Background(), "stable-child-job", "direct-resume")
		close(children.release)
		<-runResult
		t.Fatal("direct Resume acquired a child Job while delegation was executing it")
	}

	close(children.release)
	if err := <-runResult; err != nil {
		t.Fatalf("delegation execution failed: %v", err)
	}
	records, err := store.ListDelegationExecutions("parent-job", "delegate-call")
	if err != nil {
		t.Fatalf("load persisted child report: %v", err)
	}
	if len(records) != 1 || records[0].Report == nil || records[0].Report.Status != ReportCompleted {
		t.Fatalf("delegated report was not persisted before execution returned: %+v", records)
	}
	if !store.lockHeldAtEnsure {
		t.Fatal("child Job was exposed in the Job store before delegation acquired its execution lock")
	}

	ok, err = resumeLock.Acquire(context.Background(), "stable-child-job", "direct-resume")
	if err != nil || !ok {
		t.Fatalf("direct Resume could not acquire child lock after delegation completed: ok=%t err=%v", ok, err)
	}
	if err := resumeLock.Release(context.Background(), "stable-child-job", "direct-resume"); err != nil {
		t.Fatalf("release direct Resume lock: %v", err)
	}
}

type cancellingChildExecutor struct {
	cancel context.CancelFunc
	runs   map[string]int
}

func (c *cancellingChildExecutor) RecoverChild(context.Context, Execution) (Report, bool, error) {
	return Report{}, false, nil
}

func (c *cancellingChildExecutor) RunChild(_ context.Context, execution Execution, _ map[string]Report) (Report, error) {
	c.runs[execution.Task.ID]++
	c.cancel()
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCompleted, Summary: "completed before parent cancellation",
	}, nil
}

func TestRuntimeRejectsConcurrentDelegationForSameChildJob(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	if err := os.WriteFile(dbPath, []byte("sqlite placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	secondLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	store := newMemoryRuntimeStore()
	firstChild := &blockingChildExecutor{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	first := Runtime{
		Store: store, Children: firstChild, JobLock: firstLock,
		Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID:      func() string { return "stable-child-job" },
	}
	secondChildren := &fakeChildren{runs: map[string]int{}}
	second := Runtime{
		Store: store, Children: secondChildren, JobLock: secondLock,
		Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID:      func() string { return "stable-child-job" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{{
		ID: "child-task", Agent: "worker", Objective: "perform child work",
	}}}

	firstResult := make(chan error, 1)
	go func() {
		_, runErr := first.Execute(context.Background(), "parent-job", "delegate-call", plan)
		firstResult <- runErr
	}()
	select {
	case <-firstChild.started:
	case <-time.After(3 * time.Second):
		close(firstChild.release)
		<-firstResult
		t.Fatal("first delegated child did not enter execution")
	}

	if _, err := second.Execute(context.Background(), "parent-job", "delegate-call", plan); err == nil {
		close(firstChild.release)
		<-firstResult
		t.Fatal("second Runtime executed a child already owned by the first Runtime")
	}
	if len(secondChildren.runs) != 0 {
		close(firstChild.release)
		<-firstResult
		t.Fatalf("competing Runtime launched child work: %#v", secondChildren.runs)
	}

	close(firstChild.release)
	if err := <-firstResult; err != nil {
		t.Fatalf("first delegated execution failed: %v", err)
	}
	records, err := store.ListDelegationExecutions("parent-job", "delegate-call")
	if err != nil {
		t.Fatalf("load persisted delegation execution: %v", err)
	}
	if len(records) != 1 || records[0].Status != ExecutionCompleted ||
		records[0].Report == nil || records[0].Report.Summary != "child completed" {
		t.Fatalf("first Runtime did not persist the sole terminal child report: %+v", records)
	}
}

func TestRuntimeDoesNotLaunchNextWaveAfterParentCancellation(t *testing.T) {
	store := newMemoryRuntimeStore()
	ctx, cancel := context.WithCancel(context.Background())
	children := &cancellingChildExecutor{cancel: cancel, runs: map[string]int{}}
	nextID := 0
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 4, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID: func() string {
			nextID++
			return fmt.Sprintf("stable-%d", nextID)
		},
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "first", Agent: "worker", Objective: "first wave"},
		{ID: "second", Agent: "worker", Objective: "must remain planned", DependsOn: []string{"first"}},
	}}

	if _, err := runtime.Execute(ctx, "parent", "cancel-call", plan); err != context.Canceled {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	if children.runs["first"] != 1 || children.runs["second"] != 0 {
		t.Fatalf("child runs = %#v, want first=1 and second=0", children.runs)
	}
	records, err := store.ListDelegationExecutions("parent", "cancel-call")
	if err != nil {
		t.Fatalf("load persisted executions: %v", err)
	}
	byID := make(map[string]Execution, len(records))
	for _, record := range records {
		byID[record.Task.ID] = record
	}
	if byID["first"].Status != ExecutionCompleted || byID["first"].Report == nil {
		t.Fatalf("completed first child was not durably recorded: %+v", byID["first"])
	}
	if byID["second"].Status != ExecutionPlanned || byID["second"].Report != nil {
		t.Fatalf("unstarted child should remain planned for resume: %+v", byID["second"])
	}
}

func TestRuntimeDoesNotPersistPlanWhenAlreadyCancelled(t *testing.T) {
	store := newMemoryRuntimeStore()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	children := &fakeChildren{runs: map[string]int{}}
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID:      func() string { return "child" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "task", Agent: "worker", Objective: "must not be persisted"},
	}}
	if _, err := runtime.Execute(ctx, "parent", "cancelled-call", plan); err != context.Canceled {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	if len(store.plans) != 0 || len(children.runs) != 0 {
		t.Fatalf("cancelled invocation persisted or launched work: plans=%d runs=%d", len(store.plans), len(children.runs))
	}
}

type cancellingWaveChildren struct {
	started chan string
}

func (c *cancellingWaveChildren) RecoverChild(context.Context, Execution) (Report, bool, error) {
	return Report{}, false, nil
}

func (c *cancellingWaveChildren) RunChild(ctx context.Context, execution Execution, _ map[string]Report) (Report, error) {
	c.started <- execution.Task.ID
	<-ctx.Done()
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCancelled, Summary: "parent context cancelled",
	}, nil
}

func TestRuntimePersistsAllInFlightCancellationsAndDoesNotLaunchNextWave(t *testing.T) {
	store := newMemoryRuntimeStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	children := &cancellingWaveChildren{started: make(chan string, 2)}
	nextID := 0
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 3, MaxConcurrent: 2},
		ValidateAgent: func(string) error { return nil },
		NewJobID: func() string {
			nextID++
			return fmt.Sprintf("stable-%d", nextID)
		},
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "first", Agent: "worker", Objective: "first in-flight task"},
		{ID: "second", Agent: "worker", Objective: "second in-flight task"},
		{ID: "next", Agent: "worker", Objective: "must remain planned"},
	}}

	result := make(chan error, 1)
	go func() {
		_, err := runtime.Execute(ctx, "parent", "cancel-wave-call", plan)
		result <- err
	}()

	started := map[string]bool{}
	for range 2 {
		select {
		case taskID := <-children.started:
			started[taskID] = true
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for both in-flight children to start")
		}
	}
	cancel()

	select {
	case err := <-result:
		if err != context.Canceled {
			t.Fatalf("Execute error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Execute did not return after in-flight children observed cancellation")
	}
	if !started["first"] || !started["second"] {
		t.Fatalf("started children = %#v, want first and second", started)
	}

	records, err := store.ListDelegationExecutions("parent", "cancel-wave-call")
	if err != nil {
		t.Fatalf("load persisted executions: %v", err)
	}
	byID := make(map[string]Execution, len(records))
	for _, record := range records {
		byID[record.Task.ID] = record
	}
	for _, taskID := range []string{"first", "second"} {
		record := byID[taskID]
		if record.Status != ExecutionCancelled || record.Report == nil || record.Report.Status != ReportCancelled {
			t.Fatalf("in-flight task %s was not durably cancelled: %+v", taskID, record)
		}
	}
	if record := byID["next"]; record.Status != ExecutionPlanned || record.Report != nil {
		t.Fatalf("next wave task should remain planned: %+v", record)
	}
}

type delayedRecoveryChildExecutor struct {
	entered chan struct{}
	release chan struct{}
	runs    int
}

func (d *delayedRecoveryChildExecutor) RecoverChild(context.Context, Execution) (Report, bool, error) {
	close(d.entered)
	<-d.release
	return Report{}, false, nil
}

func (d *delayedRecoveryChildExecutor) RunChild(_ context.Context, execution Execution, _ map[string]Report) (Report, error) {
	d.runs++
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCompleted, Summary: "must not start after cancellation",
	}, nil
}

func TestRuntimeDoesNotStartChildWhenParentCancelledDuringRecovery(t *testing.T) {
	store := newMemoryRuntimeStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	children := &delayedRecoveryChildExecutor{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 1, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID:      func() string { return "stable-child" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "task", Agent: "worker", Objective: "must not start after cancellation"},
	}}
	result := make(chan error, 1)
	go func() {
		_, err := runtime.Execute(ctx, "parent", "cancel-during-recovery", plan)
		result <- err
	}()

	select {
	case <-children.entered:
	case <-time.After(5 * time.Second):
		close(children.release)
		<-result
		t.Fatal("child recovery did not start")
	}
	cancel()
	close(children.release)

	select {
	case err := <-result:
		if err != context.Canceled {
			t.Fatalf("Execute error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Execute did not return after recovery completed")
	}
	if children.runs != 0 {
		t.Fatalf("RunChild called %d times after parent cancellation, want 0", children.runs)
	}
}

type nonCooperativeChildExecutor struct {
	started chan string
	release chan struct{}
}

func (n *nonCooperativeChildExecutor) RecoverChild(context.Context, Execution) (Report, bool, error) {
	return Report{}, false, nil
}

func (n *nonCooperativeChildExecutor) RunChild(_ context.Context, execution Execution, _ map[string]Report) (Report, error) {
	n.started <- execution.Task.ID
	<-n.release
	return Report{
		Version: ContractVersion, TaskID: execution.Task.ID, Agent: execution.Task.Agent,
		Status: ReportCompleted, Summary: "child finished before cancellation could stop it",
	}, nil
}

func TestRuntimeWaitsForInFlightChildAfterParentCancellation(t *testing.T) {
	store := newMemoryRuntimeStore()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	children := &nonCooperativeChildExecutor{
		started: make(chan string, 2),
		release: make(chan struct{}),
	}
	runtime := Runtime{
		Store: store, Children: children,
		Policy:        RuntimePolicy{MaxTasks: 2, MaxConcurrent: 1},
		ValidateAgent: func(string) error { return nil },
		NewJobID:      func() string { return "stable-child" },
	}
	plan := Plan{Version: ContractVersion, Tasks: []Task{
		{ID: "first", Agent: "worker", Objective: "finish current work"},
		{ID: "next", Agent: "worker", Objective: "must not launch"},
	}}
	result := make(chan error, 1)
	go func() {
		_, err := runtime.Execute(ctx, "parent", "cancel-non-cooperative-child", plan)
		result <- err
	}()

	select {
	case taskID := <-children.started:
		if taskID != "first" {
			t.Fatalf("started task = %q, want first", taskID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first child did not start")
	}
	cancel()
	select {
	case err := <-result:
		t.Fatalf("Execute returned before in-flight child settled: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(children.release)

	select {
	case err := <-result:
		if err != context.Canceled {
			t.Fatalf("Execute error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Execute did not return after in-flight child settled")
	}

	records, err := store.ListDelegationExecutions("parent", "cancel-non-cooperative-child")
	if err != nil {
		t.Fatalf("load persisted executions: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("persisted executions = %d, want 2", len(records))
	}
	if records[0].Status != ExecutionCompleted || records[0].Report == nil ||
		records[0].Report.Status != ReportCompleted {
		t.Fatalf("in-flight child completion was not persisted: %+v", records[0])
	}
	if records[1].Status != ExecutionPlanned || records[1].Report != nil {
		t.Fatalf("next wave launched after cancellation: %+v", records[1])
	}
}

func TestTaskValidateIdentityAfterJSONRoundTrip(t *testing.T) {
	original := Task{
		ID:                 "recon",
		Agent:              "worker",
		Objective:          "inspect repository",
		AcceptanceCriteria: []string{"identify relevant modules"},
		DependsOn:          []string{},
		ContextRefs:        []string{},
		BudgetUSD:          1.5,
	}

	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}

	var restored Task
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}

	// JSON omitempty turns empty slices into absent fields.
	// After decoding, those fields are nil.
	if restored.DependsOn != nil || restored.ContextRefs != nil {
		t.Fatal("expected omitted empty slices to decode as nil")
	}

	plan := Plan{
		Version: ContractVersion,
		Tasks:   []Task{original},
	}

	if err := restored.ValidateIdentity(plan); err != nil {
		t.Fatalf("JSON round-trip identity should pass: %v", err)
	}
}

func TestTaskValidateIdentityRejectsChangedFields(t *testing.T) {
	original := Task{
		ID:                 "recon",
		Agent:              "worker",
		Objective:          "inspect repository",
		AcceptanceCriteria: []string{"identify relevant modules"},
		DependsOn:          []string{"setup"},
		ContextRefs:        []string{"repo"},
		BudgetUSD:          1.5,
	}

	plan := Plan{
		Version: ContractVersion,
		Tasks:   []Task{original},
	}

	changed := original
	changed.Objective = "different objective"

	if err := changed.ValidateIdentity(plan); err == nil {
		t.Fatal("expected changed task objective to be rejected")
	}

	changed = original
	changed.AcceptanceCriteria = []string{"different criteria"}

	if err := changed.ValidateIdentity(plan); err == nil {
		t.Fatal("expected changed acceptance criteria to be rejected")
	}

	changed = original
	changed.BudgetUSD = 2.0

	if err := changed.ValidateIdentity(plan); err == nil {
		t.Fatal("expected changed budget to be rejected")
	}
}
