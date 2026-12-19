package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoundedBufferCapsRetainedOutputAndContinuesDraining(t *testing.T) {
	b := newBoundedBuffer(8)
	first := []byte("123456")
	second := []byte("789abcdef")
	if n, err := b.Write(first); err != nil || n != len(first) {
		t.Fatalf("first write = (%d, %v)", n, err)
	}
	if n, err := b.Write(second); err != nil || n != len(second) {
		t.Fatalf("second write = (%d, %v)", n, err)
	}
	if got := string(b.buf); got != "12345678" {
		t.Fatalf("retained output = %q, want 8-byte prefix", got)
	}
	if !b.truncated || b.total != int64(len(first)+len(second)) {
		t.Fatalf("truncation metadata = truncated:%v total:%d", b.truncated, b.total)
	}
	if got := b.String(); !strings.Contains(got, "输出已截断") {
		t.Fatalf("String() does not disclose truncation: %q", got)
	}
}

func TestExecutorBoundsStdoutAndStderr(t *testing.T) {
	t.Setenv("LOOM_EXEC_HELPER", "1")
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e := New(root)
	e.MaxOut = 32
	stdout, stderr, err := e.Run(context.Background(), ".", exe,
		[]string{"-test.run=^TestLocalExecutorHelperProcess$", "--", "emit"})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.HasPrefix(stdout, strings.Repeat("o", 32)) || !strings.Contains(stdout, "输出已截断") {
		t.Fatalf("unexpected stdout capture: %q", stdout)
	}
	if !strings.HasPrefix(stderr, strings.Repeat("e", 32)) || !strings.Contains(stderr, "输出已截断") {
		t.Fatalf("unexpected stderr capture: %q", stderr)
	}
	if len(stdout) > 128 || len(stderr) > 128 {
		t.Fatalf("formatted output unexpectedly large: stdout=%d stderr=%d", len(stdout), len(stderr))
	}
}

func TestExecutorReturnsPromptlyWhenContextCanceled(t *testing.T) {
	t.Setenv("LOOM_EXEC_HELPER", "1")
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := root + string(os.PathSeparator) + "started"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		err error
	}
	done := make(chan result, 1)
	go func() {
		_, _, runErr := New(root).Run(ctx, ".", exe,
			[]string{"-test.run=^TestLocalExecutorHelperProcess$", "--", "wait", marker})
		done <- result{err: runErr}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case got := <-done:
			t.Fatalf("Run() returned before helper started: %v", got.err)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("helper did not signal startup before deadline")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not return promptly after cancellation")
	}
}

func TestLocalExecutorHelperProcess(t *testing.T) {
	if os.Getenv("LOOM_EXEC_HELPER") != "1" {
		return
	}
	args := strings.Join(os.Args, " ")
	switch {
	case strings.Contains(args, "emit"):
		_, _ = os.Stdout.Write([]byte(strings.Repeat("o", 4096)))
		_, _ = os.Stderr.Write([]byte(strings.Repeat("e", 4096)))
		os.Exit(0)
	case strings.Contains(args, "child-descendant") && len(os.Args) >= 4:
		started := os.Args[len(os.Args)-3]
		survived := os.Args[len(os.Args)-2]
		pidFile := os.Args[len(os.Args)-1]
		if err := os.WriteFile(pidFile, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600); err != nil {
			os.Exit(3)
		}
		if err := os.WriteFile(started, []byte("started"), 0o600); err != nil {
			os.Exit(3)
		}
		time.Sleep(750 * time.Millisecond)
		_ = os.WriteFile(survived, []byte("survived"), 0o600)
		os.Exit(0)
	case strings.Contains(args, "spawn-descendant") && len(os.Args) >= 4:
		started := os.Args[len(os.Args)-3]
		survived := os.Args[len(os.Args)-2]
		pidFile := os.Args[len(os.Args)-1]
		child := exec.Command(os.Args[0], "-test.run=^TestLocalExecutorHelperProcess$", "--", "child-descendant", started, survived, pidFile)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(4)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(started); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(5)
			}
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case strings.Contains(args, "wait") && len(os.Args) > 0:
		marker := os.Args[len(os.Args)-1]
		if err := os.WriteFile(marker, []byte("started"), 0o600); err != nil {
			os.Exit(3)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	default:
		os.Exit(2)
	}
}


func TestExecutorRejectsSymlinkWorkdirEscape(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "outside-link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, _, err := New(root).Run(context.Background(), "outside-link", "true", nil); err == nil {
		t.Fatal("executor unexpectedly accepted a workdir symlink escaping Root")
	}
}
