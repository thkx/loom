package router

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/llm/bandit"
	"github.com/thkx/loom/plugins/llm/budget"
	"github.com/thkx/loom/plugins/llm/keypool"
)

func newTestRouter(t *testing.T, chat ChatFunc) *Router {
	t.Helper()
	r := New()
	err := r.Apply(Config{
		Providers: map[string]ChatFunc{"p": chat},
		Keys:      map[string][]keypool.KeyEntry{"p": {{ID: "k1", Value: "key-1"}}},
		Models:    map[string]ModelSpec{"m1": {Provider: "p", Name: "model-1"}},
		Prices:    map[string]Price{"m1": {In: 0.1, Out: 0.2}},
		Routes:    map[string][]string{"default": {"m1"}},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	return r
}

func TestApplyRejectsEmptyDefaultRoute(t *testing.T) {
	r := New()
	err := r.Apply(Config{Routes: map[string][]string{}})
	if err == nil {
		t.Fatal("expected an error when routes.default is empty")
	}
}

func TestApplyRejectsModelWithUnknownProvider(t *testing.T) {
	r := New()
	err := r.Apply(Config{
		Models: map[string]ModelSpec{"m1": {Provider: "missing"}},
		Routes: map[string][]string{"default": {"m1"}},
	})
	if err == nil {
		t.Fatal("expected an error for a model referencing an unknown provider")
	}
}

func TestApplyRejectsInvalidModelPrices(t *testing.T) {
	invalid := []struct {
		name  string
		price Price
	}{
		{name: "negative input", price: Price{In: -0.1, Out: 0.2}},
		{name: "negative output", price: Price{In: 0.1, Out: -0.2}},
		{name: "NaN input", price: Price{In: math.NaN(), Out: 0.2}},
		{name: "infinite output", price: Price{In: 0.1, Out: math.Inf(1)}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			err := r.Apply(Config{
				Providers: map[string]ChatFunc{"p": func(context.Context, string, string, api.Request) (*api.Response, error) {
					return &api.Response{Content: "unused"}, nil
				}},
				Keys:   map[string][]keypool.KeyEntry{"p": {{ID: "k1", Value: "key-1"}}},
				Models: map[string]ModelSpec{"m1": {Provider: "p", Name: "model-1"}},
				Prices: map[string]Price{"m1": tc.price},
				Routes: map[string][]string{"default": {"m1"}},
			})
			if err == nil || !strings.Contains(err.Error(), "invalid token price") {
				t.Fatalf("expected invalid token price rejection, got %v", err)
			}
		})
	}
}

func TestApplyRejectsRouteWithUnknownModel(t *testing.T) {
	r := New()
	err := r.Apply(Config{Routes: map[string][]string{"default": {"missing-model"}}})
	if err == nil {
		t.Fatal("expected an error for a route referencing an unknown model")
	}
}

func TestDoReturnsResponseOnSuccess(t *testing.T) {
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "hello"}, nil
	})
	resp, err := r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Content != "hello" || resp.Model != "m1" {
		t.Errorf("unexpected response: %+v", resp)
	}
}

func TestDoFallsBackToDefaultRouteWhenUnknown(t *testing.T) {
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "ok"}, nil
	})
	_, err := r.Do(context.Background(), api.Request{Route: "nonexistent-route"})
	if err != nil {
		t.Fatalf("expected fallback to default route to succeed, got error: %v", err)
	}
}

func TestDoRetriesRetryableKeyErrorsUpToThreeAttempts(t *testing.T) {
	attempts := 0
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		attempts++
		return nil, &keypool.RetryableError{Status: 429, Err: errors.New("rate limited")}
	})
	_, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil {
		t.Fatal("expected an error when the only key keeps failing")
	}
	if attempts != 3 {
		t.Errorf("expected 3 attempts (one key, retried up to 3 times), got %d", attempts)
	}
}

