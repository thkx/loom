//go:build windows

package bwrap

import "os/exec"

// bwrap 只支持 Linux（见 Executor.Check），这个文件只是让包在 Windows 上也能编译通过
// （不然 go build ./... 在 Windows 上会直接失败，哪怕用户永远不会真的用到 bwrap）。
func setProcGroup(cmd *exec.Cmd) {}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
