package memoryeval

import (
	"context"
	"fmt"
)

// SearchFunc runs the production retriever and returns identity-only evidence.
// Implementations must enforce workspace scope in the query itself; EvaluateDataset
// independently verifies every returned workspace before calculating metrics.
type SearchFunc func(ctx context.Context, workspaceID, query string, limit int) ([]Evidence, error)

// DatasetResult contains only aggregate-safe metrics and per-query metric values.
// It intentionally excludes query text, payloads, and source mappings.
type DatasetResult struct {
	Split      string                      `json:"split"`
	Cases      []CaseMetrics               `json:"cases"`
	Aggregate  AggregateMetrics            `json:"aggregate"`
	ByCategory map[string]AggregateMetrics `json:"by_category"`
}

// EvaluateDataset evaluates exactly one split from a validated local dataset.
// Label lookup and retrieval remain caller-supplied so private corpus access and
// source-ID mapping stay outside this package.
func EvaluateDataset(
	ctx context.Context,
	queries []Query,
	split string,
	cutoffs []int,
	limit int,
	lookup EvidenceLookup,
	search SearchFunc,
) (DatasetResult, error) {
	if ctx == nil {
		return DatasetResult{}, fmt.Errorf("evaluation context is required")
	}
	if err := ctx.Err(); err != nil {
		return DatasetResult{}, err
	}
	if split != "development" && split != "evaluation" {
		return DatasetResult{}, fmt.Errorf("split must be development or evaluation")
	}
	if limit <= 0 || limit > 100 {
		return DatasetResult{}, fmt.Errorf("result limit must be within 1..100")
	}
	ks, err := normalizeCutoffs(cutoffs)
	if err != nil {
		return DatasetResult{}, err
	}
	if ks[len(ks)-1] > limit {
		return DatasetResult{}, fmt.Errorf("result limit %d is smaller than maximum evaluation cutoff %d", limit, ks[len(ks)-1])
	}
	if lookup == nil {
		return DatasetResult{}, fmt.Errorf("evidence lookup is required")
	}
	if search == nil {
		return DatasetResult{}, fmt.Errorf("retrieval function is required")
	}
	if err := ValidateDataset(queries); err != nil {
		return DatasetResult{}, err
	}

	result := DatasetResult{Split: split, Cases: make([]CaseMetrics, 0), ByCategory: make(map[string]AggregateMetrics)}
	for _, query := range queries {
		if err := ctx.Err(); err != nil {
			return DatasetResult{}, err
		}
		if query.Split != split {
			continue
		}
		if err := ValidateLabelWorkspace(query, lookup); err != nil {
			return DatasetResult{}, fmt.Errorf("validate query %q labels: %w", query.QueryID, err)
		}
		evidence, err := search(ctx, query.WorkspaceID, query.Query, limit)
		// A callback may return normally even after its context was canceled.
		// Do not score that partial execution as a successful evaluation.
		if err := ctx.Err(); err != nil {
			return DatasetResult{}, err
		}
		if err != nil {
			return DatasetResult{}, fmt.Errorf("retrieve query %q: %w", query.QueryID, err)
		}
		if len(evidence) > limit {
			return DatasetResult{}, fmt.Errorf("query %q returned %d results, exceeding requested limit %d", query.QueryID, len(evidence), limit)
		}
		// Do not trust the workspace label supplied by the retriever adapter.
		// Resolve every returned identity against the same authoritative local
		// corpus used for the ground-truth labels before scoring it.
		for _, item := range evidence {
			actual, found := lookup(item.Ref())
			if !found {
				return DatasetResult{}, fmt.Errorf("query %q returned %s evidence %q that does not exist in the local corpus", query.QueryID, item.Kind, item.ID)
			}
			if actual.Kind != item.Kind {
				return DatasetResult{}, fmt.Errorf("query %q returned evidence %q with kind %q; authoritative kind is %q",
					query.QueryID, item.ID, item.Kind, actual.Kind)
			}
			if actual.WorkspaceID != query.WorkspaceID || item.WorkspaceID != actual.WorkspaceID {
				return DatasetResult{}, fmt.Errorf("query %q returned evidence %q with workspace %q; authoritative workspace is %q (expected %q)",
					query.QueryID, item.ID, item.WorkspaceID, actual.WorkspaceID, query.WorkspaceID)
			}
		}
		metrics, err := Evaluate(query, evidence, cutoffs)
		if err != nil {
			return DatasetResult{}, err
		}
		result.Cases = append(result.Cases, metrics)
	}
	if len(result.Cases) == 0 {
		return DatasetResult{}, fmt.Errorf("dataset has no queries in %q split", split)
	}
	aggregate, err := Aggregate(result.Cases, cutoffs)
	if err != nil {
		return DatasetResult{}, err
	}
	result.Aggregate = aggregate

	byCategory := make(map[string][]CaseMetrics)
	for _, item := range result.Cases {
		byCategory[item.Category] = append(byCategory[item.Category], item)
	}
	for category, cases := range byCategory {
		categoryAggregate, err := Aggregate(cases, cutoffs)
		if err != nil {
			return DatasetResult{}, fmt.Errorf("aggregate category %q: %w", category, err)
		}
		result.ByCategory[category] = categoryAggregate
	}
	return result, nil
}
