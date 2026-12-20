package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const maxVerificationOutputBytes = 64 << 10

// DelegationVerification is an immutable record of a command executed by Loom
// against a direct Child workspace. It is deliberately separate from the
// Parent-authored DelegationReview ledger.
type DelegationVerification struct {
	ID              string    `json:"id"`
	ParentJobID     string    `json:"parent_job_id"`
	ToolCallID      string    `json:"tool_call_id"`
	TaskID          string    `json:"task_id"`
	ChildJobID      string    `json:"child_job_id"`
	ArtifactRef     string    `json:"artifact_ref"`
	ArtifactSHA256  string    `json:"artifact_sha256"`
	Criterion       string    `json:"criterion"`
	Command         string    `json:"command"`
	Args            []string  `json:"args"`
	Executor        string    `json:"executor"`
	Isolated        bool      `json:"isolated"`
	Status          string    `json:"status"`
	ExitCode        int       `json:"exit_code"`
	Stdout          string    `json:"stdout"`
	Stderr          string    `json:"stderr"`
	StdoutSHA256    string    `json:"stdout_sha256"`
	StderrSHA256    string    `json:"stderr_sha256"`
	StdoutTruncated bool      `json:"stdout_truncated"`
	StderrTruncated bool      `json:"stderr_truncated"`
	Error           string    `json:"error,omitempty"`
	StartedAt       time.Time `json:"started_at"`
	FinishedAt      time.Time `json:"finished_at"`
}

// DelegationVerificationTarget is resolved before command execution. The
// returned path is the immutable execution path persisted for the Child Job.
type DelegationVerificationTarget struct {
	ChildJobID     string
	ExecutionPath  string
	ArtifactSHA256 string
	ToolCallID     string
}

// ResolveDelegationVerificationTarget authorizes a verification command only
// for an exact acceptance criterion and artifact belonging to a direct Child.
func (s *Store) ResolveDelegationVerificationTarget(
	ctx context.Context, parentJobID, taskID, artifactRef, criterion string,
) (DelegationVerificationTarget, error) {
	var target DelegationVerificationTarget
	if ctx == nil {
		return target, errors.New("verification context is required")
	}
	if err := ctx.Err(); err != nil {
		return target, err
	}
	for name, value := range map[string]string{
		"Parent Job ID": parentJobID, "task ID": taskID,
		"artifact ref": artifactRef, "criterion": criterion,
	} {
		if strings.TrimSpace(value) == "" {
			return target, fmt.Errorf("%s is required", name)
		}
	}
	workspaceID, _, err := s.JobWorkspace(parentJobID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return target, errors.New("Parent Job was not found")
		}
		return target, fmt.Errorf("load Parent workspace: %w", err)
	}
	artifact, _, err := s.ReadArtifact(ctx, workspaceID, artifactRef, 8<<20)
	if err != nil {
		return target, fmt.Errorf("read verification artifact metadata and verify digest: %w", err)
	}
	if artifact.JobID == "" {
		return target, errors.New("verification artifact is not associated with a Child Job")
	}
	var toolCallID, taskJSON string
	if err := s.DB.QueryRowContext(ctx, `SELECT tool_call_id,task_json FROM delegation_tasks
		WHERE parent_job=? AND task_id=? AND child_job=?`, parentJobID, taskID, artifact.JobID).Scan(&toolCallID, &taskJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return target, errors.New("artifact does not belong to the requested direct Child task")
		}
		return target, fmt.Errorf("load persisted delegation task: %w", err)
	}
	var task struct {
		AcceptanceCriteria []string `json:"acceptance_criteria"`
	}
	if err := json.Unmarshal([]byte(taskJSON), &task); err != nil {
		return target, fmt.Errorf("decode persisted acceptance criteria: %w", err)
	}
	matched := false
	for _, declared := range task.AcceptanceCriteria {
		if strings.TrimSpace(declared) == strings.TrimSpace(criterion) {
			matched = true
			break
		}
	}
	if !matched {
		return target, errors.New("verification criterion must exactly match a criterion declared in the persisted delegation task")
	}
	owned, err := s.IsDelegatedChildOf(parentJobID, artifact.JobID)
	if err != nil {
		return target, fmt.Errorf("verify direct Child ownership: %w", err)
	}
	if !owned {
		return target, errors.New("verification Job is not a direct Child of the Parent Job")
	}
	executionPath, err := s.JobExecutionPath(artifact.JobID)
	if err != nil {
		return target, fmt.Errorf("load Child execution path: %w", err)
	}
	if !filepath.IsAbs(executionPath) || filepath.Clean(executionPath) != executionPath {
		return target, errors.New("Child Job has no valid immutable execution path")
	}
	return DelegationVerificationTarget{
		ChildJobID: artifact.JobID, ExecutionPath: executionPath,
		ArtifactSHA256: artifact.SHA256, ToolCallID: toolCallID,
	}, nil
}