func TestDoDoesNotReuseUnauthorizedOrExhaustedQuotaKey(t *testing.T) {
	for _, status := range []int{401, 402} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			attempts := 0
			r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
				attempts++
				return nil, &keypool.RetryableError{Status: status, Err: errors.New("key unavailable")}
			})
			_, err := r.Do(context.Background(), api.Request{Route: "default"})
			if err == nil {
				t.Fatal("expected provider error")
			}
			if attempts != 1 {
				t.Fatalf("provider attempts = %d, want 1 for status %d", attempts, status)
			}
		})
	}
}

func TestDoStopsRetryingOnNonRetryableError(t *testing.T) {
	attempts := 0
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		attempts++
		return nil, errors.New("not a RetryableError")
	})
	_, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if attempts != 1 {
		t.Errorf("expected exactly 1 attempt for a non-retryable error, got %d", attempts)
	}
}

func TestDoRetriesRotateAcrossMultipleKeysBeforeReusingOne(t *testing.T) {
	// 回归测试：callModel 的修复是"找不到任何可用 key 时才退回复用上一个"，不应该
	// 影响多 key 池子本来就有的轮换行为——这里验证两个 key 都健康时，第二次尝试换的
	// 是另一个 key，不是重复用第一个。
	r := New()
	var usedKeys []string
	err := r.Apply(Config{
		Providers: map[string]ChatFunc{"p": func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
			usedKeys = append(usedKeys, key)
			if len(usedKeys) == 1 {
				return nil, &keypool.RetryableError{Status: 429, Err: errors.New("rate limited")}
			}
			return &api.Response{Content: "ok"}, nil
		}},
		Keys:   map[string][]keypool.KeyEntry{"p": {{ID: "k1", Value: "key-1"}, {ID: "k2", Value: "key-2"}}},
		Models: map[string]ModelSpec{"m1": {Provider: "p", Name: "model-1"}},
		Prices: map[string]Price{"m1": {In: 0.1, Out: 0.2}},
		Routes: map[string][]string{"default": {"m1"}},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err != nil {
		t.Fatalf("expected the route to succeed on the second key, got error: %v", err)
	}
	if len(usedKeys) != 2 || usedKeys[0] == usedKeys[1] {
		t.Errorf("expected two different keys to be used, got %v", usedKeys)
	}
}

func TestDoBudgetDowngradeSkipsPolicyOrdering(t *testing.T) {
	r := New()
	err := r.Apply(Config{
		Providers: map[string]ChatFunc{"p": func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
			return &api.Response{Content: "x"}, nil
		}},
		Keys: map[string][]keypool.KeyEntry{"p": {{ID: "k1", Value: "key-1"}}},
		Models: map[string]ModelSpec{
			"cheap":     {Provider: "p", Name: "cheap-model"},
			"expensive": {Provider: "p", Name: "expensive-model"},
		},
		Prices: map[string]Price{"cheap": {Out: 0.1}, "expensive": {Out: 10}},
		Routes: map[string][]string{"default": {"expensive", "cheap"}},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	r.Budget = budget.New("job", 1.0, nil)
	// Spend 90% of the budget so Ratio() >= 0.8 triggers price-based downgrade sorting.
	if commit, resErr := r.Budget.Reserve(0.9); resErr == nil {
		commit(0.9)
	}
	var policyCalled bool
	r.Policy = &recordingPolicy{onOrder: func() { policyCalled = true }}
	resp, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Model != "cheap" {
		t.Errorf("expected budget downgrade to prefer the cheaper model first, got %s", resp.Model)
	}
	if policyCalled {
		t.Error("expected Policy.Order to be skipped when budget-downgraded")
	}
}

func TestFeedbackNoopWithoutPolicy(t *testing.T) {
	r := New()
	// Should not panic even though no Policy is configured.
	r.Feedback(context.Background(), "default", "m1", 1.0, 0.01, 1.0)
}

func TestWithNoClassifyPreventsClassifierRecursion(t *testing.T) {
	classifyCalls := 0
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "direct"}, nil
	})
	r.Classifier = bandit.NewClassifier(func(ctx context.Context, route string, msgs []bandit.Msg) (string, error) {
		classifyCalls++
		resp, err := r.Do(WithNoClassify(ctx), api.Request{Route: route})
		if err != nil {
			return "", err
		}
		return resp.Content, nil
	}, "default", 0)

	_, err := r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{
		{Role: "user", Content: "some task that does not match any classifier rule"},
	}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Exactly one classification attempt: WithNoClassify on the inner Do must have
	// prevented Do from calling the classifier again on itself.
	if classifyCalls != 1 {
		t.Errorf("expected exactly 1 classifier call (no recursive self-classification), got %d", classifyCalls)
	}
}

