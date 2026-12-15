// Package seatbelt 实现文档第 8 节"沙箱"的 macOS 轻量隔离：用系统自带的 sandbox-exec
// 隔离执行，不需要安装任何东西。原样迁移 agentflow internal/tools/exec_seatbelt.go 的
// 策略思路（默认允许、按需收紧；禁止网络；禁止写入except工作区/缓存/临时目录；禁止读取
// 用户主目录；清空环境变量），去掉了和 Go 工具链绑死的部分（GOROOT 探测、Go 专属环境
// 变量）——这个策略本身是"默认允许读、按需 deny"的风格，不需要知道命令是什么语言，
// 天然比 bwrap/Docker（默认禁止、按需 allow）更容易做成语言无关的。
//
// 局限（和 agentflow 版本一致，原样保留）：没有内存/CPU/进程数限制（macOS 没有 cgroup），
// 只有超时；主目录和数据目录之外的系统文件仍然可读（这是"默认允许"策略的代价）。
// sandbox-exec 被苹果标记为不推荐使用，但目前的 macOS 仍然可用。
package seatbelt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Executor 用 sandbox-exec 隔离执行命令。和 docker.Executor/bwrap.Executor 的差别：
// Seatbelt 没有"挂载进 /work 之类的固定路径"的概念，直接用真实路径写策略，Root 本身
// 就是沙箱里能读写的工作区。
type Executor struct {
	Root string

	// DataRoot 是不希望沙箱内读到的路径（比如 Loom 自己的数据目录：SQLite 数据库、
	// 其它任务的工作区），为空表示不额外限制——Root 本身总是被排除在"禁止读"范围之外。
	DataRoot string
	Network  bool     // 默认 false（断网）
	Env      []string // 额外环境变量

	Timeout time.Duration
	MaxOut  int

	home string // Check() 探测出的真实用户主目录（EvalSymlinks 过），自检和策略都要用
}

func New(root string) *Executor {
	return &Executor{Root: root, Timeout: 2 * time.Minute, MaxOut: 64 << 10}
}

func (e *Executor) Isolated() bool { return true }

// realPath 解析符号链接拿到真实路径——macOS 上 /tmp → /private/tmp、/var → /private/var，
// Seatbelt 规则按路径字面匹配，必须用真实路径否则会匹配不上。
func realPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

func sbStr(p string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
}

