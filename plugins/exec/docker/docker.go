// Package docker 实现文档第 8 节"沙箱"里真正隔离的一档：每条命令在一个用完即删的容器里
// 执行。原样迁移 agentflow internal/tools/exec_docker.go 的安全机制（只挂载工作区、默认
// 断网、限制内存/CPU/进程数、只读根文件系统、去掉全部 capability、非 root 用户、不传主机
// 环境变量），但去掉了 agentflow 版本里和 Go 工具链绑死的部分（GOPATH/GOMODCACHE 等环境变量、
// internal/lang.Toolchain 探测）——Loom 的 code 包是语言无关的（run_command 可以是任何命令），
// 这里改成完全由 Image/Env 配置，不对镜像里装了什么做任何假设。
//
// 和 plugins/exec/local 的关系：两者都实现 kernel/api.Executor，签名一致，code 包不需要
// 关心具体是哪种执行器；main.go 按 -sandbox 参数选一个装配进去。Isolated() 分别诚实地
// 返回 false / true，权限网关和后续的 selfheal 可以据此判断能不能信任"这个环境天然隔离"。
package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Executor 用容器隔离执行命令。Root 之下的内容整体挂载进容器的 /work（容器内的工作目录），
// 和 local.Executor 一样用 Root 作为所有相对路径的根。
type Executor struct {
	Root string // 挂载进容器的工作区根目录，对应 local.Executor.Root

	Bin     string // 默认 "docker"，也可以是 "podman"
	Image   string // 必须配置，例如 "golang:1.23" / "node:20" / "python:3.12"
	Memory  string // 例如 "1g"；为空不限制
	CPUs    string // 例如 "2"；为空不限制
	Pids    int    // 进程数上限；<=0 不限制
	Network string // 默认 "none"（断网）
	Runtime string // 可选：runsc（gVisor）等更强的运行时

	Env     []string      // 显式传进容器的环境变量（不会继承宿主机环境，和 local.Executor 的
	                       // "只传 PATH/HOME 给 MCP 子进程"是同一个思路，只是这里更严格：什么都不传，
	                       // 全部靠 Env 显式声明）
	Timeout time.Duration // 单次命令超时，0 表示用默认值
	MaxOut  int           // stdout/stderr 合并后的最大字节数，0 表示用默认值
}

func New(root, image string) *Executor {
	return &Executor{Root: root, Image: image, Network: "none", Timeout: 2 * time.Minute, MaxOut: 64 << 10}
}

func (e *Executor) Isolated() bool { return true }

func (e *Executor) bin() string {
	if e.Bin == "" {
		return "docker"
	}
	return e.Bin
}

// Name 返回实际用的二进制名字（docker 或 podman），用于日志和报错信息里说清楚是哪一个。
func (e *Executor) Name() string {
	if strings.Contains(filepath.Base(e.bin()), "podman") {
		return "podman"
	}
	return "docker"
}

