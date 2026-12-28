// Package memoryeval provides privacy-preserving, offline evaluation contracts
// for workspace-scoped memory retrieval. It has no dependency on the store or
// provider layers and never loads source payloads.

package memoryeval

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	maxDatasetRecords = 1000
	maxDatasetLine    = 1 << 20
)

// EvidenceKind identifies a supported retrieval source without coupling the
// evaluator to storage packages.
type EvidenceKind string

const (
	EvidenceKindSessionEvent EvidenceKind = "session_event"
	EvidenceKindArtifact     EvidenceKind = "artifact"
)

// EvidenceRef identifies a synthetic alias and its source kind. Real source
// IDs and alias mappings remain in the caller's private local adapter.
type EvidenceRef struct {
	Kind EvidenceKind `json:"kind"`
	ID   string       `json:"id"`
}

// Query is one labelled retrieval query. All labels use typed synthetic
// evidence aliases; source payloads and real IDs never enter this package.
type Query struct {
	QueryID                   string        `json:"query_id"`
	WorkspaceID               string        `json:"workspace_id"`
	Query                     string        `json:"query"`
	RelevantEvidence          []EvidenceRef `json:"relevant_evidence"`
	PartiallyRelevantEvidence []EvidenceRef `json:"partially_relevant_evidence,omitempty"`
	HardNegativeEvidence      []EvidenceRef `json:"hard_negative_evidence,omitempty"`
	Category                  string        `json:"category"`
	Split                     string        `json:"split"`
}

// DecodeJSONL reads a bounded UTF-8 JSONL dataset and validates every record.
// Duplicate object keys, unknown fields, and trailing JSON values are rejected.
func DecodeJSONL(r io.Reader) ([]Query, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxDatasetLine)
	queries := make([]Query, 0)
	line := 0
	for scanner.Scan() {
		line++
		raw := bytes.TrimSpace(scanner.Bytes())
		if !utf8.Valid(raw) {
			return nil, fmt.Errorf("decode JSONL line %d: input is not valid UTF-8", line)
		}
		if len(raw) == 0 {
			continue
		}
		if len(queries) >= maxDatasetRecords {
			return nil, fmt.Errorf("dataset exceeds %d records", maxDatasetRecords)
		}
		if err := rejectDuplicateJSONKeys(raw); err != nil {
			return nil, fmt.Errorf("decode JSONL line %d: %w", line, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var query Query
		if err := decoder.Decode(&query); err != nil {
			return nil, fmt.Errorf("decode JSONL line %d: %w", line, err)
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			if err == nil {
				return nil, fmt.Errorf("decode JSONL line %d: multiple JSON values", line)
			}
			return nil, fmt.Errorf("decode JSONL line %d trailing data: %w", line, err)
		}
		if err := ValidateQuery(query); err != nil {
			return nil, fmt.Errorf("validate JSONL line %d: %w", line, err)
		}
		queries = append(queries, query)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read JSONL dataset: %w", err)
	}
	if len(queries) == 0 {
		return nil, fmt.Errorf("dataset is empty")
	}
	if err := ValidateDataset(queries); err != nil {
		return nil, err
	}
	return queries, nil
}

// rejectDuplicateJSONKeys validates one JSON value while rejecting repeated
// object keys at every nesting level. encoding/json otherwise accepts duplicate
// keys and silently keeps the later value.
func rejectDuplicateJSONKeys(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := consumeJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}

func consumeJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("object key is not a string")
			}
			if _, exists := seen[key]; exists {
				return fmt.Errorf("duplicate JSON object key %q", key)
			}
			seen[key] = struct{}{}
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim('}') {
			return fmt.Errorf("unterminated JSON object")
		}
	case '[':
		for decoder.More() {
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim(']') {
			return fmt.Errorf("unterminated JSON array")
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
	return nil
}

// ValidateDataset checks stable query identity and the structural label contract.
func ValidateDataset(queries []Query) error {
	if len(queries) == 0 {
		return fmt.Errorf("dataset is empty")
	}
	if len(queries) > maxDatasetRecords {
		return fmt.Errorf("dataset exceeds %d records", maxDatasetRecords)
	}
	seen := make(map[string]struct{}, len(queries))
	for i, query := range queries {
		if err := ValidateQuery(query); err != nil {
			return fmt.Errorf("query %d: %w", i+1, err)
		}
		if _, exists := seen[query.QueryID]; exists {
			return fmt.Errorf("duplicate query_id %q", query.QueryID)
		}
		seen[query.QueryID] = struct{}{}
	}
	return nil
}

// ValidateQuery checks that full, partial, and hard-negative labels are
// non-empty where required, unique, and mutually disjoint.
func ValidateQuery(query Query) error {
	if strings.TrimSpace(query.QueryID) == "" ||
		strings.TrimSpace(query.WorkspaceID) == "" ||
		strings.TrimSpace(query.Query) == "" ||
		strings.TrimSpace(query.Category) == "" {
		return fmt.Errorf("query_id, workspace_id, query, and category are required")
	}
	if query.Category != strings.TrimSpace(query.Category) || !isAllowedQueryCategory(query.Category) {
		return fmt.Errorf("unsupported query category %q", query.Category)
	}
	if query.Split != "development" && query.Split != "evaluation" {
		return fmt.Errorf("split must be development or evaluation")
	}
	if len(query.RelevantEvidence) == 0 {
		return fmt.Errorf("at least one fully relevant evidence reference is required")
	}
	seen := make(map[EvidenceRef]string,
		len(query.RelevantEvidence)+len(query.PartiallyRelevantEvidence)+len(query.HardNegativeEvidence))
	check := func(label string, refs []EvidenceRef) error {
		for _, ref := range refs {
			if strings.TrimSpace(ref.ID) == "" {
				return fmt.Errorf("%s contains an empty evidence ID", label)
			}
			if ref.Kind != EvidenceKindSessionEvent && ref.Kind != EvidenceKindArtifact {
				return fmt.Errorf("%s contains unsupported evidence kind %q", label, ref.Kind)
			}
			if prior, exists := seen[ref]; exists {
				return fmt.Errorf("evidence reference %q/%q appears in multiple label sets (%s, %s)", ref.Kind, ref.ID, prior, label)
			}
			seen[ref] = label
		}
		return nil
	}
	if err := check("relevant", query.RelevantEvidence); err != nil {
		return err
	}
	if err := check("partially_relevant", query.PartiallyRelevantEvidence); err != nil {
		return err
	}
	return check("hard_negative", query.HardNegativeEvidence)
}

func isAllowedQueryCategory(category string) bool {
	switch category {
	case "literal", "paraphrase", "short", "CJK", "redaction-sensitive",
		"recency-sensitive", "stable-preference", "superseded-corrected", "mixed-source",
		"integration", "literal-technical":
		return true
	default:
		return false
	}
}