// StartDelegationVerification durably records intent before a command can produce side effects.
// A row left in "running" means execution may have started but no terminal result was committed;
// callers must reconcile it rather than automatically retrying the command.
func (s *Store) StartDelegationVerification(ctx context.Context, run DelegationVerification) (DelegationVerification, error) {
	if ctx == nil {
		return DelegationVerification{}, errors.New("verification context is required")
	}
	if err := ctx.Err(); err != nil {
		return DelegationVerification{}, err
	}
	if strings.TrimSpace(run.ID) == "" || len(run.ID) > 128 ||
		strings.TrimSpace(run.Command) == "" || len(run.Command) > 1024 ||
		strings.TrimSpace(run.Executor) == "" || run.StartedAt.IsZero() {
		return DelegationVerification{}, errors.New("verification identity, command, executor, and start time are required")
	}
	if len(run.Args) > 64 {
		return DelegationVerification{}, errors.New("verification accepts at most 64 command arguments")
	}
	for _, arg := range run.Args {
		if len(arg) > 4096 {
			return DelegationVerification{}, errors.New("verification command argument exceeds 4096 bytes")
		}
	}
	target, err := s.ResolveDelegationVerificationTarget(ctx, run.ParentJobID, run.TaskID, run.ArtifactRef, run.Criterion)
	if err != nil {
		return DelegationVerification{}, err
	}
	if target.ChildJobID != run.ChildJobID || target.ArtifactSHA256 != run.ArtifactSHA256 || target.ToolCallID != run.ToolCallID {
		return DelegationVerification{}, errors.New("verification target identity changed before execution")
	}
	argsJSON, err := json.Marshal(run.Args)
	if err != nil {
		return DelegationVerification{}, fmt.Errorf("encode verification arguments: %w", err)
	}
	emptyHash := sha256.Sum256(nil)
	emptyDigest := hex.EncodeToString(emptyHash[:])
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return DelegationVerification{}, fmt.Errorf("begin verification attempt transaction: %w", err)
	}
	defer tx.Rollback()
	var currentSHA, currentJob string
	if err := tx.QueryRowContext(ctx, `SELECT sha256,COALESCE(job_id,'') FROM artifact_refs
		WHERE workspace_id=(SELECT workspace_id FROM jobs WHERE id=?) AND id=?`, run.ParentJobID, run.ArtifactRef).Scan(&currentSHA, &currentJob); err != nil {
		return DelegationVerification{}, fmt.Errorf("recheck verification artifact before execution: %w", err)
	}
	if currentSHA != run.ArtifactSHA256 || currentJob != run.ChildJobID {
		return DelegationVerification{}, errors.New("verification artifact identity changed before execution")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO delegation_verifications (
		id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,criterion,
		command,args_json,executor,isolated,status,exit_code,stdout,stderr,stdout_sha256,stderr_sha256,
		stdout_truncated,stderr_truncated,error,started_at,finished_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		run.ID, run.ParentJobID, run.ToolCallID, run.TaskID, run.ChildJobID, run.ArtifactRef,
		run.ArtifactSHA256, strings.TrimSpace(run.Criterion), run.Command, string(argsJSON),
		run.Executor, verificationBoolInt(run.Isolated), "running", -1, "", "",
		emptyDigest, emptyDigest, 0, 0, "", run.StartedAt.UTC().UnixMilli(), 0)
	if err != nil {
		return DelegationVerification{}, fmt.Errorf("persist verification attempt before execution: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return DelegationVerification{}, fmt.Errorf("commit verification attempt before execution: %w", err)
	}
	run.Status, run.ExitCode = "running", -1
	run.Stdout, run.Stderr, run.Error = "", "", ""
	run.StdoutSHA256, run.StderrSHA256 = emptyDigest, emptyDigest
	run.FinishedAt = time.Time{}
	return run, nil
}

// RecordDelegationVerification persists the actual executor result. Authorization
// is rechecked after execution so artifact replacement or task reassignment fails closed.
func (s *Store) RecordDelegationVerification(ctx context.Context, run DelegationVerification) (DelegationVerification, error) {
	if ctx == nil {
		return DelegationVerification{}, errors.New("verification context is required")
	}
	if err := ctx.Err(); err != nil {
		return DelegationVerification{}, err
	}
	if strings.TrimSpace(run.ID) == "" || len(run.ID) > 128 {
		return DelegationVerification{}, errors.New("verification ID is required and must be at most 128 bytes")
	}
	if strings.TrimSpace(run.Command) == "" || len(run.Command) > 1024 {
		return DelegationVerification{}, errors.New("verification command is required and must be at most 1024 bytes")
	}
	if len(run.Args) > 64 {
		return DelegationVerification{}, errors.New("verification accepts at most 64 command arguments")
	}
	for _, arg := range run.Args {
		if len(arg) > 4096 {
			return DelegationVerification{}, errors.New("verification command argument exceeds 4096 bytes")
		}
	}
	if strings.TrimSpace(run.Executor) == "" {
		return DelegationVerification{}, errors.New("verification executor identity is required")
	}
	if run.Status != "passed" && run.Status != "failed" && run.Status != "error" {
		return DelegationVerification{}, fmt.Errorf("unsupported verification status %q", run.Status)
	}
	if run.Status == "passed" && (run.ExitCode != 0 || run.Error != "") {
		return DelegationVerification{}, errors.New("passed verification requires exit code zero and no execution error")
	}
	if run.Status == "failed" && run.ExitCode == 0 {
		return DelegationVerification{}, errors.New("failed verification requires a non-zero exit code")
	}
	if run.Status == "error" && strings.TrimSpace(run.Error) == "" {
		return DelegationVerification{}, errors.New("execution-error verification requires an error description")
	}
	if run.StartedAt.IsZero() || run.FinishedAt.Before(run.StartedAt) {
		return DelegationVerification{}, errors.New("verification timestamps are invalid")
	}
	target, err := s.ResolveDelegationVerificationTarget(ctx, run.ParentJobID, run.TaskID, run.ArtifactRef, run.Criterion)
	if err != nil {
		return DelegationVerification{}, err
	}
	if target.ChildJobID != run.ChildJobID || target.ArtifactSHA256 != run.ArtifactSHA256 || target.ToolCallID != run.ToolCallID {
		return DelegationVerification{}, errors.New("verification target identity changed during execution")
	}
	argsJSON, err := json.Marshal(run.Args)
	if err != nil {
		return DelegationVerification{}, fmt.Errorf("encode verification arguments: %w", err)
	}
	stdoutHash := sha256.Sum256([]byte(run.Stdout))
	stderrHash := sha256.Sum256([]byte(run.Stderr))
	run.StdoutSHA256 = hex.EncodeToString(stdoutHash[:])
	run.StderrSHA256 = hex.EncodeToString(stderrHash[:])
	if len(run.Stdout) > maxVerificationOutputBytes {
		run.Stdout = run.Stdout[:maxVerificationOutputBytes]
		run.StdoutTruncated = true
	}
	if len(run.Stderr) > maxVerificationOutputBytes {
		run.Stderr = run.Stderr[:maxVerificationOutputBytes]
		run.StderrTruncated = true
	}
	if len(run.Error) > 8192 {
		run.Error = run.Error[:8192]
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return DelegationVerification{}, fmt.Errorf("begin verification transaction: %w", err)
	}
	defer tx.Rollback()
	var currentSHA, currentJob string
	if err := tx.QueryRowContext(ctx, `SELECT sha256,COALESCE(job_id,'') FROM artifact_refs
		WHERE workspace_id=(SELECT workspace_id FROM jobs WHERE id=?) AND id=?`, run.ParentJobID, run.ArtifactRef).Scan(&currentSHA, &currentJob); err != nil {
		return DelegationVerification{}, fmt.Errorf("recheck verification artifact: %w", err)
	}
	if currentSHA != run.ArtifactSHA256 || currentJob != run.ChildJobID {
		return DelegationVerification{}, errors.New("verification artifact identity changed before persistence")
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO delegation_verifications (
		id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,criterion,
		command,args_json,executor,isolated,status,exit_code,stdout,stderr,stdout_sha256,stderr_sha256,
		stdout_truncated,stderr_truncated,error,started_at,finished_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		status=excluded.status,exit_code=excluded.exit_code,stdout=excluded.stdout,stderr=excluded.stderr,
		stdout_sha256=excluded.stdout_sha256,stderr_sha256=excluded.stderr_sha256,
		stdout_truncated=excluded.stdout_truncated,stderr_truncated=excluded.stderr_truncated,
		error=excluded.error,finished_at=excluded.finished_at
	WHERE delegation_verifications.status='running'
		AND delegation_verifications.parent_job=excluded.parent_job
		AND delegation_verifications.tool_call_id=excluded.tool_call_id
		AND delegation_verifications.task_id=excluded.task_id
		AND delegation_verifications.child_job=excluded.child_job
		AND delegation_verifications.artifact_ref=excluded.artifact_ref
		AND delegation_verifications.artifact_sha256=excluded.artifact_sha256
		AND delegation_verifications.criterion=excluded.criterion
		AND delegation_verifications.command=excluded.command
		AND delegation_verifications.args_json=excluded.args_json
		AND delegation_verifications.executor=excluded.executor
		AND delegation_verifications.started_at=excluded.started_at`,
		run.ID, run.ParentJobID, run.ToolCallID, run.TaskID, run.ChildJobID, run.ArtifactRef,
		run.ArtifactSHA256, strings.TrimSpace(run.Criterion), run.Command, string(argsJSON),
		run.Executor, verificationBoolInt(run.Isolated), run.Status, run.ExitCode, run.Stdout, run.Stderr,
		run.StdoutSHA256, run.StderrSHA256, verificationBoolInt(run.StdoutTruncated), verificationBoolInt(run.StderrTruncated),
		run.Error, run.StartedAt.UTC().UnixMilli(), run.FinishedAt.UTC().UnixMilli())
	if err != nil {
		return DelegationVerification{}, fmt.Errorf("persist independent verification result: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		if err != nil {
			return DelegationVerification{}, fmt.Errorf("check verification result update: %w", err)
		}
		return DelegationVerification{}, errors.New("verification attempt is missing, already finalized, or its immutable identity changed")
	}
	if err := tx.Commit(); err != nil {
		return DelegationVerification{}, fmt.Errorf("commit independent verification: %w", err)
	}
	return run, nil
}

// ListDelegationVerifications returns durable independent verification records.
func (s *Store) ListDelegationVerifications(parentJobID, toolCallID, taskID string) ([]DelegationVerification, error) {
	if strings.TrimSpace(parentJobID) == "" || strings.TrimSpace(toolCallID) == "" || strings.TrimSpace(taskID) == "" {
		return nil, errors.New("Parent Job ID, tool call ID, and task ID are required")
	}
	rows, err := s.DB.Query(`SELECT id,parent_job,tool_call_id,task_id,child_job,artifact_ref,artifact_sha256,
		criterion,command,args_json,executor,isolated,status,exit_code,stdout,stderr,stdout_sha256,stderr_sha256,
		stdout_truncated,stderr_truncated,error,started_at,finished_at
		FROM delegation_verifications WHERE parent_job=? AND tool_call_id=? AND task_id=?
		ORDER BY started_at,id`, parentJobID, toolCallID, taskID)
	if err != nil {
		return nil, fmt.Errorf("query independent verifications: %w", err)
	}
	defer rows.Close()
	var out []DelegationVerification
	for rows.Next() {
		var run DelegationVerification
		var argsJSON string
		var isolated, stdoutTruncated, stderrTruncated int
		var started, finished int64
		if err := rows.Scan(&run.ID, &run.ParentJobID, &run.ToolCallID, &run.TaskID, &run.ChildJobID,
			&run.ArtifactRef, &run.ArtifactSHA256, &run.Criterion, &run.Command, &argsJSON,
			&run.Executor, &isolated, &run.Status, &run.ExitCode, &run.Stdout, &run.Stderr,
			&run.StdoutSHA256, &run.StderrSHA256, &stdoutTruncated, &stderrTruncated,
			&run.Error, &started, &finished); err != nil {
			return nil, fmt.Errorf("scan independent verification: %w", err)
		}
		if err := json.Unmarshal([]byte(argsJSON), &run.Args); err != nil {
			return nil, fmt.Errorf("decode independent verification arguments: %w", err)
		}
		run.Isolated = isolated != 0
		run.StdoutTruncated = stdoutTruncated != 0
		run.StderrTruncated = stderrTruncated != 0
		run.StartedAt = time.UnixMilli(started).UTC()
		if finished > 0 {
			run.FinishedAt = time.UnixMilli(finished).UTC()
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate independent verifications: %w", err)
	}
	return out, nil
}

func verificationBoolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}


// MarkRunningDelegationVerificationsUnknown closes attempts that were still
// unresolved when their Parent Job reached a terminal state. This is distinct
// from restart recovery: the Parent may have handled a tool error and continued
// to completion without ever committing the command result.
func (s *Store) MarkRunningDelegationVerificationsUnknown(parentJobID, reason string) (int64, error) {
	if strings.TrimSpace(parentJobID) == "" || len(parentJobID) > 128 {
		return 0, errors.New("Parent Job ID is required and must be at most 128 bytes")
	}
	if strings.TrimSpace(reason) == "" || len(reason) > 8192 {
		return 0, errors.New("verification reconciliation reason is required and must be at most 8192 bytes")
	}
	result, err := s.DB.Exec(`UPDATE delegation_verifications
		SET status='unknown', error=?, finished_at=?
		WHERE parent_job=? AND status='running'
		AND EXISTS (SELECT 1 FROM jobs WHERE id=? AND status IN ('done','failed','cancelled'))`,
		reason, time.Now().UTC().UnixMilli(), parentJobID, parentJobID)
	if err != nil {
		return 0, fmt.Errorf("mark unfinished verification attempts for Parent Job %s unknown: %w", parentJobID, err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count unfinished verification attempts for Parent Job %s: %w", parentJobID, err)
	}
	return updated, nil
}
