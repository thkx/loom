// Package local 实现文档第 8 节"沙箱"里最朴素的一档：本地非隔离执行器。
// 对应 agentflow internal/tools/exec.go 的思路，但先不做 Docker/bwrap/Seatbelt 那种
// 真正的进程隔离（那是后续阶段，文档第 7 节环境层和这里都留了接口，只是还没接实现）。
//
// 安全边界：
//   - 命令工作目录会做词法与符号链接解析检查，拒绝静态的 Root 外路径；
//   - 有超时控制，超时直接杀掉整个进程组；
//   - 输出做了长度截断，避免把超大输出整段塞进模型上下文。
//
// 工作目录检查发生在 exec 前，仍是 check-then-use；不能抵御同一工作区内恶意并发进程替换目录组件。\n// 这些边界都不是"沙箱"级别的隔离（能跑的二进制、能访问的网络都没有限制），
// Isolated() 诚实地返回 false，权限网关和 selfheal 不能把它当作强隔离环境来信任。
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
	Root    string        // 所有命令的根目录，dir 参数相对于它解析
	Timeout time.Duration // 单次命令超时，0 表示用默认值
	MaxOut  int           // stdout/stderr 各自的最大字节数，0 表示用默认值
}

func New(root string) *Executor {
	return &Executor{Root: root, Timeout: defaultTimeout, MaxOut: defaultMaxOut}
}

func (e *Executor) Isolated() bool { return false }

// Run 实现 api.Executor。dir 是相对 Root 的路径（空字符串表示 Root 本身）；
// 不接受绝对路径或带 ".." 的路径，防止跳出 Root。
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
	cmd.SysProcAttr = setpgid() // 方便超时时把整组子进程一起杀掉
	// CommandContext 默认只杀直接子进程。若子进程创建了后代并继承了输出管道，
	// Wait 可能一直等到后代退出；因此必须在 context 取消回调里同步终止整个进程组。
	cmd.Cancel = func() error {
		return killGroup(cmd)
	}
	// Bound pipe-drain time if a process or descendant fails to exit after cancellation.
	// This prevents Run from waiting forever on inherited stdout/stderr handles.
	cmd.WaitDelay = 2 * time.Second

	stdout := newBoundedBuffer(e.maxOut())
	stderr := newBoundedBuffer(e.maxOut())
	cmd.Stdout, cmd.Stderr = stdout, stderr

	runErr := cmd.Run()
	if cctx.Err() != nil {
		// Cancel 回调负责及时杀进程组；这里再执行一次作为兜底。
		killGroup(cmd)
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			if runErr != nil && !errors.Is(runErr, context.DeadlineExceeded) {
				return stdout.String(), stderr.String(), fmt.Errorf("命令执行超时（%s）: %s（终止结果: %v）", timeout, cmdName, runErr)
			}
			return stdout.String(), stderr.String(), fmt.Errorf("命令执行超时（%s）: %s", timeout, cmdName)
		}
		if runErr != nil && !errors.Is(runErr, cctx.Err()) {
			return stdout.String(), stderr.String(), fmt.Errorf("命令已取消: %w（终止结果: %v）", cctx.Err(), runErr)
		}
		return stdout.String(), stderr.String(), fmt.Errorf("命令已取消: %w", cctx.Err())
	}
	return stdout.String(), stderr.String(), runErr
}

func (e *Executor) resolveDir(dir string) (string, error) {
	if filepath.IsAbs(dir) {
		return "", fmt.Errorf("dir 不能是绝对路径: %s", dir)
	}
	clean := filepath.Clean(filepath.Join(e.Root, dir))
	rootClean, err := filepath.EvalSymlinks(e.Root)
	if err != nil {
		return "", fmt.Errorf("解析 Root 失败: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("解析工作目录失败: %s: %w", clean, err)
	}
	rootClean, err = filepath.Abs(rootClean)
	if err != nil {
		return "", fmt.Errorf("解析 Root 绝对路径失败: %w", err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("解析工作目录绝对路径失败: %w", err)
	}
	rel, err := filepath.Rel(rootClean, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("dir 通过符号链接跳出了 Root 范围: %s", dir)
	}
	clean = resolved
	info, err := os.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("目录不存在: %s: %w", clean, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("工作路径不是目录: %s", clean)
	}
	return clean, nil
}

func (e *Executor) maxOut() int {
	if e.MaxOut <= 0 {
		return defaultMaxOut
	}
	return e.MaxOut
}

// boundedBuffer 在运行过程中最多保留 limit 字节，同时向 os/exec 报告完整写入，
// 丢弃超出部分但持续读取管道，避免子进程因短写而提前停止或阻塞。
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
	return string(b.buf) + fmt.Sprintf("\n…（输出已截断；至少收到 %d 字节）", b.total)
}

// setpgid / killGroup 是平台相关实现：Unix 下把子进程放进独立进程组，取消后整组一起杀掉，
// 避免孙进程变成孤儿继续跑；Windows 下退化成只杀直接子进程（见 proc_windows.go）。
