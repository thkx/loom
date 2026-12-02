//go:build windows

package local

import (
	"os/exec"
	"syscall"
)

func setpgid() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{} // Windows 没有 Setpgid 的等价物
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	cmd.Process.Kill() // 退化成只杀直接子进程
}
