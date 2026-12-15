//go:build !windows

package seatbelt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecutorCancellationKillsDescendantProcesses(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(root, "started")
	survived := filepath.Join(root, "survived")
	wrapper := filepath.Join(binDir, "sandbox-exec")
	script := "#!/bin/sh\nprintf started > " + quoteShellPath(started) +
		"\n(/bin/sleep 1; printf survived > " + quoteShellPath(survived) + ") &\nwait\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	e := New(root)
	e.Timeout = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := e.Run(ctx, ".", "ignored-command", nil)
		done <- err
	}()

	waitForMarker(t, started, done)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not return promptly after cancellation")
	}

	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(survived); !os.IsNotExist(err) {
		t.Fatalf("descendant completion marker exists or stat failed: %v", err)
	}
}

func waitForMarker(t *testing.T, marker string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("Run() returned before helper started: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("helper process did not start")
}

func quoteShellPath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}
