package refine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/session"
)

// scriptedVerifier returns a pre-scripted sequence of Verdicts, one per call, so tests can
// drive the exact round-by-round behavior of Loop.Run without a real model.
type scriptedVerifier struct {
	verdicts []Verdict
	errs     []error
	calls    int
}

func (v *scriptedVerifier) Verify(ctx context.Context, task, output string) (Verdict, error) {
	i := v.calls
	v.calls++
	var err error
	if i < len(v.errs) {
		err = v.errs[i]
	}
	if i < len(v.verdicts) {
		return v.verdicts[i], err
	}
	return v.verdicts[len(v.verdicts)-1], err
}

// newGeneratorAgent builds a minimal real *session.Agent whose Call always succeeds with a
// scripted response -- session.Agent isn't an interface, so refine.Loop tests need a real
// instance, but it's safe to use one with no tools/gate/hooks since the responses here never
// include ToolCalls.
func newGeneratorAgent(outputs []string) *session.Agent {
	i := 0
	return &session.Agent{
		Def: api.AgentDef{System: "you are a generator", MaxSteps: 5},
		Call: func(ctx context.Context, req api.Request) (*api.Response, error) {
			out := outputs[i]
			if i < len(outputs)-1 {
				i++
			}
			return &api.Response{Content: out, Model: "gen-model"}, nil
		},
	}
}

func TestLoopRunPassesOnFirstRound(t *testing.T) {
	gen := newGeneratorAgent([]string{"final answer"})
	verifier := &scriptedVerifier{verdicts: []Verdict{{Approved: true, Score: 95}}}
	loop := &Loop{Params: Params{MaxRounds: 3, PassScore: 80}, Generator: gen, Verifier: verifier}

	out, rounds, err := loop.Run(context.Background(), "do the thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "final answer" {
		t.Errorf("expected output 'final answer', got %q", out)
	}
	if len(rounds) != 1 {
		t.Errorf("expected exactly 1 round when it passes immediately, got %d", len(rounds))
	}
}

func TestLoopRunRetriesUntilPass(t *testing.T) {
	gen := newGeneratorAgent([]string{"draft 1", "draft 2", "draft 3 (good)"})
	verifier := &scriptedVerifier{verdicts: []Verdict{
		{Approved: false, Score: 40, Issues: []string{"missing tests"}},
		{Approved: false, Score: 70, Issues: []string{"minor style issue"}},
		{Approved: true, Score: 90},
	}}
	loop := &Loop{Params: Params{MaxRounds: 5, PassScore: 80}, Generator: gen, Verifier: verifier}

	out, rounds, err := loop.Run(context.Background(), "do the thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "draft 3 (good)" {
		t.Errorf("expected final passing output, got %q", out)
	}
	if len(rounds) != 3 {
		t.Errorf("expected 3 rounds (2 failures + 1 pass), got %d", len(rounds))
	}
}

func TestLoopRunStopsAfterTwoStaleRounds(t *testing.T) {
	gen := newGeneratorAgent([]string{"draft 1", "draft 2", "draft 3", "draft 4"})
	// Score never improves after round 1: round 2 and 3 are both <= round 1's score,
	// so stale reaches 2 and Run should stop before round 4.
	verifier := &scriptedVerifier{verdicts: []Verdict{
		{Approved: false, Score: 60, Issues: []string{"x"}},
		{Approved: false, Score: 50, Issues: []string{"x"}},
		{Approved: false, Score: 50, Issues: []string{"x"}},
	}}
	loop := &Loop{Params: Params{MaxRounds: 10, PassScore: 80}, Generator: gen, Verifier: verifier}

	_, rounds, err := loop.Run(context.Background(), "do the thing")
	if err == nil {
		t.Fatal("expected an error since the loop never passes")
	}
	if len(rounds) != 3 {
		t.Errorf("expected exactly 3 rounds before giving up on staleness, got %d", len(rounds))
	}
}

func TestLoopRunReturnsBestOutputWhenRoundsExhausted(t *testing.T) {
	gen := newGeneratorAgent([]string{"draft 1 (best)", "draft 2 (worse)"})
	verifier := &scriptedVerifier{verdicts: []Verdict{
		{Approved: false, Score: 90, Issues: []string{"x"}}, // best
		{Approved: false, Score: 40, Issues: []string{"x"}}, // worse, triggers stale=1 then loop ends (MaxRounds=2)
	}}
	loop := &Loop{Params: Params{MaxRounds: 2, PassScore: 95}, Generator: gen, Verifier: verifier}

	out, _, err := loop.Run(context.Background(), "do the thing")
	if err == nil {
		t.Fatal("expected an error since the loop never reaches PassScore")
	}
	if out != "draft 1 (best)" {
		t.Errorf("expected the best-scoring round's output to be returned even on failure, got %q", out)
	}
}

