package main

import (
	"context"
	"errors"
	"fmt"
	osExec "os/exec"
	"time"

	"github.com/thkx/loom/plugins/pack/code"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// executeChildArtifactVerification is the durable side-effect boundary shared
// by production verification and its integration tests. The intent is
// committed before Run; an unresolved attempt retains its snapshot for review.
func executeChildArtifactVerification(
	ctx context.Context,
	store *sqlite.Store,
	executor code.Exec,
	record sqlite.DelegationVerification,
	cleanupWorkspace func(),
) (sqlite.DelegationVerification, error) {
	retainWorkspace := false
	defer func() {
		if !retainWorkspace && cleanupWorkspace != nil {
			cleanupWorkspace()
		}
	}()
	if ctx == nil || store == nil || executor == nil || cleanupWorkspace == nil {
		return sqlite.DelegationVerification{}, errors.New("verification context, store, executor, and cleanup are required")
	}
	if _, ok := executor.(interface{ Isolated() bool }); !ok {
		return sqlite.DelegationVerification{}, fmt.Errorf("verification executor %T does not report its isolation level", executor)
	}
	if record.StartedAt.IsZero() {
		record.StartedAt = time.Now().UTC()
	}
	if _, err := store.StartDelegationVerification(ctx, record); err != nil {
		return sqlite.DelegationVerification{}, fmt.Errorf("persist verification attempt before execution: %w", err)
	}
	// From this point, a failed terminal write must retain the workspace:
	// the command may have produced external side effects.
	retainWorkspace = true
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	stdout, stderr, runErr := executor.Run(runCtx, "", record.Command, record.Args)
	finished := time.Now().UTC()
	runContextErr := runCtx.Err()
	cancel()

	status, exitCode, errorText := "passed", 0, ""
	if runErr != nil {
		errorText = runErr.Error()
	}
	if runContextErr != nil || errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
		// A cancelled/timed-out command may already have produced external
		// side effects. Keep the outcome unresolved for human reconciliation.
		status, exitCode = "unknown", -1
	} else if runErr != nil {
		var exitErr *osExec.ExitError
		if errors.As(runErr, &exitErr) {
			status, exitCode = "failed", exitErr.ExitCode()
		} else {
			status, exitCode = "error", -1
		}
	}
	record.Status, record.ExitCode = status, exitCode
	record.Stdout, record.Stderr, record.Error = stdout, stderr, errorText
	record.FinishedAt = finished
	// The Parent context may itself be cancelled. Terminal bookkeeping is
	// still required to durably record an unknown outcome, so detach only the
	// cancellation signal and bound this short persistence operation.
	persistCtx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelPersist()
	persisted, err := store.RecordDelegationVerification(persistCtx, record)
	if err != nil {
		return sqlite.DelegationVerification{}, fmt.Errorf("persist verification result; attempt remains unresolved: %w", err)
	}
	// Unknown is durable but unresolved: retain its exact snapshot until
	// an operator records a reconciliation decision.
	if persisted.Status != "unknown" {
		cleanupWorkspace()
	}
	return persisted, nil
}
