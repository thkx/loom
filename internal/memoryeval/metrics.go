package memoryeval

import (
	"fmt"
	"sort"
	"strings"
)

// Evidence is the minimal result identity needed by the evaluator. Payload text
// is deliberately excluded so evaluation output cannot accidentally export it.
type Evidence struct {
	Kind        EvidenceKind
	ID          string
	WorkspaceID string
}

// Ref returns the typed identity used by labels and duplicate detection.
func (e Evidence) Ref() EvidenceRef {
	return EvidenceRef{Kind: e.Kind, ID: e.ID}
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
	UnjudgedHitsAt      map[int]int
	ReciprocalRank     float64
	EmptyResults       bool
}

// AggregateMetrics is a macro-average across queries, so large workspaces do
// not dominate the result.
type AggregateMetrics struct {
	QueryCount          int
	MacroPrecisionAt    map[int]float64
	MacroRecallAt       map[int]float64
	MacroPartialHitsAt  map[int]float64
	MacroHardNegativeAt map[int]float64
	MacroUnjudgedHitsAt  map[int]float64
	MacroMRR            float64
	EmptyResultRate     float64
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
	full := evidenceSet(query.RelevantEvidence)
	partial := evidenceSet(query.PartiallyRelevantEvidence)
	negative := evidenceSet(query.HardNegativeEvidence)
	seen := make(map[EvidenceRef]struct{}, len(results))
	for _, result := range results {
		if result.WorkspaceID != query.WorkspaceID {
			return CaseMetrics{}, fmt.Errorf("workspace leakage: query %q returned evidence %q from workspace %q",
				query.QueryID, result.ID, result.WorkspaceID)
		}
		if strings.TrimSpace(result.ID) == "" {
			return CaseMetrics{}, fmt.Errorf("query %q returned an empty evidence ID", query.QueryID)
		}
		if result.Kind != EvidenceKindSessionEvent && result.Kind != EvidenceKindArtifact {
			return CaseMetrics{}, fmt.Errorf("query %q returned unsupported evidence kind %q", query.QueryID, result.Kind)
		}
		if _, exists := seen[result.Ref()]; exists {
			return CaseMetrics{}, fmt.Errorf("query %q returned duplicate evidence ID %q", query.QueryID, result.ID)
		}
		seen[result.Ref()] = struct{}{}
	}

	metrics := CaseMetrics{
		QueryID: query.QueryID, Category: query.Category, Split: query.Split,
		PrecisionAt:        make(map[int]float64, len(ks)),
		RecallAt:           make(map[int]float64, len(ks)),
		PartialHitsAt:      make(map[int]int, len(ks)),
		HardNegativeHitsAt: make(map[int]int, len(ks)),
		UnjudgedHitsAt:      make(map[int]int, len(ks)),
		EmptyResults:       len(results) == 0,
	}
	firstRelevantRank := 0
	for i, result := range results {
		if _, ok := full[result.Ref()]; ok && firstRelevantRank == 0 {
			firstRelevantRank = i + 1
		}
	}
	if firstRelevantRank > 0 {
		metrics.ReciprocalRank = 1 / float64(firstRelevantRank)
	}

	for _, k := range ks {
		fullHits, partialHits, negativeHits, unjudgedHits := 0, 0, 0, 0
		limit := k
		if limit > len(results) {
			limit = len(results)
		}
		for _, result := range results[:limit] {
			if _, ok := full[result.Ref()]; ok {
				fullHits++
			}
			if _, ok := partial[result.Ref()]; ok {
				partialHits++
			}
			_, isFull := full[result.Ref()]
			_, isPartial := partial[result.Ref()]
			_, isNegative := negative[result.Ref()]
			if isNegative {
				negativeHits++
			}
			if !isFull && !isPartial && !isNegative {
				unjudgedHits++
			}
		}
		// Precision uses k as the denominator even when fewer than k results
		// were returned, matching the documented fixed-cutoff protocol.
		metrics.PrecisionAt[k] = float64(fullHits) / float64(k)
		metrics.RecallAt[k] = float64(fullHits) / float64(len(full))
		metrics.PartialHitsAt[k] = partialHits
		metrics.HardNegativeHitsAt[k] = negativeHits
		metrics.UnjudgedHitsAt[k] = unjudgedHits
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
		QueryCount:          len(cases),
		MacroPrecisionAt:    make(map[int]float64, len(ks)),
		MacroRecallAt:       make(map[int]float64, len(ks)),
		MacroPartialHitsAt:  make(map[int]float64, len(ks)),
		MacroHardNegativeAt: make(map[int]float64, len(ks)),
		MacroUnjudgedHitsAt:  make(map[int]float64, len(ks)),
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
			partialHits, ok := item.PartialHitsAt[k]
			if !ok || partialHits < 0 {
				return AggregateMetrics{}, fmt.Errorf("query %q has missing or invalid PartialHits@%d", item.QueryID, k)
			}
			hardNegativeHits, ok := item.HardNegativeHitsAt[k]
			if !ok || hardNegativeHits < 0 {
				return AggregateMetrics{}, fmt.Errorf("query %q has missing or invalid HardNegativeHits@%d", item.QueryID, k)
			}
			out.MacroPartialHitsAt[k] += float64(partialHits)
			out.MacroHardNegativeAt[k] += float64(hardNegativeHits)
			unjudgedHits, ok := item.UnjudgedHitsAt[k]
			if !ok || unjudgedHits < 0 {
				return AggregateMetrics{}, fmt.Errorf("query %q has missing or invalid UnjudgedHits@%d", item.QueryID, k)
			}
			out.MacroUnjudgedHitsAt[k] += float64(unjudgedHits)
		}
	}
	n := float64(len(cases))
	out.MacroMRR /= n
	out.EmptyResultRate /= n
	for _, k := range ks {
		out.MacroPrecisionAt[k] /= n
		out.MacroRecallAt[k] /= n
		out.MacroPartialHitsAt[k] /= n
		out.MacroHardNegativeAt[k] /= n
		out.MacroUnjudgedHitsAt[k] /= n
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

func evidenceSet(values []EvidenceRef) map[EvidenceRef]struct{} {
	out := make(map[EvidenceRef]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}
