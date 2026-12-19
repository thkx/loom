//go:build darwin

package seatbelt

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
// macOS sandbox-exec runtime. The fake-wrapper test proves callback wiring;
// this test verifies cancellation against the host's actual Seatbelt launcher.
func TestHostRuntimeCancellationKillsDescendantProcesses(t *testing.T) {
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec is not available on this macOS host")
	}
	root := t.TempDir()
	e := New(root)
	e.Timeout = 10 * time.Second
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer checkCancel()
	if err := e.Check(checkCtx); err != nil {
		t.Fatalf("real Seatbelt isolation self-check failed: %v", err)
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
		t.Fatal("real Seatbelt command did not return promptly after cancellation")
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
