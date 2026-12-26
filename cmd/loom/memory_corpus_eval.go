package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/thkx/loom/internal/memoryeval"
	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/store/sqlite"
)

type memoryCorpusEvalManifest struct {
	Version         int                              `json:"version"`
	WorkspaceAlias  string                           `json:"workspace_alias"`
	WorkspaceID     string                           `json:"workspace_id"`
	GeneratedAt     time.Time                        `json:"generated_at"`
	QuerySources    []memoryCorpusEvalQuerySource    `json:"query_sources"`
	EvidenceSources []memoryCorpusEvalEvidenceSource `json:"evidence_sources"`
}

type memoryCorpusEvalQuerySource struct {
	QueryAlias string `json:"query_alias"`
	JobID      string `json:"job_id"`
}

type memoryCorpusEvalEvidenceSource struct {
	EvidenceAlias string `json:"evidence_alias"`
	Kind          string `json:"kind"`
	JobID         string `json:"job_id"`
	EventID       string `json:"event_id"`
	SessionID     string `json:"session_id"`
	ArtifactID    string `json:"artifact_id,omitempty"`
}

const (
	maxPrivateManifestBytes      = 8 << 20
	maxPrivateDatasetBytes       = 32 << 20
	memoryCorpusRetrieverVersionSessionEvent = "sqlite-search-events-v1"
	memoryCorpusRetrieverVersionCombined    = "sqlite-search-combined-v1"
)

type memoryCorpusEvalMetadata struct {
	CodeRevision           string    `json:"code_revision"`
	BuildModified          string    `json:"build_modified"`
	GoVersion              string    `json:"go_version"`
	GOOS                   string    `json:"goos"`
	GOARCH                 string    `json:"goarch"`
	RetrieverVersion       string    `json:"retriever_version"`
	ManifestSHA256         string    `json:"manifest_sha256"`
	DatasetSHA256          string    `json:"dataset_sha256"`
	DatabaseSnapshotSHA256 string    `json:"database_snapshot_sha256"`
	CorpusGeneratedAt      time.Time `json:"corpus_generated_at"`
}

type memoryCorpusEvalReport struct {
	Version     int                      `json:"version"`
	GeneratedAt time.Time                `json:"generated_at"`
	Metadata    memoryCorpusEvalMetadata `json:"metadata"`
	Result      memoryeval.DatasetResult `json:"result"`
}

