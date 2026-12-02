//go:build !windows

package seatbelt

import (
	"os/exec"
	"syscall"
)

// setProcGroup/killGroup 原样迁移 plugins/exec/local 的思路：把子进程放进独立进程组，
// 超时时整组一起杀掉。sandbox-exec 只支持 macOS（Executor.Check 已经挡在前面），这个文件
// 用 !windows 构建标签只是为了和 plugins/exec/local、plugins/exec/bwrap 的写法保持一致。
func setProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
