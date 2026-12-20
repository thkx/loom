package executionview

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

type memoryStore struct {
	jobs        map[string]Job
	invocations []Invocation
}

func (s memoryStore) ExecutionJob(_ context.Context, id string) (Job, bool, error) {
	job, ok := s.jobs[id]
	return job, ok, nil
}

func (s memoryStore) ExecutionDelegations(_ context.Context, parent string) ([]Invocation, error) {
	var out []Invocation
	for _, invocation := range s.invocations {
		if invocation.ParentJobID == parent {
			out = append(out, invocation)
		}
	}
	return out, nil
}

type memoryLog map[string][]api.SessionEvent

func (l memoryLog) Append(_ context.Context, event api.SessionEvent) error {
	l[event.SessionID] = append(l[event.SessionID], event)
	return nil
}

func (l memoryLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	return append([]api.SessionEvent(nil), l[sessionID]...), nil
}

func event(t *testing.T, sessionID string, seq int, kind api.SessionEventKind, payload any) api.SessionEvent {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return api.SessionEvent{SessionID: sessionID, Seq: seq, Kind: kind, Time: time.Unix(int64(seq+1), 0), Payload: raw}
}

func TestBuildReconstructsMultipleDelegationsInParentEventOrder(t *testing.T) {
	ctx := context.Background()
	parent := Job{ID: "parent", Task: "complete project", Status: "running"}
	childA := Job{ID: "child-a", Task: "research", Status: "done"}
	childB := Job{ID: "child-b", Task: "implement", Status: "running"}
	plan := func(id, agent, objective string) delegation.Task {
		return delegation.Task{ID: id, Agent: agent, Objective: objective, AcceptanceCriteria: []string{"tests pass"}}
	}
	invocations := []Invocation{
		{ParentJobID: "parent", ToolCallID: "call-later", PlanVersion: delegation.ContractVersion, TaskCount: 1, CreatedAt: time.Unix(10, 0),
			Executions: []delegation.Execution{{ParentJobID: "parent", ToolCallID: "call-later", Task: plan("b", "coder", "implement"), ChildJobID: "child-b", Status: delegation.ExecutionRunning}}},
		{ParentJobID: "parent", ToolCallID: "call-first", PlanVersion: delegation.ContractVersion, TaskCount: 1, CreatedAt: time.Unix(11, 0),
			Executions: []delegation.Execution{{ParentJobID: "parent", ToolCallID: "call-first", Task: plan("a", "researcher", "research"), ChildJobID: "child-a", Status: delegation.ExecutionCompleted,
				Report: &delegation.Report{Version: delegation.ContractVersion, TaskID: "a", Agent: "researcher", Status: delegation.ReportCompleted, Summary: "research complete"}}},
			Reviews: []Review{{ID: "review-1", ParentJobID: "parent", ToolCallID: "call-first", TaskID: "a", ChildJobID: "child-a", ArtifactRef: "artifact-1", ArtifactSHA256: strings.Repeat("b", 64), VerificationID: "verification-1",
				ArtifactSetSHA256: strings.Repeat("e", 64), Criterion: "tests pass", Outcome: "accepted", Evidence: "verified by parent"}},
			Verifications: []Verification{
				{ID: "verification-1", ParentJobID: "parent", ToolCallID: "call-first", TaskID: "a", ChildJobID: "child-a",
					ArtifactRef:   "artifact-1", ArtifactSHA256: strings.Repeat("b", 64), ArtifactSetSHA256: strings.Repeat("e", 64),
					ArtifactCount: 1, ArtifactRefs: []VerificationArtifactRef{{Ref: "artifact-1", SHA256: strings.Repeat("b", 64)}},
					Criterion:     "tests pass", Command: "go",
					Executor:      "*local.Executor", Isolated: false, Status: "passed", ExitCode: 0,
					StdoutSHA256:  strings.Repeat("c", 64), StderrSHA256: strings.Repeat("d", 64),
					StartedAt:     time.Unix(12, 0), FinishedAt: time.Unix(13, 0)},
				{ID: "verification-2", ParentJobID: "parent", ToolCallID: "call-first", TaskID: "a", ChildJobID: "child-a",
					ArtifactRef: "artifact-1", ArtifactSHA256: strings.Repeat("b", 64), Criterion: "tests pass", Command: "go test",
					Executor:    "*local.Executor", Isolated: false, Status: "running", ExitCode: -1,
					StartedAt:   time.Unix(14, 0)},
			}},
	}
	log := memoryLog{
		"parent": {
			event(t, "parent", 0, api.EventUserInput, map[string]any{"text": "private prompt"}),
			event(t, "parent", 1, api.EventModelCall, map[string]any{
				"request":  api.Request{},
				"response": api.Response{ToolCalls: []api.ToolCall{{ID: "call-first"}}},
			}),
			event(t, "parent", 2, api.EventToolAttemptStarted, map[string]any{"id": "call-first", "name": "delegate_tasks", "args": "private args"}),
			event(t, "parent", 3, api.EventToolCall, map[string]any{"id": "call-first", "name": "delegate_tasks", "result": "private result", "executed": true, "completed": true}),
			event(t, "parent", 4, api.EventToolAttemptStarted, map[string]any{"id": "call-later", "name": "delegate_tasks"}),
		},
		"child-a": {event(t, "child-a", 0, api.EventUserInput, map[string]any{"text": "private child prompt"})},
		"child-b": {},
	}
	builder := Builder{Store: memoryStore{jobs: map[string]Job{"parent": parent, "child-a": childA, "child-b": childB}, invocations: invocations}, Log: log}
	view, err := builder.Build(ctx, "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Delegations) != 2 || view.Delegations[0].ToolCallID != "call-first" || view.Delegations[1].ToolCallID != "call-later" {
		t.Fatalf("delegations are not ordered by parent event sequence: %#v", view.Delegations)
	}
	if view.Delegations[0].EventSeq == nil || *view.Delegations[0].EventSeq != 2 {
		t.Fatalf("first invocation event sequence = %#v", view.Delegations[0].EventSeq)
	}
	if len(view.Delegations[0].Children) != 1 || view.Delegations[0].Children[0].Execution.Report == nil {
		t.Fatalf("completed child report missing: %#v", view.Delegations[0].Children)
	}
	if got := view.Delegations[0].Children[0].Reviews; len(got) != 1 || got[0].ID != "review-1" || got[0].Outcome != "accepted" ||
		got[0].VerificationID != "verification-1" || got[0].ArtifactSetSHA256 != strings.Repeat("e", 64) {
		t.Fatalf("durable Child review missing from execution projection: %#v", got)
	}
	if got := view.Delegations[0].Children[0].Verifications; len(got) != 2 ||
		got[0].ID != "verification-1" || got[0].Status != "passed" ||
		got[1].ID != "verification-2" || got[1].Status != "running" ||
		!got[1].FinishedAt.IsZero() || got[0].Isolated || got[0].ArtifactSHA256 != strings.Repeat("b", 64) ||
		got[0].ArtifactSetSHA256 != strings.Repeat("e", 64) || got[0].ArtifactCount != 1 {
		t.Fatalf("completed and unresolved executor verifications missing from execution projection: %#v", got)
	}
	if len(view.Events) != 5 || len(view.Delegations[1].Children[0].Events) != 0 {
		t.Fatalf("event history was not reconstructed")
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private prompt", "private args", "private result", "private child prompt"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("execution view leaked raw event content %q", secret)
		}
	}
	if len(view.IntegrityIssues) != 0 {
		t.Fatalf("unexpected integrity issues: %v", view.IntegrityIssues)
	}
	if len(view.UnresolvedAttempts) != 1 || view.UnresolvedAttempts[0].ToolCallID != "call-later" {
		t.Fatalf("unknown tool side effect was not preserved as unresolved: %#v", view.UnresolvedAttempts)
	}
}