func TestDecisionLogWrittenAndFeedbackBackfills(t *testing.T) {
	sink := &memDecisionSink{}
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "ok"}, nil
	})
	r.Policy = bandit.NewLinUCB(nil)
	r.Decisions = sink

	_, err := r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{{Role: "user", Content: "x"}}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sink.written) != 1 {
		t.Fatalf("expected Do to write exactly 1 decision log, got %d", len(sink.written))
	}
	if sink.written[0].Action == "" || sink.written[0].Executed != "" {
		t.Errorf("expected the first write to have an Action but no Executed yet, got %+v", sink.written[0])
	}

	r.Feedback(context.Background(), "default", "m1", 0.9, 0.01, 1.0)
	if len(sink.written) != 2 {
		t.Fatalf("expected Feedback to write a second (backfilled) decision log, got %d writes", len(sink.written))
	}
	backfilled := sink.written[1]
	if backfilled.Executed != "m1" || backfilled.Quality != 0.9 {
		t.Errorf("expected backfilled log to have Executed=m1 Quality=0.9, got %+v", backfilled)
	}
	if backfilled.ID != sink.written[0].ID {
		t.Errorf("expected backfill to reuse the same decision ID, got %q vs %q", backfilled.ID, sink.written[0].ID)
	}
}

// recordingPolicy is a minimal bandit.Policy for tests that just need to know whether
// Order/Feedback were called.
type recordingPolicy struct {
	onOrder func()
}

func (p *recordingPolicy) Order(ctx context.Context, route string, cands []string) []string {
	if p.onOrder != nil {
		p.onOrder()
	}
	return cands
}

func (p *recordingPolicy) Feedback(ctx context.Context, route, model string, reward, cost, weight float64) {
}

// memDecisionSink is an in-memory bandit.DecisionSink that records every write (including
// the same ID written twice, as Router does for the pending-then-backfilled pattern).
type memDecisionSink struct {
	written []bandit.DecisionLog
}

func (m *memDecisionSink) WriteDecision(d *bandit.DecisionLog) error {
	m.written = append(m.written, *d)
	return nil
}

// TestDoReleasesBudgetReservationWhenProviderPanics verifies that a panic from
// a provider cannot strand an in-memory reservation and distort later budget
// decisions. The panic itself remains visible to the caller.
func TestDoReleasesBudgetReservationWhenProviderPanics(t *testing.T) {
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		panic("provider panic")
	})
	r.Budget = budget.New("process", 10000, nil)

	func() {
		defer func() {
			if got := recover(); got != "provider panic" {
				t.Fatalf("expected provider panic to propagate, got %v", got)
			}
		}()
		_, _ = r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{
			{Role: "user", Content: "exercise reservation cleanup"},
		}})
	}()

	if got := r.Budget.Ratio(); got != 0 {
		t.Fatalf("expected reservation to be released after panic, budget ratio = %v", got)
	}
	if got := r.Budget.Spent(); got != 0 {
		t.Fatalf("expected panic not to be charged as a completed model call, spent = %v", got)
	}
}

