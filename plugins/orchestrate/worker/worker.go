// Package worker runs durable queued Jobs with a bounded number of concurrent
// executions. It deliberately delegates task semantics to the supplied Runner.
package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/plugins/store/sqlite"
)

type QueueStore interface {
	ListQueuedJobsForWorkspace(workspaceID string, limit int) ([]sqlite.QueuedJob, error)
	ClaimQueuedJobForWorkspace(id, workspaceID string) (bool, error)
	FailRunningJob(id, reason string) (bool, error)
	CancelRunningJob(id, reason string) (bool, error)
}

type Runner func(context.Context, sqlite.QueuedJob, *coord.JobLease) error

// RecoveryStore exposes bounded recovery candidates and the lifecycle/workspace
// reads that must be repeated after acquiring a Job lease.
type RecoveryStore interface {
	ListRecoverableJobsForWorkspaceAfter(workspaceID, afterID string, limit int) ([]sqlite.QueuedJob, error)
	JobStatus(id string) (string, error)
	JobWorkspace(id string) (string, string, error)
}

type Worker struct {
	Store QueueStore
	// ResumeJob is optional. When configured, abandoned claimed/running Jobs are
	// scanned and resumed under the same lease protocol as queued execution.
	ResumeJob Runner
	// WorkspacePath is the canonical root used to reject stale or foreign candidates.
	WorkspacePath string
	// JobLock is acquired before the durable queue claim and held through execution.
	// This closes the claimed-without-lock window across independent processes.
	JobLock coord.Locker
	// WorkspaceID scopes queue reads; empty selects only legacy/unscoped Jobs.
	WorkspaceID  string
	RunJob       Runner
	Concurrency  int
	BatchSize    int
	PollInterval time.Duration
	// JobTimeout sets a cooperative cancellation deadline for one execution,
	// including graceful-shutdown draining. A non-positive value disables it.
	JobTimeout time.Duration
	OnError    func(error)
}