func TestBuildRejectsReviewOutsideVerificationArtifactManifest(t *testing.T) {
	parent := Job{ID: "parent", Status: "done"}
	child := Job{ID: "child", Status: "done"}
	digest := strings.Repeat("a", 64)
	setDigest := strings.Repeat("b", 64)
	invocation := Invocation{
		ParentJobID: "parent", ToolCallID: "call", PlanVersion: delegation.ContractVersion, TaskCount: 1,
		Executions:  []delegation.Execution{{
			ParentJobID: "parent", ToolCallID: "call",
			Task:        delegation.Task{ID: "task", Agent: "coder", Objective: "build"},
			ChildJobID:  "child", Status: delegation.ExecutionCompleted,
		}},
		Verifications: []Verification{{
			ID:           "verification", ParentJobID: "parent", ToolCallID: "call", TaskID: "task", ChildJobID: "child",
			ArtifactRef:  "member-artifact", ArtifactSHA256: digest, ArtifactSetSHA256: setDigest, ArtifactCount: 1,
			ArtifactRefs: []VerificationArtifactRef{{Ref: "member-artifact", SHA256: digest}},
			Criterion:    "tests pass", Command: "go test", Executor: "local", Status: "passed", ExitCode: 0,
			StartedAt:    time.Unix(1, 0), FinishedAt: time.Unix(2, 0),
		}},
		Reviews: []Review{{
			ID:                "review", ParentJobID: "parent", ToolCallID: "call", TaskID: "task", ChildJobID: "child",
			ArtifactRef:       "foreign-artifact", ArtifactSHA256: digest, VerificationID: "verification",
			ArtifactSetSHA256: setDigest, Criterion: "tests pass", Outcome: "accepted",
		}},
	}
	log := memoryLog{
		"parent": {event(t, "parent", 0, api.EventToolAttemptStarted, map[string]any{"id": "call", "name": "delegate_tasks"})},
		"child":  {},
	}
	_, err := (Builder{
		Store: memoryStore{jobs: map[string]Job{"parent": parent, "child": child}, invocations: []Invocation{invocation}},
		Log:   log,
	}).Build(context.Background(), "parent")
	if err == nil || !strings.Contains(err.Error(), "outside its verification manifest") {
		t.Fatalf("review outside verification manifest was not rejected: %v", err)
	}
}

