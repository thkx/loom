//go:build windows

package local

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func setpgid() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{} // Windows 没有 Setpgid 的等价物
}

func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	// 退化成只杀直接子进程；Windows Job Object 进程树清理尚未实现。
	err := cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return os.ErrProcessDone
	}
	return err
}