func (w *Worker) Run(ctx context.Context) error {
	if w.Store == nil || w.JobLock == nil || w.RunJob == nil {
		return fmt.Errorf("worker requires a queue store, JobLock, and runner")
	}
	recoveryEnabled := false
	if w.ResumeJob != nil {
		if _, ok := w.Store.(RecoveryStore); !ok {
			return fmt.Errorf("worker recovery requires a store that supports RecoveryStore")
		}
		recoveryEnabled = true
	}
	workspacePath := ""
	if recoveryEnabled {
		if strings.TrimSpace(w.WorkspacePath) == "" {
			return fmt.Errorf("worker recovery requires an explicit workspace path")
		}
		absolute, err := filepath.Abs(w.WorkspacePath)
		if err != nil {
			return fmt.Errorf("resolve worker workspace path: %w", err)
		}
		workspacePath = filepath.Clean(absolute)
	}
	concurrency := w.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	batchSize := w.BatchSize
	if batchSize <= 0 {
		batchSize = concurrency
	}
	poll := w.PollInterval
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}

	// Shutdown stops intake but lets already-claimed Jobs finish. Preserve context
	// values for tracing/auth while detaching cancellation and deadlines from the
	// service lifecycle signal.
	jobContext := context.WithoutCancel(ctx)
	slots := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	recoveryCursor := ""
	report := func(err error) {
		if w.OnError != nil {
			w.OnError(err)
		}
	}
	execute := func(job sqlite.QueuedJob, lease *coord.JobLease, runner Runner, manageFailure bool) {
		defer wg.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				_, err := w.Store.FailRunningJob(job.ID, "worker panic")
				if err != nil {
					report(fmt.Errorf("persist panic failure for Job %s: %w", job.ID, err))
				}
				report(fmt.Errorf("worker panic for Job %s: %v\n%s", job.ID, recovered, debug.Stack()))
			}
			if lease != nil {
				if err := lease.Release(); err != nil {
					report(fmt.Errorf("release Job lock for %s after execution: %w", job.ID, err))
				}
			}
			<-slots
		}()
		runContext := jobContext
		cancel := func() {}
		if w.JobTimeout > 0 {
			runContext, cancel = context.WithTimeout(jobContext, w.JobTimeout)
		}
		defer cancel()
		runErr := runner(runContext, job, lease)
		if !manageFailure {
			if runErr != nil {
				// A failed recovery attempt must not remain claimed/running and
				// get retried on every poll. Persist it as failed so a human or
				// explicit Resume can decide when to try again.
				_, failErr := w.Store.FailRunningJob(job.ID, "worker recovery failed")
				if failErr != nil {
					report(fmt.Errorf("persist recovery failure for Job %s: %w", job.ID, failErr))
				}
				report(fmt.Errorf("resume Job %s: %w", job.ID, runErr))
			}
			return
		}
		if errors.Is(runContext.Err(), context.DeadlineExceeded) {
			// A deadline is a failed execution even when a provider normalizes
			// its cancellation error to context.Canceled or returns nil.
			_, failErr := w.Store.FailRunningJob(job.ID, "worker job timed out")
			if failErr != nil {
				report(fmt.Errorf("persist worker timeout for Job %s: %w", job.ID, failErr))
			}
			if runErr == nil {
				runErr = context.DeadlineExceeded
			}
			report(fmt.Errorf("execute Job %s: %w", job.ID, runErr))
		} else if runErr != nil {
			if errors.Is(runErr, context.Canceled) {
				_, cancelErr := w.Store.CancelRunningJob(job.ID, "execution cancelled")
				if cancelErr != nil {
					report(fmt.Errorf("persist worker cancellation for Job %s: %w", job.ID, cancelErr))
				}
			} else {
				_, failErr := w.Store.FailRunningJob(job.ID, "worker execution failed")
				if failErr != nil {
					report(fmt.Errorf("persist worker failure for Job %s: %w", job.ID, failErr))
				}
			}
			report(fmt.Errorf("execute Job %s: %w", job.ID, runErr))
		}
	}

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			wg.Wait()
			return ctx.Err()
		}
		available := cap(slots) - len(slots)
		dispatched := 0
		if available > 0 {
			limit := batchSize
			if limit > available {
				limit = available
			}
			// Recovery candidates are hints only. Acquire the execution lease,
			// then re-read lifecycle and workspace state before invoking Resume.
			if w.ResumeJob != nil {
				if recoveryStore, ok := w.Store.(RecoveryStore); ok {
					candidates, scanErr := recoveryStore.ListRecoverableJobsForWorkspaceAfter(w.WorkspaceID, recoveryCursor, limit)
					if scanErr != nil {
						wg.Wait()
						return fmt.Errorf("list recoverable Jobs: %w", scanErr)
					}
					if len(candidates) == 0 {
						recoveryCursor = ""
					} else {
						recoveryCursor = candidates[len(candidates)-1].ID
					}
					for _, candidate := range candidates {
						acquiredSlot := false
						select {
						case slots <- struct{}{}:
							acquiredSlot = true
						case <-ctx.Done():
						}
						if !acquiredSlot {
							break
						}
						if ctx.Err() != nil {
							<-slots
							break
						}
						lease, acquired, acquireErr := coord.TryAcquireJobLease(ctx, w.JobLock, candidate.ID, fmt.Sprintf("worker-%d", os.Getpid()))
						if acquireErr != nil {
							<-slots
							report(fmt.Errorf("acquire Job lock before recovery %s: %w", candidate.ID, acquireErr))
							continue
						}
						if !acquired {
							<-slots
							continue
						}
						status, statusErr := recoveryStore.JobStatus(candidate.ID)
						workspaceID, jobWorkspacePath, workspaceErr := recoveryStore.JobWorkspace(candidate.ID)
						if statusErr != nil || workspaceErr != nil {
							if releaseErr := lease.Release(); releaseErr != nil {
								report(fmt.Errorf("release Job lock after recovery recheck error %s: %w", candidate.ID, releaseErr))
							}
							<-slots
							if statusErr != nil {
								report(fmt.Errorf("re-read Job status before recovery %s: %w", candidate.ID, statusErr))
							} else {
								report(fmt.Errorf("re-read Job workspace before recovery %s: %w", candidate.ID, workspaceErr))
							}
							continue
						}
						if status != "claimed" && status != "running" {
							if releaseErr := lease.Release(); releaseErr != nil {
								report(fmt.Errorf("release Job lock after recovery candidate changed %s: %w", candidate.ID, releaseErr))
							}
							<-slots
							continue
						}
						candidateWorkspacePath, pathErr := filepath.Abs(jobWorkspacePath)
						if pathErr != nil || strings.TrimSpace(jobWorkspacePath) == "" || workspaceID != w.WorkspaceID || filepath.Clean(candidateWorkspacePath) != workspacePath {
							if releaseErr := lease.Release(); releaseErr != nil {
								report(fmt.Errorf("release Job lock after workspace mismatch %s: %w", candidate.ID, releaseErr))
							}
							<-slots
							report(fmt.Errorf("skip recovery candidate %s: workspace identity or path does not match this Worker", candidate.ID))
							continue
						}
						candidate.WorkspaceID = workspaceID
						candidate.WorkspacePath = jobWorkspacePath
						dispatched++
						wg.Add(1)
						go execute(candidate, lease, w.ResumeJob, false)
					}
				}
			}
			available = cap(slots) - len(slots)
			if available == 0 {
				if dispatched > 0 {
					continue
				}
				goto waitForPoll
			}
			if limit > available {
				limit = available
			}
			jobs, err := w.Store.ListQueuedJobsForWorkspace(w.WorkspaceID, limit)
			if err != nil {
				wg.Wait()
				return fmt.Errorf("list queued Jobs: %w", err)
			}
			for _, job := range jobs {
				acquired := false
				select {
				case slots <- struct{}{}:
					acquired = true
				case <-ctx.Done():
					break
				}
				if !acquired {
					break
				}
				if ctx.Err() != nil {
					<-slots
					break
				}
				var lease *coord.JobLease
				if w.JobLock != nil {
					var ok bool
					lease, ok, err = coord.TryAcquireJobLease(ctx, w.JobLock, job.ID, fmt.Sprintf("worker-%d", os.Getpid()))
					if err != nil {
						<-slots
						report(fmt.Errorf("acquire Job lock before claim %s: %w", job.ID, err))
						continue
					}
					if !ok {
						<-slots
						continue
					}
				}
				if ctx.Err() != nil {
					if lease != nil {
						if err := lease.Release(); err != nil {
							report(fmt.Errorf("release Job lock for unclaimed Job %s: %w", job.ID, err))
						}
					}
					<-slots
					break
				}
				claimed, err := w.Store.ClaimQueuedJobForWorkspace(job.ID, w.WorkspaceID)
				if err != nil {
					if lease != nil {
						if releaseErr := lease.Release(); releaseErr != nil {
							report(fmt.Errorf("release Job lock after claim error %s: %w", job.ID, releaseErr))
						}
					}
					<-slots
					report(fmt.Errorf("claim queued Job %s: %w", job.ID, err))
					continue
				}
				if !claimed {
					if lease != nil {
						if releaseErr := lease.Release(); releaseErr != nil {
							report(fmt.Errorf("release Job lock after lost claim %s: %w", job.ID, releaseErr))
						}
					}
					<-slots
					continue
				}
				dispatched++
				wg.Add(1)
				go execute(job, lease, w.RunJob, true)
			}
		}
		if dispatched > 0 {
			continue
		}
	waitForPoll:
		select {
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