func TestBuildPreservesParentChildTraceCorrelation(t *testing.T) {
	parent := Job{ID: "parent", Task: "coordinate", Status: "running"}
	child := Job{ID: "child", Task: "implement", Status: "done"}
	invocation := Invocation{
		ParentJobID: "parent", ToolCallID: "delegate-call",
		PlanVersion: delegation.ContractVersion, TaskCount: 1,
		Executions:  []delegation.Execution{{
			ParentJobID: "parent", ToolCallID: "delegate-call",
			Task:        delegation.Task{ID: "task-1", Agent: "coder", Objective: "implement"},
			ChildJobID:  "child", Status: delegation.ExecutionCompleted,
			Report:      &delegation.Report{Version: delegation.ContractVersion, TaskID: "task-1",
				Agent: "coder", Status: delegation.ReportCompleted, Summary: "done"},
		}},
	}
	parentEvent := event(t, "parent", 0, api.EventToolAttemptStarted, map[string]any{"id": "delegate-call", "name": "delegate_tasks"})
	parentEvent.TraceID, parentEvent.SpanID = "trace-shared", "span-parent"
	childEvent := event(t, "child", 0, api.EventUserInput, map[string]any{"text": "private"})
	childEvent.TraceID, childEvent.SpanID = "trace-shared", "span-child"
	log := memoryLog{"parent": {parentEvent}, "child": {childEvent}}
	view, err := (Builder{
		Store: memoryStore{jobs: map[string]Job{"parent": parent, "child": child}, invocations: []Invocation{invocation}},
		Log:   log,
	}).Build(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Events) != 1 || view.Events[0].TraceID != "trace-shared" || view.Events[0].SpanID != "span-parent" {
		t.Fatalf("parent event correlation was not projected: %+v", view.Events)
	}
	if len(view.Delegations) != 1 || len(view.Delegations[0].Children) != 1 {
		t.Fatalf("delegation projection missing: %+v", view.Delegations)
	}
	childEvents := view.Delegations[0].Children[0].Events
	if len(childEvents) != 1 || childEvents[0].TraceID != "trace-shared" || childEvents[0].SpanID != "span-child" {
		t.Fatalf("child event correlation was not projected: %+v", childEvents)
	}
	if view.Events[0].SpanID == childEvents[0].SpanID {
		t.Fatal("parent and child events must retain distinct span identities")
	}
}

func TestBuildReportsMissingChildJobWithoutInventingSuccess(t *testing.T) {
	invocation := Invocation{ParentJobID: "parent", ToolCallID: "call-1", PlanVersion: delegation.ContractVersion, TaskCount: 1, Executions: []delegation.Execution{{
		ParentJobID: "parent", ToolCallID: "call-1",
		Task:        delegation.Task{ID: "task-1", Agent: "researcher", Objective: "research"},
		ChildJobID:  "missing-child", Status: delegation.ExecutionRunning,
	}}}
	log := memoryLog{"parent": {event(t, "parent", 0, api.EventToolAttemptStarted, map[string]any{"id": "call-1", "name": "delegate_tasks"})}}
	view, err := (Builder{Store: memoryStore{jobs: map[string]Job{"parent": {ID: "parent", Status: "running"}}, invocations: []Invocation{invocation}}, Log: log}).Build(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.IntegrityIssues) != 1 || view.Delegations[0].Children[0].Job != nil {
		t.Fatalf("missing child job was not surfaced as an integrity issue: %#v", view)
	}
}

