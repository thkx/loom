//go:build windows

package seatbelt

import "os/exec"

// sandbox-exec 只支持 macOS（见 Executor.Check），这个文件只是让包在 Windows 上也能
// 编译通过。
func setProcGroup(cmd *exec.Cmd) {}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
