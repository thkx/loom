package memoryeval

import (
	"fmt"
	"sort"
	"strings"
)

// Evidence is the minimal result identity needed by the evaluator. Payload text
// is deliberately excluded so evaluation output cannot accidentally export it.
type Evidence struct {
	WorkspaceID string
	EventID     string
}

// CaseMetrics contains per-query metrics at the requested cutoffs.
type CaseMetrics struct {
	QueryID            string
	Category           string
	Split              string
	PrecisionAt        map[int]float64
	RecallAt           map[int]float64
	PartialHitsAt      map[int]int
	HardNegativeHitsAt map[int]int
	ReciprocalRank     float64
	EmptyResults       bool
}

// AggregateMetrics is a macro-average across queries, so large workspaces do
// not dominate the result.
type AggregateMetrics struct {
	QueryCount       int
	MacroPrecisionAt map[int]float64
	MacroRecallAt    map[int]float64
	MacroMRR         float64
	EmptyResultRate  float64
}

// Evaluate computes multi-label metrics for one query. The caller supplies the
// top-ranked result page; every result is checked for workspace leakage.
func Evaluate(query Query, results []Evidence, cutoffs []int) (CaseMetrics, error) {
	if err := ValidateQuery(query); err != nil {
		return CaseMetrics{}, err
	}
	ks, err := normalizeCutoffs(cutoffs)
	if err != nil {
		return CaseMetrics{}, err
	}
	full := stringSet(query.RelevantEventIDs)
	partial := stringSet(query.PartiallyRelevantEventIDs)
	negative := stringSet(query.HardNegativeEventIDs)
	seen := make(map[string]struct{}, len(results))
	for _, result := range results {
		if result.WorkspaceID != query.WorkspaceID {
			return CaseMetrics{}, fmt.Errorf("workspace leakage: query %q returned event %q from workspace %q",
				query.QueryID, result.EventID, result.WorkspaceID)
		}
		if strings.TrimSpace(result.EventID) == "" {
			return CaseMetrics{}, fmt.Errorf("query %q returned an empty event ID", query.QueryID)
		}
		if _, exists := seen[result.EventID]; exists {
			return CaseMetrics{}, fmt.Errorf("query %q returned duplicate event ID %q", query.QueryID, result.EventID)
		}
		seen[result.EventID] = struct{}{}
	}

	metrics := CaseMetrics{
		QueryID: query.QueryID, Category: query.Category, Split: query.Split,
		PrecisionAt:        make(map[int]float64, len(ks)),
		RecallAt:           make(map[int]float64, len(ks)),
		PartialHitsAt:      make(map[int]int, len(ks)),
		HardNegativeHitsAt: make(map[int]int, len(ks)),
		EmptyResults:       len(results) == 0,
	}
	firstRelevantRank := 0
	for i, result := range results {
		if _, ok := full[result.EventID]; ok && firstRelevantRank == 0 {
			firstRelevantRank = i + 1
		}
	}
	if firstRelevantRank > 0 {
		metrics.ReciprocalRank = 1 / float64(firstRelevantRank)
	}

	for _, k := range ks {
		fullHits, partialHits, negativeHits := 0, 0, 0
		limit := k
		if limit > len(results) {
			limit = len(results)
		}
		for _, result := range results[:limit] {
			if _, ok := full[result.EventID]; ok {
				fullHits++
			}
			if _, ok := partial[result.EventID]; ok {
				partialHits++
			}
			if _, ok := negative[result.EventID]; ok {
				negativeHits++
			}
		}
		// Precision uses k as the denominator even when fewer than k results
		// were returned, matching the documented fixed-cutoff protocol.
		metrics.PrecisionAt[k] = float64(fullHits) / float64(k)
		metrics.RecallAt[k] = float64(fullHits) / float64(len(full))
		metrics.PartialHitsAt[k] = partialHits
		metrics.HardNegativeHitsAt[k] = negativeHits
	}
	return metrics, nil
}

// Aggregate computes macro-averaged metrics across a non-empty result set.
func Aggregate(cases []CaseMetrics, cutoffs []int) (AggregateMetrics, error) {
	if len(cases) == 0 {
		return AggregateMetrics{}, fmt.Errorf("cannot aggregate an empty evaluation")
	}
	ks, err := normalizeCutoffs(cutoffs)
	if err != nil {
		return AggregateMetrics{}, err
	}
	out := AggregateMetrics{
		QueryCount:       len(cases),
		MacroPrecisionAt: make(map[int]float64, len(ks)),
		MacroRecallAt:    make(map[int]float64, len(ks)),
	}
	seenQueryIDs := make(map[string]struct{}, len(cases))
	datasetSplit := ""
	for _, item := range cases {
		if strings.TrimSpace(item.QueryID) == "" {
			return AggregateMetrics{}, fmt.Errorf("aggregate contains an empty query ID")
		}
		if _, exists := seenQueryIDs[item.QueryID]; exists {
			return AggregateMetrics{}, fmt.Errorf("aggregate contains duplicate query ID %q", item.QueryID)
		}
		seenQueryIDs[item.QueryID] = struct{}{}
		if item.Split != "development" && item.Split != "evaluation" {
			return AggregateMetrics{}, fmt.Errorf("query %q has unsupported split %q", item.QueryID, item.Split)
		}
		if datasetSplit == "" {
			datasetSplit = item.Split
		} else if item.Split != datasetSplit {
			return AggregateMetrics{}, fmt.Errorf("cannot aggregate mixed dataset splits %q and %q", datasetSplit, item.Split)
		}
		out.MacroMRR += item.ReciprocalRank
		if item.EmptyResults {
			out.EmptyResultRate++
		}
		for _, k := range ks {
			precision, ok := item.PrecisionAt[k]
			if !ok {
				return AggregateMetrics{}, fmt.Errorf("query %q is missing Precision@%d", item.QueryID, k)
			}
			recall, ok := item.RecallAt[k]
			if !ok {
				return AggregateMetrics{}, fmt.Errorf("query %q is missing Recall@%d", item.QueryID, k)
			}
			out.MacroPrecisionAt[k] += precision
			out.MacroRecallAt[k] += recall
		}
	}
	n := float64(len(cases))
	out.MacroMRR /= n
	out.EmptyResultRate /= n
	for _, k := range ks {
		out.MacroPrecisionAt[k] /= n
		out.MacroRecallAt[k] /= n
	}
	return out, nil
}

func normalizeCutoffs(cutoffs []int) ([]int, error) {
	if len(cutoffs) == 0 {
		return nil, fmt.Errorf("at least one cutoff is required")
	}
	seen := make(map[int]struct{}, len(cutoffs))
	out := make([]int, 0, len(cutoffs))
	for _, k := range cutoffs {
		if k <= 0 || k > 100 {
			return nil, fmt.Errorf("cutoff %d is outside 1..100", k)
		}
		if _, exists := seen[k]; !exists {
			seen[k] = struct{}{}
			out = append(out, k)
		}
	}
	sort.Ints(out)
	return out, nil
}

func stringSet(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}