func TestBuildAllowsReservedChildBeforeSchedulerMaterializesJob(t *testing.T) {
	invocation := Invocation{ParentJobID: "parent", ToolCallID: "call-planned",
		PlanVersion: delegation.ContractVersion, TaskCount: 1,
		Executions:  []delegation.Execution{{
			ParentJobID: "parent", ToolCallID: "call-planned",
			Task:        delegation.Task{ID: "task-1", Agent: "researcher", Objective: "research"},
			ChildJobID:  "reserved-child", Status: delegation.ExecutionPlanned,
		}},
	}
	log := memoryLog{"parent": {event(t, "parent", 0, api.EventToolAttemptStarted, map[string]any{"id": "call-planned", "name": "delegate_tasks"})}}
	view, err := (Builder{Store: memoryStore{jobs: map[string]Job{"parent": {ID: "parent", Status: "running"}}, invocations: []Invocation{invocation}}, Log: log}).Build(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.IntegrityIssues) != 0 || view.Delegations[0].Children[0].Job != nil {
		t.Fatalf("reserved planned child was incorrectly treated as corruption: %#v", view)
	}
}

func TestBuildRejectsCorruptSessionOrderingAndMalformedPayload(t *testing.T) {
	parent := Job{ID: "parent", Status: "running"}
	store := memoryStore{jobs: map[string]Job{"parent": parent}}
	t.Run("duplicate sequence", func(t *testing.T) {
		log := memoryLog{"parent": {
			event(t, "parent", 1, api.EventUserInput, map[string]any{}),
			event(t, "parent", 1, api.EventUserInput, map[string]any{}),
		}}
		if _, err := (Builder{Store: store, Log: log}).Build(context.Background(), "parent"); err == nil {
			t.Fatal("expected non-monotonic event sequence error")
		}
	})
	t.Run("malformed known payload", func(t *testing.T) {
		log := memoryLog{"parent": {{SessionID: "parent", Seq: 0, Kind: api.EventToolCall, Payload: json.RawMessage("{")}}}
		if _, err := (Builder{Store: store, Log: log}).Build(context.Background(), "parent"); err == nil {
			t.Fatal("expected malformed event payload error")
		}
	})
}

func TestBuildRequiresExistingParentAndReadDependencies(t *testing.T) {
	if _, err := (Builder{}).Build(context.Background(), "parent"); err == nil {
		t.Fatal("expected missing read dependencies error")
	}
	if _, err := (Builder{Store: memoryStore{}, Log: memoryLog{}}).Build(context.Background(), "missing"); err == nil {
		t.Fatal("expected missing parent error")
	}
}

func TestSummarizeModelCallProjectsUsageWithoutModelContent(t *testing.T) {
	usage := api.Usage{
		Prompt:    120, Completion: 30, TokenUsageAvailable: true,
		CacheHit:  80, CacheMiss: 40, CacheUsageAvailable: true,
		Reasoning: 12, ReasoningUsageAvailable: true,
	}
	event := event(t, "job-1", 1, api.EventModelCall, map[string]any{
		"request":  api.Request{Messages: []api.Message{{Role: "user", Content: "private prompt"}}},
		"response": api.Response{Content: "private model response", Usage: usage, Model: "test-model"},
	})
	got, err := summarizeEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	if got.Usage != usage {
		t.Fatalf("usage projection = %+v, want %+v", got.Usage, usage)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private prompt", "private model response"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("model event projection leaked %q", secret)
		}
	}
}

func TestBuildRejectsNonHexReviewArtifactDigest(t *testing.T) {
	invocation := Invocation{
		ParentJobID: "parent", ToolCallID: "call-1",
		PlanVersion: delegation.ContractVersion, TaskCount: 1,
		Executions:  []delegation.Execution{{
			ParentJobID: "parent", ToolCallID: "call-1",
			Task:        delegation.Task{ID: "task-1", Agent: "researcher", Objective: "research",
				AcceptanceCriteria: []string{"source checked"}},
			ChildJobID: "child", Status: delegation.ExecutionRunning,
		}},
		Reviews: []Review{{
			ID:             "review-1", ParentJobID: "parent", ToolCallID: "call-1",
			TaskID:         "task-1", ChildJobID: "child", ArtifactRef: "artifact-1",
			ArtifactSHA256: strings.Repeat("z", 64), Criterion: "source checked",
			Outcome:        "accepted", Evidence: "reviewed",
		}},
	}
	store := memoryStore{
		jobs: map[string]Job{
			"parent": {ID: "parent", Status: "running"},
			"child":  {ID: "child", Status: "running"},
		},
		invocations: []Invocation{invocation},
	}
	log := memoryLog{"parent": {
		event(t, "parent", 0, api.EventToolAttemptStarted, map[string]any{"id": "call-1", "name": "delegate_tasks"}),
	}}
	if _, err := (Builder{Store: store, Log: log}).Build(context.Background(), "parent"); err == nil ||
		!strings.Contains(err.Error(), "malformed artifact SHA-256") {
		t.Fatalf("expected malformed review digest rejection, got %v", err)
	}
}
