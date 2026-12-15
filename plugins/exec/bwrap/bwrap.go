// Package bwrap 实现文档第 8 节"沙箱"的 Linux 轻量隔离：用 bubblewrap（无需 Docker、
// 镜像或 root）给每条命令建一个新的 user/pid/net/ipc/uts 命名空间。原样迁移 agentflow
// internal/tools/exec_bwrap.go 的隔离机制（默认断网、只读挂载系统目录、读写挂载工作区、
// .git 只读、/tmp 内存盘、清空环境变量、有 systemd 用户会话时用 systemd-run 加
// MemoryMax/CPUQuota），但去掉了和 Go 工具链绑死的部分（GOROOT 探测、
// internal/lang.Toolchain、GOPATH/GOMODCACHE 等环境变量）——这些逻辑在 agentflow 里
// 是因为"要隔离的东西几乎总是 Go 项目"，Loom 的 code 包语言无关，run_command 可以是任何
// 命令；把系统目录（/usr、/bin 等）整体只读挂载进去，命令需要的工具链二进制本来就在
// PATH 上能找到，不需要单独探测和挂载某种语言的安装目录。
//
// 和 plugins/exec/docker、plugins/exec/local 的关系：三者都实现 kernel/api.Executor，
// 签名一致，code 包不关心具体是哪种执行器。Isolated() 诚实返回 true。
package bwrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// systemDirs 整体只读挂载的系统目录：命令需要的工具链二进制（go/node/python/...）
// 通常装在这些路径下（或者是指向它们的符号链接），挂进去之后 PATH 上原本能找到的命令
// 在沙箱里也能找到，不需要针对某种语言单独处理。
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/lib32",
	"/etc/alternatives", "/etc/ld.so.cache", "/opt"}

// Executor 用 bwrap 隔离执行命令。Root 挂载成沙箱内的 /work（读写），和 docker.Executor
// 用容器时的 /work 是同一个思路，方便两种执行器之间切换时心智模型一致。
type Executor struct {
	Root string

	Bin     string   // 默认 "bwrap"
	Memory  string   // 例如 "1g"；为空不限制（bwrap 本身不限制资源，需要 systemd 用户会话配合）
	CPUs    string   // 例如 "2"
	Pids    int      // TasksMax；<=0 不限制
	Network bool     // 默认 false（断网）；true 时共享宿主机网络并挂载 DNS/证书相关文件
	Env     []string // 显式传进沙箱的环境变量（bwrap 会 --clearenv，不会继承宿主机环境）

	Timeout time.Duration
	MaxOut  int

	useSystemd bool // Check() 探测出有可用的 systemd 用户会话时设为 true
}

func New(root string) *Executor {
	return &Executor{Root: root, Timeout: 2 * time.Minute, MaxOut: 64 << 10}
}

func (e *Executor) Isolated() bool { return true }

func (e *Executor) bin() string {
	if e.Bin == "" {
		return "bwrap"
	}
	return e.Bin
}

// Check：确认是 Linux、bwrap 存在，然后真正在沙箱里跑一次自检（有些发行版的 AppArmor/
// Kernel 配置禁用了非特权 user namespace，只有实际跑一次才知道）。如果配了资源限制
// （Memory/CPUs/Pids）而且有可用的 systemd 用户会话，后续的 Run 会通过 systemd-run
// 附加这些限制——bwrap 本身不做资源限制。
func (e *Executor) Check(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("bubblewrap 只支持 Linux")
	}
	if _, err := exec.LookPath(e.bin()); err != nil {
		return fmt.Errorf("没有找到 %s（可以用包管理器安装 bubblewrap）", e.bin())
	}
	if (e.Memory != "" || e.CPUs != "" || e.Pids > 0) && systemdUserOK(ctx) {
		e.useSystemd = true
	}
	return e.selfCheck(ctx)
}

func systemdUserOK(ctx context.Context) bool {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(cctx, "systemd-run", "--user", "--scope", "--quiet", "true").Run() == nil
}