// Check：确认是 macOS、sandbox-exec 存在，然后真正跑一次自检——配置写对了不代表运行时
// 真的生效，必须实际验证沙箱内读不到主目录。
func (e *Executor) Check(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("sandbox-exec 只支持 macOS")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		return fmt.Errorf("没有找到 sandbox-exec")
	}
	e.home, _ = os.UserHomeDir()
	e.home = realPath(e.home)

	dir, err := os.MkdirTemp("", "loom-seatbelt-check")
	if err != nil {
		return fmt.Errorf("沙箱自检：创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(dir)

	probe := &Executor{Root: dir, DataRoot: e.DataRoot, Network: e.Network, Env: e.Env,
		Timeout: 20 * time.Second, home: e.home}

	out, _, err := probe.Run(ctx, "", "sh", []string{"-c", "echo ok"})
	if err != nil {
		return fmt.Errorf("沙箱自检：sandbox-exec 无法运行：%w（%s）", err, strings.TrimSpace(out))
	}

	// 自检：确认沙箱内确实读不到主目录（如果探测出了主目录）。
	if e.home != "" {
		out, _, err := probe.Run(ctx, "", "sh", []string{"-c",
			fmt.Sprintf("ls %s >/dev/null 2>&1; echo EXIT=$?", shellQuote(e.home))})
		if err != nil {
			return fmt.Errorf("沙箱自检：探测主目录读权限失败：%w", err)
		}
		if strings.Contains(out, "EXIT=0") {
			return fmt.Errorf("沙箱自检失败：沙箱内仍能读取主目录，拒绝把这当作隔离环境")
		}
	}

	// 自检：配置了断网时，确认沙箱内确实连不上外网。
	if !e.Network {
		out, _, err := probe.Run(ctx, "", "sh", []string{"-c",
			"(curl -m 3 -s http://1.1.1.1 || nc -w 3 -z 1.1.1.1 80) >/dev/null 2>&1; echo EXIT=$?"})
		if err == nil && strings.Contains(out, "EXIT=0") {
			return fmt.Errorf("沙箱自检失败：配置了断网但沙箱内仍能联网，拒绝把这当作隔离环境")
		}
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Profile 生成 Seatbelt 策略（纯函数，方便单独测试，不依赖真的有 sandbox-exec）。
func (e *Executor) Profile(workDir, tmpDir string) string {
	// 真实的 go test 失败发现这里：home 这一个路径漏了 realPath——workDir/tmpDir/
	// dataRoot 三个都过了 realPath，只有 home 直接用 e.home 原样写进策略。这不只是
	// 测试断言对不上：macOS 上 /var 是指向 /private/var 的符号链接，sandbox-exec
	// 实际检查的是解析后的路径，如果 e.home 恰好落在一个带符号链接的目录下（和
	// workDir/tmpDir 完全一样的路径形态，没有理由唯独它不需要解析），这条
	// deny file-read* 规则写的路径就和沙箱真正比对的路径不一致，保护可能根本不生效
	// ——这是一处真实的安全相关缺陷，不只是让测试断言改对就完事。
	workDir, tmpDir, home, dataRoot := realPath(workDir), realPath(tmpDir), realPath(e.home), realPath(e.DataRoot)
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("(version 1)")
	w("(allow default)")
	if !e.Network {
		w("(deny network*)")
		w(`(allow network* (local unix-socket))`)
	}
	for _, p := range []string{home, dataRoot} {
		if p != "" {
			w("(deny file-read* (subpath %s))", sbStr(p))
		}
	}
	// 工作区和临时目录即使落在主目录之下也要显式放开读——deny 和 allow 都写了同一个路径时，
	// 后面的规则优先，这里的 allow 写在 deny 之后，保证工作区本身永远可读。
	var ar []string
	for _, p := range []string{workDir, tmpDir} {
		if p != "" {
			ar = append(ar, "(subpath "+sbStr(p)+")")
		}
	}
	if len(ar) > 0 {
		w("(allow file-read* %s)", strings.Join(ar, " "))
	}
	w("(allow file-read-metadata)") // 只放开元数据（stat），不放开主目录的列目录/文件内容
	w("(deny file-write*)")
	w(`(allow file-write* (subpath %s) (subpath %s) (literal "/dev/null") (literal "/dev/zero") `+
		`(literal "/dev/tty") (regex #"^/dev/fd/") (regex #"^/dev/ttys"))`, sbStr(workDir), sbStr(tmpDir))
	w("(deny file-write* (subpath %s))", sbStr(filepath.Join(workDir, ".git")))
	w("(deny process-info* (target others))")
	w("(deny mach-priv-host-port)")
	return b.String()
}

// Run 实现 api.Executor。dir 的路径校验和 docker.Executor.resolveSub 一样。
func (e *Executor) Run(ctx context.Context, dir, cmdName string, args []string) (string, string, error) {
	workSub, err := resolveSub(e.Root, dir)
	if err != nil {
		return "", "", err
	}
	workDir := e.Root
	if workSub != "" {
		workDir = filepath.Join(e.Root, workSub)
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}

	tmp, err := os.MkdirTemp("", "loom-seatbelt-run-")
	if err != nil {
		return "", "", fmt.Errorf("创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(tmp)

	profile := e.Profile(workDir, tmp)
	argv := append([]string{cmdName}, args...)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sandbox-exec", append([]string{"-p", profile}, argv...)...)
	cmd.Dir = workDir
	env := []string{"HOME=" + tmp, "TMPDIR=" + tmp, "PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C"}
	cmd.Env = append(env, e.Env...)
	setProcGroup(cmd)
	// A user cancellation must stop sandbox-exec and every command it started;
	// killing only the wrapper can leave workspace side effects running.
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

func (e *Executor) maxOut() int {
	if e.MaxOut <= 0 {
		return 64 << 10
	}
	return e.MaxOut
}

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
