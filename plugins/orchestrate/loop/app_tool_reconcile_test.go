package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/store/sqlite"
)

type fakeEventBackend struct {
	rows     map[string][]eventlog.Row
	onAppend func(eventlog.Row)
}

func (f *fakeEventBackend) AppendEvent(row eventlog.Row) error {
	f.rows[row.SessionID] = append(f.rows[row.SessionID], row)
	if f.onAppend != nil {
		f.onAppend(row)
	}
	return nil
}

func (f *fakeEventBackend) LoadEvents(sessionID string) ([]eventlog.Row, error) {
	return append([]eventlog.Row(nil), f.rows[sessionID]...), nil
}

func reconciliationFixture(t *testing.T, callIDs ...string) (*fakeJobStore, *fakeEventBackend, string) {
	t.Helper()
	const jobID, stepID = "job-reconcile", "publish"
	store := newFakeJobStore()
	store.tasks[jobID] = "publish a release"
	store.steps[jobID] = map[string]dag.StepRow{
		stepID: {
			Agent: "worker", Input: "publish release", Status: string(dag.Failed),
			Error: "[recovery-blocked] tool outcome unknown; operator reconciliation required",
		},
	}
	sessionID := jobID + ":" + stepID
	backend := &fakeEventBackend{rows: map[string][]eventlog.Row{}}
	calls := make([]api.ToolCall, 0, len(callIDs))
	for _, id := range callIDs {
		calls = append(calls, api.ToolCall{
			ID: id, Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "publish_release", Arguments: "{}"},
		})
	}
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: calls}})
	if err != nil {
		t.Fatalf("marshal model event: %v", err)
	}
	backend.rows[sessionID] = append(backend.rows[sessionID], eventlog.Row{
		ID: "model-1", SessionID: sessionID, Seq: 0, Kind: string(api.EventModelCall), Payload: string(modelPayload),
	})
	for i, id := range callIDs {
		payload, err := json.Marshal(map[string]any{
			"id": id, "name": "publish_release", "args": "{}", "idempotent": false, "irreversible": true,
		})
		if err != nil {
			t.Fatalf("marshal attempt event: %v", err)
		}
		backend.rows[sessionID] = append(backend.rows[sessionID], eventlog.Row{
			ID: "start-" + id, SessionID: sessionID, Seq: i + 1,
			Kind: string(api.EventToolAttemptStarted), Payload: string(payload),
		})
	}
	return store, backend, sessionID
}

func TestResolveToolAttemptReopensStepAfterAllUnknownCallsAreResolved(t *testing.T) {
	store, backend, sessionID := reconciliationFixture(t, "publish-1", "publish-2")
	lock := &countingLock{allow: true}
	app := &App{Store: store, EventLog: backend, JobLock: lock}

	if err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-1",
		"completed", "provider dashboard confirms release v1.2.3 is visible"); err == nil ||
		!strings.Contains(err.Error(), "still require operator review") {
		t.Fatalf("first resolution should leave the step blocked while another attempt remains, got %v", err)
	}
	if store.steps["job-reconcile"]["publish"].Status != string(dag.Failed) {
		t.Fatal("step must remain failed until every unknown attempt is reconciled")
	}

	if err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-2",
		"not_executed", "provider dashboard confirms no second release was created"); err != nil {
		t.Fatalf("resolve final unknown attempt: %v", err)
	}
	row := store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Pending) || row.Error != "" {
		t.Fatalf("step should be reopened only after all attempts are resolved: %+v", row)
	}
	if lock.acquireCalls != 2 || lock.releaseCalls != 2 {
		t.Fatalf("expected lock around each reconciliation, got acquire=%d release=%d", lock.acquireCalls, lock.releaseCalls)
	}
	events, err := (eventlog.StoreAdapter{Backend: backend}).Load(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("load reconciled events: %v", err)
	}
	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatalf("replay reconciled events: %v", err)
	}
	if len(replayed.UnknownToolAttempts) != 0 {
		t.Fatalf("all unknown attempts should be resolved: %+v", replayed.UnknownToolAttempts)
	}
	if len(replayed.Messages) != 3 || !strings.Contains(replayed.Messages[2].Content, "operator verified") {
		t.Fatalf("replay should preserve both operator decisions: %+v", replayed.Messages)
	}
}