func TestDoAccountsUsageFromRejectedProviderResponse(t *testing.T) {
	wantCost := (10*0.1 + 3*0.2) / 1e6
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "partial output",
			Usage:   api.Usage{Prompt: 10, Completion: 3, TokenUsageAvailable: true},
		}, errors.New("provider response rejected: incomplete finish reason")
	})
	r.Budget = budget.New("job", 1, nil)
	var recordedCost float64
	r.OnUsage = func(_ string, _ string, _ int, _ int, cost float64) {
		recordedCost = cost
	}

	resp, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil {
		t.Fatal("expected rejected provider response error")
	}
	if resp == nil || resp.Accounting == nil {
		t.Fatalf("rejected provider response must be preserved with its accounting receipt, got %+v", resp)
	}
	if resp.Content != "partial output" || resp.Accounting.CallID == "" {
		t.Fatalf("rejected response accounting receipt was not preserved: %+v", resp)
	}
	if got := r.Budget.Spent(); math.Abs(got-wantCost) > 1e-12 {
		t.Fatalf("USD budget spent = %.12f, want %.12f", got, wantCost)
	}
	if math.Abs(recordedCost-wantCost) > 1e-12 {
		t.Fatalf("usage observer cost = %.12f, want %.12f", recordedCost, wantCost)
	}
}

func TestDoPreservesProviderReportedZeroUsage(t *testing.T) {
	var gotIn, gotOut int
	var gotCost float64
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "a response whose length would produce estimated tokens",
			Usage:   api.Usage{TokenUsageAvailable: true},
		}, nil
	})
	r.OnUsage = func(route, model string, in, out int, cost float64) {
		gotIn, gotOut, gotCost = in, out, cost
	}

	if _, err := r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{
		{Role: "user", Content: "a sufficiently long request to make token estimation nonzero"},
	}}); err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	if gotIn != 0 || gotOut != 0 || gotCost != 0 {
		t.Fatalf("expected provider-reported zero usage to be preserved, got input=%d output=%d cost=%f", gotIn, gotOut, gotCost)
	}
}

func TestDoEstimatesUsageWhenProviderCountersAreUnavailable(t *testing.T) {
	var gotIn, gotOut int
	var gotEstimated bool
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "a response with enough content to produce a nonzero estimated output token count",
		}, nil
	})
	r.OnUsage = func(route, model string, in, out int, cost float64) {
		gotIn, gotOut = in, out
	}
	r.OnUsageRecord = func(_ context.Context, record UsageRecord) error {
		gotEstimated = record.Estimated
		return nil
	}

	if _, err := r.Do(context.Background(), api.Request{Route: "default", Messages: []api.Message{
		{Role: "user", Content: "a sufficiently long request to make estimated input tokens nonzero"},
	}}); err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	if gotIn <= 0 || gotOut <= 0 || !gotEstimated {
		t.Fatalf("expected positive estimated usage and Estimated=true, got input=%d output=%d estimated=%t", gotIn, gotOut, gotEstimated)
	}
}

func TestDoEmitsContextAwareNormalizedUsage(t *testing.T) {
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "ok", Usage: api.Usage{Prompt: 12, Completion: 7, TokenUsageAvailable: true}}, nil
	})
	ctx := api.WithJobID(context.Background(), "job-usage-1")
	var got UsageRecord
	var gotJob string
	r.OnUsageRecord = func(callCtx context.Context, record UsageRecord) error {
		got, gotJob = record, api.JobIDFrom(callCtx)
		return nil
	}
	resp, err := r.Do(ctx, api.Request{Route: "default"})
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	if gotJob != "job-usage-1" {
		t.Fatalf("expected original Job ID in usage callback context, got %q", gotJob)
	}
	if got.Route != "default" || got.Model != "m1" || got.InputTokens != 12 || got.OutputTokens != 7 || got.CostUSD <= 0 || got.Estimated || got.CallID == "" {
		t.Fatalf("unexpected normalized usage record: %+v", got)
	}
	if resp.Accounting == nil || resp.Accounting.CallID == "" || resp.Accounting.CallID != got.CallID {
		t.Fatalf("response and usage ledger must share a durable accounting identity: response=%+v usage=%+v", resp.Accounting, got)
	}
}