func TestLoopRunRejectsMissingGeneratorOrVerifier(t *testing.T) {
	if _, _, err := (&Loop{Verifier: &scriptedVerifier{}}).Run(context.Background(), "x"); err == nil {
		t.Error("expected an error when Generator is nil")
	}
	if _, _, err := (&Loop{Generator: newGeneratorAgent([]string{"x"})}).Run(context.Background(), "x"); err == nil {
		t.Error("expected an error when Verifier is nil")
	}
}

func TestLoopRunOnRoundCallbackReceivesModelAlias(t *testing.T) {
	gen := newGeneratorAgent([]string{"final"})
	verifier := &scriptedVerifier{verdicts: []Verdict{{Approved: true, Score: 90}}}
	var gotModel string
	var gotScore int
	loop := &Loop{Params: Params{MaxRounds: 3, PassScore: 80}, Generator: gen, Verifier: verifier,
		OnRound: func(round, score int, approved bool, model string) {
			gotModel, gotScore = model, score
		}}
	if _, _, err := loop.Run(context.Background(), "x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotModel != "gen-model" {
		t.Errorf("expected OnRound to receive the real model alias 'gen-model', got %q", gotModel)
	}
	if gotScore != 90 {
		t.Errorf("expected OnRound to receive score 90, got %d", gotScore)
	}
}

