//go:build linux

package bwrap

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestHostRuntimeCancellationKillsDescendantProcesses exercises the real
// bubblewrap binary and its namespace setup. The ordinary fake-wrapper test
// remains useful for fast cross-platform coverage, but cannot prove that
// bubblewrap's own process/session behavior is compatible with cancellation.
func TestHostRuntimeCancellationKillsDescendantProcesses(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bubblewrap is not installed; dedicated host-runtime CI installs it")
	}
	root := t.TempDir()
	e := New(root)
	e.Timeout = 10 * time.Second
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer checkCancel()
	if err := e.Check(checkCtx); err != nil {
		// Preserve the real wrapper's stderr in CI diagnostics; Check intentionally
		// returns a concise user-facing error, while this acceptance test needs
		// enough detail to distinguish kernel policy from executor regressions.
		_, stderr, probeErr := e.Run(context.Background(), ".", "sh", []string{"-c", "echo host-runtime-probe"})
		t.Fatalf("real bubblewrap isolation self-check failed: %v; diagnostic stderr=%q; probe=%v", err, stderr, probeErr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	script := "printf started > started; (sleep 2; printf survived > survived) & echo $! > descendant.pid; wait"
	go func() {
		_, _, err := e.Run(ctx, ".", "sh", []string{"-c", script})
		done <- err
	}()
	waitForHostMarker(t, filepath.Join(root, "started"), done)
	// The start marker is written before the shell forks its background child.
	// Wait for the child's PID file so cancellation is tested against an
	// already-created descendant, not a scheduling race during process startup.
	waitForHostMarker(t, filepath.Join(root, "descendant.pid"), done)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("real bubblewrap command did not return promptly after cancellation")
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(root, "survived")); !os.IsNotExist(err) {
		t.Fatalf("descendant completed a delayed side effect after cancellation: %v", err)
	}
}

func waitForHostMarker(t *testing.T, marker string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("sandbox command returned before starting its descendant: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("sandbox command did not create its start marker")
}