func TestDoReportsUsageObserverErrorWithoutFailingSuccessfulCall(t *testing.T) {
	observerErr := errors.New("usage persistence unavailable")
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "provider succeeded", Usage: api.Usage{TokenUsageAvailable: true}}, nil
	})
	var reported error
	r.OnUsageRecord = func(context.Context, UsageRecord) error { return observerErr }
	r.OnUsageError = func(_ context.Context, err error) { reported = err }

	resp, err := r.Do(api.WithJobID(context.Background(), "job-usage-2"), api.Request{Route: "default"})
	if err != nil {
		t.Fatalf("usage observer failure must not fail a successful provider call: %v", err)
	}
	if resp == nil || resp.Content != "provider succeeded" {
		t.Fatalf("expected successful provider response to be preserved, got %+v", resp)
	}
	if !errors.Is(reported, observerErr) {
		t.Fatalf("expected observer error to be reported, got %v", reported)
	}
}

func TestDoPreservesBillableRejectedResponseForDurableLogging(t *testing.T) {
	r := newTestRouter(t, func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "rejected", FinishReason: "content_filter", Usage: api.Usage{Prompt: 8, Completion: 3, TokenUsageAvailable: true}}, errors.New("semantic response rejection")
	})
	resp, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil {
		t.Fatal("expected semantic response rejection")
	}
	if resp == nil || resp.Accounting == nil || resp.Accounting.CallID == "" {
		t.Fatalf("billable rejected response must retain its accounting receipt: %+v", resp)
	}
	if resp.Accounting.InputTokens != 8 || resp.Accounting.OutputTokens != 3 {
		t.Fatalf("unexpected rejected response accounting: %+v", resp.Accounting)
	}
}

