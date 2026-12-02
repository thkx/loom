package mcp

import (
	"context"
	"testing"
)

func TestParseElicitURLMode(t *testing.T) {
	raw := mustJSON(t, map[string]any{"mode": "url", "url": "https://example.com/pay"})
	req, err := parseElicit(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Mode != "url" || req.URL != "https://example.com/pay" {
		t.Errorf("unexpected parsed request: %+v", req)
	}
}

func TestParseElicitURLModeRejectsNonHTTP(t *testing.T) {
	raw := mustJSON(t, map[string]any{"mode": "url", "url": "ftp://example.com/x"})
	if _, err := parseElicit(raw); err == nil {
		t.Fatal("expected non-http(s) URL to be rejected")
	}
}

func TestParseElicitURLModeRejectsCredentials(t *testing.T) {
	raw := mustJSON(t, map[string]any{"mode": "url", "url": "https://user:pass@example.com/x"})
	if _, err := parseElicit(raw); err == nil {
		t.Fatal("expected a URL with embedded credentials to be rejected")
	}
}

func TestParseElicitDefaultsToFormMode(t *testing.T) {
	raw := mustJSON(t, map[string]any{"message": "please fill this in"})
	req, err := parseElicit(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Mode != "form" {
		t.Errorf("expected default mode 'form', got %q", req.Mode)
	}
}

func TestParseElicitFormFieldsAndRequired(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"mode": "form",
		"requestedSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string"},
				"age":  map[string]any{"type": "integer"},
			},
			"required": []string{"name"},
		},
	})
	req, err := parseElicit(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(req.Fields) != 2 {
		t.Fatalf("expected 2 fields, got %d", len(req.Fields))
	}
	byName := map[string]ElicitField{}
	for _, f := range req.Fields {
		byName[f.Name] = f
	}
	if !byName["name"].Required {
		t.Error("expected 'name' field to be required")
	}
	if byName["age"].Required {
		t.Error("expected 'age' field to not be required")
	}
	if byName["age"].Type != "integer" {
		t.Errorf("expected age field type 'integer', got %q", byName["age"].Type)
	}
}

func TestParseElicitFormRejectsTooManyFields(t *testing.T) {
	props := map[string]any{}
	for i := 0; i < 51; i++ {
		props[string(rune('a'+i%26))+string(rune('0'+i/26))] = map[string]any{"type": "string"}
	}
	raw := mustJSON(t, map[string]any{
		"mode":            "form",
		"requestedSchema": map[string]any{"properties": props},
	})
	if _, err := parseElicit(raw); err == nil {
		t.Fatal("expected too many fields to be rejected")
	}
}

func TestParseElicitFormEnumField(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"mode": "form",
		"requestedSchema": map[string]any{
			"properties": map[string]any{
				"color": map[string]any{"type": "string", "enum": []string{"red", "blue"}},
			},
		},
	})
	req, err := parseElicit(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(req.Fields) != 1 || req.Fields[0].Type != "enum" {
		t.Fatalf("expected a single enum field, got %+v", req.Fields)
	}
}

func TestParseElicitFormRejectsUnsupportedFieldType(t *testing.T) {
	raw := mustJSON(t, map[string]any{
		"mode": "form",
		"requestedSchema": map[string]any{
			"properties": map[string]any{
				"nested": map[string]any{"type": "object"},
			},
		},
	})
	if _, err := parseElicit(raw); err == nil {
		t.Fatal("expected nested object field type to be rejected")
	}
}

func TestParseElicitUnknownModeRejected(t *testing.T) {
	raw := mustJSON(t, map[string]any{"mode": "carrier-pigeon"})
	if _, err := parseElicit(raw); err == nil {
		t.Fatal("expected unknown mode to be rejected")
	}
}

// fakeElicitor records what it was asked and returns a canned result.
type fakeElicitor struct {
	result ElicitResult
	err    error
	got    ElicitRequest
}

func (f *fakeElicitor) Elicit(ctx context.Context, server string, req ElicitRequest) (ElicitResult, error) {
	f.got = req
	return f.result, f.err
}

func TestClientElicitWithoutElicitorCancels(t *testing.T) {
	c := &Client{name: "srv"} // no elicitor configured
	res, err := c.elicit(context.Background(), mustJSON(t, map[string]any{"mode": "url", "url": "https://x.com"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Action != "cancel" {
		t.Errorf("expected action 'cancel' without an Elicitor, got %q", res.Action)
	}
}

func TestClientElicitDeclinesMalformedRequest(t *testing.T) {
	fe := &fakeElicitor{result: ElicitResult{Action: "accept"}}
	c := &Client{name: "srv", elicitor: fe}
	res, err := c.elicit(context.Background(), mustJSON(t, map[string]any{"mode": "url", "url": "not-a-url"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Action != "decline" {
		t.Errorf("expected malformed request to be declined without reaching the Elicitor, got %q", res.Action)
	}
}

func TestClientElicitDelegatesToElicitor(t *testing.T) {
	fe := &fakeElicitor{result: ElicitResult{Action: "accept", Content: map[string]any{"name": "Alice"}}}
	c := &Client{name: "srv", elicitor: fe}
	raw := mustJSON(t, map[string]any{
		"mode": "form",
		"requestedSchema": map[string]any{
			"properties": map[string]any{"name": map[string]any{"type": "string"}},
		},
	})
	res, err := c.elicit(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Action != "accept" || res.Content["name"] != "Alice" {
		t.Errorf("expected accepted result with content passed through, got %+v", res)
	}
	if fe.got.Mode != "form" {
		t.Errorf("expected the Elicitor to receive the parsed request, got %+v", fe.got)
	}
}

func TestClientElicitURLModeStripsContent(t *testing.T) {
	fe := &fakeElicitor{result: ElicitResult{Action: "accept", Content: map[string]any{"should": "be-dropped"}}}
	c := &Client{name: "srv", elicitor: fe}
	raw := mustJSON(t, map[string]any{"mode": "url", "url": "https://example.com"})
	res, err := c.elicit(context.Background(), raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Content != nil {
		t.Errorf("expected url-mode accept to strip content, got %+v", res.Content)
	}
}