func TestResolveToolAttemptUsesPriorGenerationAfterSteer(t *testing.T) {
	store, backend, legacySessionID := reconciliationFixture(t, "publish-old")
	row := store.steps["job-reconcile"]["publish"]
	row.Generation = 2
	row.Error = "[recovery-blocked] previous generation 1 has an unresolved EventLog outcome; reconcile it before executing generation 2"
	store.steps["job-reconcile"]["publish"] = row

	priorSessionID := dag.SessionIDForStep("job-reconcile", "publish", 1)
	backend.rows[priorSessionID] = backend.rows[legacySessionID]
	delete(backend.rows, legacySessionID)

	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	attempts, err := app.ListUnknownToolAttempts(context.Background(), "job-reconcile", "publish")
	if err != nil {
		t.Fatalf("list prior-generation attempts: %v", err)
	}
	if len(attempts) != 1 || attempts[0].ID != "publish-old" {
		t.Fatalf("expected unresolved attempt from generation 1, got %+v", attempts)
	}

	if err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-old",
		"completed", "provider confirms the prior operation completed"); err != nil {
		t.Fatalf("resolve prior-generation attempt: %v", err)
	}
	events, err := (eventlog.StoreAdapter{Backend: backend}).Load(context.Background(), priorSessionID)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.UnknownToolAttempts) != 0 {
		t.Fatalf("prior generation still has unresolved attempts: %+v", replayed.UnknownToolAttempts)
	}
	row = store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Failed) || !dag.IsRecoveryBlockedError(row.Error) || row.Generation != 2 {
		t.Fatalf("resolving prior-generation tool attempts must not release the current generation: %+v", row)
	}
}

func TestResolveToolAttemptRejectsUnverifiedCallID(t *testing.T) {
	store, backend, _ := reconciliationFixture(t, "publish-1")
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "wrong-id",
		"completed", "verified")
	if err == nil {
		t.Fatal("expected unknown tool call id to be rejected")
	}
	if store.steps["job-reconcile"]["publish"].Status != string(dag.Failed) {
		t.Fatal("invalid reconciliation must not reopen the step")
	}
}

func TestResolveToolAttemptRequiresExplicitVerificationDetail(t *testing.T) {
	store, backend, _ := reconciliationFixture(t, "publish-1")
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-1", "not_executed", " ")
	if err == nil || !strings.Contains(err.Error(), "detail is required") {
		t.Fatalf("expected explicit verification detail to be required, got %v", err)
	}
}

func TestResolveToolAttemptRequiresRecoveryBlockedStep(t *testing.T) {
	store, backend, _ := reconciliationFixture(t, "publish-1")
	row := store.steps["job-reconcile"]["publish"]
	row.Error = "ordinary execution failure"
	store.steps["job-reconcile"]["publish"] = row
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-1", "completed", "verified")
	if err == nil || !strings.Contains(err.Error(), "recovery-blocked") {
		t.Fatalf("expected ordinary failed step to reject reconciliation, got %v", err)
	}
	if errors.Is(err, dag.ErrRecoveryBlocked) {
		t.Fatal("reconciliation validation should return an operator input error, not a recovery sentinel")
	}
}

func TestListUnknownToolAttemptsReturnsOnlyUnresolvedCalls(t *testing.T) {
	store, backend, _ := reconciliationFixture(t, "publish-1", "publish-2")
	app := &App{Store: store, EventLog: backend}
	attempts, err := app.ListUnknownToolAttempts(context.Background(), "job-reconcile", "publish")
	if err != nil {
		t.Fatalf("list unresolved tool attempts: %v", err)
	}
	if len(attempts) != 2 || attempts[0].ID != "publish-1" || attempts[1].ID != "publish-2" {
		t.Fatalf("expected both unknown attempts in stable order, got %+v", attempts)
	}
}