func TestDoDoesNotFallbackAfterRejectedProviderResponse(t *testing.T) {
	var primaryCalls, fallbackCalls int
	r := New()
	if err := r.Apply(Config{
		Providers: map[string]ChatFunc{
			"primary": func(context.Context, string, string, api.Request) (*api.Response, error) {
				primaryCalls++
				return &api.Response{
					Content: "partial output",
					Usage:   api.Usage{Prompt: 5, Completion: 2, TokenUsageAvailable: true},
				}, errors.New("provider rejected incomplete response")
			},
			"fallback": func(context.Context, string, string, api.Request) (*api.Response, error) {
				fallbackCalls++
				return &api.Response{Content: "must not be called"}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{
			"primary":  {{ID: "primary-key", Value: "primary-secret"}},
			"fallback": {{ID: "fallback-key", Value: "fallback-secret"}},
		},
		Models: map[string]ModelSpec{
			"primary-model":  {Provider: "primary", Name: "primary-model"},
			"fallback-model": {Provider: "fallback", Name: "fallback-model"},
		},
		Prices: map[string]Price{"primary-model": {In: 0.1, Out: 0.2}, "fallback-model": {In: 0.1, Out: 0.2}},
		Routes: map[string][]string{"default": {"primary-model", "fallback-model"}},
	}); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	resp, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil || resp == nil || resp.Accounting == nil {
		t.Fatalf("expected billable rejected response and error, got response=%+v err=%v", resp, err)
	}
	if primaryCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("rejected response triggered fallback: primary=%d fallback=%d", primaryCalls, fallbackCalls)
	}
}

func TestDoRejectsUnknownPriceWhenCostBudgetIsEnabled(t *testing.T) {
	var calls int
	r := New()
	if err := r.Apply(Config{
		Providers: map[string]ChatFunc{"p": func(context.Context, string, string, api.Request) (*api.Response, error) {
			calls++
			return &api.Response{Content: "should not be called"}, nil
		}},
		Keys:   map[string][]keypool.KeyEntry{"p": {{ID: "k1", Value: "key-1"}}},
		Models: map[string]ModelSpec{"unpriced": {Provider: "p", Name: "model-with-unknown-price"}},
		Routes: map[string][]string{"default": {"unpriced"}},
	}); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	r.Budget = budget.New("job", 1.0, nil)

	_, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil || !strings.Contains(err.Error(), "no configured price") {
		t.Fatalf("expected unknown-price budget rejection, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("provider was called %d times despite unknown price and active budget", calls)
	}
	if got := r.Budget.Spent(); got != 0 {
		t.Fatalf("unknown-price request changed budget spend: %f", got)
	}
	if got := r.Budget.Ratio(); got != 0 {
		t.Fatalf("unknown-price request changed budget reservation ratio: %f", got)
	}
}

func TestDoRecordsUnknownCostWithoutConfiguredPrice(t *testing.T) {
	r := New()
	if err := r.Apply(Config{
		Providers: map[string]ChatFunc{"p": func(context.Context, string, string, api.Request) (*api.Response, error) {
			return &api.Response{Content: "ok", Usage: api.Usage{Prompt: 10, Completion: 5, TokenUsageAvailable: true}}, nil
		}},
		Keys:   map[string][]keypool.KeyEntry{"p": {{ID: "k", Value: "key"}}},
		Models: map[string]ModelSpec{"custom": {Provider: "p", Name: "custom-model"}},
		Routes: map[string][]string{"default": {"custom"}},
	}); err != nil {
		t.Fatal(err)
	}
	var got UsageRecord
	r.OnUsageRecord = func(_ context.Context, record UsageRecord) error {
		got = record
		return nil
	}
	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err != nil {
		t.Fatal(err)
	}
	if got.CostKnown || got.CostUSD != 0 {
		t.Fatalf("unknown price usage = cost %v known %t; want unknown, not free", got.CostUSD, got.CostKnown)
	}
}

type memoryTokenBudget struct {
	remaining       int64
	reserved        map[string]int64
	settled         map[string]int64
	unknown         map[string]bool
	reserveCalls    int
	settleActualErr error
}

func newMemoryTokenBudget(limit int64) *memoryTokenBudget {
	return &memoryTokenBudget{
		remaining: limit,
		reserved:  map[string]int64{},
		settled:   map[string]int64{},
		unknown:   map[string]bool{},
	}
}

func (m *memoryTokenBudget) RemainingTokenBudget(context.Context, string) (int64, error) {
	return m.remaining, nil
}

func (m *memoryTokenBudget) ReserveTokenBudget(_ context.Context, _, id string, tokens int64) error {
	if tokens <= 0 || tokens > m.remaining {
		return errors.New("token budget exceeded")
	}
	m.remaining -= tokens
	m.reserved[id] = tokens
	m.reserveCalls++
	return nil
}

func (m *memoryTokenBudget) SettleTokenBudget(ctx context.Context, id string, actual *int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if actual != nil && m.settleActualErr != nil {
		return m.settleActualErr
	}
	reserved, ok := m.reserved[id]
	if !ok {
		return errors.New("reservation not found")
	}
	if actual == nil {
		m.unknown[id] = true
		return nil
	}
	m.settled[id] = *actual
	m.remaining += reserved - *actual
	delete(m.reserved, id)
	return nil
}

func TestDoUsesDurableTokenBudgetForSuccessfulProviderAttempt(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "ok",
			Usage:   api.Usage{Prompt: 12, Completion: 7, TokenUsageAvailable: true},
		}, nil
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	if budget.reserveCalls != 1 || len(budget.settled) != 1 || len(budget.unknown) != 0 {
		t.Fatalf("unexpected token accounting state: %+v", budget)
	}
	for id, actual := range budget.settled {
		if actual != 19 || budget.reserved[id] != 0 {
			t.Fatalf("reservation %q settled %d tokens, want 19", id, actual)
		}
	}
	if budget.remaining != 9_981 {
		t.Fatalf("remaining token budget = %d, want 9981", budget.remaining)
	}
}

func TestDoSettlesDurableUsageFromRejectedProviderResponse(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "partial output",
			Usage:   api.Usage{Prompt: 12, Completion: 7, TokenUsageAvailable: true},
		}, errors.New("provider response rejected: incomplete finish reason")
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	resp, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil || resp == nil || resp.Accounting == nil {
		t.Fatalf("expected rejected response with accounting receipt and an error, got response=%+v err=%v", resp, err)
	}
	if budget.reserveCalls != 1 || len(budget.settled) != 1 || len(budget.unknown) != 0 || len(budget.reserved) != 0 {
		t.Fatalf("billable rejected response was not settled exactly once: %+v", budget)
	}
	for id, actual := range budget.settled {
		if actual != 19 || budget.reserved[id] != 0 {
			t.Fatalf("reservation %q settled %d tokens, want 19", id, actual)
		}
	}
	if budget.remaining != 9_981 {
		t.Fatalf("remaining token budget = %d, want 9981", budget.remaining)
	}
}