func TestLoopRunDoesNotCallOnRoundWhenVerifyErrors(t *testing.T) {
	gen := newGeneratorAgent([]string{"draft 1", "draft 2"})
	verifier := &scriptedVerifier{
		verdicts: []Verdict{{}, {Approved: true, Score: 90}},
		errs:     []error{errors.New("verifier blew up"), nil},
	}
	called := 0
	loop := &Loop{Params: Params{MaxRounds: 3, PassScore: 80}, Generator: gen, Verifier: verifier,
		OnRound: func(round, score int, approved bool, model string) { called++ }}
	if _, _, err := loop.Run(context.Background(), "x"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 1 {
		t.Errorf("expected OnRound to be skipped for the round where Verify errored, got %d calls", called)
	}
}

func TestParseVerdictExtractsJSONFromSurroundingText(t *testing.T) {
	raw := `Here is my review:
{"approved": true, "score": 85, "issues": [], "suggest": ["consider renaming x"]}
Thanks!`
	v, err := ParseVerdict(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.Approved || v.Score != 85 || len(v.Suggest) != 1 {
		t.Errorf("unexpected parsed verdict: %+v", v)
	}
}

func TestParseVerdictNoJSONReturnsError(t *testing.T) {
	if _, err := ParseVerdict("no json here at all"); err == nil {
		t.Fatal("expected an error when no JSON object is present")
	}
}

func TestVerdictPass(t *testing.T) {
	cases := []struct {
		v    Verdict
		pass int
		want bool
	}{
		{Verdict{Approved: true, Score: 90}, 80, true},
		{Verdict{Approved: true, Score: 70}, 80, false},                        // below pass score
		{Verdict{Approved: false, Score: 95}, 80, false},                       // not approved
		{Verdict{Approved: true, Score: 95, Issues: []string{"x"}}, 80, false}, // has issues
	}
	for _, c := range cases {
		if got := c.v.Pass(c.pass); got != c.want {
			t.Errorf("Pass(%d) on %+v: expected %v, got %v", c.pass, c.v, c.want, got)
		}
	}
}

func TestLLMVerifierRetriesOnJSONParseFailure(t *testing.T) {
	calls := 0
	caller := func(ctx context.Context, req api.Request) (*api.Response, error) {
		calls++
		if calls == 1 {
			return &api.Response{Content: "not json"}, nil
		}
		return &api.Response{Content: `{"approved": true, "score": 88, "issues": [], "suggest": []}`}, nil
	}
	lv := LLMVerifier{Caller: caller, Criteria: "check it"}
	v, err := lv.Verify(context.Background(), "task", "output")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.Approved || v.Score != 88 {
		t.Errorf("unexpected verdict after retry: %+v", v)
	}
	if calls != 2 {
		t.Errorf("expected exactly 2 calls (1 failure + 1 retry), got %d", calls)
	}
}

func TestLLMVerifierGivesUpAfterTwoParseFailures(t *testing.T) {
	caller := func(ctx context.Context, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "still not json"}, nil
	}
	lv := LLMVerifier{Caller: caller, Criteria: "check it"}
	if _, err := lv.Verify(context.Background(), "task", "output"); err == nil {
		t.Fatal("expected an error after exhausting parse retries")
	}
}

func TestLLMVerifierPropagatesCallerError(t *testing.T) {
	caller := func(ctx context.Context, req api.Request) (*api.Response, error) {
		return nil, errors.New("model call failed")
	}
	lv := LLMVerifier{Caller: caller, Criteria: "check it"}
	if _, err := lv.Verify(context.Background(), "task", "output"); err == nil {
		t.Fatal("expected the caller's error to propagate")
	}
}

func TestChainStopsAtFirstRejectionAndTakesLowestScore(t *testing.T) {
	chain := Chain{
		stubVerifier{Verdict{Approved: true, Score: 90}},
		stubVerifier{Verdict{Approved: false, Score: 30, Issues: []string{"fails step 2"}}},
		stubVerifier{Verdict{Approved: true, Score: 100}}, // should never be reached
	}
	v, err := chain.Verify(context.Background(), "task", "output")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.Approved {
		t.Error("expected chain to be not-approved after the second verifier rejects")
	}
	if v.Score != 30 {
		t.Errorf("expected lowest score 30, got %d", v.Score)
	}
	if len(v.Issues) != 1 {
		t.Errorf("expected issues from the rejecting verifier to be included, got %v", v.Issues)
	}
}

func TestChainAllApprovedMergesEverything(t *testing.T) {
	chain := Chain{
		stubVerifier{Verdict{Approved: true, Score: 90, Suggest: []string{"a"}}},
		stubVerifier{Verdict{Approved: true, Score: 80, Suggest: []string{"b"}}},
	}
	v, err := chain.Verify(context.Background(), "task", "output")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.Approved || v.Score != 80 {
		t.Errorf("expected approved with the lowest score (80), got %+v", v)
	}
	if len(v.Suggest) != 2 {
		t.Errorf("expected suggestions from both verifiers merged, got %v", v.Suggest)
	}
}

// stubVerifier is a Verifier that always returns a fixed Verdict.
type stubVerifier struct{ v Verdict }

func (s stubVerifier) Verify(ctx context.Context, task, output string) (Verdict, error) {
	return s.v, nil
}

type refineCaptureLog struct {
	events []api.SessionEvent
}

func (l *refineCaptureLog) Append(_ context.Context, event api.SessionEvent) error {
	l.events = append(l.events, event)
	return nil
}

func (l *refineCaptureLog) Load(_ context.Context, sessionID string) ([]api.SessionEvent, error) {
	out := make([]api.SessionEvent, 0, len(l.events))
	for _, event := range l.events {
		if event.SessionID == sessionID {
			out = append(out, event)
		}
	}
	return out, nil
}

func TestLLMVerifierPersistsUsageForEveryAttempt(t *testing.T) {
	log := &refineCaptureLog{}
	calls := 0
	caller := func(context.Context, api.Request) (*api.Response, error) {
		calls++
		if calls == 1 {
			return &api.Response{
				Content: "not json",
				Usage:   api.Usage{Prompt: 5, Completion: 1, TokenUsageAvailable: true},
				Model:   "review-model",
			}, nil
		}
		return &api.Response{
			Content: `{"approved": true, "score": 88, "issues": [], "suggest": []}`,
			Usage:   api.Usage{Prompt: 7, Completion: 2, TokenUsageAvailable: true},
			Model:   "review-model",
		}, nil
	}
	verifier := LLMVerifier{Caller: caller, Log: eventlog.New(log, "review-job"), Criteria: "check it"}
	verdict, err := verifier.Verify(context.Background(), "task", "output")
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if !verdict.Approved || calls != 2 {
		t.Fatalf("verdict=%+v calls=%d, want approved after two attempts", verdict, calls)
	}
	var modelEvents []api.SessionEvent
	for _, event := range log.events {
		if event.Kind == api.EventModelCall {
			modelEvents = append(modelEvents, event)
		}
	}
	if len(modelEvents) != 2 {
		t.Fatalf("persisted verifier model-call events = %d, want 2", len(modelEvents))
	}
	var final struct {
		Response api.Response `json:"response"`
	}
	if err := json.Unmarshal(modelEvents[1].Payload, &final); err != nil {
		t.Fatalf("decode verifier model event: %v", err)
	}
	want := api.Usage{Prompt: 7, Completion: 2, TokenUsageAvailable: true}
	if final.Response.Usage != want {
		t.Fatalf("final verifier usage = %+v, want %+v", final.Response.Usage, want)
	}
}

func TestLoopRunDoesNotVerifyGeneratorResponseAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gen := newGeneratorAgent([]string{"late response"})
	original := gen.Call
	gen.Call = func(callCtx context.Context, req api.Request) (*api.Response, error) {
		resp, err := original(callCtx, req)
		cancel()
		return resp, err
	}
	verifier := &scriptedVerifier{verdicts: []Verdict{{Approved: true, Score: 100}}}
	loop := &Loop{Params: Params{MaxRounds: 2, PassScore: 80}, Generator: gen, Verifier: verifier}

	out, rounds, err := loop.Run(ctx, "task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if out != "" || len(rounds) != 0 || verifier.calls != 0 {
		t.Fatalf("canceled generation was accepted: out=%q rounds=%d verifier_calls=%d", out, len(rounds), verifier.calls)
	}
}

