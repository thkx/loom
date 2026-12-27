package coord

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestFileLockSubprocessHelper(t *testing.T) {
	if os.Getenv("LOOM_FILELOCK_HELPER") != "1" {
		return
	}
	lock, err := NewFileLock(os.Getenv("LOOM_FILELOCK_DB"))
	if err != nil {
		os.Exit(10)
	}
	ok, err := lock.Acquire(context.Background(), "shared-job", "child-process")
	if err != nil || !ok {
		os.Exit(11)
	}
	if err := os.WriteFile(os.Getenv("LOOM_FILELOCK_READY"), []byte("ready"), 0o600); err != nil {
		os.Exit(12)
	}
	for {
		runtime.KeepAlive(lock)
		time.Sleep(time.Second)
	}
}

func TestFileLockExcludesOtherProcessesAndReleasesOnExit(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loom.db")
	if err := os.WriteFile(dbPath, []byte("sqlite placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentLock, err := NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	ready := filepath.Join(dir, "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestFileLockSubprocessHelper$")
	cmd.Env = append(os.Environ(),
		"LOOM_FILELOCK_HELPER=1",
		"LOOM_FILELOCK_DB="+dbPath,
		"LOOM_FILELOCK_READY="+ready,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			<-waited
			t.Fatal("subprocess did not acquire its Job lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	ok, err := parentLock.Acquire(context.Background(), "shared-job", "parent-process")
	if err != nil {
		_ = cmd.Process.Kill()
		<-waited
		t.Fatal(err)
	}
	if ok {
		_ = parentLock.Release(context.Background(), "shared-job", "parent-process")
		_ = cmd.Process.Kill()
		<-waited
		t.Fatal("second process acquired a Job lock already held by the helper")
	}

	if err := cmd.Process.Kill(); err != nil {
		<-waited
		t.Fatal(err)
	}
	if err := <-waited; err == nil {
		t.Fatal("expected helper process to be terminated")
	}

	ok, err = parentLock.Acquire(context.Background(), "shared-job", "parent-process")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("OS file lock was not released after holder process exited")
	}
	if err := parentLock.Release(context.Background(), "shared-job", "parent-process"); err != nil {
		t.Fatal(err)
	}
}

func TestFileLockRejectsWrongHolderAndSameProcessReentry(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	if err := os.WriteFile(dbPath, []byte("sqlite placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := lock.Acquire(context.Background(), "job", "owner")
	if err != nil || !ok {
		t.Fatalf("Acquire = %t, %v", ok, err)
	}
	if ok, err := lock.Acquire(context.Background(), "job", "second"); err != nil || ok {
		t.Fatalf("same-process reentry = %t, %v; want false, nil", ok, err)
	}
	if err := lock.Release(context.Background(), "job", "second"); err == nil {
		t.Fatal("wrong holder released the Job lock")
	}
	if err := lock.Renew(context.Background(), "job", "owner", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(context.Background(), "job", "owner"); err != nil {
		t.Fatal(err)
	}
}

func TestJobLeaseTracksOwnershipAndRelease(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "lease.db")
	if err := os.WriteFile(dbPath, []byte("sqlite placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	lease, ok, err := TryAcquireJobLease(context.Background(), lock, "lease-job", "worker")
	if err != nil || !ok {
		t.Fatalf("TryAcquireJobLease = (%v, %t, %v)", lease, ok, err)
	}
	if !lease.ValidFor("lease-job") {
		t.Fatal("new lease does not validate for its Job")
	}
	if lease.ValidFor("another-job") {
		t.Fatal("lease validated for a different Job")
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
	if lease.ValidFor("lease-job") {
		t.Fatal("released lease still validates")
	}
	if err := lease.Release(); err == nil {
		t.Fatal("second lease release unexpectedly succeeded")
	}
	ok, err = lock.Acquire(context.Background(), "lease-job", "next-owner")
	if err != nil || !ok {
		t.Fatalf("Job lock was not available after lease release: acquired=%t err=%v", ok, err)
	}
	if err := lock.Release(context.Background(), "lease-job", "next-owner"); err != nil {
		t.Fatal(err)
	}
}

// TestFileLockCanonicalizesSymlinkAliases ensures database symlink aliases share
// one process-shared lock namespace instead of allowing duplicate Job execution.
func TestFileLockCanonicalizesSymlinkAliases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may require elevated privileges on Windows")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loom.db")
	if err := os.WriteFile(dbPath, []byte("sqlite placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliasPath := filepath.Join(dir, "loom-alias.db")
	if err := os.Symlink(dbPath, aliasPath); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}

	realPathLock, err := NewFileLock(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	aliasPathLock, err := NewFileLock(aliasPath)
	if err != nil {
		t.Fatal(err)
	}
	if realPathLock.root != aliasPathLock.root {
		t.Fatalf("lock roots differ for the same database: real=%q alias=%q", realPathLock.root, aliasPathLock.root)
	}

	ok, err := realPathLock.Acquire(context.Background(), "shared-job", "real-path-owner")
	if err != nil || !ok {
		t.Fatalf("acquire through real path = %t, %v", ok, err)
	}
	ok, err = aliasPathLock.Acquire(context.Background(), "shared-job", "symlink-owner")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		_ = aliasPathLock.Release(context.Background(), "shared-job", "symlink-owner")
		t.Fatal("symlink alias acquired a Job lock already held through the real path")
	}
	if err := realPathLock.Release(context.Background(), "shared-job", "real-path-owner"); err != nil {
		t.Fatal(err)
	}
}

type retryReleaseLocker struct {
	held         bool
	releaseCalls int
}

func (l *retryReleaseLocker) Acquire(context.Context, string, string) (bool, error) {
	if l.held {
		return false, nil
	}
	l.held = true
	return true, nil
}

func (l *retryReleaseLocker) Release(context.Context, string, string) error {
	l.releaseCalls++
	if l.releaseCalls == 1 {
		return fmt.Errorf("injected release failure")
	}
	l.held = false
	return nil
}

func (l *retryReleaseLocker) Renew(context.Context, string, string, time.Duration) error {
	return nil
}

func TestJobLeaseCanRetryReleaseAfterLockerError(t *testing.T) {
	locker := &retryReleaseLocker{}
	lease, ok, err := TryAcquireJobLease(context.Background(), locker, "retry-release", "worker")
	if err != nil || !ok {
		t.Fatalf("TryAcquireJobLease = (%v, %t, %v)", lease, ok, err)
	}
	if err := lease.Release(); err == nil {
		t.Fatal("expected injected release failure")
	}
	if !lease.ValidFor("retry-release") {
		t.Fatal("lease became invalid even though the underlying lock was not released")
	}
	if err := lease.Release(); err != nil {
		t.Fatalf("retry release: %v", err)
	}
	if lease.ValidFor("retry-release") {
		t.Fatal("lease remained valid after successful retry release")
	}
	if locker.held || locker.releaseCalls != 2 {
		t.Fatalf("locker state after retry: held=%t releaseCalls=%d", locker.held, locker.releaseCalls)
	}
}