// Check 启动时检查 docker/podman 是否可用、镜像是否存在，然后真正跑一次容器做自检——
// 和 agentflow 的 bwrap/Seatbelt 版本一样的思路："隔离生效了"不能只凭配置参数假设，
// 配置写对了不代表运行时真的生效（比如 Docker Desktop 某些配置下 --read-only 被忽略、
// 或者宿主机的 Docker 守护进程本身就是用特权模式跑的）。自检内容：
//   1. 容器内尝试写根文件系统（非 /tmp、非挂载点）应该失败——验证 --read-only 生效；
//   2. 配了 Network: "none" 时，容器内应该连不上外网——验证断网生效。
// 任何一项自检失败都当作 Check 失败，不会静默放行——用户以为有隔离实际上没有比明确报错更糟。
func (e *Executor) Check(ctx context.Context) error {
	if e.Image == "" {
		return fmt.Errorf("docker 执行器需要配置 Image")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(cctx, e.bin(), "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		return fmt.Errorf("%s 不可用（%v）：%s", e.bin(), err, strings.TrimSpace(string(out)))
	}
	if err := exec.CommandContext(cctx, e.bin(), "image", "inspect", e.Image).Run(); err != nil {
		return fmt.Errorf("镜像 %s 不存在，请先执行：%s pull %s", e.Image, e.bin(), e.Image)
	}
	return e.selfCheck(ctx)
}

// selfCheck 真正起一个临时容器验证隔离确实生效，而不是只信任配置参数。用一个独立的临时
// 工作区（不是 e.Root）跑，避免自检产生的文件混进用户的真实工作目录。镜像里必须有 sh——
// 绝大多数通用语言镜像（golang/node/python 等官方镜像）都基于某种 Linux 基础镜像，有 sh；
// 极少数极简镜像（比如 scratch）没有的话，自检本身跑不起来，返回错误说明原因，而不是
// 误判成"隔离失效"。
func (e *Executor) selfCheck(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "loom-docker-check")
	if err != nil {
		return fmt.Errorf("沙箱自检：创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(dir)

	probe := &Executor{Root: dir, Bin: e.Bin, Image: e.Image, Memory: e.Memory, CPUs: e.CPUs,
		Pids: e.Pids, Network: e.Network, Runtime: e.Runtime, Env: e.Env, Timeout: 20 * time.Second}

	// 自检 1：只读根文件系统——容器内尝试在 /etc 下创建文件应该失败（权限拒绝或只读文件系统）。
	// /work（挂载点）和 /tmp 本身是可写的，不能用来测，要测一个根文件系统里真正只读的路径。
	out, _, err := probe.Run(ctx, "", "sh", []string{"-c", "touch /etc/loom-sandbox-probe 2>&1; echo EXIT=$?"})
	if err != nil {
		return fmt.Errorf("沙箱自检：运行探测命令失败（镜像 %s 里可能没有 sh）：%w", e.Image, err)
	}
	if strings.Contains(out, "EXIT=0") {
		return fmt.Errorf("沙箱自检失败：容器内仍能写根文件系统（--read-only 没有生效），" +
			"拒绝把这当作隔离环境")
	}

	// 自检 2：断网——Network 为空或显式 "none" 时才测；配了别的网络模式（比如 "bridge"）
	// 是用户主动要联网，不应该被自检当成失败。
	if e.Network == "" || e.Network == "none" {
		out, _, err := probe.Run(ctx, "", "sh", []string{"-c",
			"(wget -T 3 -q -O- http://1.1.1.1 || curl -m 3 -s http://1.1.1.1) >/dev/null 2>&1; echo EXIT=$?"})
		if err == nil && strings.Contains(out, "EXIT=0") {
			return fmt.Errorf("沙箱自检失败：配置了断网（Network=%q）但容器内仍能联网，" +
				"拒绝把这当作隔离环境", e.Network)
		}
		// err != nil 或者命令本身跑不起来（没有 wget/curl）不算自检失败——那只说明没法用这种
		// 方式验证联网与否，不代表联网成功；只有"明确拿到 EXIT=0"才算隔离失效的证据。
	}
	return nil
}

// Run 实现 api.Executor。dir 是相对 Root 的路径（校验方式和 local.Executor.resolveDir 一致，
// 防止用 ".." 或绝对路径跳出 Root），挂载给容器的是整个 Root（而不是只挂 dir 子目录）——
// 这样命令里引用 Root 下其它路径（比如相对路径的 import、配置文件）还能正常工作，
// 容器内的工作目录用 -w 切到 dir 对应的位置。
func (e *Executor) Run(ctx context.Context, dir, cmdName string, args []string) (string, string, error) {
	workSub, err := e.resolveSub(dir)
	if err != nil {
		return "", "", err
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	name := "loom-" + shortID()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := append([]string{cmdName}, args...)
	dockerArgs := e.args(name, workSub, argv)
	cmd := exec.CommandContext(cctx, e.bin(), dockerArgs...)
	// 取消或超时：只杀掉 docker 客户端进程的话容器本身还会继续跑，必须显式 kill 容器
	// （原样迁移 agentflow 的教训，--rm 只保证容器退出后被清理，不保证客户端断开时容器也停）。
	cmd.Cancel = func() error {
		kctx, kc := context.WithTimeout(context.Background(), 10*time.Second)
		defer kc()
		exec.CommandContext(kctx, e.bin(), "kill", name).Run()
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = 10 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()

	if cctx.Err() == context.DeadlineExceeded {
		return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
			fmt.Errorf("命令执行超时（%s）: %s", timeout, cmdName)
	}
	if ee, ok := runErr.(*exec.ExitError); ok {
		switch ee.ExitCode() {
		case 125:
			return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
				fmt.Errorf("%s 启动容器失败（镜像 %s）：%w", e.Name(), e.Image, runErr)
		case 127:
			return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
				fmt.Errorf("镜像 %s 里没有命令 %s", e.Image, cmdName)
		case 137:
			return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()),
				fmt.Errorf("进程被杀（可能超出内存上限 %s）", e.Memory)
		}
	}
	return trunc(stdout.String(), e.maxOut()), trunc(stderr.String(), e.maxOut()), runErr
}

// args 生成 "docker run" 之后的完整参数列表（纯函数，方便单独测试，不依赖真的有 docker）。
// workSub 是相对 Root 的子目录（可能是空字符串，表示 Root 本身），容器内切到 /work/<workSub>。
func (e *Executor) args(name, workSub string, argv []string) []string {
	network := e.Network
	if network == "" {
		network = "none"
	}
	containerDir := "/work"
	if workSub != "" {
		containerDir = filepath.ToSlash(filepath.Join("/work", workSub))
	}
	a := []string{"run", "--rm", "--name", name,
		"--network", network,
		"--read-only",
		"--tmpfs", "/tmp:rw,exec,size=512m",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"-v", e.Root + ":/work",
		"-w", containerDir,
	}
	// .git 只读：模型写的代码不能植入 hook 或改仓库配置（和 agentflow 一致，只是这里挂的是
	// 整个 Root 下的 .git，不是某个子目录的——Loom 的 Root 本身就对应一个工作区）。
	if _, err := os.Lstat(filepath.Join(e.Root, ".git")); err == nil {
		a = append(a, "-v", filepath.Join(e.Root, ".git")+":/work/.git:ro")
	}
	if e.Memory != "" {
		a = append(a, "--memory", e.Memory, "--memory-swap", e.Memory)
	}
	if e.CPUs != "" {
		a = append(a, "--cpus", e.CPUs)
	}
	if e.Pids > 0 {
		a = append(a, "--pids-limit", fmt.Sprint(e.Pids))
	}
	if e.Runtime != "" {
		a = append(a, "--runtime", e.Runtime)
	}
	// Linux 上用当前用户的 uid/gid，容器里写出来的文件在宿主机上归属不变；
	// macOS/Windows 的 Docker Desktop 跑在虚拟机里，这个映射没有意义，用固定的 1000:1000。
	if runtime.GOOS == "linux" {
		a = append(a, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
	} else {
		a = append(a, "--user", "1000:1000")
	}
	a = append(a, "-e", "HOME=/tmp")
	for _, e2 := range e.Env {
		a = append(a, "-e", e2)
	}
	a = append(a, e.Image)
	return append(a, argv...)
}

func (e *Executor) resolveSub(dir string) (string, error) {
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
	rel, err := filepath.Rel(rootClean, clean)
	if err != nil || rel == "." {
		return "", nil
	}
	return rel, nil
}

func (e *Executor) maxOut() int {
	if e.MaxOut <= 0 {
		return 64 << 10
	}
	return e.MaxOut
}

func trunc(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n…（输出被截断，完整长度 %d 字节）", len(s))
}

// shortID 给容器起一个不会撞名的名字；不需要 agentflow internal/control.NewID 那种
// 全局唯一 ID 生成器，这里只是给同时跑着的容器加个区分度，8 字节随机数足够。
func shortID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprint(time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
