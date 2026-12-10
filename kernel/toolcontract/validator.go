// Package toolcontract validates tool input against the JSON Schema declared by the tool.
package toolcontract

import (
	"fmt"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	maxSchemaBytes = 256 << 10
	maxInputBytes  = 1 << 20
	schemaLocation = "urn:loom:tool-input-schema"
)

type compiledSchema struct {
	schema *jsonschema.Schema
	err    error
}

// Validator compiles each distinct schema once and safely shares it across calls.
type Validator struct {
	mu       sync.Mutex
	compiled map[string]compiledSchema
}

func NewValidator() *Validator {
	return &Validator{compiled: make(map[string]compiledSchema)}
}

// Compile validates and compiles a tool schema. Empty schemas retain the existing
// behavior of an unconstrained JSON object schema.
func (v *Validator) Compile(rawSchema string) error {
	_, err := v.compiledSchema(rawSchema)
	if err != nil {
		return fmt.Errorf("compile tool input schema: %w", err)
	}
	return nil
}

// Validate checks that rawInput is valid JSON and conforms to rawSchema.
func (v *Validator) Validate(rawSchema, rawInput string) error {
	if len(rawInput) > maxInputBytes {
		return fmt.Errorf("tool arguments exceed %d bytes", maxInputBytes)
	}
	schema, err := v.compiledSchema(rawSchema)
	if err != nil {
		return fmt.Errorf("compile tool input schema: %w", err)
	}
	instance, err := jsonschema.UnmarshalJSON(strings.NewReader(rawInput))
	if err != nil {
		return fmt.Errorf("tool arguments are not valid JSON: %w", err)
	}
	if err := schema.Validate(instance); err != nil {
		return fmt.Errorf("tool arguments do not match the declared schema: %w", err)
	}
	return nil
}

func (v *Validator) compiledSchema(raw string) (*jsonschema.Schema, error) {
	if v == nil {
		return nil, fmt.Errorf("tool input validator is nil")
	}
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	if len(raw) > maxSchemaBytes {
		return nil, fmt.Errorf("tool input schema exceeds %d bytes", maxSchemaBytes)
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if cached, ok := v.compiled[raw]; ok {
		return cached.schema, cached.err
	}

	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err == nil {
		err = rejectRemoteReferences(doc)
	}
	var compiled *jsonschema.Schema
	if err == nil {
		compiler := jsonschema.NewCompiler()
		compiler.DefaultDraft(jsonschema.Draft2020)
		compiler.UseLoader(denyExternalSchemaLoader{})
		err = compiler.AddResource(schemaLocation, doc)
		if err == nil {
			compiled, err = compiler.Compile(schemaLocation)
		}
	}
	v.compiled[raw] = compiledSchema{schema: compiled, err: err}
	return compiled, err
}

// Tool schemas are local application configuration. External references would make
// compiling a tool schema perform implicit network or filesystem access; local JSON
// Pointer references remain supported.
func rejectRemoteReferences(value any) error {
	switch current := value.(type) {
	case map[string]any:
		for key, child := range current {
			if key == "$ref" || key == "$dynamicRef" || key == "$recursiveRef" {
				ref, ok := child.(string)
				if !ok || !strings.HasPrefix(ref, "#") {
					return fmt.Errorf("external %s references are not supported: %v", key, child)
				}
			}
			if err := rejectRemoteReferences(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range current {
			if err := rejectRemoteReferences(child); err != nil {
				return err
			}
		}
	}
	return nil
}


// denyExternalSchemaLoader is a defense-in-depth boundary. Tool schemas may use
// embedded/local references, but compilation must never fetch remote or filesystem
// resources, including custom meta-schemas.
type denyExternalSchemaLoader struct{}

func (denyExternalSchemaLoader) Load(location string) (any, error) {
	return nil, fmt.Errorf("external schema resource loading is disabled: %s", location)
}