func TestResolveToolAttemptSurfacesJobLockReleaseError(t *testing.T) {
	store, backend, _ := reconciliationFixture(t, "publish-1")
	releaseErr := errors.New("unlock transport failed")
	app := &App{
		Store: store, EventLog: backend,
		JobLock: releaseErrorLock{releaseErr: releaseErr},
	}

	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-1",
		"completed", "provider dashboard confirms the release is visible")
	if !errors.Is(err, releaseErr) {
		t.Fatalf("expected reconciliation lock release error to be surfaced, got %v", err)
	}
	if store.steps["job-reconcile"]["publish"].Status != string(dag.Pending) {
		t.Fatal("reconciliation should remain durably applied even when lock release reports an error")
	}
}

func TestResolveToolAttemptSupportsSingleAgentJobSession(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.JobStart("child-job", "perform delegated task", "", ""); err != nil {
		t.Fatalf("start job: %v", err)
	}
	if err := store.SetJobAgent("child-job", "worker"); err != nil {
		t.Fatalf("set Agent identity: %v", err)
	}
	// Simulate a process crash recovered by Resume before the operator inspects
	// the unknown attempt. Reconciliation must accept this failed-but-recoverable Job.
	if _, err := store.RecoverJob("child-job"); err != nil {
		t.Fatalf("recover interrupted Job: %v", err)
	}

	backend := &fakeEventBackend{rows: map[string][]eventlog.Row{}}
	callID := "tool-call-1"
	modelPayload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{ToolCalls: []api.ToolCall{{
		ID: callID, Type: "function",
		Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "publish_release", Arguments: "{}"},
	}}}})
	if err != nil {
		t.Fatalf("marshal model event: %v", err)
	}
	attemptPayload, err := json.Marshal(map[string]any{
		"id": callID, "name": "publish_release", "args": "{}",
		"idempotent": false, "irreversible": true,
	})
	if err != nil {
		t.Fatalf("marshal attempt event: %v", err)
	}
	backend.rows["child-job"] = []eventlog.Row{
		{ID: "model-1", SessionID: "child-job", Seq: 0, Kind: string(api.EventModelCall), Payload: string(modelPayload)},
		{ID: "attempt-1", SessionID: "child-job", Seq: 1, Kind: string(api.EventToolAttemptStarted), Payload: string(attemptPayload)},
	}
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}

	attempts, err := app.ListUnknownToolAttempts(context.Background(), "child-job", "main")
	if err != nil {
		t.Fatalf("list single-Agent attempts: %v", err)
	}
	if len(attempts) != 1 || attempts[0].ID != callID {
		t.Fatalf("unexpected single-Agent attempts: %+v", attempts)
	}
	if err := app.ResolveToolAttempt(context.Background(), "child-job", "main", callID,
		"completed", "provider confirms the side effect completed"); err != nil {
		t.Fatalf("resolve single-Agent attempt: %v", err)
	}
	events, err := (eventlog.StoreAdapter{Backend: backend}).Load(context.Background(), "child-job")
	if err != nil {
		t.Fatalf("reload child session: %v", err)
	}
	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatalf("replay reconciled child session: %v", err)
	}
	if len(replayed.UnknownToolAttempts) != 0 {
		t.Fatalf("single-Agent session still has unknown attempts: %+v", replayed.UnknownToolAttempts)
	}
}

func TestResolveToolAttemptRejectsWhileJobIsOwnedByAnotherExecution(t *testing.T) {
	store, backend, sessionID := reconciliationFixture(t, "publish-1")
	lock := &rejectingLock{}
	app := &App{Store: store, EventLog: backend, JobLock: lock}

	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-1",
		"completed", "provider dashboard confirms release v1.2.3 is visible")
	if err == nil || !strings.Contains(err.Error(), "locked by another process") {
		t.Fatalf("expected reconciliation to reject an owned Job, got %v", err)
	}
	if lock.acquireCalls != 1 {
		t.Fatalf("Job lock Acquire calls = %d, want 1", lock.acquireCalls)
	}
	if store.steps["job-reconcile"]["publish"].Status != string(dag.Failed) {
		t.Fatal("rejected reconciliation must not reopen the recovery-blocked step")
	}
	if got := len(backend.rows[sessionID]); got != 2 {
		t.Fatalf("rejected reconciliation appended %d events, want no mutation (2 original events)", got)
	}
}

