package local

import (
	"context"
	"os"
	"strings"
	"testing"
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
	if got := b.String(); !strings.Contains(got, "output truncated") {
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
	if !strings.HasPrefix(stdout, strings.Repeat("o", 32)) || !strings.Contains(stdout, "output truncated") {
		t.Fatalf("unexpected stdout capture: %q", stdout)
	}
	if !strings.HasPrefix(stderr, strings.Repeat("e", 32)) || !strings.Contains(stderr, "output truncated") {
		t.Fatalf("unexpected stderr capture: %q", stderr)
	}
	if len(stdout) > 128 || len(stderr) > 128 {
		t.Fatalf("formatted output unexpectedly large: stdout=%d stderr=%d", len(stdout), len(stderr))
	}
}

func TestLocalExecutorHelperProcess(t *testing.T) {
	if os.Getenv("LOOM_EXEC_HELPER") != "1" {
		return
	}
	if !strings.Contains(strings.Join(os.Args, " "), "emit") {
		os.Exit(2)
	}
	_, _ = os.Stdout.Write([]byte(strings.Repeat("o", 4096)))
	_, _ = os.Stderr.Write([]byte(strings.Repeat("e", 4096)))
	os.Exit(0)
}