func TestDoMarksReservationUnknownWhenSuccessfulUsageSettlementFails(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	settleErr := errors.New("sqlite temporarily unavailable")
	budget.settleActualErr = settleErr
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "provider succeeded",
			Usage:   api.Usage{Prompt: 12, Completion: 7, TokenUsageAvailable: true},
		}, nil
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	resp, err := r.Do(context.Background(), api.Request{Route: "default"})
	if err == nil || !strings.Contains(err.Error(), "retained as unknown") {
		t.Fatalf("expected settlement failure with unknown reservation, got response=%+v err=%v", resp, err)
	}
	if resp != nil || len(budget.unknown) != 1 || len(budget.settled) != 0 || len(budget.reserved) != 1 {
		t.Fatalf("failed settlement did not retain an unknown reservation: response=%+v budget=%+v", resp, budget)
	}
}

func TestDoAccountsEstimatedCostAndRetainsUnknownTokenReservationOnRejectedResponse(t *testing.T) {
	tokenBudget := newMemoryTokenBudget(10_000)
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		return &api.Response{Content: "partial response without usage"},
			errors.New("provider rejected incomplete response")
	})
	r.TokenBudgetStore = tokenBudget
	r.TokenBudgetAccount = "provider"
	r.Budget = budget.New("job", 1, nil)
	var recorded UsageRecord
	r.OnUsageRecord = func(_ context.Context, got UsageRecord) error {
		recorded = got
		return nil
	}

	resp, err := r.Do(context.Background(), api.Request{
		Route:    "default",
		Messages: []api.Message{{Role: "user", Content: "please summarize this important document"}},
	})
	if err == nil || resp == nil || resp.Accounting == nil {
		t.Fatalf("expected rejected response with accounting receipt and an error, got response=%+v err=%v", resp, err)
	}
	if !recorded.Estimated || recorded.InputTokens <= 0 || recorded.OutputTokens <= 0 || recorded.CostUSD <= 0 {
		t.Fatalf("expected estimated billable usage to be recorded, got %+v", recorded)
	}
	if got := r.Budget.Spent(); math.Abs(got-recorded.CostUSD) > 1e-12 {
		t.Fatalf("USD budget spent = %.12f, want estimated %.12f", got, recorded.CostUSD)
	}
	if len(tokenBudget.unknown) != 1 || len(tokenBudget.settled) != 0 || len(tokenBudget.reserved) != 1 {
		t.Fatalf("ambiguous provider token usage must remain unknown: %+v", tokenBudget)
	}
}

func TestDoRetainsUnknownReservationWhenProviderUsageIsMissing(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	var attempts int
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		attempts++
		return &api.Response{Content: "provider completed but omitted usage"}, nil
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err == nil {
		t.Fatal("expected missing usage to fail closed")
	}
	if attempts != 1 || budget.reserveCalls != 1 || len(budget.unknown) != 1 || budget.remaining != 0 {
		t.Fatalf("unknown usage did not retain full reservation: attempts=%d budget=%+v", attempts, budget)
	}
}

func TestDoStopsAutomaticRetryAfterAmbiguousProviderFailureWithTokenBudget(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	var attempts int
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		attempts++
		return nil, &keypool.RetryableError{Status: 429, Err: errors.New("rate limited")}
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err == nil {
		t.Fatal("expected provider failure")
	}
	if attempts != 1 || budget.reserveCalls != 1 || len(budget.unknown) != 1 {
		t.Fatalf("ambiguous failure was retried or released: attempts=%d budget=%+v", attempts, budget)
	}
}

