// Package local 实现文档第 8 节"沙箱"里最朴素的一档：本地非隔离执行器。
// 对应 agentflow internal/tools/exec.go 的思路，但先不做 Docker/bwrap/Seatbelt 那种
// 真正的进程隔离（那是后续阶段，文档第 7 节环境层和这里都留了接口，只是还没接实现）。
//
// 安全边界：
//   - 命令只能在 Root 之下的目录运行（Run 的 dir 参数会被拼到 Root 下，并校验不能用 ".." 跳出去）；
//   - 有超时控制，超时直接杀掉整个进程组；
//   - 输出做了长度截断，避免把超大输出整段塞进模型上下文。
// 这些边界都不是"沙箱"级别的隔离（能跑的二进制、能访问的网络都没有限制），
// Isolated() 诚实地返回 false，权限网关和 selfheal 不能把它当作强隔离环境来信任。
package local

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Executor struct {
	Root    string        // 所有命令的根目录，dir 参数相对于它解析
	Timeout time.Duration // 单次命令超时，0 表示用默认值
	MaxOut  int           // stdout/stderr 各自的最大字节数，0 表示用默认值
}

func New(root string) *Executor {
	return &Executor{Root: root, Timeout: 2 * time.Minute, MaxOut: 64 * 1024}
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
		timeout = 2 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, cmdName, args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = setpgid() // 方便超时时把整组子进程一起杀掉

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	runErr := cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		killGroup(cmd)
		return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
			fmt.Errorf("命令执行超时（%s）: %s", timeout, cmdName)
	}
	return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()), runErr
}



func (e *Executor) resolveDir(dir string) (string, error) {
	if filepath.IsAbs(dir) {
		return "", fmt.Errorf("dir 不能是绝对路径: %s", dir)
	}
	clean := filepath.Clean(filepath.Join(e.Root, dir))
	rootClean := filepath.Clean(e.Root)
	if clean != rootClean && !strings.HasPrefix(clean, rootClean+string(filepath.Separator)) {
		return "", fmt.Errorf("dir 跳出了 Root 范围: %s", dir)
	}
	if _, err := os.Stat(clean); err != nil {
		return "", fmt.Errorf("目录不存在: %s: %w", clean, err)
	}
	return clean, nil
}

func (e *Executor) maxOut() int {
	if e.MaxOut <= 0 {
		return 64 * 1024
	}
	return e.MaxOut
}

func trunc(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n…（输出被截断，完整长度 %d 字节）", len(s))
}

// setpgid / killGroup 是平台相关实现：Unix 下把子进程放进独立进程组，超时后整组一起杀掉，
// 避免孙进程变成孤儿继续跑；Windows 下 exec.Cmd 没有等价的 Setpgid，退化成只杀直接子进程
// （见 proc_windows.go）。见 agentflow internal/tools/proc_unix.go / proc_windows.go 的思路。

