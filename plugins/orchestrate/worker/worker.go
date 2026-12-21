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

// QueuedPageStore exposes bounded FIFO pages so a locked candidate does not
// pin every subsequent queue scan to the same oldest page.
type QueuedPageStore interface {
	ListQueuedJobsForWorkspaceAfter(workspaceID string, after sqlite.QueuedJobCursor, limit int) ([]sqlite.QueuedJob, sqlite.QueuedJobCursor, error)
}

type RecoveryStore interface {
	ListRecoverableJobsForWorkspaceAfter(workspaceID, afterID string, limit int) ([]sqlite.QueuedJob, error)
	JobStatus(id string) (string, error)
	JobWorkspace(id string) (string, string, error)
}

type RecoverablePageStore interface {
	ListRecoverableJobsForWorkspacePage(workspaceID string, after sqlite.RecoverableJobCursor, limit int) ([]sqlite.QueuedJob, sqlite.RecoverableJobCursor, error)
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
	var recoveryPageCursor sqlite.RecoverableJobCursor
	var queueCursor sqlite.QueuedJobCursor
	fatalRelease := make(chan error, 1)
	signalFatal := func(err error) {
		select {
		case fatalRelease <- err:
		default:
		}
		if w.OnError != nil {
			go w.OnError(err)
		}
	}
	report := func(err error) {
		if w.OnError != nil {
			w.OnError(err)
		}
	}
	releaseLease := func(lease *coord.JobLease, jobID, phase string) error {
		if lease == nil {
			return nil
		}
		if err := lease.Release(); err != nil {
			wrapped := fmt.Errorf("release Job lock for %s %s: %w", jobID, phase, err)
			// Stop intake before invoking the caller's callback: it may block or
			// perform slow I/O, but must not delay the Worker's fail-stop signal.
			// The fatal signal and return path must remain independent of
			// user-supplied callback latency.
			signalFatal(wrapped)
			return wrapped
		}
		return nil
	}
	checkFatalRelease := func() error {
		select {
		case err := <-fatalRelease:
			return err
		default:
			return nil
		}
	}
	execute := func(job sqlite.QueuedJob, lease *coord.JobLease, runner Runner, manageFailure bool) {
		defer wg.Done()
		var deferredReport error
		defer func() {
			if recovered := recover(); recovered != nil {
				_, err := w.Store.FailRunningJob(job.ID, "worker panic")
				if err != nil {
					signalFatal(fmt.Errorf("persist panic failure for Job %s: %w (panic: %v)", job.ID, err, recovered))
				} else {
					deferredReport = fmt.Errorf("worker panic for Job %s: %v\n%s", job.ID, recovered, debug.Stack())
				}
			}
			// Never call user-provided error reporting while holding the Job lease
			// or a worker slot. OnError may block indefinitely; cleanup and lock
			// release must not depend on callback latency.
			_ = releaseLease(lease, job.ID, "after execution")
			<-slots
			if deferredReport != nil {
				go report(deferredReport)
			}
		}()
		runContext := jobContext
		cancel := func() {}
		if w.JobTimeout > 0 {
			runContext, cancel = context.WithTimeout(jobContext, w.JobTimeout)
		}
		defer cancel()
		runErr := runner(runContext, job, lease)
		if errors.Is(runContext.Err(), context.DeadlineExceeded) {
			// A deadline is a failed execution even when a provider normalizes
			// its cancellation error to context.Canceled or returns nil. Recovery
			// attempts need the same guarantee as newly claimed Jobs.
			_, failErr := w.Store.FailRunningJob(job.ID, "worker job timed out")
			if failErr != nil {
				signalFatal(fmt.Errorf("persist worker timeout for Job %s: %w", job.ID, failErr))
				return
			}
			if runErr == nil {
				runErr = context.DeadlineExceeded
			}
			deferredReport = fmt.Errorf("execute Job %s: %w", job.ID, runErr)
			return
		}
		if !manageFailure {
			if runErr != nil {
				// A failed recovery attempt must not remain claimed/running and
				// get retried on every poll. Persist it as failed so a human or
				// explicit Resume can decide when to try again.
				_, failErr := w.Store.FailRunningJob(job.ID, "worker recovery failed")
				if failErr != nil {
					signalFatal(fmt.Errorf("persist recovery failure for Job %s: %w (recovery error: %v)", job.ID, failErr, runErr))
				} else {
					deferredReport = fmt.Errorf("resume Job %s: %w", job.ID, runErr)
				}
			}
			return
		}
		if errors.Is(runContext.Err(), context.DeadlineExceeded) {
			// A deadline is a failed execution even when a provider normalizes
			// its cancellation error to context.Canceled or returns nil.
			_, failErr := w.Store.FailRunningJob(job.ID, "worker job timed out")
			if failErr != nil {
				signalFatal(fmt.Errorf("persist worker timeout for Job %s: %w", job.ID, failErr))
				return
			}
			if runErr == nil {
				runErr = context.DeadlineExceeded
			}
			deferredReport = fmt.Errorf("execute Job %s: %w", job.ID, runErr)
		} else if runErr != nil {
			if errors.Is(runErr, context.Canceled) {
				_, cancelErr := w.Store.CancelRunningJob(job.ID, "execution cancelled")
				if cancelErr != nil {
					signalFatal(fmt.Errorf("persist worker cancellation for Job %s: %w (execution error: %v)", job.ID, cancelErr, runErr))
					return
				}
			} else {
				_, failErr := w.Store.FailRunningJob(job.ID, "worker execution failed")
				if failErr != nil {
					signalFatal(fmt.Errorf("persist worker failure for Job %s: %w (execution error: %v)", job.ID, failErr, runErr))
					return
				}
			}
			deferredReport = fmt.Errorf("execute Job %s: %w", job.ID, runErr)
		}
	}

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		if err := checkFatalRelease(); err != nil {
			wg.Wait()
			return err
		}
		if ctx.Err() != nil {
			wg.Wait()
			if err := checkFatalRelease(); err != nil {
				return err
			}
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
					var candidates []sqlite.QueuedJob
					var scanErr error
					if paged, ok := w.Store.(RecoverablePageStore); ok {
						var next sqlite.RecoverableJobCursor
						candidates, next, scanErr = paged.ListRecoverableJobsForWorkspacePage(w.WorkspaceID, recoveryPageCursor, limit)
						if len(candidates) == 0 {
							recoveryPageCursor = sqlite.RecoverableJobCursor{}
						} else {
							recoveryPageCursor = next
						}
					} else {
						candidates, scanErr = recoveryStore.ListRecoverableJobsForWorkspaceAfter(w.WorkspaceID, recoveryCursor, limit)
						if len(candidates) == 0 {
							recoveryCursor = ""
						} else {
							recoveryCursor = candidates[len(candidates)-1].ID
						}
					}
					if scanErr != nil {
						wg.Wait()
						return fmt.Errorf("list recoverable Jobs: %w", scanErr)
					}
					for _, candidate := range candidates {
						if err := checkFatalRelease(); err != nil {
							wg.Wait()
							return err
						}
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
							releaseErr := releaseLease(lease, candidate.ID, "after recovery recheck error")
							<-slots
							if releaseErr != nil {
								wg.Wait()
								return releaseErr
							}
							if statusErr != nil {
								report(fmt.Errorf("re-read Job status before recovery %s: %w", candidate.ID, statusErr))
							} else {
								report(fmt.Errorf("re-read Job workspace before recovery %s: %w", candidate.ID, workspaceErr))
							}
							continue
						}
						if status != "claimed" && status != "running" {
							releaseErr := releaseLease(lease, candidate.ID, "after recovery candidate changed")
							<-slots
							if releaseErr != nil {
								wg.Wait()
								return releaseErr
							}
							continue
						}
						candidateWorkspacePath, pathErr := filepath.Abs(jobWorkspacePath)
						if pathErr != nil || strings.TrimSpace(jobWorkspacePath) == "" || workspaceID != w.WorkspaceID || filepath.Clean(candidateWorkspacePath) != workspacePath {
							releaseErr := releaseLease(lease, candidate.ID, "after workspace mismatch")
							<-slots
							if releaseErr != nil {
								wg.Wait()
								return releaseErr
							}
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
			var jobs []sqlite.QueuedJob
			var err error
			if paged, ok := w.Store.(QueuedPageStore); ok {
				var next sqlite.QueuedJobCursor
				jobs, next, err = paged.ListQueuedJobsForWorkspaceAfter(w.WorkspaceID, queueCursor, limit)
				if len(jobs) == 0 {
					queueCursor = sqlite.QueuedJobCursor{}
				} else {
					queueCursor = next
				}
			} else {
				jobs, err = w.Store.ListQueuedJobsForWorkspace(w.WorkspaceID, limit)
			}
			if err != nil {
				wg.Wait()
				return fmt.Errorf("list queued Jobs: %w", err)
			}
			for _, job := range jobs {
				if err := checkFatalRelease(); err != nil {
					wg.Wait()
					return err
				}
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
					releaseErr := releaseLease(lease, job.ID, "for unclaimed Job")
					<-slots
					if releaseErr != nil {
						wg.Wait()
						return releaseErr
					}
					break
				}
				claimed, err := w.Store.ClaimQueuedJobForWorkspace(job.ID, w.WorkspaceID)
				if err != nil {
					releaseErr := releaseLease(lease, job.ID, "after claim error")
					<-slots
					if releaseErr != nil {
						wg.Wait()
						return releaseErr
					}
					report(fmt.Errorf("claim queued Job %s: %w", job.ID, err))
					continue
				}
				if !claimed {
					releaseErr := releaseLease(lease, job.ID, "after lost claim")
					<-slots
					if releaseErr != nil {
						wg.Wait()
						return releaseErr
					}
					continue
				}
				dispatched++
				wg.Add(1)
				go execute(job, lease, w.RunJob, true)
			}
		}
		if err := checkFatalRelease(); err != nil {
			wg.Wait()
			return err
		}
		if dispatched > 0 {
			continue
		}
	waitForPoll:
		select {
		case err := <-fatalRelease:
			wg.Wait()
			return err
		case <-ctx.Done():
			wg.Wait()
			if err := checkFatalRelease(); err != nil {
				return err
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
