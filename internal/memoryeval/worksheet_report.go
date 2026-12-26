package memoryeval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// AnnotationQualityReport contains aggregate-only worksheet diagnostics.
type AnnotationQualityReport struct {
	Version                     int            `json:"version"`
	Queries                     int            `json:"queries"`
	Candidates                  int            `json:"candidates"`
	QueriesBySplit              map[string]int `json:"queries_by_split"`
	QueriesByCategory           map[string]int `json:"queries_by_category"`
	CandidatesBySplit           map[string]int `json:"candidates_by_split"`
	CandidatesByKind            map[string]int `json:"candidates_by_kind"`
	Labels                      map[string]int `json:"labels"`
	EvidenceAliasesReused       int            `json:"evidence_aliases_reused"`
	RepeatedEvidenceReferences  int            `json:"repeated_evidence_references"`
	CrossSplitFamilyLeaks       int            `json:"cross_split_family_leaks"`
	SplitIsolation              string         `json:"split_isolation"`
}

// AnalyzeWorksheet validates the canonical converter contract before reporting
// aggregate counts. It never emits query text, excerpts, or source identities.
func AnalyzeWorksheet(worksheetReader, manifestReader io.Reader) (AnnotationQualityReport, error) {
	var report AnnotationQualityReport
	if worksheetReader == nil || manifestReader == nil {
		return report, fmt.Errorf("worksheet and manifest are required")
	}
	worksheetBytes, err := io.ReadAll(io.LimitReader(worksheetReader, maxWorksheetBytes+1))
	if err != nil {
		return report, err
	}
	manifestBytes, err := io.ReadAll(io.LimitReader(manifestReader, maxWorksheetBytes+1))
	if err != nil {
		return report, err
	}
	if len(worksheetBytes) > maxWorksheetBytes || len(manifestBytes) > maxWorksheetBytes {
		return report, fmt.Errorf("worksheet or manifest exceeds %d bytes", maxWorksheetBytes)
	}

	// Reuse the evaluator's canonical validation so a report cannot bless a
	// worksheet that the actual dataset converter would reject.
	var validated bytes.Buffer
	if err := ConvertWorksheet(bytes.NewReader(worksheetBytes), bytes.NewReader(manifestBytes), &validated); err != nil {
		return report, fmt.Errorf("validate annotation worksheet: %w", err)
	}

	var worksheet annotationWorksheet
	if err := decodeBoundedStrict(bytes.NewReader(worksheetBytes), &worksheet); err != nil {
		return report, err
	}
	var manifest corpusManifest
	if err := decodeBoundedStrict(bytes.NewReader(manifestBytes), &manifest); err != nil {
		return report, err
	}

	report = AnnotationQualityReport{
		Version:           1,
		QueriesBySplit:    map[string]int{},
		QueriesByCategory: map[string]int{},
		CandidatesBySplit: map[string]int{},
		CandidatesByKind:  map[string]int{},
		Labels: map[string]int{
			"relevant":           0,
			"partially_relevant": 0,
			"hard_negative":      0,
			"ignore":              0,
			"unlabelled":          0,
		},
		SplitIsolation: "pass",
	}

	kinds := make(map[string]string, len(manifest.EvidenceSources))
	for _, source := range manifest.EvidenceSources {
		kinds[source.EvidenceAlias] = source.Kind
	}
	uses := map[string]int{}
	for _, query := range worksheet.Queries {
		split := strings.TrimSpace(query.Split)
		if split == "" {
			split = "(unspecified)"
		}
		category := strings.TrimSpace(query.Category)
		if category == "" {
			category = "(unspecified)"
		}
		report.Queries++
		report.QueriesBySplit[split]++
		report.QueriesByCategory[category]++

		for _, candidate := range query.Candidates {
			report.Candidates++
			report.CandidatesBySplit[split]++
			kind := strings.TrimSpace(candidate.Kind)
			if kind == "" {
				kind = kinds[candidate.EvidenceAlias]
			}
			report.CandidatesByKind[kind]++

			label := strings.TrimSpace(candidate.Label)
			if label == "" {
				label = "unlabelled"
			}
			report.Labels[label]++
			uses[candidate.EvidenceAlias]++
		}
	}
	for _, count := range uses {
		if count > 1 {
			report.EvidenceAliasesReused++
			report.RepeatedEvidenceReferences += count - 1
		}
	}
	return report, nil
}

// EncodeAnnotationQualityReport writes deterministic indented JSON.
func EncodeAnnotationQualityReport(report AnnotationQualityReport, output io.Writer) error {
	if output == nil {
		return fmt.Errorf("output is required")
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return err
	}
	written, err := output.Write(buffer.Bytes())
	if err != nil {
		return err
	}
	if written != buffer.Len() {
		return io.ErrShortWrite
	}
	return nil
}