type cancelReturningVerifier struct {
	cancel context.CancelFunc
	calls  int
}

func (v *cancelReturningVerifier) Verify(context.Context, string, string) (Verdict, error) {
	v.calls++
	v.cancel()
	return Verdict{Approved: true, Score: 100}, nil
}

func TestLoopRunRejectsVerdictReturnedAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	verifier := &cancelReturningVerifier{cancel: cancel}
	loop := &Loop{Params: Params{MaxRounds: 2, PassScore: 80}, Generator: newGeneratorAgent([]string{"draft"}),
		Verifier: verifier}

	out, rounds, err := loop.Run(ctx, "task")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if out != "" || len(rounds) != 0 || verifier.calls != 1 {
		t.Fatalf("canceled verdict was accepted: out=%q rounds=%d verifier_calls=%d", out, len(rounds), verifier.calls)
	}
}

func TestLLMVerifierDoesNotRetryLateResponseAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	caller := func(context.Context, api.Request) (*api.Response, error) {
		calls++
		cancel()
		return &api.Response{Content: "not json"}, nil
	}
	verifier := LLMVerifier{Caller: caller, Criteria: "check it"}
	if _, err := verifier.Verify(ctx, "task", "output"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Verify() error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("provider calls = %d, want 1; canceled verifier must not issue JSON-repair retry", calls)
	}
}


func TestLoopRunPropagatesVerifierDeadlineExceeded(t *testing.T) {
	verifier := &scriptedVerifier{
		verdicts: []Verdict{{Approved: false, Score: 10}},
		errs:     []error{context.DeadlineExceeded},
	}
	loop := &Loop{Params: Params{MaxRounds: 3, PassScore: 80}, Generator: newGeneratorAgent([]string{"draft 1", "draft 2"}),
		Verifier: verifier}

	_, rounds, err := loop.Run(context.Background(), "task")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v, want context.DeadlineExceeded", err)
	}
	if len(rounds) != 0 || verifier.calls != 1 {
		t.Fatalf("deadline failure was treated as a review verdict: rounds=%d verifier_calls=%d", len(rounds), verifier.calls)
	}
}

func TestLoopRunPropagatesGeneratorDeadlineExceeded(t *testing.T) {
	gen := newGeneratorAgent([]string{"unused"})
	gen.Call = func(context.Context, api.Request) (*api.Response, error) {
		return nil, context.DeadlineExceeded
	}
	verifier := &scriptedVerifier{verdicts: []Verdict{{Approved: true, Score: 100}}}
	loop := &Loop{Params: Params{MaxRounds: 2, PassScore: 80}, Generator: gen, Verifier: verifier}

	_, rounds, err := loop.Run(context.Background(), "task")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v, want context.DeadlineExceeded", err)
	}
	if len(rounds) != 0 || verifier.calls != 0 {
		t.Fatalf("generator deadline failure advanced the loop: rounds=%d verifier_calls=%d", len(rounds), verifier.calls)
	}
}
