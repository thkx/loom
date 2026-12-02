package mcp

import (
	"context"
	"testing"
)

func TestParseSampleAcceptsPlainTextMessages(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages": []map[string]any{
			{"role": "user", "content": map[string]any{"type": "text", "text": "hello"}},
		},
	})
	req, err := parseSample(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(req.Messages) != 1 || req.Messages[0].Text != "hello" {
		t.Errorf("unexpected parsed messages: %+v", req.Messages)
	}
}

func TestParseSampleRejectsTools(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages":  []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "x"}}},
		"tools":     []map[string]any{{"name": "search"}},
	})
	if _, err := parseSample(raw); err == nil {
		t.Fatal("expected a sampling request with tools to be rejected")
	}
}

func TestParseSampleRejectsIncludeContext(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens":      100,
		"messages":       []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "x"}}},
		"includeContext": "thisServer",
	})
	if _, err := parseSample(raw); err == nil {
		t.Fatal("expected a request asking for server context to be rejected")
	}
}

func TestParseSampleRejectsZeroMaxTokens(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens": 0,
		"messages":  []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "x"}}},
	})
	if _, err := parseSample(raw); err == nil {
		t.Fatal("expected maxTokens<=0 to be rejected")
	}
}

func TestParseSampleRejectsEmptyMessages(t *testing.T) {
	raw := mustJSON(t, map[string]any{"maxTokens": 100, "messages": []map[string]any{}})
	if _, err := parseSample(raw); err == nil {
		t.Fatal("expected empty messages to be rejected")
	}
}

func TestParseSampleRejectsUnknownRole(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages":  []map[string]any{{"role": "system", "content": map[string]any{"type": "text", "text": "x"}}},
	})
	if _, err := parseSample(raw); err == nil {
		t.Fatal("expected a non-user/assistant role to be rejected")
	}
}

func TestParseSampleRejectsNonTextContent(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages":  []map[string]any{{"role": "user", "content": map[string]any{"type": "image", "data": "..."}}},
	})
	if _, err := parseSample(raw); err == nil {
		t.Fatal("expected non-text content to be rejected")
	}
}

func TestParseSampleCapturesModelPreferences(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages":  []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "x"}}},
		"modelPreferences": map[string]any{
			"hints":          []map[string]any{{"name": "gpt-4o"}},
			"costPriority":   0.5,
			"speedPriority":  0.2,
		},
	})
	req, err := parseSample(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(req.Hints) != 1 || req.Hints[0] != "gpt-4o" {
		t.Errorf("expected hint 'gpt-4o', got %v", req.Hints)
	}
	if req.CostPriority == nil || *req.CostPriority != 0.5 {
		t.Errorf("expected cost priority 0.5, got %v", req.CostPriority)
	}
}

// fakeSampler records what it was asked and returns a canned result.
type fakeSampler struct {
	result SampleResult
	err    error
	got    SampleRequest
}

func (f *fakeSampler) Sample(ctx context.Context, server string, req SampleRequest) (SampleResult, error) {
	f.got = req
	return f.result, f.err
}

func TestClientSampleWithoutSamplerDeclines(t *testing.T) {
	c := &Client{name: "srv"} // no sampler configured
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages":  []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "x"}}},
	})
	_, err := c.sample(context.Background(), raw)
	if err == nil {
		t.Fatal("expected sampling without a Sampler to be declined")
	}
}

func TestClientSampleDelegatesToSampler(t *testing.T) {
	fs := &fakeSampler{result: SampleResult{Text: "hi there", Model: "gpt-4o"}}
	c := &Client{name: "srv", sampler: fs}
	raw := mustJSON(t, map[string]any{
		"maxTokens": 100,
		"messages":  []map[string]any{{"role": "user", "content": map[string]any{"type": "text", "text": "hello"}}},
	})
	wire, err := c.sample(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content, ok := wire["content"].(map[string]any)
	if !ok || content["text"] != "hi there" {
		t.Errorf("expected wire result to carry sampler's text, got %+v", wire)
	}
	if wire["stopReason"] != "endTurn" {
		t.Errorf("expected default stopReason 'endTurn', got %v", wire["stopReason"])
	}
	if len(fs.got.Messages) != 1 || fs.got.Messages[0].Text != "hello" {
		t.Errorf("expected the Sampler to receive the parsed request, got %+v", fs.got)
	}
}

func TestClientSampleRejectsMalformedRequestBeforeReachingSampler(t *testing.T) {
	fs := &fakeSampler{}
	c := &Client{name: "srv", sampler: fs}
	raw := mustJSON(t, map[string]any{"maxTokens": 0, "messages": []map[string]any{}})
	if _, err := c.sample(context.Background(), raw); err == nil {
		t.Fatal("expected a malformed sampling request to be rejected")
	}
	// fs.got should remain zero-valued: validation failed before the Sampler was ever called.
	if fs.got.MaxTokens != 0 {
		t.Errorf("expected Sampler not to be called for a malformed request, but got MaxTokens=%d", fs.got.MaxTokens)
	}
}
