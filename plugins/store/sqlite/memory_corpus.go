package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/security"
)

const (
	memoryCorpusMaxJobs = 30
	// Bound database work independently from the number of valid queries emitted.
	memoryCorpusMaxJobScan    = 10000
	memoryCorpusMaxCandidates = 12
	memoryCorpusMaxTaskBytes  = 1600
	memoryCorpusMaxExcerpt    = 1200
)

// MemoryCorpusWorksheet is a private review artifact. CandidateRelation is
// provenance only; it is deliberately not a relevance label.
type MemoryCorpusWorksheet struct {
	Version        int                          `json:"version"`
	WorkspaceAlias string                       `json:"workspace_alias"`
	Queries        []MemoryCorpusQueryCandidate `json:"queries"`
}

type MemoryCorpusQueryCandidate struct {
	QueryAlias string `json:"query_alias"`
	QuerySeed  string `json:"query_seed"`
	// Bootstrap is intentionally conservative: an annotator must review the
	// query category and promote a query to the evaluation split explicitly.
	Category   string                          `json:"category"`
	Split      string                          `json:"split"`
	Candidates []MemoryCorpusEvidenceCandidate `json:"candidates"`
}

type MemoryCorpusEvidenceCandidate struct {
	EvidenceAlias     string `json:"evidence_alias"`
	Kind              string `json:"kind"`
	CandidateRelation string `json:"candidate_relation"`
	Excerpt           string `json:"excerpt"`
}

// MemoryCorpusSourceManifest contains real source identities and must be kept
// separate from the worksheet with owner-only filesystem permissions.
type MemoryCorpusSourceManifest struct {
	Version                int                          `json:"version"`
	WorkspaceAlias         string                       `json:"workspace_alias"`
	WorkspaceID            string                       `json:"workspace_id"`
	GeneratedAt            time.Time                    `json:"generated_at"`
	DatabaseSnapshotSHA256 string                       `json:"database_snapshot_sha256"`
	QuerySources           []MemoryCorpusQuerySource    `json:"query_sources"`
	EvidenceSources        []MemoryCorpusEvidenceSource `json:"evidence_sources"`
}

type MemoryCorpusQuerySource struct {
	QueryAlias string `json:"query_alias"`
	JobID      string `json:"job_id"`
}

type MemoryCorpusEvidenceSource struct {
	EvidenceAlias string `json:"evidence_alias"`
	Kind          string `json:"kind"`
	JobID         string `json:"job_id"`
	EventID       string `json:"event_id"`
	SessionID     string `json:"session_id"`
	ArtifactID    string `json:"artifact_id,omitempty"`
}

type memoryCorpusJob struct {
	id   string
	task string
}

type memoryCorpusEvent struct {
	jobID   string
	eventID string
	session string
	kind    string
	excerpt string
}

type memoryCorpusArtifact struct {
	refID   string
	excerpt string
}

