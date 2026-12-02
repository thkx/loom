//go:build !windows

package local

import (
	"os/exec"
	"syscall"
)

func setpgid() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// 杀掉整个进程组（负 pid），而不仅仅是直接子进程，避免孙进程成为孤儿继续跑。
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