func TestResolveToolAttemptRejectsTerminalSingleAgentJobs(t *testing.T) {
	for _, terminalStatus := range []string{"done", "cancelled"} {
		t.Run(terminalStatus, func(t *testing.T) {
			store, err := sqlite.Open(":memory:")
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer store.Close()
			const jobID, callID = "terminal-single-agent", "tool-call-terminal"
			if err := store.JobStart(jobID, "perform task", "", ""); err != nil {
				t.Fatal(err)
			}
			if err := store.SetJobAgent(jobID, "worker"); err != nil {
				t.Fatal(err)
			}
			if err := store.JobEnd(jobID, terminalStatus, 0, nil, "terminal result"); err != nil {
				t.Fatal(err)
			}

			modelPayload, err := json.Marshal(struct {
				Response api.Response `json:"response"`
			}{Response: api.Response{ToolCalls: []api.ToolCall{{
				ID: callID, Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: "publish_release", Arguments: "{}"},
			}}}})
			if err != nil {
				t.Fatal(err)
			}
			attemptPayload, err := json.Marshal(map[string]any{
				"id": callID, "name": "publish_release", "args": "{}",
				"idempotent": false, "irreversible": true,
			})
			if err != nil {
				t.Fatal(err)
			}
			backend := &fakeEventBackend{rows: map[string][]eventlog.Row{
				jobID: {
					{ID: "model", SessionID: jobID, Seq: 0, Kind: string(api.EventModelCall), Payload: string(modelPayload)},
					{ID: "attempt", SessionID: jobID, Seq: 1, Kind: string(api.EventToolAttemptStarted), Payload: string(attemptPayload)},
				},
			}}
			app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}

			err = app.ResolveToolAttempt(context.Background(), jobID, "main", callID,
				"completed", "operator verified the external operation")
			if err == nil || !strings.Contains(err.Error(), "not recoverable") {
				t.Fatalf("expected terminal Job to reject reconciliation, got %v", err)
			}
			if got := len(backend.rows[jobID]); got != 2 {
				t.Fatalf("terminal Job event history changed: got %d events, want 2", got)
			}
			status, _, reason, err := store.JobResult(jobID)
			if err != nil {
				t.Fatal(err)
			}
			if status != terminalStatus || reason != "terminal result" {
				t.Fatalf("terminal Job changed: status=%q reason=%q", status, reason)
			}
		})
	}
}

type noJobLifecycleReader struct {
	JobStore
}

func TestResolveToolAttemptFailsClosedWithoutJobLifecycleReader(t *testing.T) {
	store, backend, sessionID := reconciliationFixture(t, "publish-no-status")
	app := &App{
		Store:    noJobLifecycleReader{JobStore: store},
		EventLog: backend,
		JobLock:  &countingLock{allow: true},
	}

	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-no-status",
		"completed", "operator verified the external operation")
	if err == nil || !strings.Contains(err.Error(), "cannot verify Job lifecycle state") {
		t.Fatalf("expected reconciliation to fail closed without a lifecycle reader, got %v", err)
	}
	if got := len(backend.rows[sessionID]); got != 2 {
		t.Fatalf("missing lifecycle reader must not mutate EventLog: got %d events, want 2", got)
	}
	if store.steps["job-reconcile"]["publish"].Status != string(dag.Failed) {
		t.Fatal("missing lifecycle reader must not reopen the Step")
	}
}

func TestResolveToolAttemptRejectsTerminalDAGJobsWithoutJobResult(t *testing.T) {
	for _, terminalStatus := range []string{"done", "cancelled", "queued"} {
		t.Run(terminalStatus, func(t *testing.T) {
			store, backend, sessionID := reconciliationFixture(t, "publish-terminal")
			// fakeJobStore intentionally exposes JobStatus but not JobResult.
			// Reconciliation must still enforce the durable Job lifecycle.
			store.statuses["job-reconcile"] = terminalStatus
			app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}

			err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-terminal",
				"completed", "operator verified the external operation")
			if err == nil || !strings.Contains(err.Error(), "not recoverable") {
				t.Fatalf("expected terminal DAG Job to reject reconciliation, got %v", err)
			}
			if got := len(backend.rows[sessionID]); got != 2 {
				t.Fatalf("terminal Job event history changed: got %d events, want 2", got)
			}
			if store.steps["job-reconcile"]["publish"].Status != string(dag.Failed) {
				t.Fatal("terminal Job reconciliation must not reopen the Step")
			}
		})
	}
}

