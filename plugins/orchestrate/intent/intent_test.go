package intent

import (
	"context"
	"errors"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestClassifyRuleMatch(t *testing.T) {
	c := &Classifier{Rules: DefaultRules()}
	if got := c.Classify(context.Background(), "你好"); got != Tier0Direct {
		t.Errorf("expected Tier0Direct for greeting, got %v", got)
	}
	if got := c.Classify(context.Background(), "帮我完成这个复杂任务"); got != Tier3Dynamic {
		t.Errorf("expected Tier3Dynamic for complex task keyword, got %v", got)
	}
}

func TestClassifyNoFallbackDefaultsToTier1(t *testing.T) {
	c := &Classifier{Rules: DefaultRules()}
	got := c.Classify(context.Background(), "随便写点什么不在规则里的东西")
	if got != Tier1Single {
		t.Errorf("expected Tier1Single when no fallback configured, got %v", got)
	}
}

func TestClassifyFallbackParsesLenientOutput(t *testing.T) {
	cases := []struct {
		modelOutput string
		want        Tier
	}{
		{"direct", Tier0Direct},
		{"  Direct.  ", Tier0Direct},
		{"答案是：dynamic_plan", Tier3Dynamic},
		{"single_agent", Tier1Single},
		{"这是一个 single_agent 类型的任务。", Tier1Single},
	}
	for _, tc := range cases {
		c := &Classifier{Rules: nil, FallbackCall: func(ctx context.Context, req api.Request) (*api.Response, error) {
			return &api.Response{Content: tc.modelOutput}, nil
		}}
		got := c.Classify(context.Background(), "some task not matching any rule")
		if got != tc.want {
			t.Errorf("output %q: expected %v, got %v", tc.modelOutput, tc.want, got)
		}
	}
}

func TestClassifyFallbackUnparsableDefaultsToTier1(t *testing.T) {
	c := &Classifier{Rules: nil, FallbackCall: func(ctx context.Context, req api.Request) (*api.Response, error) {
		return &api.Response{Content: "I have no idea what you mean"}, nil
	}}
	got := c.Classify(context.Background(), "task")
	if got != Tier1Single {
		t.Errorf("expected Tier1Single for unparsable model output, got %v", got)
	}
}

func TestClassifyFallbackRetriesOnTransientError(t *testing.T) {
	calls := 0
	c := &Classifier{Rules: nil, FallbackCall: func(ctx context.Context, req api.Request) (*api.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("transient network error")
		}
		return &api.Response{Content: "direct"}, nil
	}}
	got := c.Classify(context.Background(), "task")
	if got != Tier0Direct {
		t.Errorf("expected Tier0Direct after retry succeeds, got %v", got)
	}
	if calls != 2 {
		t.Errorf("expected exactly 2 calls (1 failure + 1 retry), got %d", calls)
	}
}

func TestClassifyFallbackGivesUpAfterRetriesExhausted(t *testing.T) {
	calls := 0
	c := &Classifier{Rules: nil, FallbackCall: func(ctx context.Context, req api.Request) (*api.Response, error) {
		calls++
		return nil, errors.New("persistent failure")
	}}
	got := c.Classify(context.Background(), "task")
	if got != Tier1Single {
		t.Errorf("expected Tier1Single when fallback keeps failing, got %v", got)
	}
	if calls != fallbackMaxRetries+1 {
		t.Errorf("expected %d calls total, got %d", fallbackMaxRetries+1, calls)
	}
}

func TestEscalate(t *testing.T) {
	if got := Escalate(Tier1Single); got != Tier2Template {
		t.Errorf("expected Tier2Template, got %v", got)
	}
	if got := Escalate(Tier3Dynamic); got != Tier3Dynamic {
		t.Errorf("expected Escalate at max tier to stay at Tier3Dynamic, got %v", got)
	}
}

func TestClassifyWithTraceReturnsSuccessfulFallbackUsage(t *testing.T) {
	c := &Classifier{
		FallbackRoute: "fast",
		FallbackCall: func(_ context.Context, req api.Request) (*api.Response, error) {
			if req.Route != "fast" || len(req.Messages) != 2 {
				t.Fatalf("unexpected classifier request: %#v", req)
			}
			return &api.Response{
				Content: "dynamic_plan",
				Model:   "classifier-model",
				Usage:   api.Usage{Prompt: 12, Completion: 2, TokenUsageAvailable: true},
			}, nil
		},
	}
	tier, trace := c.ClassifyWithTrace(context.Background(), "unmatched request")
	if tier != Tier3Dynamic {
		t.Fatalf("tier = %v, want Tier3Dynamic", tier)
	}
	if trace == nil || trace.Response.Model != "classifier-model" || trace.Response.Usage.Prompt != 12 {
		t.Fatalf("classification trace did not preserve model usage: %#v", trace)
	}
}

func TestClassifyWithTracePreservesUsageEvenWhenOutputFallsBack(t *testing.T) {
	c := &Classifier{
		FallbackCall: func(context.Context, api.Request) (*api.Response, error) {
			return &api.Response{
				Content: "unrecognized response",
				Usage:   api.Usage{Prompt: 8, Completion: 3, TokenUsageAvailable: true},
			}, nil
		},
	}
	tier, trace := c.ClassifyWithTrace(context.Background(), "unmatched request")
	if tier != Tier1Single {
		t.Fatalf("tier = %v, want safe Tier1Single fallback", tier)
	}
	if trace == nil || trace.Response.Usage.Prompt != 8 {
		t.Fatalf("successful but unparseable model call was not preserved: %#v", trace)
	}
}
