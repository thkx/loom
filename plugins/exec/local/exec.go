// Package local implements the simplest non-isolated local executor.
// Commands are constrained to Root and have a timeout. This is not a security
// sandbox: executables and network access are not restricted.
package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const defaultTimeout = 2 * time.Minute
const defaultMaxOut = 64 * 1024

type Executor struct {
	Root    string
	Timeout time.Duration
	MaxOut  int // maximum captured bytes per stream; excess output is discarded
}

func New(root string) *Executor {
	return &Executor{Root: root, Timeout: defaultTimeout, MaxOut: defaultMaxOut}
}

func (e *Executor) Isolated() bool { return false }

// Run implements api.Executor. Output capture is bounded while the process is
// running, not after it exits, so a noisy command cannot grow buffers without limit.
func (e *Executor) Run(ctx context.Context, dir, cmdName string, args []string) (string, string, error) {
	workDir, err := e.resolveDir(dir)
	if err != nil {
		return "", "", err
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, cmdName, args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = setpgid()

	stdout := newBoundedBuffer(e.maxOut())
	stderr := newBoundedBuffer(e.maxOut())
	cmd.Stdout, cmd.Stderr = stdout, stderr

	runErr := cmd.Run()
	if cctx.Err() != nil {
		// CommandContext kills the direct child. Also terminate its process group
		// on platforms that support it, so descendants do not outlive cancellation.
		killGroup(cmd)
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return stdout.String(), stderr.String(), fmt.Errorf("command timed out after %s: %s", timeout, cmdName)
		}
		return stdout.String(), stderr.String(), fmt.Errorf("command canceled: %w", cctx.Err())
	}
	return stdout.String(), stderr.String(), runErr
}

func (e *Executor) resolveDir(dir string) (string, error) {
	if filepath.IsAbs(dir) {
		return "", fmt.Errorf("dir must be relative: %s", dir)
	}
	clean := filepath.Clean(filepath.Join(e.Root, dir))
	rootClean := filepath.Clean(e.Root)
	if clean != rootClean && !strings.HasPrefix(clean, rootClean+string(filepath.Separator)) {
		return "", fmt.Errorf("dir escapes executor root: %s", dir)
	}
	info, err := os.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("directory does not exist: %s: %w", clean, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("working path is not a directory: %s", clean)
	}
	return clean, nil
}

func (e *Executor) maxOut() int {
	if e.MaxOut <= 0 {
		return defaultMaxOut
	}
	return e.MaxOut
}

// boundedBuffer retains at most limit bytes while reporting all input as consumed
// to os/exec's copy loop. It intentionally discards excess output rather than
// returning a short write, which would prematurely stop draining the child pipe.
type boundedBuffer struct {
	buf       []byte
	limit     int
	total     int64
	truncated bool
}

func newBoundedBuffer(limit int) *boundedBuffer {
	return &boundedBuffer{limit: limit}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.total += int64(len(p))
	remaining := b.limit - len(b.buf)
	if remaining > 0 {
		n := len(p)
		if n > remaining {
			n = remaining
		}
		b.buf = append(b.buf, p[:n]...)
	}
	if len(p) > remaining {
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	if !b.truncated {
		return string(b.buf)
	}
	return string(b.buf) + fmt.Sprintf("\n…(output truncated; at least %d bytes received)", b.total)
}

// setpgid / killGroup are platform-specific. Unix kills the process group;
// Windows currently falls back to killing the direct child.
