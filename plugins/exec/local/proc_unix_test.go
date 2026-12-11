//go:build !windows

package local

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestExecutorCancellationKillsDescendantProcesses(t *testing.T) {
	t.Setenv("LOOM_EXEC_HELPER", "1")
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	started := root + string(os.PathSeparator) + "descendant-started"
	survived := root + string(os.PathSeparator) + "descendant-survived"
	pidFile := root + string(os.PathSeparator) + "descendant.pid"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, _, runErr := New(root).Run(ctx, ".", exe, []string{
			"-test.run=^TestLocalExecutorHelperProcess$", "--",
			"spawn-descendant", started, survived, pidFile,
		})
		done <- runErr
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case runErr := <-done:
			t.Fatalf("Run() returned before descendant started: %v", runErr)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("descendant did not start before deadline")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Ensure a surviving descendant cannot leak beyond the test, even if the
	// process-group termination implementation regresses.
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(string(data))
		if err != nil {
			return
		}
		process, err := os.FindProcess(pid)
		if err == nil {
			_ = process.Kill()
		}
	})

	cancel()
	select {
	case runErr := <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not return promptly after cancellation")
	}

	time.Sleep(900 * time.Millisecond)
	if _, err := os.Stat(survived); err == nil {
		t.Fatal("descendant survived cancellation and completed its delayed write")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat descendant completion marker: %v", err)
	}
}

// Keep the exec import explicit in this Unix-only test: the helper executable
// is launched by the shared test helper in exec_test.go.
var _ = exec.ErrNotFound
