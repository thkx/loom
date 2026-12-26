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

// Query is one labelled retrieval query. Event IDs should be synthetic aliases;
// any alias-to-source mapping must remain outside the repository.
type Query struct {
	QueryID                   string   `json:"query_id"`
	WorkspaceID               string   `json:"workspace_id"`
	Query                     string   `json:"query"`
	RelevantEventIDs          []string `json:"relevant_event_ids"`
	PartiallyRelevantEventIDs []string `json:"partially_relevant_event_ids,omitempty"`
	HardNegativeEventIDs      []string `json:"hard_negative_event_ids,omitempty"`
	Category                  string   `json:"category"`
	Split                     string   `json:"split"`
}

// DecodeJSONL reads a bounded UTF-8 JSONL dataset and validates every record.
// Unknown fields and trailing JSON values are rejected.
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
	if query.Split != "development" && query.Split != "evaluation" {
		return fmt.Errorf("split must be development or evaluation")
	}
	if len(query.RelevantEventIDs) == 0 {
		return fmt.Errorf("at least one fully relevant event ID is required")
	}
	seen := make(map[string]string,
		len(query.RelevantEventIDs)+len(query.PartiallyRelevantEventIDs)+len(query.HardNegativeEventIDs))
	check := func(label string, ids []string) error {
		for _, id := range ids {
			if strings.TrimSpace(id) == "" {
				return fmt.Errorf("%s contains an empty event ID", label)
			}
			if prior, exists := seen[id]; exists {
				return fmt.Errorf("event ID %q appears in both or multiple label sets (%s, %s)", id, prior, label)
			}
			seen[id] = label
		}
		return nil
	}
	if err := check("relevant", query.RelevantEventIDs); err != nil {
		return err
	}
	if err := check("partially_relevant", query.PartiallyRelevantEventIDs); err != nil {
		return err
	}
	return check("hard_negative", query.HardNegativeEventIDs)
}
