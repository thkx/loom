package toolcontract

import (
	"strings"
	"sync"
	"testing"
)

const testSchema = `{
	"type": "object",
	"properties": {
		"name": {"type": "string", "minLength": 1},
		"count": {"type": "integer", "minimum": 1}
	},
	"required": ["name", "count"],
	"additionalProperties": false
}`

func TestValidateAcceptsMatchingInput(t *testing.T) {
	v := NewValidator()
	if err := v.Validate(testSchema, `{"name":"task","count":2}`); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
}

func TestValidateRejectsSchemaViolations(t *testing.T) {
	cases := []struct {
		name string
		args string
	}{
		{name: "missing required property", args: `{"name":"task"}`},
		{name: "wrong type", args: `{"name":"task","count":"2"}`},
		{name: "additional property", args: `{"name":"task","count":2,"extra":true}`},
		{name: "malformed JSON", args: `{"name":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := NewValidator().Validate(testSchema, tc.args); err == nil {
				t.Fatal("expected invalid input to be rejected")
			}
		})
	}
}

func TestCompileRejectsInvalidAndRemoteSchemas(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "malformed schema", raw: `{"type":`, want: "compile"},
		{name: "external reference", raw: `{"$ref":"https://example.com/schema.json"}`, want: "external"},
		{name: "external dynamic reference", raw: `{"$dynamicRef":"file:///tmp/schema.json"}`, want: "external"},
		{name: "external recursive reference", raw: `{"$recursiveRef":"https://example.com/schema.json"}`, want: "external"},
		{name: "remote meta-schema", raw: `{"$schema":"https://example.com/meta/schema","type":"object"}`, want: "external schema resource loading is disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := NewValidator().Compile(tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateSupportsLocalReferences(t *testing.T) {
	schema := `{
		"$defs": {"label": {"type":"string", "minLength":1}},
		"type":"object",
		"properties":{"name":{"$ref":"#/$defs/label"}},
		"required":["name"]
	}`
	if err := NewValidator().Validate(schema, `{"name":"ok"}`); err != nil {
		t.Fatalf("local reference rejected: %v", err)
	}
}

func TestValidateCachesCompilationAndIsConcurrentSafe(t *testing.T) {
	v := NewValidator()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := v.Validate(testSchema, `{"name":"task","count":2}`); err != nil {
				t.Errorf("concurrent validation failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if len(v.compiled) != 1 {
		t.Fatalf("expected one compiled schema, got %d", len(v.compiled))
	}
}

func TestEmptySchemaAcceptsAnyJSONValue(t *testing.T) {
	if err := NewValidator().Validate("", `["legacy",1,true]`); err != nil {
		t.Fatalf("empty schema should preserve unconstrained JSON behavior: %v", err)
	}
}