// selfCheck 真正起一次沙箱验证隔离确实生效：只读根文件系统（sh 本身来自只读挂载的系统目录，
// 尝试写系统目录应该失败）和断网（Network=false 时）。用独立的临时工作区，不污染 e.Root。
func (e *Executor) selfCheck(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "loom-bwrap-check")
	if err != nil {
		return fmt.Errorf("沙箱自检：创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(dir)

	probe := &Executor{Root: dir, Bin: e.Bin, Memory: e.Memory, CPUs: e.CPUs, Pids: e.Pids,
		Network: e.Network, Env: e.Env, Timeout: 20 * time.Second, useSystemd: e.useSystemd}

	out, _, err := probe.Run(ctx, "", "sh", []string{"-c", "touch /usr/loom-sandbox-probe 2>&1; echo EXIT=$?"})
	if err != nil {
		return fmt.Errorf("沙箱自检：运行探测命令失败（可能没有 sh，或者系统禁止了非特权 "+
			"user namespace）：%w", err)
	}
	if strings.Contains(out, "EXIT=0") {
		return fmt.Errorf("沙箱自检失败：沙箱内仍能写只读挂载的系统目录，拒绝把这当作隔离环境")
	}

	if !e.Network {
		out, _, err := probe.Run(ctx, "", "sh", []string{"-c",
			"(wget -T 3 -q -O- http://1.1.1.1 || curl -m 3 -s http://1.1.1.1) >/dev/null 2>&1; echo EXIT=$?"})
		if err == nil && strings.Contains(out, "EXIT=0") {
			return fmt.Errorf("沙箱自检失败：配置了断网但沙箱内仍能联网，拒绝把这当作隔离环境")
		}
	}
	return nil
}

// Run 实现 api.Executor。dir 的路径校验和 docker.Executor.resolveSub 一样
// （禁止绝对路径和跳出 Root），沙箱内切到 /work/<dir>。
func (e *Executor) Run(ctx context.Context, dir, cmdName string, args []string) (string, string, error) {
	workSub, err := resolveSub(e.Root, dir)
	if err != nil {
		return "", "", err
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := append([]string{cmdName}, args...)
	full := e.args(workSub, argv)
	cmd := exec.CommandContext(cctx, full[0], full[1:]...)
	// bwrap 会 --clearenv 清空自己进程的环境；但如果外面包了 systemd-run，这几个变量是
	// systemd-run 自己需要的（用户会话总线地址等），不会泄露进沙箱内部。
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "XDG_RUNTIME_DIR=" + os.Getenv("XDG_RUNTIME_DIR"),
		"DBUS_SESSION_BUS_ADDRESS=" + os.Getenv("DBUS_SESSION_BUS_ADDRESS")}
	setProcGroup(cmd)
	// CommandContext normally kills only the wrapper process. The sandbox may
	// have descendants (or systemd-run may wrap bwrap), so cancellation must
	// terminate the complete process group just like the timeout path does.
	cmd.Cancel = func() error {
		killGroup(cmd)
		return nil
	}
	cmd.WaitDelay = 5 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		killGroup(cmd)
		return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
			fmt.Errorf("命令执行超时（%s）: %s", timeout, cmdName)
	}
	if errors.Is(cctx.Err(), context.Canceled) {
		killGroup(cmd)
		return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
			fmt.Errorf("命令已取消: %w", context.Canceled)
	}
	return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()), runErr
}

// args 生成完整命令行（纯函数，方便单独测试，不依赖真的有 bwrap）。
func (e *Executor) args(workSub string, argv []string) []string {
	a := []string{"--die-with-parent", "--new-session", "--unshare-all", "--clearenv"}
	if e.Network {
		a = append(a, "--share-net")
		for _, p := range []string{"/etc/resolv.conf", "/etc/hosts", "/etc/ssl", "/etc/ca-certificates", "/etc/pki"} {
			if _, err := os.Stat(p); err == nil {
				a = append(a, "--ro-bind", p, p)
			}
		}
	}
	for _, p := range systemDirs {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 { // 不少发行版的 /bin、/lib 是指向 /usr 的符号链接
			if t, err := os.Readlink(p); err == nil {
				a = append(a, "--symlink", t, p)
				continue
			}
		}
		a = append(a, "--ro-bind", p, p)
	}
	workDir := "/work"
	if workSub != "" {
		workDir = filepath.ToSlash(filepath.Join("/work", workSub))
	}
	a = append(a, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--bind", e.Root, "/work")
	if _, err := os.Lstat(filepath.Join(e.Root, ".git")); err == nil {
		a = append(a, "--ro-bind", filepath.Join(e.Root, ".git"), "/work/.git")
	}
	a = append(a, "--chdir", workDir)

	env := []string{"HOME=/tmp", "TMPDIR=/tmp", "PATH=/usr/local/bin:/usr/bin:/bin"}
	for _, e2 := range e.Env {
		if k, v, ok := strings.Cut(e2, "="); ok {
			env = append(env, k+"="+v)
		}
	}
	for _, e2 := range env {
		if k, v, ok := strings.Cut(e2, "="); ok {
			a = append(a, "--setenv", k, v)
		}
	}
	a = append(a, argv...)

	full := append([]string{e.bin()}, a...)
	if e.useSystemd {
		sd := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect"}
		if e.Memory != "" {
			sd = append(sd, "-p", "MemoryMax="+strings.ToUpper(e.Memory), "-p", "MemorySwapMax=0")
		}
		if c, err := strconv.ParseFloat(e.CPUs, 64); err == nil && c > 0 {
			sd = append(sd, "-p", fmt.Sprintf("CPUQuota=%d%%", int(c*100)))
		}
		if e.Pids > 0 {
			sd = append(sd, "-p", fmt.Sprintf("TasksMax=%d", e.Pids))
		}
		full = append(append(sd, "--"), full...)
	}
	return full
}

func (e *Executor) maxOut() int {
	if e.MaxOut <= 0 {
		return 64 << 10
	}
	return e.MaxOut
}

// resolveSub 校验 dir 相对 root 的子路径，返回相对子路径（和 docker.Executor.resolveSub
// 的逻辑一致，独立实现是因为两个包之间不应该互相 import——都是叶子插件，不共享内部函数）。
func resolveSub(root, dir string) (string, error) {
	if filepath.IsAbs(dir) {
		return "", fmt.Errorf("dir 不能是绝对路径: %s", dir)
	}
	clean := filepath.Clean(filepath.Join(root, dir))
	rootClean := filepath.Clean(root)
	if clean != rootClean && !strings.HasPrefix(clean, rootClean+string(filepath.Separator)) {
		return "", fmt.Errorf("dir 跳出了 Root 范围: %s", dir)
	}
	if _, err := os.Stat(clean); err != nil {
		return "", fmt.Errorf("目录不存在: %s: %w", clean, err)
	}
	rel, err := filepath.Rel(rootClean, clean)
	if err != nil || rel == "." {
		return "", nil
	}
	return rel, nil
}

func trunc(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n…（输出被截断，完整长度 %d 字节）", len(s))
}
