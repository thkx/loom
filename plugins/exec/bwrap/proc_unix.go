//go:build !windows

package bwrap

import (
	"os/exec"
	"syscall"
)

// setProcGroup 原样迁移 plugins/exec/local 的做法：把子进程放进独立进程组，方便超时时
// 把整组一起杀掉。bwrap 本身只支持 Linux（Executor.Check 已经把这一点挡在前面），这个
// 文件用 !windows 而不是严格的 linux 构建标签，是因为它和 local 包的写法保持一致、
// 并且在非 Linux 的类 Unix 系统上编译也不会出问题（只是运行时 Check 会直接拒绝）。
func setProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