func cmdMemoryCorpusEvaluate(args []string) error {
	fs := flag.NewFlagSet("memory corpus-evaluate", flag.ContinueOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	manifestPath := fs.String("manifest", "", "私有 source manifest JSON（仅本地读取）")
	datasetPath := fs.String("dataset", "", "已匿名化的 evaluator JSONL")
	split := fs.String("split", "evaluation", "评估 split：development 或 evaluation")
	cutoffText := fs.String("cutoffs", "1,3,5", "逗号分隔的排名截断点")
	limit := fs.Int("limit", 10, "生产检索返回上限（1..100）")
	retriever := fs.String("retriever", "session_event", "检索路径：session_event（首个基线）或 combined（SessionEvent + policy-enabled Artifact）")
	outPath := fs.String("out", "", "必须指定一个不存在的私有 JSON 报告文件")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("memory corpus-evaluate 不接受额外参数")
	}
	if strings.TrimSpace(*manifestPath) == "" || strings.TrimSpace(*datasetPath) == "" || strings.TrimSpace(*outPath) == "" {
		return errors.New("必须同时指定 -manifest、-dataset 和 -out")
	}
	if *limit <= 0 || *limit > 100 {
		return errors.New("-limit 必须在 1..100 之间")
	}
	cutoffs, err := parseMemoryEvalCutoffs(*cutoffText)
	if err != nil {
		return err
	}
	if cutoffs[len(cutoffs)-1] > *limit {
		return errors.New("-limit 不能小于最大 cutoff")
	}
	manifestAbs, err := filepath.Abs(*manifestPath)
	if err != nil {
		return err
	}
	datasetAbs, err := filepath.Abs(*datasetPath)
	if err != nil {
		return err
	}
	outAbs, err := filepath.Abs(*outPath)
	if err != nil {
		return err
	}
	if outAbs == manifestAbs || outAbs == datasetAbs {
		return errors.New("报告输出不能覆盖 manifest 或 dataset")
	}
	manifestBytes, err := readBoundedPrivateFile(manifestAbs, maxPrivateManifestBytes)
	if err != nil {
		return fmt.Errorf("读取 private manifest: %w", err)
	}
	manifestDigest := sha256.Sum256(manifestBytes)
	manifest, err := decodeMemoryCorpusEvalManifest(bytes.NewReader(manifestBytes))
	if err != nil {
		return fmt.Errorf("读取 private manifest: %w", err)
	}
	datasetBytes, err := readBoundedPrivateFile(datasetAbs, maxPrivateDatasetBytes)
	if err != nil {
		return fmt.Errorf("读取匿名 evaluator dataset: %w", err)
	}
	datasetDigest := sha256.Sum256(datasetBytes)
	queries, err := memoryeval.DecodeJSONL(bytes.NewReader(datasetBytes))
	if err != nil {
		return fmt.Errorf("读取 evaluator dataset: %w", err)
	}
	if manifest.Version != 1 || strings.TrimSpace(manifest.WorkspaceAlias) == "" || strings.TrimSpace(manifest.WorkspaceID) == "" {
		return errors.New("private manifest version or workspace identity is invalid")
	}
	syntheticWorkspace := "synthetic-workspace:" + manifest.WorkspaceAlias
	for _, query := range queries {
		if query.WorkspaceID != syntheticWorkspace {
			return fmt.Errorf("query %q does not belong to this manifest workspace alias", query.QueryID)
		}
	}
	if *retriever != "session_event" && *retriever != "combined" {
		return errors.New("-retriever 必须是 session_event 或 combined")
	}
	retrieverVersion, retrieverDescription, err := memoryCorpusEvalRetrieverInfo(*retriever)
	if err != nil {
		return err
	}
	if err := validateMemoryCorpusEvalRetrieverLabels(queries, *split, *retriever); err != nil {
		return err
	}
	if manifest.GeneratedAt.IsZero() {
		return errors.New("private manifest is missing its corpus generation timestamp")
	}
	ctx := context.Background()
	snapshotDir, err := os.MkdirTemp("", "loom-memory-eval-")
	if err != nil {
		return fmt.Errorf("create private evaluation snapshot directory: %w", err)
	}
	defer os.RemoveAll(snapshotDir)
	snapshotPath := filepath.Join(snapshotDir, "snapshot.sqlite")
	source, err := sqlite.OpenReadOnly(*dbPath)
	if err != nil {
		return fmt.Errorf("open Loom SQLite database read-only: %w", err)
	}
	backupErr := source.BackupTo(ctx, snapshotPath)
	closeSourceErr := source.Close()
	if backupErr != nil {
		return fmt.Errorf("create consistent evaluation database snapshot: %w", backupErr)
	}
	if closeSourceErr != nil {
		return fmt.Errorf("close source database after snapshot: %w", closeSourceErr)
	}
	snapshotDigest, err := sha256File(snapshotPath)
	if err != nil {
		return fmt.Errorf("fingerprint evaluation database snapshot: %w", err)
	}
	store, err := sqlite.OpenReadOnly(snapshotPath)
	if err != nil {
		return fmt.Errorf("open immutable evaluation snapshot read-only: %w", err)
	}
	defer store.Close()
	querySources := make(map[string]string, len(manifest.QuerySources))
	for _, source := range manifest.QuerySources {
		if strings.TrimSpace(source.QueryAlias) == "" || strings.TrimSpace(source.JobID) == "" {
			return errors.New("private manifest has an incomplete query source")
		}
		if _, exists := querySources[source.QueryAlias]; exists {
			return fmt.Errorf("private manifest repeats query alias %q", source.QueryAlias)
		}
		workspaceID, _, lookupErr := store.JobWorkspace(source.JobID)
		if lookupErr != nil || workspaceID != manifest.WorkspaceID {
			return fmt.Errorf("query source %q is absent or outside the manifest workspace", source.QueryAlias)
		}
		querySources[source.QueryAlias] = source.JobID
	}
	for _, query := range queries {
		if _, exists := querySources[query.QueryID]; !exists {
			return fmt.Errorf("dataset query alias %q is absent from private manifest", query.QueryID)
		}
	}
	identities := make(map[string]memoryeval.EvidenceIdentity, len(manifest.EvidenceSources)+64)
	sourceAliases := make(map[string]string, len(manifest.EvidenceSources)+64)
	for _, source := range manifest.EvidenceSources {
		if strings.TrimSpace(source.EvidenceAlias) == "" {
			return errors.New("private manifest has an empty evidence alias")
		}
		if _, exists := identities[source.EvidenceAlias]; exists {
			return fmt.Errorf("private manifest repeats evidence alias %q", source.EvidenceAlias)
		}
		kind := memoryeval.EvidenceKind(source.Kind)
		var sourceKey string
		switch kind {
		case memoryeval.EvidenceKindSessionEvent:
			if source.JobID == "" || source.EventID == "" || source.SessionID == "" {
				return fmt.Errorf("SessionEvent source %q is incomplete", source.EvidenceAlias)
			}
			var actualWorkspace string
			err := store.DB.QueryRowContext(ctx, `SELECT j.workspace_id FROM session_events e JOIN jobs j ON j.id=CASE WHEN instr(e.session_id, ':') > 0 THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1) ELSE e.session_id END WHERE j.id=? AND e.id=? AND e.session_id=?`, source.JobID, source.EventID, source.SessionID).Scan(&actualWorkspace)
			if err != nil || actualWorkspace != manifest.WorkspaceID {
				return fmt.Errorf("SessionEvent source alias %q is absent or outside the manifest workspace", source.EvidenceAlias)
			}
			sourceKey = memoryEvalSourceKey(kind, source.EventID)
		case memoryeval.EvidenceKindArtifact:
			if source.ArtifactID == "" {
				return fmt.Errorf("Artifact source %q is incomplete", source.EvidenceAlias)
			}
			var actualWorkspace string
			err := store.DB.QueryRowContext(ctx, `SELECT workspace_id FROM artifact_refs WHERE workspace_id=? AND id=?`, manifest.WorkspaceID, source.ArtifactID).Scan(&actualWorkspace)
			if err != nil || actualWorkspace != manifest.WorkspaceID {
				return fmt.Errorf("Artifact source alias %q is absent or outside the manifest workspace", source.EvidenceAlias)
			}
			sourceKey = memoryEvalSourceKey(kind, "artifact:"+manifest.WorkspaceID+":"+source.ArtifactID)
		default:
			return fmt.Errorf("evidence source alias %q has unsupported kind %q", source.EvidenceAlias, source.Kind)
		}
		if prior, exists := sourceAliases[sourceKey]; exists {
			return fmt.Errorf("manifest aliases %q and %q resolve to the same source", prior, source.EvidenceAlias)
		}
		identities[source.EvidenceAlias] = memoryeval.EvidenceIdentity{Kind: kind, WorkspaceID: syntheticWorkspace}
		sourceAliases[sourceKey] = source.EvidenceAlias
	}
	lookup := func(ref memoryeval.EvidenceRef) (memoryeval.EvidenceIdentity, bool) {
		identity, ok := identities[ref.ID]
		return identity, ok && identity.Kind == ref.Kind
	}
	result, err := memoryeval.EvaluateDataset(ctx, queries, *split, cutoffs, *limit, lookup,
		func(ctx context.Context, _ string, query string, requested int) ([]memoryeval.Evidence, error) {
			var hits []api.MemoryHit
			if *retriever == "session_event" {
				eventHits, err := store.SearchEvents(ctx, manifest.WorkspaceID, query, requested)
				if err != nil {
					return nil, err
				}
				hits = make([]api.MemoryHit, 0, len(eventHits))
				for _, eventHit := range eventHits {
					hits = append(hits, api.MemoryHit{
						EvidenceKind: api.MemoryEvidenceSessionEvent,
						SourceID:     eventHit.Event.ID, JobID: eventHit.JobID,
						EventID: eventHit.Event.ID, SessionID: eventHit.Event.SessionID,
						Seq: eventHit.Event.Seq, Kind: eventHit.Event.Kind,
						Time: eventHit.Event.Time, Payload: eventHit.Event.Payload, Rank: eventHit.Rank,
					})
				}
			} else {
				var err error
				hits, err = store.Search(ctx, manifest.WorkspaceID, query, requested)
				if err != nil {
					return nil, err
				}
			}
			out := make([]memoryeval.Evidence, 0, len(hits))
			for _, hit := range hits {
				kind, key, identityErr := memoryCorpusEvalHitIdentity(hit, manifest.WorkspaceID)
				if identityErr != nil {
					return nil, identityErr
				}
				switch kind {
				case memoryeval.EvidenceKindSessionEvent:
					var actualWorkspace string
					lookupErr := store.DB.QueryRowContext(ctx, `SELECT j.workspace_id FROM session_events e JOIN jobs j ON j.id=CASE WHEN instr(e.session_id, ':') > 0 THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1) ELSE e.session_id END WHERE j.id=? AND e.id=? AND e.session_id=?`, hit.JobID, hit.EventID, hit.SessionID).Scan(&actualWorkspace)
					if lookupErr != nil || actualWorkspace != manifest.WorkspaceID {
						return nil, errors.New("production search returned SessionEvent outside the selected workspace")
					}
				case memoryeval.EvidenceKindArtifact:
					var actualWorkspace string
					lookupErr := store.DB.QueryRowContext(ctx, `SELECT workspace_id FROM artifact_refs WHERE workspace_id=? AND id=?`, manifest.WorkspaceID, hit.Artifact.RefID).Scan(&actualWorkspace)
					if lookupErr != nil || actualWorkspace != manifest.WorkspaceID {
						return nil, errors.New("production search returned an unknown Artifact source")
					}
				}
				alias, exists := sourceAliases[key]
				if !exists {
					alias = fmt.Sprintf("retrieved-%06d", len(sourceAliases)+1)
					for {
						if _, collision := identities[alias]; !collision {
							break
						}
						alias = "x-" + alias
					}
					sourceAliases[key] = alias
					identities[alias] = memoryeval.EvidenceIdentity{Kind: kind, WorkspaceID: syntheticWorkspace}
				}
				out = append(out, memoryeval.Evidence{Kind: kind, ID: alias, WorkspaceID: syntheticWorkspace})
			}
			return out, nil
		})
	if err != nil {
		return fmt.Errorf("evaluate production workspace-scoped retrieval: %w", err)
	}
	revision, modified := memoryCorpusEvalBuildInfo()
	report := memoryCorpusEvalReport{
		Version: 1, GeneratedAt: time.Now().UTC(), Result: result,
		Metadata: memoryCorpusEvalMetadata{
			CodeRevision: revision, BuildModified: modified,
			GoVersion: runtime.Version(), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
			RetrieverVersion:       retrieverVersion,
			ManifestSHA256:         hex.EncodeToString(manifestDigest[:]),
			DatasetSHA256:          hex.EncodeToString(datasetDigest[:]),
			DatabaseSnapshotSHA256: snapshotDigest,
			CorpusGeneratedAt:      manifest.GeneratedAt,
		},
	}
	if err := writePrivateJSON(outAbs, report); err != nil {
		return fmt.Errorf("write private evaluation report: %w", err)
	}
	fmt.Fprintf(os.Stdout, "local-only retrieval evaluation report created: %s\n", outAbs)
	fmt.Fprintf(os.Stdout, "split=%s queries=%d; retriever=SQLite Store.Search (SessionEvent + policy-enabled Artifact)\n", result.Split, result.Aggregate.QueryCount)
	fmt.Fprintln(os.Stdout, "Report contains metrics and synthetic query aliases only; no source IDs, query text, or retrieved payloads are exported.")
	return nil
}

