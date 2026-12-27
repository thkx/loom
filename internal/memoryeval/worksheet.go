package memoryeval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const maxWorksheetBytes = 8 << 20

type annotationWorksheet struct {
	Version        int              `json:"version"`
	WorkspaceAlias string           `json:"workspace_alias"`
	Queries        []worksheetQuery `json:"queries"`
}

type worksheetQuery struct {
	QueryAlias string               `json:"query_alias"`
	QuerySeed  string               `json:"query_seed"`
	Query      string               `json:"query,omitempty"`
	Category   string               `json:"category,omitempty"`
	Split      string               `json:"split,omitempty"`
	Candidates []worksheetCandidate `json:"candidates"`
}

type worksheetCandidate struct {
	EvidenceAlias     string `json:"evidence_alias"`
	Kind              string `json:"kind"`
	CandidateRelation string `json:"candidate_relation"`
	Excerpt           string `json:"excerpt"`
	Label             string `json:"label,omitempty"`
}

type corpusManifest struct {
	Version                int                `json:"version"`
	WorkspaceAlias         string             `json:"workspace_alias"`
	WorkspaceID            string             `json:"workspace_id"`
	GeneratedAt            string             `json:"generated_at"`
	DatabaseSnapshotSHA256 string             `json:"database_snapshot_sha256,omitempty"`
	QuerySources           []manifestQuery    `json:"query_sources"`
	EvidenceSources        []manifestEvidence `json:"evidence_sources"`
}

type manifestQuery struct {
	QueryAlias string `json:"query_alias"`
	JobID      string `json:"job_id"`
}

type manifestEvidence struct {
	EvidenceAlias string `json:"evidence_alias"`
	Kind          string `json:"kind"`
	JobID         string `json:"job_id"`
	EventID       string `json:"event_id"`
	SessionID     string `json:"session_id"`
	ArtifactID    string `json:"artifact_id,omitempty"`
}