func TestDoDoesNotFallbackAfterAmbiguousProviderFailureWithTokenBudget(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	var firstCalls, fallbackCalls int
	r := New()
	err := r.Apply(Config{
		Providers: map[string]ChatFunc{
			"first": func(context.Context, string, string, api.Request) (*api.Response, error) {
				firstCalls++
				return nil, &keypool.RetryableError{Status: 429, Err: errors.New("rate limited")}
			},
			"fallback": func(context.Context, string, string, api.Request) (*api.Response, error) {
				fallbackCalls++
				return &api.Response{Content: "must not be called"}, nil
			},
		},
		Keys: map[string][]keypool.KeyEntry{
			"first":    {{ID: "k1", Value: "key-1"}},
			"fallback": {{ID: "k2", Value: "key-2"}},
		},
		Models: map[string]ModelSpec{
			"primary":  {Provider: "first", Name: "primary-model"},
			"fallback": {Provider: "fallback", Name: "fallback-model"},
		},
		Routes: map[string][]string{"default": {"primary", "fallback"}},
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err == nil {
		t.Fatal("expected ambiguous provider failure")
	}
	if firstCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("provider fallback crossed an unknown reservation: primary=%d fallback=%d", firstCalls, fallbackCalls)
	}
	if budget.reserveCalls != 1 || len(budget.unknown) != 1 {
		t.Fatalf("expected exactly one retained unknown reservation, got %+v", budget)
	}
}

func TestDoRejectsIncompleteDurableTokenBudgetConfiguration(t *testing.T) {
	var calls int
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		calls++
		return &api.Response{Content: "must not call"}, nil
	})
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err == nil {
		t.Fatal("expected incomplete token budget configuration to fail")
	}
	if calls != 0 {
		t.Fatalf("provider called %d times with incomplete token budget config", calls)
	}
}

func TestDoRetainsUnknownReservationForOverflowingProviderUsage(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("int64 overflow usage cannot be represented by int on 32-bit platforms")
	}
	budget := newMemoryTokenBudget(math.MaxInt64)
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		return &api.Response{
			Content: "ok",
			Usage: api.Usage{
				Prompt: int(math.MaxInt64), Completion: 1, TokenUsageAvailable: true,
			},
		}, nil
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(context.Background(), api.Request{Route: "default"}); err == nil {
		t.Fatal("expected overflowing provider usage to fail closed")
	}
	if budget.reserveCalls != 1 || len(budget.unknown) != 1 || len(budget.settled) != 0 {
		t.Fatalf("overflowing usage was not retained as unknown: %+v", budget)
	}
}

func TestDoPersistsUnknownReservationAfterProviderContextCancellation(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	ctx, cancel := context.WithCancel(context.Background())
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		cancel()
		return nil, ctx.Err()
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(ctx, api.Request{Route: "default"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Do error = %v, want context.Canceled", err)
	}
	if budget.reserveCalls != 1 || len(budget.unknown) != 1 || len(budget.settled) != 0 {
		t.Fatalf("cancelled provider attempt was not persisted as unknown: %+v", budget)
	}
}

func TestDoPersistsUnknownReservationWhenUsageIsMissingAfterCancellation(t *testing.T) {
	budget := newMemoryTokenBudget(10_000)
	ctx, cancel := context.WithCancel(context.Background())
	r := newTestRouter(t, func(context.Context, string, string, api.Request) (*api.Response, error) {
		cancel()
		return &api.Response{Content: "provider completed without usage"}, nil
	})
	r.TokenBudgetStore = budget
	r.TokenBudgetAccount = "provider"

	if _, err := r.Do(ctx, api.Request{Route: "default"}); err == nil {
		t.Fatal("expected missing usage to fail closed")
	}
	if budget.reserveCalls != 1 || len(budget.unknown) != 1 || len(budget.settled) != 0 {
		t.Fatalf("missing usage after cancellation was not persisted as unknown: %+v", budget)
	}
}
