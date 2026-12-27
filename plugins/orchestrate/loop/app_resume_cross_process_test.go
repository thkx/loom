package loop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// TestResumeFileLockSubprocessHelper is the second-process side of the Resume
// ownership integration test. It intentionally holds the same durable Job lock
// that a worker must acquire before starting execution.
func TestResumeFileLockSubprocessHelper(t *testing.T) {
	if os.Getenv("LOOM_RESUME_LOCK_HELPER") != "1" {
		return
	}
	lock, err := coord.NewFileLock(os.Getenv("LOOM_RESUME_LOCK_DB"))
	if err != nil {
		os.Exit(10)
	}
	jobID := os.Getenv("LOOM_RESUME_LOCK_JOB_ID")
	if jobID == "" {
		jobID = "resume-cross-process"
	}
	ok, err := lock.Acquire(context.Background(), jobID, "worker-process")
	if err != nil || !ok {
		os.Exit(11)
	}
	if err := os.WriteFile(os.Getenv("LOOM_RESUME_LOCK_READY"), []byte("ready"), 0o600); err != nil {
		os.Exit(12)
	}
	for {
		runtime.KeepAlive(lock)
		time.Sleep(time.Second)
	}
}

func TestResumeWaitsForCrossProcessExecutionOwnerBeforeRecovery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	const jobID = "resume-cross-process"
	if err := store.JobStart(jobID, "recover after worker exit", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}
	if err := store.SetJobAgent(jobID, "general"); err != nil {
		t.Fatalf("persist Job Agent: %v", err)
	}

	ready := filepath.Join(dir, "worker-ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestResumeFileLockSubprocessHelper$")
	cmd.Env = append(os.Environ(),
		"LOOM_RESUME_LOCK_HELPER=1",
		"LOOM_RESUME_LOCK_DB="+dbPath,
		"LOOM_RESUME_LOCK_READY="+ready,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lock-holder process: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	processWaited := false
	t.Cleanup(func() {
		if !processWaited {
			_ = cmd.Process.Kill()
			<-waited
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second process did not acquire the Job lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatalf("create parent Job lock: %v", err)
	}
	app := &App{Store: store, JobLock: lock}
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("Resume must not recover a Job while another process owns its execution lock")
	}
	status, err := store.JobStatus(jobID)
	if err != nil {
		t.Fatalf("read Job status after rejected Resume: %v", err)
	}
	if status != "running" {
		t.Fatalf("rejected Resume changed Job status to %q; want running", status)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("terminate lock-holder process: %v", err)
	}
	if err := <-waited; err == nil {
		t.Fatal("expected lock-holder process to be terminated")
	}
	processWaited = true

	// The helper process is now gone, so the OS lock must be released. Resume
	// should acquire it, recover the interrupted Job, and then stop because this
	// test deliberately does not configure a Session registry for actual replay.
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("expected Resume to reach replay and stop because Session registry is absent")
	}
	status, err = store.JobStatus(jobID)
	if err != nil {
		t.Fatalf("read Job status after recovery: %v", err)
	}
	if status != "failed" {
		t.Fatalf("Resume did not recover the interrupted Job after lock release: status=%q", status)
	}
}

// TestResumeRecoversClaimedJobOnlyAfterWorkerProcessExits covers the crash
// window after durable queue claim but before execution ownership is acquired.
// A claimed Job has not entered the running state; Resume may recover it only
// after it obtains the same cross-process Job lock.
func TestResumeRecoversClaimedJobOnlyAfterWorkerProcessExits(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	const jobID = "resume-claimed-cross-process"
	if err := store.ReserveJob(jobID, "recover claimed work", "workspace-a", dir); err != nil {
		t.Fatalf("reserve Job: %v", err)
	}
	claimed, err := store.ClaimQueuedJobForWorkspace(jobID, "workspace-a")
	if err != nil || !claimed {
		t.Fatalf("claim Job: claimed=%v err=%v", claimed, err)
	}
	status, err := store.JobStatus(jobID)
	if err != nil {
		t.Fatalf("read claimed Job status: %v", err)
	}
	if status != "claimed" {
		t.Fatalf("queue claim status = %q, want claimed", status)
	}

	ready := filepath.Join(dir, "worker-ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestResumeFileLockSubprocessHelper$")
	cmd.Env = append(os.Environ(),
		"LOOM_RESUME_LOCK_HELPER=1",
		"LOOM_RESUME_LOCK_DB="+dbPath,
		"LOOM_RESUME_LOCK_JOB_ID="+jobID,
		"LOOM_RESUME_LOCK_READY="+ready,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lock-holder process: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	processWaited := false
	t.Cleanup(func() {
		if !processWaited {
			_ = cmd.Process.Kill()
			<-waited
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker process did not acquire the Job lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	lock, err := coord.NewFileLock(dbPath)
	if err != nil {
		t.Fatalf("create parent Job lock: %v", err)
	}
	app := &App{Store: store, JobLock: lock, WorkspaceID: "workspace-a", WorkspacePath: dir}
	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("Resume must not recover a claimed Job while worker process owns its lock")
	}
	status, err = store.JobStatus(jobID)
	if err != nil {
		t.Fatalf("read Job status while worker owns lock: %v", err)
	}
	if status != "claimed" {
		t.Fatalf("rejected Resume changed claimed Job status to %q", status)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("terminate worker process: %v", err)
	}
	if err := <-waited; err == nil {
		t.Fatal("expected worker process to be terminated")
	}
	processWaited = true

	if _, err := app.Resume(context.Background(), jobID); err == nil {
		t.Fatal("expected Resume to stop before replay because Session registry is absent")
	}
	status, err = store.JobStatus(jobID)
	if err != nil {
		t.Fatalf("read Job status after claimed recovery: %v", err)
	}
	if status != "failed" {
		t.Fatalf("Resume did not recover claimed Job after lock release: status=%q", status)
	}
}