// ConvertWorksheet validates a locally annotated worksheet against its private
// source manifest and emits evaluator JSONL containing only synthetic aliases.
// The manifest and excerpts are never copied into the output.
func ConvertWorksheet(worksheetReader, manifestReader io.Reader, output io.Writer) error {
	if worksheetReader == nil || manifestReader == nil || output == nil {
		return fmt.Errorf("worksheet, manifest, and output are required")
	}
	var worksheet annotationWorksheet
	if err := decodeBoundedStrict(worksheetReader, &worksheet); err != nil {
		return fmt.Errorf("decode annotation worksheet: %w", err)
	}
	var manifest corpusManifest
	if err := decodeBoundedStrict(manifestReader, &manifest); err != nil {
		return fmt.Errorf("decode private source manifest: %w", err)
	}
	if worksheet.Version != 1 || manifest.Version != 1 {
		return fmt.Errorf("unsupported worksheet or manifest version")
	}
	if strings.TrimSpace(worksheet.WorkspaceAlias) == "" ||
		worksheet.WorkspaceAlias != manifest.WorkspaceAlias ||
		strings.TrimSpace(manifest.WorkspaceID) == "" {
		return fmt.Errorf("worksheet and manifest workspace identities do not match")
	}

	querySources := make(map[string]string, len(manifest.QuerySources))
	for _, source := range manifest.QuerySources {
		if strings.TrimSpace(source.QueryAlias) == "" || strings.TrimSpace(source.JobID) == "" {
			return fmt.Errorf("manifest contains an incomplete query source")
		}
		if _, exists := querySources[source.QueryAlias]; exists {
			return fmt.Errorf("manifest contains duplicate query alias %q", source.QueryAlias)
		}
		querySources[source.QueryAlias] = source.JobID
	}
	evidenceSources := make(map[string]manifestEvidence, len(manifest.EvidenceSources))
	for _, source := range manifest.EvidenceSources {
		if strings.TrimSpace(source.EvidenceAlias) == "" || strings.TrimSpace(source.Kind) == "" {
			return fmt.Errorf("manifest contains an incomplete evidence source")
		}
		if _, exists := evidenceSources[source.EvidenceAlias]; exists {
			return fmt.Errorf("manifest contains duplicate evidence alias %q", source.EvidenceAlias)
		}
		switch EvidenceKind(source.Kind) {
		case EvidenceKindSessionEvent:
			if source.JobID == "" || source.EventID == "" || source.SessionID == "" {
				return fmt.Errorf("manifest SessionEvent source %q is incomplete", source.EvidenceAlias)
			}
		case EvidenceKindArtifact:
			if source.ArtifactID == "" {
				return fmt.Errorf("manifest Artifact source %q is incomplete", source.EvidenceAlias)
			}
		default:
			return fmt.Errorf("manifest evidence %q has unsupported kind %q", source.EvidenceAlias, source.Kind)
		}
		evidenceSources[source.EvidenceAlias] = source
	}

	if len(worksheet.Queries) == 0 || len(worksheet.Queries) > maxDatasetRecords {
		return fmt.Errorf("worksheet query count must be within 1..%d", maxDatasetRecords)
	}
	seenQueries := make(map[string]struct{}, len(worksheet.Queries))
	queries := make([]Query, 0, len(worksheet.Queries))
	familySplits := make(map[string]string)
	claimFamilySplit := func(family, split string) error {
		if prior, exists := familySplits[family]; exists && prior != split {
			return fmt.Errorf("source family appears in both %q and %q splits", prior, split)
		}
		familySplits[family] = split
		return nil
	}
	workspaceAlias := "synthetic-workspace:" + worksheet.WorkspaceAlias
	if workspaceAlias == manifest.WorkspaceID {
		return fmt.Errorf("synthetic workspace identity collides with private source identity")
	}
	for _, item := range worksheet.Queries {
		alias := strings.TrimSpace(item.QueryAlias)
		if alias == "" {
			return fmt.Errorf("worksheet contains an empty query alias")
		}
		if _, exists := seenQueries[alias]; exists {
			return fmt.Errorf("worksheet contains duplicate query alias %q", alias)
		}
		seenQueries[alias] = struct{}{}
		queryJobID, exists := querySources[alias]
		if !exists {
			return fmt.Errorf("query alias %q is absent from private source manifest", alias)
		}
		split := strings.TrimSpace(item.Split)
		if err := claimFamilySplit("job:"+queryJobID, split); err != nil {
			return fmt.Errorf("query %q: %w", alias, err)
		}
		queryText := strings.TrimSpace(item.Query)
		if queryText == "" {
			queryText = strings.TrimSpace(item.QuerySeed)
		}
		if queryText == "" {
			return fmt.Errorf("query %q has neither an edited query nor a query seed", alias)
		}
		if len(queryText) > maxDatasetLine/2 {
			return fmt.Errorf("query %q text exceeds the allowed size", alias)
		}
		if len(item.Candidates) == 0 || len(item.Candidates) > 100 {
			return fmt.Errorf("query %q candidate count must be within 1..100", alias)
		}
		query := Query{
			QueryID: alias, WorkspaceID: workspaceAlias, Query: queryText,
			Category: strings.TrimSpace(item.Category), Split: strings.TrimSpace(item.Split),
		}
		seenCandidate := make(map[string]struct{}, len(item.Candidates))
		for _, candidate := range item.Candidates {
			evidenceAlias := strings.TrimSpace(candidate.EvidenceAlias)
			if evidenceAlias == "" {
				return fmt.Errorf("query %q contains an empty evidence alias", alias)
			}
			if _, exists := seenCandidate[evidenceAlias]; exists {
				return fmt.Errorf("query %q contains duplicate evidence alias %q", alias, evidenceAlias)
			}
			seenCandidate[evidenceAlias] = struct{}{}
			source, exists := evidenceSources[evidenceAlias]
			if !exists {
				return fmt.Errorf("evidence alias %q is absent from private source manifest", evidenceAlias)
			}
			if candidate.Kind != source.Kind {
				return fmt.Errorf("evidence alias %q kind mismatch: worksheet=%q manifest=%q", evidenceAlias, candidate.Kind, source.Kind)
			}
			family := ""
			switch EvidenceKind(source.Kind) {
			case EvidenceKindSessionEvent:
				family = "job:" + source.JobID
			case EvidenceKindArtifact:
				family = "artifact:" + source.ArtifactID
			}
			if err := claimFamilySplit(family, split); err != nil {
				return fmt.Errorf("query %q evidence %q: %w", alias, evidenceAlias, err)
			}
			ref := EvidenceRef{Kind: EvidenceKind(candidate.Kind), ID: evidenceAlias}
			switch candidate.Label {
			case "relevant":
				query.RelevantEvidence = append(query.RelevantEvidence, ref)
			case "partially_relevant":
				query.PartiallyRelevantEvidence = append(query.PartiallyRelevantEvidence, ref)
			case "hard_negative":
				query.HardNegativeEvidence = append(query.HardNegativeEvidence, ref)
			case "ignore", "":
				// Ignored and unlabelled candidates are not ground truth.
			default:
				return fmt.Errorf("query %q evidence %q has unsupported label %q", alias, evidenceAlias, candidate.Label)
			}
		}
		if err := ValidateQuery(query); err != nil {
			return fmt.Errorf("validate annotated query %q: %w", alias, err)
		}
		queries = append(queries, query)
	}
	if err := ValidateDataset(queries); err != nil {
		return err
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	for _, query := range queries {
		if err := encoder.Encode(query); err != nil {
			return fmt.Errorf("encode evaluator query %q: %w", query.QueryID, err)
		}
	}
	written, err := output.Write(buffer.Bytes())
	if err != nil {
		return fmt.Errorf("write evaluator dataset: %w", err)
	}
	if written != buffer.Len() {
		return io.ErrShortWrite
	}
	return nil
}

// DecodeStrictJSON validates one bounded UTF-8 JSON value, rejecting duplicate
// object keys, unknown fields, and trailing values. It is intended for private
// local manifests and other small, security-sensitive JSON contracts.
func DecodeStrictJSON(reader io.Reader, target any) error {
	if reader == nil || target == nil {
		return fmt.Errorf("reader and target are required")
	}
	return decodeBoundedStrict(reader, target)
}

func decodeBoundedStrict(reader io.Reader, target any) error {
	raw, err := io.ReadAll(io.LimitReader(reader, maxWorksheetBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxWorksheetBytes {
		return fmt.Errorf("input exceeds %d bytes", maxWorksheetBytes)
	}
	if !utf8.Valid(raw) {
		return fmt.Errorf("input is not valid UTF-8")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return fmt.Errorf("input is empty")
	}
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}