func staleExecutionFixture(t *testing.T) (*fakeJobStore, *fakeEventBackend, string) {
	t.Helper()
	store, backend, _ := reconciliationFixture(t)
	const jobID, stepID = "job-reconcile", "publish"
	row := store.steps[jobID][stepID]
	row.Generation = 2
	row.Error = "[recovery-blocked] previous generation 1 completed after generation 2 was steered; reconcile before re-execution"
	store.steps[jobID][stepID] = row
	sessionID := dag.SessionIDForStep(jobID, stepID, 1)
	payload, err := json.Marshal(struct {
		Response api.Response `json:"response"`
	}{Response: api.Response{Content: "release v1.2.3 published"}})
	if err != nil {
		t.Fatal(err)
	}
	backend.rows[sessionID] = []eventlog.Row{{ID: "final", SessionID: sessionID, Seq: 0, Kind: string(api.EventModelCall), Payload: string(payload)}}
	return store, backend, sessionID
}

func TestResolveStaleExecutionAcceptsVerifiedPriorFinalAnswer(t *testing.T) {
	store, backend, sessionID := staleExecutionFixture(t)
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	detail := "verified that the release published by generation 1 is exactly the requested v1.2.3 release"
	if err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "completed", detail); err != nil {
		t.Fatalf("accept verified prior execution: %v", err)
	}
	row := store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Done) || row.Output != "release v1.2.3 published" || row.Generation != 2 || row.Error != "" {
		t.Fatalf("expected current generation to complete without changing identity: %+v", row)
	}
	if got := len(backend.rows[sessionID]); got != 2 || backend.rows[sessionID][1].Kind != string(api.EventStaleExecutionReconciled) {
		t.Fatalf("expected durable stale execution audit event, got %+v", backend.rows[sessionID])
	}
}

func TestResolveStaleExecutionAllowsExplicitSafeRetry(t *testing.T) {
	store, backend, _ := staleExecutionFixture(t)
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	detail := "checked the deployment target and confirmed the prior execution made no changes"
	if err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "safe_to_retry", detail); err != nil {
		t.Fatalf("confirm safe retry: %v", err)
	}
	row := store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Pending) || row.Generation != 2 || row.Error != "" {
		t.Fatalf("expected current generation to become pending without changing identity: %+v", row)
	}
}

func TestResolveStaleExecutionRequiresUnknownToolAttemptsResolved(t *testing.T) {
	store, backend, legacySessionID := reconciliationFixture(t, "unknown-call")
	row := store.steps["job-reconcile"]["publish"]
	row.Generation = 2
	row.Error = "[recovery-blocked] previous generation 1 completed after steer"
	store.steps["job-reconcile"]["publish"] = row
	priorSessionID := dag.SessionIDForStep("job-reconcile", "publish", 1)
	backend.rows[priorSessionID] = backend.rows[legacySessionID]
	delete(backend.rows, legacySessionID)
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "safe_to_retry", "reviewed")
	if err == nil || !strings.Contains(err.Error(), "unknown tool attempt") {
		t.Fatalf("expected unresolved tool attempt to block stale reconciliation, got %v", err)
	}
	if store.steps["job-reconcile"]["publish"].Status != string(dag.Failed) {
		t.Fatal("unresolved prior side effect must keep current generation blocked")
	}
}

func TestResolveStaleExecutionIsIdempotent(t *testing.T) {
	store, backend, _ := staleExecutionFixture(t)
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	detail := "verified that old result satisfies the current goal"
	for i := 0; i < 2; i++ {
		if err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "completed", detail); err != nil {
			t.Fatalf("reconcile attempt %d: %v", i, err)
		}
	}
	if got := len(backend.rows[dag.SessionIDForStep("job-reconcile", "publish", 1)]); got != 2 {
		t.Fatalf("idempotent retry appended duplicate audit records: got %d events", got)
	}
}

type failOnceStepSaver struct {
	*fakeJobStore
	fail bool
}

