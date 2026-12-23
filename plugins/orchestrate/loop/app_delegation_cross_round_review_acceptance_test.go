package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestParentReviewsArtifactAndDelegatesTargetedSecondRound(t *testing.T) {
	base := t.TempDir()
	parentRoot := filepath.Join(base, "parent")
	if err := os.MkdirAll(parentRoot, 0o700); err != nil {
		t.Fatalf("create Parent workspace: %v", err)
	}
	dbPath := filepath.Join(base, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	defer func() { _ = store.Close() }()

	const workspaceID = "workspace-cross-round-review"
	const criterion = "The deliverable includes retry validation."
	const finalAnswer = "The second-round artifact passed Parent review."

	host := plugin.NewHost()
	for _, def := range []api.AgentDef{
		{Name: "parent", Route: "parent", System: "You are the accountable main Agent.", MaxSteps: 12},
		{Name: "worker", Route: "worker", System: "Produce the requested artifact.", MaxSteps: 6, Tools: []string{"write_file", "capture_artifact"}},
	} {
		if err := host.Slots.Provide(api.SlotAgentDef, def.Name, def); err != nil {
			t.Fatalf("register AgentDef %q: %v", def.Name, err)
		}
	}

	toolCall := func(id, name string, args any) api.ToolCall {
		raw, marshalErr := json.Marshal(args)
		if marshalErr != nil {
			t.Fatalf("marshal %s arguments: %v", name, marshalErr)
		}
		return api.ToolCall{
			ID: id, Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: name, Arguments: string(raw)},
		}
	}
	planArgs := func(objective string) string {
		raw, marshalErr := json.Marshal(struct {
			Plan delegation.Plan `json:"plan"`
		}{Plan: delegation.Plan{
			Version: delegation.ContractVersion,
			Tasks: []delegation.Task{{
				ID: "deliver", Agent: "worker", Objective: objective,
				AcceptanceCriteria: []string{criterion},
			}},
		}})
		if marshalErr != nil {
			t.Fatalf("marshal delegation plan: %v", marshalErr)
		}
		return string(raw)
	}
	lastTool := func(req api.Request) (api.Message, bool) {
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "tool" {
				return req.Messages[i], true
			}
		}
		return api.Message{}, false
	}
	reportArtifactRef := func(req api.Request) (string, error) {
		message, ok := lastTool(req)
		if !ok {
			return "", fmt.Errorf("parent did not receive a delegation report")
		}
		var reports []delegation.Report
		if err := json.Unmarshal([]byte(message.Content), &reports); err != nil {
			return "", fmt.Errorf("decode child reports %q: %w", message.Content, err)
		}
		if len(reports) != 1 || reports[0].Status != delegation.ReportCompleted || len(reports[0].Artifacts) != 1 {
			return "", fmt.Errorf("unexpected child report: %+v", reports)
		}
		return reports[0].Artifacts[0].Ref, nil
	}

	parentCalls := 0
	var firstRef, secondRef string
	llm := router.New()
	if err := llm.Apply(router.Config{
		Providers: map[string]router.ChatFunc{
			"mock": func(_ context.Context, _, model string, req api.Request) (*api.Response, error) {
				if model == "parent-model" {
					parentCalls++
					hasTool := func(name string) bool {
						for _, item := range req.Tools {
							if item.Function.Name == name {
								return true
							}
						}
						return false
					}
					for _, name := range []string{"delegate_tasks", "read_child_artifact", "review_child_artifact"} {
						if !hasTool(name) {
							return nil, fmt.Errorf("parent is missing %s", name)
						}
					}
					switch parentCalls {
					case 1:
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("delegate-round-one", "delegate_tasks", json.RawMessage(planArgs("first-round: produce a baseline implementation"))),
						}}, nil
					case 2:
						var err error
						firstRef, err = reportArtifactRef(req)
						if err != nil {
							return nil, err
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("read-round-one", "read_child_artifact", map[string]string{"ref": firstRef}),
						}}, nil
					case 3:
						message, ok := lastTool(req)
						if !ok || !strings.Contains(message.Content, "baseline implementation without retry validation") {
							return nil, fmt.Errorf("Parent did not inspect the first-round artifact: %+v", message)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("review-round-one", "review_child_artifact", map[string]string{
								"task_id": "deliver", "ref": firstRef, "criterion": criterion,
								"outcome": "needs_work", "evidence": "The baseline omits retry validation.",
							}),
						}}, nil
					case 4:
						message, ok := lastTool(req)
						if !ok || !strings.Contains(message.Content, `"outcome":"needs_work"`) {
							return nil, fmt.Errorf("Parent did not receive the needs_work review receipt before interruption: %+v", message)
						}
						// Simulate a process/provider interruption after the review receipt
						// is durably recorded, but before the Parent starts round two.
						return nil, fmt.Errorf("simulated interruption after first-round review")
					case 5:
						message, ok := lastTool(req)
						if !ok || !strings.Contains(message.Content, `"outcome":"needs_work"`) {
							return nil, fmt.Errorf("resumed Parent did not receive the durable needs_work review receipt: %+v", message)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("delegate-round-two", "delegate_tasks", json.RawMessage(planArgs("second-round: add retry validation to the baseline"))),
						}}, nil
					case 6:
						var err error
						secondRef, err = reportArtifactRef(req)
						if err != nil {
							return nil, err
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("read-round-two", "read_child_artifact", map[string]string{"ref": secondRef}),
						}}, nil
					case 7:
						message, ok := lastTool(req)
						if !ok || !strings.Contains(message.Content, "implementation with retry validation") {
							return nil, fmt.Errorf("Parent did not inspect the second-round artifact: %+v", message)
						}
						return &api.Response{Model: model, ToolCalls: []api.ToolCall{
							toolCall("review-round-two", "review_child_artifact", map[string]string{
								"task_id": "deliver", "ref": secondRef, "criterion": criterion,
								"outcome": "accepted", "evidence": "The required retry validation is present.",
							}),
						}}, nil
					case 8:
						message, ok := lastTool(req)
						if !ok || !strings.Contains(message.Content, `"outcome":"accepted"`) {
							return nil, fmt.Errorf("Parent did not receive the accepted review receipt: %+v", message)
						}
						return &api.Response{Model: model, Content: finalAnswer}, nil
					default:
						return nil, fmt.Errorf("unexpected Parent model call %d", parentCalls)
					}
				}

				if model != "worker-model" {
					return nil, fmt.Errorf("unexpected model %q", model)
				}
				lastCallID := ""
				secondRound := false
				for _, message := range req.Messages {
					if message.Role == "tool" {
						lastCallID = message.ToolCallID
					}
					if message.Role == "user" && strings.Contains(message.Content, "second-round") {
						secondRound = true
					}
				}
				suffix := "first"
				body := "baseline implementation without retry validation"
				if secondRound {
					suffix = "second"
					body = "baseline implementation with retry validation"
				}
				switch lastCallID {
				case "write-" + suffix:
					return &api.Response{Model: model, ToolCalls: []api.ToolCall{
						toolCall("capture-"+suffix, "capture_artifact", map[string]string{"path": "deliverable.txt"}),
					}}, nil
				case "capture-" + suffix:
					return &api.Response{Model: model, Content: "artifact written and captured"}, nil
				case "":
					return &api.Response{Model: model, ToolCalls: []api.ToolCall{
						toolCall("write-"+suffix, "write_file", map[string]string{"path": "deliverable.txt", "content": body}),
					}}, nil
				default:
					return nil, fmt.Errorf("unexpected %s-round child tool result %q", suffix, lastCallID)
				}
			},
		},
		Keys: map[string][]keypool.KeyEntry{"mock": {{ID: "mock-key", Value: "mock-key"}}},
		Models: map[string]router.ModelSpec{
			"parent-model": {Provider: "mock", Name: "parent-model"},
			"worker-model": {Provider: "mock", Name: "worker-model"},
		},
		Prices: map[string]router.Price{"parent-model": {}, "worker-model": {}},
		Routes: map[string][]string{
			"default": {"parent-model"}, "parent": {"parent-model"}, "worker": {"worker-model"},
		},
	}); err != nil {
		t.Fatalf("configure Mock Provider router: %v", err)
	}

	app := &App{
		WorkspaceID: workspaceID, WorkspacePath: parentRoot,
		Host: host, Router: llm, Store: store, EventLog: store,
		Gate: perm.NewGate(perm.PersonalIdentity()), Sess: session.NewRegistry(),
		JobLock: mustTestJobLock(t, dbPath), MaxConcurrentChildren: 1,
		BuildChildTools: func(_ context.Context, childJobID, agentName, _ string) (map[string]*api.Tool, error) {
			if agentName != "worker" {
				return nil, fmt.Errorf("unexpected child Agent %q", agentName)
			}
			childRoot := filepath.Join(base, "children", childJobID)
			if err := os.MkdirAll(childRoot, 0o700); err != nil {
				return nil, err
			}
			if err := store.SetJobExecutionPath(childJobID, childRoot); err != nil {
				return nil, err
			}
			write := &api.Tool{
				Name: "write_file", Schema: `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`,
				Idempotent: true, Declared: true, DefaultAction: api.Allow,
				Fn: func(_ context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Path    string `json:"path"`
						Content string `json:"content"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					if filepath.Base(input.Path) != input.Path || input.Path == "." || input.Path == ".." {
						return "", fmt.Errorf("write path must be a plain filename")
					}
					if err := os.WriteFile(filepath.Join(childRoot, input.Path), []byte(input.Content), 0o600); err != nil {
						return "", err
					}
					return "written", nil
				},
			}
			capture := &api.Tool{
				Name: "capture_artifact", Schema: `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`,
				Declared: true, DefaultAction: api.Allow,
				Fn: func(toolCtx context.Context, raw json.RawMessage) (string, error) {
					var input struct {
						Path string `json:"path"`
					}
					if err := json.Unmarshal(raw, &input); err != nil {
						return "", err
					}
					ref, err := store.CaptureArtifactFromWorkspace(toolCtx, childRoot, sqlite.ArtifactCapture{
						WorkspaceID: workspaceID, RefID: "artifact-" + childJobID, JobID: childJobID,
						SourcePath: input.Path, FileName: filepath.Base(input.Path), MaxBytes: 1024,
					})
					if err != nil {
						return "", err
					}
					encoded, err := json.Marshal(ref)
					return string(encoded), err
				},
			}
			return map[string]*api.Tool{"write_file": write, "capture_artifact": capture}, nil
		},
		CollectChildArtifacts: func(ctx context.Context, childJobID string) ([]delegation.Artifact, error) {
			hits, err := store.SearchArtifacts(ctx, workspaceID, childJobID, 100)
			if err != nil {
				return nil, err
			}
			out := make([]delegation.Artifact, 0, len(hits))
			for _, hit := range hits {
				if hit.Ref.JobID == childJobID {
					out = append(out, delegation.Artifact{Kind: "file", Ref: hit.Ref.ID})
				}
			}
			return out, nil
		},
		ReadChildArtifact: func(ctx context.Context, refID string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			ref, payload, err := store.ReadArtifact(ctx, workspaceID, refID, 128<<10)
			if err != nil {
				return "", err
			}
			owned, err := store.IsDelegatedChildOf(parentJobID, ref.JobID)
			if err != nil {
				return "", err
			}
			if !owned {
				return "", fmt.Errorf("artifact is not owned by a direct Child of Parent %q", parentJobID)
			}
			return string(payload), nil
		},
		RecordChildReview: func(ctx context.Context, taskID, refID, criterion, outcome, evidence string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			review, err := store.RecordDelegationReview(ctx, "review-"+refID, parentJobID, taskID, refID, criterion, outcome, evidence)
			if err != nil {
				return "", err
			}
			encoded, err := json.Marshal(review)
			return string(encoded), err
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = app.RunTaskWithID(ctx, "parent-job-cross-round-review", "parent",
		"deliver an implementation, inspect its artifact, request a targeted correction, and verify the revised artifact")
	if err == nil || !strings.Contains(err.Error(), "simulated interruption after first-round review") {
		t.Fatalf("RunTaskWithID error = %v, want simulated interruption after durable first-round review", err)
	}
	status, statusErr := store.JobStatus("parent-job-cross-round-review")
	if statusErr != nil || status != "failed" {
		t.Fatalf("Parent status after interruption = %q, err=%v; want failed", status, statusErr)
	}

	// Reconstruct the Store and App as a new process would. Resume must replay
	// the durable needs_work receipt and start a distinct second delegation.
	if err := store.Close(); err != nil {
		t.Fatalf("close SQLite store after interruption: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen SQLite store for Parent Resume: %v", err)
	}
	app.Store, app.EventLog = store, store
	app.JobLock = mustTestJobLock(t, dbPath)
	app.Sess = session.NewRegistry()

	result, err := app.Resume(ctx, "parent-job-cross-round-review")
	if err != nil {
		t.Fatalf("Resume Parent after cross-round interruption: %v", err)
	}
	if result != finalAnswer {
		t.Fatalf("resumed Parent final answer = %q, want %q", result, finalAnswer)
	}
	if parentCalls != 8 {
		t.Fatalf("Parent model calls = %d, want 8 (including one interrupted attempt)", parentCalls)
	}
	if firstRef == "" || secondRef == "" || firstRef == secondRef {
		t.Fatalf("round artifact refs are not distinct: first=%q second=%q", firstRef, secondRef)
	}

	var parentJobID string
	if err := store.DB.QueryRow("SELECT id FROM jobs WHERE task=?", "deliver an implementation, inspect its artifact, request a targeted correction, and verify the revised artifact").Scan(&parentJobID); err != nil {
		t.Fatalf("load Parent Job ID: %v", err)
	}

	// Reopen SQLite before checking durable reports, review decisions, artifacts,
	// and the parent event timeline. This proves both rounds survive process-style
	// store reconstruction rather than only remaining in in-memory test state.
	if err := store.Close(); err != nil {
		t.Fatalf("close SQLite store before replay: %v", err)
	}
	store, err = sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen SQLite store: %v", err)
	}

	type roundEvidence struct {
		toolCallID string
		outcome    string
		ref        string
	}
	rounds := []roundEvidence{
		{toolCallID: "delegate-round-one", outcome: "needs_work", ref: firstRef},
		{toolCallID: "delegate-round-two", outcome: "accepted", ref: secondRef},
	}
	var firstChildJobID, secondChildJobID, firstDigest, secondDigest string
	for i, round := range rounds {
		executions, err := store.ListDelegationExecutions(parentJobID, round.toolCallID)
		if err != nil || len(executions) != 1 || executions[0].Report == nil {
			t.Fatalf("durable executions for %s = %+v, err=%v", round.toolCallID, executions, err)
		}
		execution := executions[0]
		if execution.Report.Status != delegation.ReportCompleted || len(execution.Report.Artifacts) != 1 || execution.Report.Artifacts[0].Ref != round.ref {
			t.Fatalf("durable report for %s lost its artifact: %+v", round.toolCallID, execution.Report)
		}
		reviews, err := store.ListDelegationReviews(parentJobID, round.toolCallID, "deliver")
		if err != nil || len(reviews) != 1 {
			t.Fatalf("durable reviews for %s = %+v, err=%v", round.toolCallID, reviews, err)
		}
		review := reviews[0]
		if review.Outcome != round.outcome || review.ArtifactRef != round.ref ||
			review.ChildJobID != execution.ChildJobID || review.ToolCallID != round.toolCallID ||
			review.ArtifactSHA256 == "" || review.Criterion != criterion {
			t.Fatalf("review provenance for %s = %+v; execution=%+v", round.toolCallID, review, execution)
		}
		if i == 0 {
			firstChildJobID, firstDigest = execution.ChildJobID, review.ArtifactSHA256
		} else {
			secondChildJobID, secondDigest = execution.ChildJobID, review.ArtifactSHA256
		}
	}
	if firstChildJobID == secondChildJobID || firstDigest == secondDigest {
		t.Fatalf("round identities or artifact digests were reused: child=%q/%q digest=%q/%q",
			firstChildJobID, secondChildJobID, firstDigest, secondDigest)
	}

	events, err := (eventlog.StoreAdapter{Backend: store}).Load(ctx, parentJobID)
	if err != nil {
		t.Fatalf("reload Parent EventLog: %v", err)
	}
	replayed, err := eventlog.Replay(events)
	if err != nil {
		t.Fatalf("replay Parent EventLog: %v", err)
	}
	if !replayed.Complete || replayed.FinalAnswer != finalAnswer {
		t.Fatalf("replayed Parent completion = complete:%v answer:%q", replayed.Complete, replayed.FinalAnswer)
	}
	expectedCalls := []string{
		"delegate-round-one", "read-round-one", "review-round-one",
		"delegate-round-two", "read-round-two", "review-round-two",
	}
	positions := make(map[string]int, len(expectedCalls))
	for i, message := range replayed.Messages {
		if message.Role == "tool" {
			for _, callID := range expectedCalls {
				if message.ToolCallID == callID {
					positions[callID] = i
				}
			}
		}
	}
	lastPosition := -1
	for _, callID := range expectedCalls {
		position, ok := positions[callID]
		if !ok || position <= lastPosition {
			t.Fatalf("Parent replay lost or reordered tool result %q: positions=%v", callID, positions)
		}
		lastPosition = position
	}
}