func memoryCorpusEvalRetrieverInfo(retriever string) (version, description string, err error) {
	switch retriever {
	case "session_event":
		return memoryCorpusRetrieverVersionSessionEvent, "SessionEvent Store.SearchEvents", nil
	case "combined":
		return memoryCorpusRetrieverVersionCombined, "combined Store.Search (SessionEvent + policy-enabled Artifact)", nil
	default:
		return "", "", fmt.Errorf("unsupported retrieval path %q", retriever)
	}
}

func decodeMemoryCorpusEvalManifest(reader io.Reader) (memoryCorpusEvalManifest, error) {
	var manifest memoryCorpusEvalManifest
	if err := memoryeval.DecodeStrictJSON(reader, &manifest); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func parseMemoryEvalCutoffs(raw string) ([]int, error) {
	parts := strings.Split(raw, ",")
	if len(parts) == 0 {
		return nil, errors.New("at least one cutoff is required")
	}
	cutoffs := make([]int, 0, len(parts))
	seen := make(map[int]struct{}, len(parts))
	for _, part := range parts {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || value <= 0 || value > 100 {
			return nil, fmt.Errorf("invalid memory evaluation cutoff %q", part)
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		cutoffs = append(cutoffs, value)
	}
	if len(cutoffs) == 0 {
		return nil, errors.New("at least one cutoff is required")
	}
	return cutoffs, nil
}

func memoryEvalSourceKey(kind memoryeval.EvidenceKind, sourceID string) string {
	return string(kind) + ":" + sourceID
}

// memoryCorpusEvalHitIdentity validates that the public SourceID agrees with
// the typed provenance fields before a retrieval hit can be mapped to labels.
func memoryCorpusEvalHitIdentity(hit api.MemoryHit, workspaceID string) (memoryeval.EvidenceKind, string, error) {
	switch hit.EvidenceKind {
	case api.MemoryEvidenceSessionEvent:
		if hit.EventID == "" || hit.JobID == "" || hit.SessionID == "" || hit.SourceID != hit.EventID {
			return "", "", errors.New("production search returned incomplete or inconsistent SessionEvent provenance")
		}
		return memoryeval.EvidenceKindSessionEvent, memoryEvalSourceKey(memoryeval.EvidenceKindSessionEvent, hit.EventID), nil
	case api.MemoryEvidenceArtifact:
		if hit.Artifact == nil || hit.Artifact.RefID == "" || hit.Artifact.WorkspaceID != workspaceID {
			return "", "", errors.New("production search returned incomplete or foreign Artifact provenance")
		}
		wantSourceID := "artifact:" + workspaceID + ":" + hit.Artifact.RefID
		if hit.SourceID != wantSourceID {
			return "", "", errors.New("production search returned inconsistent Artifact source identity")
		}
		return memoryeval.EvidenceKindArtifact, memoryEvalSourceKey(memoryeval.EvidenceKindArtifact, hit.SourceID), nil
	default:
		return "", "", fmt.Errorf("production search returned unsupported evidence kind %q", hit.EvidenceKind)
	}
}

func readBoundedPrivateFile(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("private input exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func memoryCorpusEvalBuildInfo() (revision, modified string) {
	revision, modified = "unknown", "unknown"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return revision, modified
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	return revision, modified
}

func validateMemoryCorpusEvalRetrieverLabels(queries []memoryeval.Query, split, retriever string) error {
	if retriever != "session_event" && retriever != "combined" {
		return fmt.Errorf("unsupported retrieval path %q", retriever)
	}
	if retriever == "combined" {
		return nil
	}
	for _, query := range queries {
		if query.Split != split {
			continue
		}
		refs := [][]memoryeval.EvidenceRef{
			query.RelevantEvidence, query.PartiallyRelevantEvidence, query.HardNegativeEvidence,
		}
		for _, group := range refs {
			for _, ref := range group {
				if ref.Kind != memoryeval.EvidenceKindSessionEvent {
					return fmt.Errorf("split %q contains non-SessionEvent labels; use -retriever combined or remove those labels", split)
				}
			}
		}
	}
	return nil
}