func (f *failOnceStepSaver) SaveStepAtGeneration(job, id, agent, input, status, output, errMsg string, dependsOn []string, generation int64) error {
	if f.fail {
		f.fail = false
		return errors.New("simulated Step persistence failure")
	}
	return f.fakeJobStore.SaveStepAtGeneration(job, id, agent, input, status, output, errMsg, dependsOn, generation)
}

func TestResolveStaleExecutionRecoversAfterAuditAppendBeforeStepWrite(t *testing.T) {
	store, backend, sessionID := staleExecutionFixture(t)
	flaky := &failOnceStepSaver{fakeJobStore: store, fail: true}
	app := &App{Store: flaky, EventLog: backend, JobLock: &countingLock{allow: true}}
	detail := "verified that old result satisfies the current goal"

	err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "completed", detail)
	if err == nil || !strings.Contains(err.Error(), "simulated Step persistence failure") {
		t.Fatalf("expected simulated Step write failure, got %v", err)
	}
	if got := len(backend.rows[sessionID]); got != 2 {
		t.Fatalf("audit decision should be durable exactly once after first attempt, got %d events", got)
	}
	row := store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Failed) || !dag.IsRecoveryBlockedError(row.Error) {
		t.Fatalf("failed Step write must leave the current generation blocked: %+v", row)
	}

	// Simulate a process restart: construct a fresh App and lock owner while
	// retaining only the durable Store and EventLog state from the failed attempt.
	restarted := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	if err := restarted.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "completed", detail); err != nil {
		t.Fatalf("restarted App should finish the already-recorded decision: %v", err)
	}
	row = store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Done) || row.Output != "release v1.2.3 published" || row.Generation != 2 {
		t.Fatalf("retry did not apply the durable decision: %+v", row)
	}
	if got := len(backend.rows[sessionID]); got != 2 {
		t.Fatalf("retry duplicated durable audit decision: got %d events", got)
	}
}

func TestResolveStaleExecutionDoesNotReapplyDecisionAfterStepAdvances(t *testing.T) {
	store, backend, _ := staleExecutionFixture(t)
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}
	detail := "verified that old result satisfies the current goal"
	if err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "completed", detail); err != nil {
		t.Fatalf("initial reconciliation: %v", err)
	}
	row := store.steps["job-reconcile"]["publish"]
	row.Status = string(dag.Failed)
	row.Output = ""
	row.Error = "new generation execution failed"
	store.steps["job-reconcile"]["publish"] = row

	err := app.ResolveStaleExecution(context.Background(), "job-reconcile", "publish", 1, "completed", detail)
	if err == nil || !strings.Contains(err.Error(), "has since changed") {
		t.Fatalf("expected stale idempotency retry to reject changed Step state, got %v", err)
	}
	row = store.steps["job-reconcile"]["publish"]
	if row.Status != string(dag.Failed) || row.Error != "new generation execution failed" {
		t.Fatalf("replayed stale decision must not overwrite later execution state: %+v", row)
	}
}

func TestResolveToolAttemptDoesNotOverwriteConcurrentSteer(t *testing.T) {
	store, backend, _ := reconciliationFixture(t, "publish-1")
	backend.onAppend = func(eventlog.Row) {
		// Steer advances the generation after the operator decision is appended
		// but before ResolveToolAttempt attempts to reopen the Step.
		row := store.steps["job-reconcile"]["publish"]
		row.Generation++
		row.Status = string(dag.Pending)
		row.Error = ""
		store.steps["job-reconcile"]["publish"] = row
	}
	app := &App{Store: store, EventLog: backend, JobLock: &countingLock{allow: true}}

	err := app.ResolveToolAttempt(context.Background(), "job-reconcile", "publish", "publish-1",
		"completed", "provider dashboard confirms release v1.2.3 is visible")
	if err == nil || !strings.Contains(err.Error(), "stale Step generation") {
		t.Fatalf("expected generation CAS to reject the stale reconciliation write, got %v", err)
	}
	row := store.steps["job-reconcile"]["publish"]
	if row.Generation != 1 || row.Status != string(dag.Pending) || row.Error != "" {
		t.Fatalf("stale tool reconciliation overwrote the concurrent Steer state: %+v", row)
	}
	if got := len(backend.rows["job-reconcile:publish"]); got != 3 {
		t.Fatalf("operator audit event should remain durable exactly once, got %d events", got)
	}
}