// BuildMemoryCorpusWorksheet discovers candidate queries and typed SessionEvent
// evidence from a single workspace. It must be called on a read-only Store
// backed by an immutable SQLite snapshot. It does not assign relevance labels.
func (s *Store) BuildMemoryCorpusWorksheet(
	ctx context.Context,
	workspaceID string,
	maxJobs int,
	maxCandidatesPerQuery int,
) (MemoryCorpusWorksheet, MemoryCorpusSourceManifest, error) {
	if s == nil || s.DB == nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, errors.New("SQLite store is not initialized")
	}
	if ctx == nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, errors.New("corpus context is required")
	}
	if err := ctx.Err(); err != nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, errors.New("exact workspace ID is required")
	}
	if maxJobs <= 0 || maxJobs > memoryCorpusMaxJobs {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, fmt.Errorf("max Jobs must be within 1..%d", memoryCorpusMaxJobs)
	}
	if maxCandidatesPerQuery <= 0 || maxCandidatesPerQuery > memoryCorpusMaxCandidates {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, fmt.Errorf("candidate limit must be within 1..%d", memoryCorpusMaxCandidates)
	}

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, fmt.Errorf("begin read-only corpus snapshot transaction: %w", err)
	}
	defer tx.Rollback()

	jobs, err := loadMemoryCorpusJobs(ctx, tx, workspaceID, memoryCorpusMaxJobScan+1)
	if err != nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
	}
	scanLimitReached := len(jobs) > memoryCorpusMaxJobScan
	if scanLimitReached {
		jobs = jobs[:memoryCorpusMaxJobScan]
	}
	worksheet := MemoryCorpusWorksheet{Version: 1}
	manifest := MemoryCorpusSourceManifest{
		Version: 1, WorkspaceID: workspaceID, GeneratedAt: time.Now().UTC(),
		QuerySources:    make([]MemoryCorpusQuerySource, 0, len(jobs)),
		EvidenceSources: make([]MemoryCorpusEvidenceSource, 0, len(jobs)*maxCandidatesPerQuery),
	}
	aliasSet := make(map[string]struct{}, 1+len(jobs)*(maxCandidatesPerQuery+1))
	evidenceAliases := make(map[string]string)
	artifactLimit := maxCandidatesPerQuery / 4
	eventBudget := maxCandidatesPerQuery - artifactLimit
	artifacts := make([]memoryCorpusArtifact, 0)
	if artifactLimit > 0 {
		artifacts, err = loadMemoryCorpusArtifacts(ctx, tx, workspaceID, artifactLimit)
		if err != nil {
			return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
		}
	}
	workspaceAlias, err := newMemoryCorpusAlias("ws", aliasSet)
	if err != nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
	}
	worksheet.WorkspaceAlias = workspaceAlias
	manifest.WorkspaceAlias = workspaceAlias

	for _, job := range jobs {
		if len(worksheet.Queries) >= maxJobs {
			break
		}
		if err := ctx.Err(); err != nil {
			return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
		}
		seed := boundedMemoryCorpusText(security.RedactMemoryPayload(job.task), memoryCorpusMaxTaskBytes)
		if strings.TrimSpace(seed) == "" {
			continue
		}
		originLimit := (eventBudget + 1) / 2
		origin, err := loadMemoryCorpusEvents(ctx, tx, job.id, "", workspaceID, originLimit)
		if err != nil {
			return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
		}
		if len(origin) == 0 {
			continue
		}
		otherLimit := eventBudget - len(origin)
		other := make([]memoryCorpusEvent, 0)
		if otherLimit > 0 {
			other, err = loadMemoryCorpusEvents(ctx, tx, job.id, workspaceID, workspaceID, otherLimit)
			if err != nil {
				return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
			}
		}

		queryAlias, err := newMemoryCorpusAlias("q", aliasSet)
		if err != nil {
			return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
		}
		query := MemoryCorpusQueryCandidate{
			QueryAlias: queryAlias, QuerySeed: seed,
			Category: "literal", Split: "development",
			Candidates: make([]MemoryCorpusEvidenceCandidate, 0, len(origin)+len(other)),
		}
		manifest.QuerySources = append(manifest.QuerySources, MemoryCorpusQuerySource{QueryAlias: queryAlias, JobID: job.id})
		for _, candidate := range append(origin, other...) {
			sourceKey := "session_event:" + candidate.eventID
			evidenceAlias, exists := evidenceAliases[sourceKey]
			if !exists {
				evidenceAlias, err = newMemoryCorpusAlias("ev", aliasSet)
				if err != nil {
					return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
				}
				evidenceAliases[sourceKey] = evidenceAlias
				manifest.EvidenceSources = append(manifest.EvidenceSources, MemoryCorpusEvidenceSource{
					EvidenceAlias: evidenceAlias, Kind: "session_event", JobID: candidate.jobID,
					EventID: candidate.eventID, SessionID: candidate.session,
				})
			}
			relation := "same_workspace_other_job"
			if candidate.jobID == job.id {
				relation = "originating_job"
			}
			query.Candidates = append(query.Candidates, MemoryCorpusEvidenceCandidate{
				EvidenceAlias: evidenceAlias, Kind: "session_event",
				CandidateRelation: relation, Excerpt: boundedMemoryCorpusText(
					security.RedactMemoryPayload(candidate.excerpt), memoryCorpusMaxExcerpt),
			})
		}
		for _, artifact := range artifacts {
			sourceKey := "artifact:" + artifact.refID
			evidenceAlias, exists := evidenceAliases[sourceKey]
			if !exists {
				evidenceAlias, err = newMemoryCorpusAlias("ev", aliasSet)
				if err != nil {
					return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, err
				}
				evidenceAliases[sourceKey] = evidenceAlias
				manifest.EvidenceSources = append(manifest.EvidenceSources, MemoryCorpusEvidenceSource{
					EvidenceAlias: evidenceAlias, Kind: "artifact", ArtifactID: artifact.refID,
				})
			}
			query.Candidates = append(query.Candidates, MemoryCorpusEvidenceCandidate{
				EvidenceAlias: evidenceAlias, Kind: "artifact",
				CandidateRelation: "same_workspace_artifact",
				Excerpt:           boundedMemoryCorpusText(security.RedactMemoryPayload(artifact.excerpt), memoryCorpusMaxExcerpt),
			})
		}
		worksheet.Queries = append(worksheet.Queries, query)
	}
	if scanLimitReached && len(worksheet.Queries) < maxJobs {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, fmt.Errorf(
			"corpus candidate scan limit reached (%d Jobs) before producing %d valid queries; narrow the workspace or raise the reviewed scan bound",
			memoryCorpusMaxJobScan, maxJobs,
		)
	}
	if len(worksheet.Queries) == 0 {
		counts, diagnosticErr := diagnoseMemoryCorpusJobs(ctx, tx, workspaceID)
		if diagnosticErr != nil {
			return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, diagnosticErr
		}
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, fmt.Errorf(
			"no eligible real corpus queries found: database_jobs=%d database_workspaces=%d selected_workspace_jobs=%d completed_live_jobs=%d jobs_with_session_events=%d jobs_with_search_projection=%d; if database_jobs>0 but selected_workspace_jobs=0, -workdir does not select the workspace used by this database",
			counts.databaseJobs, counts.databaseWorkspaces, counts.workspaceJobs, counts.completedLiveJobs, counts.jobsWithEvents, counts.jobsWithProjection,
		)
	}
	if err := tx.Commit(); err != nil {
		return MemoryCorpusWorksheet{}, MemoryCorpusSourceManifest{}, fmt.Errorf("finish corpus snapshot read: %w", err)
	}
	return worksheet, manifest, nil
}

type memoryCorpusDiagnosticCounts struct {
	databaseJobs       int
	databaseWorkspaces int
	workspaceJobs      int
	completedLiveJobs  int
	jobsWithEvents     int
	jobsWithProjection int
}

// diagnoseMemoryCorpusJobs distinguishes a workspace mismatch from missing
// execution history or missing redacted search projections. It reads counts only;
// no source identifiers or payloads leave the local database.
func diagnoseMemoryCorpusJobs(ctx context.Context, tx *sql.Tx, workspaceID string) (memoryCorpusDiagnosticCounts, error) {
	const jobExpr = `CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END`
	var counts memoryCorpusDiagnosticCounts
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(DISTINCT workspace_id) FROM jobs`).Scan(
		&counts.databaseJobs, &counts.databaseWorkspaces,
	); err != nil {
		return memoryCorpusDiagnosticCounts{}, fmt.Errorf("count local corpus database Jobs: %w", err)
	}
	err := tx.QueryRowContext(ctx, `SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN j.status='done' AND j.execution_mode='live' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN j.status='done' AND j.execution_mode='live' AND EXISTS (
			SELECT 1 FROM session_events e WHERE `+jobExpr+`=j.id
		) THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN j.status='done' AND j.execution_mode='live' AND EXISTS (
			SELECT 1 FROM session_events e
			JOIN session_event_search_projection p ON p.event_id=e.id
			WHERE `+jobExpr+`=j.id
		) THEN 1 ELSE 0 END),0)
		FROM jobs j WHERE j.workspace_id=?`, workspaceID).Scan(
		&counts.workspaceJobs, &counts.completedLiveJobs, &counts.jobsWithEvents, &counts.jobsWithProjection,
	)
	if err != nil {
		return memoryCorpusDiagnosticCounts{}, fmt.Errorf("diagnose local corpus source eligibility: %w", err)
	}
	return counts, nil
}

func loadMemoryCorpusJobs(ctx context.Context, tx *sql.Tx, workspaceID string, limit int) ([]memoryCorpusJob, error) {
	const jobExpr = `CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END`
	rows, err := tx.QueryContext(ctx, `SELECT j.id,j.task
		FROM jobs j
		WHERE j.workspace_id=? AND j.status='done' AND j.execution_mode='live'
		AND EXISTS (
			SELECT 1
			FROM session_events e
			JOIN session_event_search_projection p ON p.event_id=e.id
			WHERE `+jobExpr+`=j.id
		)
		ORDER BY j.ended_at DESC,j.created_at DESC,j.id ASC
		LIMIT ?`, workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("discover completed live Jobs for local corpus: %w", err)
	}
	defer rows.Close()
	jobs := make([]memoryCorpusJob, 0, limit)
	for rows.Next() {
		var job memoryCorpusJob
		if err := rows.Scan(&job.id, &job.task); err != nil {
			return nil, fmt.Errorf("read local corpus Job candidate: %w", err)
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate local corpus Job candidates: %w", err)
	}
	return jobs, nil
}

func loadMemoryCorpusEvents(
	ctx context.Context,
	tx *sql.Tx,
	excludeJobID string,
	workspaceID string,
	originWorkspaceID string,
	limit int,
) ([]memoryCorpusEvent, error) {
	if limit <= 0 {
		return nil, nil
	}
	const jobExpr = `CASE
		WHEN instr(e.session_id, ':') > 0
		THEN substr(e.session_id, 1, instr(e.session_id, ':') - 1)
		ELSE e.session_id
	END`
	query := `SELECT j.id,e.id,e.session_id,e.kind,p.payload
		FROM session_events e
		JOIN session_event_search_projection p ON p.event_id=e.id
		JOIN jobs j ON j.id=` + jobExpr + `
		WHERE j.workspace_id=? AND j.status='done' AND j.execution_mode='live'`
	args := []any{originWorkspaceID}
	if workspaceID == "" {
		query += " AND j.id=?"
		args = append(args, excludeJobID)
	} else {
		query += " AND j.id<>?"
		args = append(args, excludeJobID)
	}
	query += " ORDER BY e.ts DESC,e.id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load local corpus SessionEvent candidates: %w", err)
	}
	defer rows.Close()
	out := make([]memoryCorpusEvent, 0, limit)
	for rows.Next() {
		var item memoryCorpusEvent
		if err := rows.Scan(&item.jobID, &item.eventID, &item.session, &item.kind, &item.excerpt); err != nil {
			return nil, fmt.Errorf("read local corpus SessionEvent candidate: %w", err)
		}
		item.excerpt = boundedMemoryCorpusText(item.excerpt, memoryCorpusMaxExcerpt)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate local corpus SessionEvent candidates: %w", err)
	}
	return out, nil
}

func newMemoryCorpusAlias(prefix string, used map[string]struct{}) (string, error) {
	for attempts := 0; attempts < 8; attempts++ {
		var raw [12]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", fmt.Errorf("generate local corpus alias: %w", err)
		}
		alias := prefix + "-" + hex.EncodeToString(raw[:])
		if _, exists := used[alias]; exists {
			continue
		}
		used[alias] = struct{}{}
		return alias, nil
	}
	return "", errors.New("could not generate a unique local corpus alias")
}

func boundedMemoryCorpusText(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for !utf8.ValidString(value) && len(value) > 0 {
		value = value[:len(value)-1]
	}
	return strings.TrimSpace(value)
}

func loadMemoryCorpusArtifacts(ctx context.Context, tx *sql.Tx, workspaceID string, limit int) ([]memoryCorpusArtifact, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.id,p.content
		FROM artifact_memory_search_projection p
		JOIN artifact_refs r ON r.workspace_id=p.workspace_id AND r.id=p.ref_id
		JOIN artifact_memory_index_policy policy
			ON policy.workspace_id=p.workspace_id AND policy.ref_id=p.ref_id
		WHERE p.workspace_id=? AND policy.enabled=1
			AND policy.policy_version=p.policy_version
			AND p.sha256=r.sha256
			AND p.source_path=r.source_path
			AND p.file_name=r.file_name
		ORDER BY r.captured_at DESC,r.id ASC
		LIMIT ?`, workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("load explicitly indexed local Artifact candidates: %w", err)
	}
	defer rows.Close()
	out := make([]memoryCorpusArtifact, 0, limit)
	for rows.Next() {
		var item memoryCorpusArtifact
		if err := rows.Scan(&item.refID, &item.excerpt); err != nil {
			return nil, fmt.Errorf("read local Artifact candidate: %w", err)
		}
		item.excerpt = boundedMemoryCorpusText(item.excerpt, memoryCorpusMaxExcerpt)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate local Artifact candidates: %w", err)
	}
	return out, nil
}
