// Loom CLI 入口：personal profile 骨架版本（M3：支持意图分档/DAG/replan/resume/Steer）。
// 用法：
//
//	loom run -task "总结一下这段文字"                   # Tier0/1：直答或单 Agent
//	loom run -task "先调研...再写一份报告..." -ctl :8787  # 可能分档到 Tier3 动态 DAG；
//	                                                      # 开着 -ctl 时可以在运行期用另一个终端 Steer
//	loom resume -ctl :8787 <job_id>                     # 从中断的 DAG 任务继续跑，并允许审批
//	loom steer -ctl :8787 <job_id> "新的指令"             # 对一个开着 -ctl 的运行中任务转向
//	loom steer -interrupt <job_id> ""                    # 中断
//
// 注意：Go 的 flag 包遇到第一个非 "-" 开头的参数就停止解析标志位，
// 所以 resume/steer/approve/ask 的子命令标志必须写在 job_id/request_id 之前。
// -env 可以放在子命令之前或之后。
//
// 环境变量（也可以写进一个配置文件，见下）：
//
//	LOOM_API_BASE   OpenAI 兼容接口地址，默认 https://api.openai.com/v1
//	LOOM_API_KEY    逗号分隔的多个 key（KeyPool 轮询）
//	LOOM_MODEL      模型名，默认 gpt-4o-mini
//	LOOM_PLAN_MODEL 规划用的模型别名路由，默认和 LOOM_MODEL 一致（建议配更强的模型）
//
// 配置文件：
//
//	默认会尝试读取当前目录下的 loom.env（KEY=VALUE 格式，支持 # 注释），
//	找不到就安静地跳过，不是错误。用 -env 指定其他路径，或者直接继续用 export。
//	文件里的值不会覆盖已经 export 过的同名变量——命令行环境变量始终优先。
//	示例 loom.env：
//	  LOOM_API_BASE=https://api.openai.com/v1
//	  LOOM_API_KEY=sk-...
//	  LOOM_MODEL=gpt-4o-mini
//	  LOOM_PLAN_MODEL=gpt-4o   # 可选：给动态规划用更强的模型
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/thkx/loom/internal/jobworkspace"
	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/kernel/config"
	"github.com/thkx/loom/kernel/coord"
	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/kernel/perm"
	"github.com/thkx/loom/kernel/plugin"
	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/kernel/trace"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/exec/bwrap"
	"github.com/thkx/loom/plugins/exec/docker"
	"github.com/thkx/loom/plugins/exec/local"
	"github.com/thkx/loom/plugins/exec/seatbelt"
	"github.com/thkx/loom/plugins/facts"
	"github.com/thkx/loom/plugins/frontend/ctl"
	"github.com/thkx/loom/plugins/llm/bandit"
	"github.com/thkx/loom/plugins/llm/budget"
	"github.com/thkx/loom/plugins/llm/keypool"
	"github.com/thkx/loom/plugins/llm/router"
	"github.com/thkx/loom/plugins/mcp"
	"github.com/thkx/loom/plugins/model/openai"
	"github.com/thkx/loom/plugins/modelconfig"
	"github.com/thkx/loom/plugins/orchestrate/intent"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/orchestrate/planner"
	"github.com/thkx/loom/plugins/orchestrate/worker"
	"github.com/thkx/loom/plugins/pack/code"
	"github.com/thkx/loom/plugins/pack/files"
	"github.com/thkx/loom/plugins/pack/general"
	"github.com/thkx/loom/plugins/pack/mcptools"
	"github.com/thkx/loom/plugins/pack/memory"
	"github.com/thkx/loom/plugins/pack/research"
	"github.com/thkx/loom/plugins/pluginproc"
	"github.com/thkx/loom/plugins/selfheal"
	"github.com/thkx/loom/plugins/store/sqlite"
	"github.com/thkx/loom/plugins/web"
)

func main() {
	args := os.Args[1:]
	envPath, args := extractEnvFlag(args, "loom.env")
	if len(args) == 0 {
		usage()
		os.Exit(1)
	}
	sub, rest := args[0], args[1:]
	// 同时兼容 loom -env path run ... 和 loom run -env path ...。
	envPath, rest = extractEnvFlag(rest, envPath)
	if err := config.LoadEnvFile(envPath); err != nil {
		fatal(fmt.Errorf("读取配置文件 %s 失败: %w", envPath, err))
	}
	closeTrace := setupTracing()
	defer closeTrace()
	switch sub {
	case "run":
		cmdRun(rest)
	case "worker":
		cmdWorker(rest)
	case "resume":
		cmdResume(rest)
	case "status":
		cmdStatus(rest)
	case "reconcile":
		cmdReconcile(rest)
	case "steer":
		cmdSteer(rest)
	case "approve":
		cmdApprove(rest)
	case "ask":
		cmdAsk(rest)
	case "ope":
		cmdOPE(rest)
	case "memory":
		cmdMemory(rest)
	case "artifact":
		if err := cmdArtifact(rest); err != nil {
			fatal(err)
		}
	case "budget":
		if err := cmdBudget(rest); err != nil {
			fatal(err)
		}
	default:
		usage()
		os.Exit(1)
	}
}

const (
	traceFileMaxBytes    int64 = 10 << 20
	traceFileBackupCount       = 3
)

// setupTracing 按 LOOM_TRACE 环境变量配置 kernel/trace 的导出目标：
//   - 未设置：不追踪（trace.NoopExporter，零开销）；
//   - "stderr"：每个 span 结束时打一行 JSON 到标准错误；
//   - 其它值当作文件路径：追加写入，并按 10MiB 单文件上限保留 3 个轮转备份。
//
// 单条 span JSONL 记录最多 64KiB；超出时保留关联/状态字段并省略错误文本和属性。
// 返回的 closeFn 在进程退出前调用，负责关掉打开的文件（stderr 不需要关）。
// 这一层抽象的本意见 kernel/trace 包注释——真的要接 OTel Collector 时，只需要换一个
// trace.Exporter 实现，这个函数本身大概也不需要大改，无非是换成读 LOOM_OTEL_ENDPOINT
// 之类的变量去初始化真正的 OTel SDK exporter。
func setupTracing() func() {
	// Clear any previously installed process-wide exporter before attempting setup.
	// Every failure path below must leave tracing disabled rather than retaining a stale writer.
	trace.SetDefaultExporter(trace.NoopExporter{})
	target := envOr("LOOM_TRACE", "")
	if target == "" {
		trace.SetDefaultExporter(trace.NoopExporter{})
		return func() {}
	}
	if target == "stderr" {
		trace.SetDefaultExporter(trace.NewJSONLExporter(os.Stderr))
		return func() { trace.SetDefaultExporter(trace.NoopExporter{}) }
	}
	f, err := trace.NewRotatingFile(target, traceFileMaxBytes, traceFileBackupCount)
	if err != nil {
		fmt.Fprintln(os.Stderr, "警告：打开追踪日志文件失败，追踪已关闭：", err)
		return func() {}
	}
	trace.SetDefaultExporter(trace.NewJSONLExporter(f))
	return func() {
		trace.SetDefaultExporter(trace.NoopExporter{})
		_ = f.Close()
	}
}

// extractEnvFlag 在子命令自己的 flag.FlagSet 解析之前，先单独摘出全局的 -env <path>，
// 因为配置文件要在 buildApp 读取 LOOM_* 环境变量之前就加载完。
// 摘取方式很简单：找到 "-env"（或 "--env"），取紧跟着的下一个参数作为路径，并把这两项从参数列表里去掉。
func extractEnvFlag(args []string, def string) (path string, rest []string) {
	path = def
	for i := 0; i < len(args); i++ {
		if (args[i] == "-env" || args[i] == "--env") && i+1 < len(args) {
			path = args[i+1]
			rest = append(rest, args[:i]...)
			rest = append(rest, args[i+2:]...)
			return path, rest
		}
	}
	return path, args
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法:
loom [-env loom.env] worker [-db loom.db] [-workdir .] [-submit 127.0.0.1:8788] [-concurrency 1] [-job-timeout 30m]\nloom [-env loom.env] run -task "..." [-agent general] [-budget 1.0] [-ctl :8787] [-workdir .] \
       [-mcp name=command arg1 arg2 ...] [-plugin name=command arg1 arg2 ...] [-no-linucb] \
       [-sandbox local|docker|podman|bwrap|seatbelt] [-image IMG] [-mem 1g] [-cpus 2] [-pids 256] [-net none] [-selfheal]
       # -mcp、-plugin 都可重复传多次
  loom [-env loom.env] resume [-ctl :8787] [-db loom.db] [-workdir .] [-sandbox ...] [-image ...] [-selfheal] [-plugin ...] <job_id>
  loom [-env loom.env] status [-db loom.db] [-json] <job_id>  # 离线只读查看任务执行状态
  loom [-env loom.env] reconcile [-db loom.db] [-workdir .] <job_id> <step_id|main> list
  loom [-env loom.env] reconcile [-db loom.db] [-workdir .] <job_id> <step_id|main> <tool_call_id> completed "<verification detail>"
  loom [-env loom.env] reconcile [-db loom.db] [-workdir .] -confirm-no-side-effect <job_id> <step_id|main> <tool_call_id> not-executed "<verification detail>"
  # single-Agent parent/child Jobs use the reserved session selector "main"
  loom [-env loom.env] steer [-ctl :8787] [-interrupt] [-step <step_id>] <job_id> ["新的指令"]

  loom [-env loom.env] approve [-ctl :8787] <request_id> yes  # 批准
  loom [-env loom.env] approve [-ctl :8787] <request_id> no   # 拒绝
  loom [-env loom.env] ask [-ctl :8787] [list]                 # 列出 agent 正在等回答的问题
  loom [-env loom.env] ask [-ctl :8787] <question_id> "回答内容"
  loom [-env loom.env] ope [-route code] [-days 30] [-lambda 0.3,0.5] [-strong M] [-cheap M] [-db loom.db]
  loom [-env loom.env] memory export [-db loom.db] [-workdir .] [-out loom-memory.jsonl]
  loom [-env loom.env] memory import -db loom.db -workdir <existing-empty-target> -in loom-memory.jsonl
  loom [-env loom.env] memory prune-events -before <RFC3339> [-db loom.db] [-workdir .] [-apply]
  loom [-env loom.env] memory purge-workspace [-db loom.db] [-workdir .] [-apply]  # 默认 dry-run，-apply 永久删除可归属数据
  loom [-env loom.env] memory corpus-prepare -db loom.db [-workdir .] -out <new-private-dir> [-max-jobs 20] [-candidates 8]  # 一步生成候选、私有快照和离线标注页
  loom [-env loom.env] memory corpus-bootstrap -db loom.db [-workdir .] -out <new-private-dir> [-max-jobs 20] [-candidates 8]  # 本地只读生成标注候选
  loom [-env loom.env] memory corpus-annotate -worksheet annotation-worksheet.json -manifest source-manifest.private.json -out annotate.html  # 本地离线浏览器标注页
  loom [-env loom.env] memory corpus-convert -worksheet annotation-worksheet.json -manifest source-manifest.private.json -out evaluation.jsonl  # 本地校验并匿名转换人工标注
  loom [-env loom.env] memory corpus-report -worksheet annotation-worksheet.json -manifest source-manifest.private.json -out annotation-quality.private.json  # 本地输出聚合标注质量报告
  loom [-env loom.env] memory corpus-evaluate -snapshot source-snapshot.sqlite -manifest source-manifest.private.json -dataset evaluation.jsonl -split evaluation -retriever session_event -out report.json  # 本地运行固定快照上的 SessionEvent 基线；combined 为显式混合检索
  loom [-env loom.env] artifact capture -path <relative-file> [-db loom.db] [-workdir .] [-max-bytes 1048576]
  loom [-env loom.env] artifact search -query <text> [-db loom.db] [-workdir .] [-limit 10]
  loom [-env loom.env] artifact read -ref <artifact-ref> [-db loom.db] [-workdir .] [-max-bytes 1048576]
  loom [-env loom.env] artifact audit-acceptances [-db loom.db] [-workdir .]  # 只读检查历史重复发布目标
  loom [-env loom.env] artifact memory enable|disable -ref <artifact-ref> [-db loom.db] [-workdir .]
  loom [-env loom.env] artifact memory search -query <text> [-db loom.db] [-workdir .] [-limit 10]
  loom [-env loom.env] budget show [-db loom.db]  # 离线只读查看累计预算与活动 Reservation
  loom [-env loom.env] budget set -limit <tokens> [-db loom.db]  # 调整累计预算上限
  loom [-env loom.env] budget reconcile -reservation <id> -actual-tokens <n> [-db loom.db]  # 对账 unknown Reservation
       # capture 默认不启用 Memory；read 显式输出原始内容；memory enable/disable 控制脱敏索引授权。
       # 离线评估：用已经积累的决策日志回答"换一个选模型策略，奖励会怎么变"，见下方说明

-env 指定配置文件路径，默认 loom.env；也可以直接用 export 设置环境变量，两者可以混用，
export 的值优先。-workdir 指定 coder/researcher agent 读写文件、搜索网页的根目录/范围，
默认当前目录——文件操作只能在这个目录之下，不能用 ".." 或绝对路径跳出去。

run_command 默认用本地非隔离执行（-sandbox local，和不加这个参数一样）：能跑的二进制、
能访问的网络都没有限制，只有超时和输出截断。四种隔离模式可选：

  -sandbox docker（或 podman）：每条命令放进一个用完即删的容器，只挂载 -workdir 指定的
    目录（.git 只读）、默认断网（-net 改，比如 bridge）、--read-only 只读根文件系统、
    去掉全部 capability、非 root 用户，还可以用 -mem/-cpus/-pids 限制资源。
    必须配 -image（比如 golang:1.23 / node:20 / python:3.12）。

  -sandbox bwrap（仅 Linux）：用 bubblewrap 建新的 user/pid/net/ipc/uts 命名空间，
    不需要 Docker、镜像或 root。系统目录（/usr、/bin 等）整体只读挂载，-workdir 读写挂载，
    .git 只读，默认断网，/tmp 是内存盘。有可用的 systemd 用户会话时 -mem/-cpus/-pids
    通过 systemd-run 生效；没有的话 bwrap 本身不限制资源。

  -sandbox seatbelt（仅 macOS）：用系统自带的 sandbox-exec，不需要安装任何东西。
    默认允许大部分操作，重点收紧网络（默认断网）、写入（只放开 -workdir、缓存、临时目录）、
    读取（禁止用户主目录）。没有内存/CPU/进程数限制（macOS 没有 cgroup），-mem/-cpus/-pids
    对它没有效果。

所有隔离模式启动时都会真的跑一次沙箱做自检（而不是只检查配置参数本身），验证隔离确实
生效（比如 --read-only 真的挡住了写、断网真的连不上外网），自检失败直接退出，不会在
隔离失败时静默退回不隔离执行。

write_file、run_command 这类有副作用的工具默认需要人工确认：跑着 -ctl 的任务遇到确认请求会
停下来等待，这时候另开一个终端用 loom approve 查看和处理，任务会在收到结果后自动继续。
researcher agent 调用 ask_user 时同理，会停下来等，用 loom ask 回答。

网页搜索默认关闭，三种后端任选一种配置（都没配时 web_search 会报错）：
  LOOM_SEARXNG_URL     自建或公开的 SearXNG 实例地址，例如 https://searx.example.com（免费，不需要 key）
  LOOM_SEARCH_API_KEY  Brave 或 Tavily 的 API key；只配这个默认当 Brave
  LOOM_SEARCH_PROVIDER 显式指定 searxng / brave / tavily，优先于上面两个自动猜测

追踪（kernel/trace，不是接入 OpenTelemetry Collector 本身，见该包注释里"为什么不直接接
OTel"）默认关闭，配置 LOOM_TRACE 开启：
  LOOM_TRACE=stderr       每个 span 结束时打一行 JSON 到标准错误
  LOOM_TRACE=path/to.log  追加写入；单文件上限 10MiB，保留 3 个轮转备份（每条 span 最大 64KiB）
追踪覆盖关键路径：router.Router.Do（一次模型调用）、dag.Executor.Run/每个 DAG 步骤、
session.Agent.RunHistory（一次 ReAct 循环）/execTool（一次工具调用），每条记录带耗时、
成败、和路由/模型/工具名等属性。

异常检测规则引擎（plugins/selfheal，见 docs/SELFHEAL.md）默认关闭，-selfheal 开启：
每一步 ReAct 循环结束后读这个会话到目前为止的事件日志，检查三类信号——同一工具连续
失败、单次模型调用的 token 用量或耗时远超此前平均水平——命中就往当前任务注入一条
Steer 提醒（和 loom steer 命令走同一条路径），不会自动回滚或升级，只是提醒模型"不要
重复同样的动作"。默认关闭是因为这是第一次真正启用 Hook 总线、第一次真正拿事件日志做
运行期决策的新能力，规则的实际误报率还没有被真实任务验证过。resume 一个用 -selfheal
跑起来的任务时应该传同一个值，否则续跑时检测会悄悄停掉。

接入 MCP 服务器（比如官方的文件系统/Git MCP 服务器，或任何 stdio/HTTP 传输的 MCP 服务器）：
  loom run -task "..." -ctl :8787 -mcp fs="npx -y @modelcontextprotocol/server-filesystem /tmp"
  loom run -task "..." -ctl :8787 -mcp remote=https://example.com/mcp
接上之后，这些工具会注册成一个新的 "mcp" agent；工具名是 "服务器名__工具名"（双下划线），
默认都需要人工确认（第三方代码，不盲目信任）。HTTP 传输需要鉴权头时设置环境变量
LOOM_MCP_HTTP_HEADERS_<NAME>（NAME 是 -mcp 里的服务器名，大写，非字母数字换成下划线），
格式 "Authorization: Bearer xxx||X-Other: yyy"（双竖线分隔多个头）。
只支持旧版握手协议（initialize/tools 系列），新版无状态协商、sampling/elicit、订阅通知留给后续阶段。

接入 process 级插件（docs/PLUGIN_ISOLATION.md）——和 MCP 不同，这是 Loom 自己的插件
协议（manifest/setup/tool.call/teardown 四个方法），不是连接别人实现的 MCP 服务器，
插件子进程要用 plugins/pluginproc/sdk 这个 SDK 写（或者任何语言照协议自己实现，SDK
只是方便用 Go 写）：
  loom run -task "..." -plugin demo="./bin/my-plugin"
工具会按子进程 setup 响应里声明的名字直接注册（不加前缀，和 MCP 工具的
"服务器名__工具名"命名不同——process 级插件是内核自己的扩展机制，不是第三方服务器，
工具名冲突由插件作者自己负责，不需要内核强制加前缀区分）。子进程崩溃或退出会让它
提供的工具调用直接报错，不会让整个 loom 进程跟着崩（进程边界本身就是隔离的意义）。

模型路由默认用 LinUCB 按反馈学习排模型顺序，但只有 coder_reviewed 这类会调用
Router.Feedback 的路径才真正喂数据给它——没有反馈来源时它和固定顺序没什么区别。
开着 LinUCB 时会自动配一个任务分类器（规则→缓存→小模型兜底，判断 category/difficulty/
needs_tools），用它的结果构造特征向量；-no-linucb 把 LinUCB 和分类器一起关掉，退回配置里
Routes 声明的固定顺序。学到的状态存进 -db 指定的 SQLite 文件（policy_state 表），启动时
自动读回，正常退出（Ctrl+C、命令跑完）时自动保存；进程被强杀（kill -9）不会触发保存，
这期间的学习进度会丢。

开着 LinUCB 时，每次选模型还会顺便记一条决策日志（选的时候用的概率分布、候选有哪些，
等结果出来后回填实际用的模型和奖励）。攒够了（每条路由至少 20 条）之后用 loom ope 做离线
评估：不用真的切换线上策略，用已经发生的日志回答"如果当时用另一个策略会怎样"——
始终用某个模型、规则二选一、回放训练出的 LinUCB，几种策略在同一份测试集上对比
DM/IPS/SNIPS/DR 四种估计量。优先看 DR（一般认为最可靠），两个策略的置信区间重叠时
不能断定谁更好，ESS（有效样本数）太小的结果也不可信。`)
}

// sandboxOpts 配置 code 包用哪种执行器：
//   - "" / "local"：本地非隔离执行（plugins/exec/local）
//   - "docker" / "podman"：每条命令在一个用完即删的容器里跑（plugins/exec/docker）
//   - "bwrap"：Linux 上用 bubblewrap 隔离，不需要 Docker/镜像/root（plugins/exec/bwrap）
//   - "seatbelt"：macOS 上用系统自带的 sandbox-exec 隔离，不需要安装任何东西
//     （plugins/exec/seatbelt）；Memory/CPUs/Pids 对它没有意义（macOS 没有 cgroup）
//
// 任何隔离模式 Check 失败都会直接 fatal——宁可启动失败，也不要悄悄退回不隔离的执行器，
// 那样用户以为有隔离实际上没有。
type sandboxOpts struct {
	Mode    string
	Image   string // docker/podman 必须配置；bwrap/seatbelt 不使用（语言无关，不依赖镜像）
	Memory  string
	CPUs    string
	Pids    int
	Network string
}

// buildExecutor 按 sandbox.Mode 选执行器。返回的 isolated 对应 Executor.Isolated()，
// 只用来打印一行提示，不参与任何判定逻辑——真正的判定仍然是 Executor.Isolated() 本身，
// 这里只是不想为了打印而再调一次接口方法。任何隔离模式下 Check 失败都直接 fatal
// （见 sandboxOpts 的注释：不能静默退回不隔离执行）。
func buildExecutor(workDir string, sandbox sandboxOpts) (code.Exec, bool) {
	switch sandbox.Mode {
	case "", "local":
		return local.New(workDir), false
	case "docker", "podman":
		d := docker.New(workDir, sandbox.Image)
		if sandbox.Mode == "podman" {
			d.Bin = "podman"
		}
		d.Memory, d.CPUs, d.Pids = sandbox.Memory, sandbox.CPUs, sandbox.Pids
		if sandbox.Network != "" {
			d.Network = sandbox.Network
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := d.Check(ctx); err != nil {
			fatal(fmt.Errorf("沙箱检查失败（-sandbox %s）：%w", sandbox.Mode, err))
		}
		return d, true
	case "bwrap":
		b := bwrap.New(workDir)
		b.Memory, b.CPUs, b.Pids = sandbox.Memory, sandbox.CPUs, sandbox.Pids
		b.Network = sandbox.Network != "" && sandbox.Network != "none"
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := b.Check(ctx); err != nil {
			fatal(fmt.Errorf("沙箱检查失败（-sandbox bwrap）：%w", err))
		}
		return b, true
	case "seatbelt":
		sb := seatbelt.New(workDir)
		sb.Network = sandbox.Network != "" && sandbox.Network != "none"
		// Memory/CPUs/Pids 对 Seatbelt 没有意义（macOS 没有 cgroup），配了就提示一下，
		// 而不是默默忽略——用户可能以为配了就生效。
		if sandbox.Memory != "" || sandbox.CPUs != "" || sandbox.Pids > 0 {
			fmt.Fprintln(os.Stderr, "警告：-mem/-cpus/-pids 对 -sandbox seatbelt 没有效果（macOS 没有 cgroup），已忽略")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := sb.Check(ctx); err != nil {
			fatal(fmt.Errorf("沙箱检查失败（-sandbox seatbelt）：%w", err))
		}
		return sb, true
	default:
		fatal(fmt.Errorf("未知的 -sandbox 取值 %q（可选 local / docker / podman / bwrap / seatbelt）", sandbox.Mode))
		return nil, false // 不会执行到这里，fatal 已经 os.Exit
	}
}

// executorForRoot creates a fresh executor instance for a Job while preserving
// the configured sandbox mode and resource settings. Unknown implementations fail closed.
func executorForRoot(original code.Exec, root string) (code.Exec, error) {
	if original == nil {
		return nil, fmt.Errorf("job executor is required")
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, fmt.Errorf("job execution root must be absolute and clean: %q", root)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("inspect job execution root %q: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("job execution root is not a directory: %q", root)
	}
	switch current := original.(type) {
	case *local.Executor:
		clone := *current
		clone.Root = root
		return &clone, nil
	case *docker.Executor:
		clone := *current
		clone.Root = root
		clone.Env = slices.Clone(current.Env)
		return &clone, nil
	case *bwrap.Executor:
		clone := *current
		clone.Root = root
		clone.Env = slices.Clone(current.Env)
		return &clone, nil
	case *seatbelt.Executor:
		clone := *current
		clone.Root = root
		clone.Env = slices.Clone(current.Env)
		return &clone, nil
	default:
		return nil, fmt.Errorf("unsupported executor implementation %T; refusing unsafe Job scoping", original)
	}
}

// buildJobScopedTools binds filesystem and command tools to one allocated Job root.
func buildJobScopedTools(original code.Exec, root string) (map[string]*api.Tool, error) {
	jobExec, err := executorForRoot(original, root)
	if err != nil {
		return nil, err
	}
	codeTools := (&code.Pack{Root: root, Exec: jobExec}).Tools()
	fileTools := (&files.Pack{Root: root}).Tools()
	tools := make(map[string]*api.Tool, len(codeTools)+len(fileTools))
	for _, tool := range append(codeTools, fileTools...) {
		if tool == nil || strings.TrimSpace(tool.Name) == "" {
			return nil, fmt.Errorf("Job-scoped tool has no name or implementation")
		}
		if _, exists := tools[tool.Name]; exists {
			return nil, fmt.Errorf("duplicate Job-scoped tool %q", tool.Name)
		}
		tools[tool.Name] = tool
	}
	return tools, nil
}

// buildApp 组装内核 + 插件（run/resume 共用的装配逻辑）。workDir 是 code 包
// 读写文件、跑命令的根目录——不传就用当前目录，Executor/code 包会把所有路径限制在它之下。
// 返回的 *approval.Approver 给调用方用来开 ctl 服务器，接收 loom approve 发来的批复。
func buildApp(dbPath, workDir string, budgetUSD float64, mcpServers []mcp.ServerConfig, pluginProcs []pluginproc.Pack, noLinUCB bool, sandbox sandboxOpts, enableSelfheal bool) (*loop.App, *approval.Approver, *approval.Asker, func()) {
	host := plugin.NewHost()
	gate := perm.NewGate(perm.PersonalIdentity())
	sess := session.NewRegistry()

	workDir, workspaceID, err := resolveWorkspace(workDir)
	if err != nil {
		fatal(err)
	}

	exec, execIsolated := buildExecutor(workDir, sandbox)
	if execIsolated {
		fmt.Fprintf(os.Stderr, "沙箱：%s 隔离执行（镜像 %s）", sandbox.Mode, sandbox.Image)
	} else {
		fmt.Fprintln(os.Stderr, "沙箱：本地非隔离执行（-sandbox docker 开启容器隔离）")
	}

	// 存储要先于场景包建好：research 包的 put_fact/get_fact 需要一个真正的 FactStore 实现。
	st, err := sqlite.Open(dbPath)
	if err != nil {
		fatal(err)
	}
	jobLock, err := coord.NewFileLock(dbPath)
	if err != nil {
		st.Close()
		fatal(fmt.Errorf("初始化跨进程任务锁失败: %w", err))
	}
	// Child workspaces are durable beside the database and recoverable after restart.
	childWorkspaceBase := filepath.Join(filepath.Dir(dbPath), "job-workspaces")
	if dbPath == ":memory:" {
		childWorkspaceBase = filepath.Join(os.TempDir(), "loom-job-workspaces", workspaceID)
	}
	childWorkspaceBase, err = filepath.Abs(childWorkspaceBase)
	if err != nil {
		st.Close()
		fatal(fmt.Errorf("resolve Child workspace allocation root: %w", err))
	}
	childWorkspaceAllocator := &jobworkspace.Allocator{Store: st, Root: childWorkspaceBase}
	// Do not recover all running Jobs at startup. Another Loom process may still own them;
	// interrupted Jobs are recovered lazily by Resume while holding their Job execution lock.
	factStore := facts.Adapter{Backend: st}

	asker := approval.NewAsker(10 * time.Minute)

	// 自动猜测搜索后端：配了 LOOM_SEARXNG_URL 就当 searxng；配了 LOOM_SEARCH_API_KEY
	// 但没配 LOOM_SEARCH_PROVIDER 就默认当 brave（商用 API 里更常见，免费额度也够用）；
	// 都没配就是 none。LOOM_SEARCH_PROVIDER 显式设置时优先于这个猜测。
	searchProvider := "none"
	searxURL := envOr("LOOM_SEARXNG_URL", "")
	searchKey := envOr("LOOM_SEARCH_API_KEY", "")
	if searxURL != "" {
		searchProvider = "searxng"
	} else if searchKey != "" {
		searchProvider = "brave"
	}
	searcher, err0 := web.NewSearcher(web.SearchConfig{
		Provider: envOr("LOOM_SEARCH_PROVIDER", searchProvider),
		BaseURL:  searxURL,
		APIKey:   searchKey,
	})
	if err0 != nil {
		fmt.Fprintln(os.Stderr, "警告：搜索服务配置有问题，web_search 会报错：", err0)
	}
	fetcher := web.NewFetcher()

	host.Register(general.Pack{})
	host.Register(&memory.Pack{Searcher: st, Log: eventlog.StoreAdapter{Backend: st}, WorkspaceID: workspaceID})
	host.Register(&code.Pack{Exec: exec, Root: workDir})
	host.Register(&files.Pack{Root: workDir})
	researchPack := &research.Pack{Asker: asker, Facts: factStore, Fetcher: web.FetcherAdapter{F: fetcher}}
	if searcher != nil {
		researchPack.Searcher = web.SearcherAdapter{S: searcher}
	}
	host.Register(researchPack)

	settingsPath, err := modelconfig.DefaultPath()
	if err != nil {
		fatal(fmt.Errorf("解析本地模型配置路径失败: %w", err))
	}
	modelSettings, _, err := modelconfig.StartupConfig(settingsPath)
	if err != nil {
		fatal(fmt.Errorf("读取本地模型配置失败: %w", err))
	}
	baseURL := modelSettings.BaseURL
	model := modelSettings.Model
	apiKeys := []string{}
	if rawKeys := envOr("LOOM_API_KEY", ""); rawKeys != "" {
		apiKeys = strings.Split(rawKeys, ",")
	} else if modelSettings.APIKey != "" {
		apiKeys = []string{modelSettings.APIKey}
	}
	planModel := envOr("LOOM_PLAN_MODEL", model)

	prov := openai.New(baseURL)
	var keys []keypool.KeyEntry
	for i, k := range apiKeys {
		if strings.TrimSpace(k) != "" {
			keys = append(keys, keypool.KeyEntry{ID: fmt.Sprint(i), Value: strings.TrimSpace(k)})
		}
	}
	if len(keys) == 0 {
		fmt.Fprintln(os.Stderr, "警告：尚未配置模型 API Key；请在 Loom Workspace Settings 中配置，或设置 LOOM_API_KEY")
	}

	// coder_reviewed 的校验路由默认和生成一样，想避免"同一个模型自己审查自己"可以配
	// LOOM_REVIEW_MODEL 换一个模型（文档第 11.2 节 Level 1，"原 agent 重试，带着失败原因"）。
	reviewModel := envOr("LOOM_REVIEW_MODEL", model)

	// The initial cumulative token budget is a durable account-wide limit. The
	// router reserves the full remaining balance for each provider attempt until
	// trustworthy usage is returned. This blocks concurrent/ambiguous follow-up
	// calls; a provider-side per-request hard cap still requires an enforced
	// context/input bound and is not claimed by this first implementation.
	const tokenBudgetAccount = "provider:default"
	if err := st.EnsureTokenBudget(context.Background(), tokenBudgetAccount, 10_000_000); err != nil {
		fatal(fmt.Errorf("configure durable provider token budget: %w", err))
	}

	r := router.New()
	r.TokenBudgetStore = st
	r.TokenBudgetAccount = tokenBudgetAccount
	if budgetUSD > 0 {
		r.Budget = budget.New("job", budgetUSD, nil)
	}
	if err := r.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"default": prov.Chat},
		Keys:      map[string][]keypool.KeyEntry{"default": keys},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "default", Name: model},
			"plan":    {Provider: "default", Name: planModel},
			"review":  {Provider: "default", Name: reviewModel},
		},
		Prices: modelPrices(modelSettings, model, planModel, reviewModel),
		Routes: map[string][]string{"default": {"default"}, "plan": {"plan"}, "review": {"review"}},
	}); err != nil {
		fatal(err)
	}

	// Persist successful model-call usage against the durable Job identity carried
	// by the original Router context. Calls without a Job ID (including the
	// pre-Job intent classifier) are deliberately not assigned to a guessed Job.
	r.OnUsageRecord = func(ctx context.Context, usage router.UsageRecord) error {
		jobID := api.JobIDFrom(ctx)
		if jobID == "" {
			return nil
		}
		agent, err := st.JobAgent(jobID)
		if err != nil {
			return fmt.Errorf("resolve Agent for usage Job %s: %w", jobID, err)
		}
		return st.RecordUsageWithCallID(usage.CallID, jobID, agent, usage.Route, usage.Model, usage.InputTokens, usage.OutputTokens, usage.CostUSD, usage.CostKnown, usage.Estimated)
	}
	r.OnUsageError = func(ctx context.Context, err error) {
		fmt.Fprintf(os.Stderr, "warning: model usage persistence failed (job=%q): %v\n", api.JobIDFrom(ctx), err)
	}

	// LinUCB：按反馈学习给每条路由排模型顺序。默认开启——没喂过反馈之前退化成正常的
	// 固定顺序（冷启动奖励会先让每个模型都试几次），只有接了 coder_reviewed 之类会调用
	// Router.Feedback 的调用方，它才真正开始学到东西。-no-linucb 可以关掉，退回纯固定链。
	//
	// 学到的状态存进 SQLite 的 policy_state 表，三道保险：
	//   1. 启动时 LoadFrom 读回；
	//   2. 每 5 次 Feedback，或者距上次保存超过 2 分钟（先满足哪个条件就触发），顺便存一次；
	//   3. 另开一个后台协程每 2 分钟无条件存一次，兜底"长任务里一次 Feedback 都没发生"的情况；
	//   4. closeFn 正常退出时再存一次，确保最后的状态不丢。
	// kill -9 等强杀仍然会丢最近一小段时间的进度，但窗口从"整个进程生命周期"缩小到了"几分钟"。
	var linucb *bandit.LinUCB
	var stopBackgroundSave func()
	if !noLinUCB {
		linucb = bandit.NewLinUCB(nil)
		if err := linucb.LoadFrom(st); err != nil {
			fmt.Fprintln(os.Stderr, "警告：读取 LinUCB 学习状态失败，从头开始学：", err)
		}
		linucb.EnableAutoSave(st, 5, 2*time.Minute)
		stopBackgroundSave = linucb.StartBackgroundSave(st, 2*time.Minute)
		r.Policy = linucb
		r.Lambda, r.CostRef = 0.3, 0.01

		// 给 LinUCB 的特征向量配一个真正的任务分类器（规则→缓存→小模型兜底，见
		// plugins/llm/bandit/classifier.go），替换掉没有它时的关键词猜测。分类器自己调模型
		// 用 "default" 路由——不单独配一个分类专用的廉价模型别名，这个版本先共用，
		// 想换更便宜的模型做分类，之后给 Models/Routes 加一个 "classify" 别名即可，
		// 这里只要把下面的 Route 字段改掉，不用动 Classifier 的实现。
		r.Classifier = bandit.NewClassifier(classifierCaller(r), "default", 500)
		// 决策日志：只有配了 LinUCB（它实现 bandit.ProbPolicy）才有意义去记，Router.Do
		// 会自动检测 Policy 是否满足 ProbPolicy，这里只需要给 Decisions 赋值。
		// -no-linucb 时 Policy 是 nil，Router.Do 不会走到记决策日志的分支，st 配不配都没差。
		r.Decisions = st
	}

	// mcptools 的 Elicitor/Sampler 接到已有的审批基础设施和模型路由上（见
	// plugins/pack/mcptools/adapters.go）：服务器发来的 elicitation/create 转成一个
	// 文本问题交给 asker（和 ask_user 工具走的是同一套阻塞问答机制），sampling/createMessage
	// 走 r.Do（和 agent 自己的模型调用走同一个 Router，受同样的预算限制）。两者都是可选能力，
	// 大多数 MCP 服务器只提供工具，完全不会触发这两个路径。
	for i := range mcpServers {
		mcpServers[i].Elicitor = mcptools.AskElicitor{Asker: asker}
		mcpServers[i].Sampler = mcptools.RouterSampler{Call: r.Do, Route: "default"}
	}
	if len(mcpServers) > 0 {
		host.Register(&mcptools.Pack{Manager: mcp.NewManager(), Servers: mcpServers})
	}
	// process 级插件（docs/PLUGIN_ISOLATION.md 第5节）：每个 -plugin 对应一个独立
	// 子进程，Setup 时各自启动、拿到它声明的工具清单、给每个工具注册转发代理。
	// pluginProcs 存的是值而不是指针（flag.Value 的 Set 方法里 append 的是值），
	// host.Register 需要 api.Plugin（指针接收者实现），这里取地址传进去。
	for i := range pluginProcs {
		host.Register(&pluginProcs[i])
	}
	// selfheal 默认关闭（docs/SELFHEAL.md 第4节：这是第一次真正启用 Hook 总线、第一次
	// 真正读事件日志做决策的新能力，静态审查没法验证规则的实际误报率，默认关闭让现有
	// 用户的行为不受影响，需要的人显式用 -selfheal 打开）。Log 用 eventlog.StoreAdapter
	// 包一层 st（*sqlite.Store 隐式满足 eventlog.Backend，和上面 EventLog 字段用的是
	// 同一个 st），不能直接传 st 本身——selfheal 需要 api.SessionLog 这个更底层的接口
	// （按任意 sessionID 查询，不是某个 agent 自己绑死一个 SessionID 的 *eventlog.Logger）。
	if enableSelfheal {
		host.Register(&selfheal.Plugin{Log: eventlog.StoreAdapter{Backend: st}, Sess: sess})
	}
	if err := host.Boot(); err != nil {
		fatal(err)
	}

	classifier := &intent.Classifier{Rules: intent.DefaultRules(), FallbackCall: r.Do, FallbackRoute: "default"}
	pl := &planner.Planner{Call: r.Do, Route: "plan", Agents: host.Slots.Names(api.SlotAgentDef)}

	approver := approval.New(10 * time.Minute)

	// coder_reviewed：给 coder agent 配一个代码审查循环。Planner 生成 DAG 时可以直接把
	// 某个步骤的 agent 填成 "coder_reviewed"，-agent coder_reviewed 也能在 Tier1 单 Agent
	// 路径下用。
	reviewed := map[string]loop.ReviewConfig{
		"coder_reviewed": {
			Generator: "coder", Route: "review", MaxRounds: 3, PassScore: 80,
			Criteria: "你是代码审查员。检查生成的代码是否满足需求、有没有明显 bug、是否遵循了基本的代码规范。",
		},
	}

	artifactIO := newChildArtifactIO(st, workspaceID)

	app := &loop.App{WorkspaceID: workspaceID, WorkspacePath: workDir,
		Host: host, Router: r, Store: st, Gate: gate, Sess: sess,
		Classify: classifier, Plan: pl, MaxReplan: 2, Approver: approver, ReviewedAgents: reviewed,
		// Resume, child Jobs, and Reconcile share one canonical database-derived lock set.
		JobLock: jobLock,
		BuildChildTools: func(ctx context.Context, childJobID, agentName, parentWorkspaceRoot string) (map[string]*api.Tool, error) {
			childRoot, err := childWorkspaceAllocator.Allocate(ctx, childJobID, parentWorkspaceRoot)
			if err != nil {
				return nil, err
			}
			allScopedTools, err := buildJobScopedTools(exec, childRoot)
			if err != nil {
				return nil, err
			}
			raw, ok := host.Slots.Get(api.SlotAgentDef, agentName)
			if !ok {
				return nil, fmt.Errorf("unknown child Agent %q", agentName)
			}
			def, ok := raw.(api.AgentDef)
			if !ok {
				return nil, fmt.Errorf("registered child Agent %q has an invalid definition", agentName)
			}
			allowedTools := make(map[string]*api.Tool)
			for _, name := range def.Tools {
				if tool, exists := allScopedTools[name]; exists {
					allowedTools[name] = tool
				}
			}
			// Artifact capture is available only to Agents already authorized to
			// modify or execute within their isolated Child workspace.
			if slices.Contains(def.Tools, "write_file") || slices.Contains(def.Tools, "run_command") {
				allowedTools["capture_artifact"] = &api.Tool{
					Name:        "capture_artifact",
					Description: "Capture one regular file from this Child's isolated workspace as a bounded durable artifact for Parent review. Use a workspace-relative path.",
					Schema:      `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`,
					Idempotent:  false, DefaultAction: api.Allow, Declared: true,
					Fn: func(toolCtx context.Context, args json.RawMessage) (string, error) {
						var input struct {
							Path string `json:"path"`
						}
						if err := json.Unmarshal(args, &input); err != nil {
							return "", err
						}
						if strings.TrimSpace(input.Path) == "" {
							return "", fmt.Errorf("artifact path is required")
						}
						base := input.Path
						if slash := strings.LastIndex(base, "/"); slash >= 0 {
							base = base[slash+1:]
						}
						ref, err := st.CaptureArtifactFromWorkspace(toolCtx, childRoot, sqlite.ArtifactCapture{
							WorkspaceID: workspaceID, RefID: session.NewID(), JobID: childJobID,
							SourcePath: input.Path, FileName: base, MaxBytes: 8 << 20,
						})
						if err != nil {
							return "", err
						}
						encoded, err := json.Marshal(ref)
						if err != nil {
							return "", err
						}
						return string(encoded), nil
					},
				}
			}
			return allowedTools, nil
		},
		CollectChildArtifacts:         artifactIO.Collect,
		ReadChildArtifact:             artifactIO.Read,
		AcceptChildArtifact:           artifactIO.Accept,
		RecordChildReview:             artifactIO.Review,
		RecordChildVerificationReview: artifactIO.ReviewVerification,
		RunChildVerificationSet: func(ctx context.Context, taskID string, artifactRefs []string, criterion, command string, args []string) (string, error) {
			parentJobID := api.JobIDFrom(ctx)
			if strings.TrimSpace(parentJobID) == "" {
				return "", fmt.Errorf("trusted Parent Job identity is required for verification")
			}
			if len(artifactRefs) == 0 || len(artifactRefs) > 64 {
				return "", fmt.Errorf("verification requires between 1 and 64 artifact references")
			}
			target, err := st.ResolveDelegationVerificationTarget(ctx, parentJobID, taskID, artifactRefs[0], criterion)
			if err != nil {
				return "", err
			}
			workspaceID, _, err := st.JobWorkspace(parentJobID)
			if err != nil {
				return "", fmt.Errorf("load Parent workspace for verification: %w", err)
			}
			verificationArtifacts := make([]jobworkspace.VerificationArtifact, 0, len(artifactRefs))
			manifest := make([]sqlite.DelegationVerificationArtifact, 0, len(artifactRefs))
			seenRefs := make(map[string]struct{}, len(artifactRefs))
			for _, ref := range artifactRefs {
				if strings.TrimSpace(ref) == "" {
					return "", fmt.Errorf("verification artifact reference cannot be empty")
				}
				if _, exists := seenRefs[ref]; exists {
					return "", fmt.Errorf("verification artifact set contains duplicate reference %q", ref)
				}
				seenRefs[ref] = struct{}{}
				artifact, payload, err := st.ReadArtifact(ctx, workspaceID, ref, 8<<20)
				if err != nil {
					return "", fmt.Errorf("read Child artifact %q for verification: %w", ref, err)
				}
				if artifact.JobID != target.ChildJobID {
					return "", fmt.Errorf("all verification artifacts must belong to the same direct Child Job")
				}
				if ref == artifactRefs[0] && (artifact.SourcePath != target.ArtifactPath || artifact.SHA256 != target.ArtifactSHA256) {
					return "", fmt.Errorf("primary Child artifact identity changed before snapshot verification")
				}
				verificationArtifacts = append(verificationArtifacts, jobworkspace.VerificationArtifact{
					Path: artifact.SourcePath, Bytes: payload, SHA256: artifact.SHA256,
				})
				manifest = append(manifest, sqlite.DelegationVerificationArtifact{
					Ref: ref, SourcePath: artifact.SourcePath, SHA256: artifact.SHA256,
				})
			}
			artifactSetDigest, err := jobworkspace.VerificationArtifactSetDigest(verificationArtifacts)
			if err != nil {
				return "", fmt.Errorf("validate exact verification artifact set: %w", err)
			}

			attemptID := session.NewID()
			verificationRoot, snapshotDigest, cleanupVerificationWorkspace, err :=
				childWorkspaceAllocator.MaterializeArtifactsVerification(
					ctx, target.ChildJobID, target.ExecutionPath, attemptID, verificationArtifacts,
				)
			if err != nil {
				return "", fmt.Errorf("prepare immutable artifact-set verification workspace: %w", err)
			}
			verificationWorkspaceHandedOff := false
			defer func() {
				if !verificationWorkspaceHandedOff {
					cleanupVerificationWorkspace()
				}
			}()

			jobExec, err := executorForRoot(exec, verificationRoot)
			if err != nil {
				return "", fmt.Errorf("scope verification executor to immutable snapshot: %w", err)
			}
			isolationReporter, ok := jobExec.(interface{ Isolated() bool })
			if !ok {
				return "", fmt.Errorf("verification executor %T does not report its isolation level", jobExec)
			}
			started := time.Now().UTC()
			record := sqlite.DelegationVerification{
				ID: attemptID, ParentJobID: parentJobID, ToolCallID: target.ToolCallID,
				TaskID: taskID, ChildJobID: target.ChildJobID, ArtifactRef: artifactRefs[0],
				ArtifactSHA256: target.ArtifactSHA256, Artifacts: manifest,
				Criterion: criterion, Command: command, Args: args,
				Executor: fmt.Sprintf("%T", jobExec), Isolated: isolationReporter.Isolated(), StartedAt: started,
			}
			verificationWorkspaceHandedOff = true
			persisted, err := executeChildArtifactVerification(ctx, st, jobExec, record, cleanupVerificationWorkspace)
			if err != nil {
				return "", fmt.Errorf("execute snapshot verification: %w", err)
			}
			encoded, err := json.Marshal(struct {
				sqlite.DelegationVerification
				SnapshotSHA256   string `json:"snapshot_sha256"`
				OverlaySetSHA256 string `json:"overlay_set_sha256"`
			}{DelegationVerification: persisted, SnapshotSHA256: snapshotDigest, OverlaySetSHA256: artifactSetDigest})
			if err != nil {
				return "", fmt.Errorf("encode snapshot verification result: %w", err)
			}
			return string(encoded), nil
		},

		// EventLog 默认开启（docs/SESSION_LOG.md 第4节第6步的建议：会话日志承担 resume
		// 恢复步骤内部历史这个核心功能，不该默认关闭）。st 是 *sqlite.Store，隐式满足
		// eventlog.Backend（AppendEvent/LoadEvents 操作的就是 eventlog.Row）。
		EventLog: st}
	closeFn := func() {
		// buildApp returns the App to its caller, so Host must stay alive for the
		// App's entire lifetime. Callers defer this cleanup function after use.
		if err := host.Shutdown(); err != nil {
			fmt.Fprintf(os.Stderr, "plugin shutdown: %v\n", err)
		}
		if linucb != nil {
			if stopBackgroundSave != nil {
				stopBackgroundSave()
			}
			if err := linucb.SaveTo(st); err != nil {
				fmt.Fprintln(os.Stderr, "警告：保存 LinUCB 学习状态失败：", err)
			}
		}
		st.Close()
	}
	return app, approver, asker, closeFn
}

func configureControlServer(app *loop.App, approver *approval.Approver, asker *approval.Asker, addr string) error {
	if addr == "" {
		// 没有可访问的审批端点时不能让 Agent 阻塞等待一个永远不会到来的答复。
		// nil 会让权限网关把 Confirm 操作立即拒绝，和 CLI 的提示保持一致。
		app.Approver = nil
		return nil
	}
	// buildApp initially wires the approver; disable it until the listener is
	// known to be available so a failed bind cannot leave approvals waiting.
	app.Approver = nil
	srv := &ctl.Server{App: app, Approver: approver, Asker: asker, Addr: addr}
	listener, err := srv.Listen()
	if err != nil {
		return fmt.Errorf("控制端口启动失败: %w", err)
	}
	app.Approver = approver
	go func() {
		if err := srv.Serve(listener); err != nil {
			fmt.Fprintln(os.Stderr, "控制端口运行失败:", err)
		}
	}()
	fmt.Fprintf(os.Stderr, "控制端口已开启：http://%s/steer\n", listener.Addr())
	return nil
}

func resolveWorkspace(workDir string) (string, string, error) {
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			return "", "", fmt.Errorf("获取当前工作目录失败: %w", err)
		}
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return "", "", fmt.Errorf("解析工作区路径失败: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(absWorkDir); err == nil {
		absWorkDir = resolved
	}
	workDir = filepath.Clean(absWorkDir)
	workspaceHash := sha256.Sum256([]byte(workDir))
	return workDir, hex.EncodeToString(workspaceHash[:]), nil
}

func cmdMemory(args []string) {
	if len(args) == 0 {
		usage()
		os.Exit(1)
	}
	var err error
	switch args[0] {
	case "export":
		err = cmdMemoryExport(args[1:])
	case "import":
		err = cmdMemoryImport(args[1:])
	case "prune-events":
		err = cmdMemoryPruneEvents(args[1:])
	case "purge-workspace":
		err = cmdMemoryPurgeWorkspace(args[1:])
	case "corpus-prepare":
		err = cmdMemoryCorpusPrepare(args[1:])
	case "corpus-bootstrap":
		err = cmdMemoryCorpusBootstrap(args[1:])
	case "corpus-annotate":
		err = cmdMemoryCorpusAnnotate(args[1:])
	case "corpus-convert":
		err = cmdMemoryCorpusConvert(args[1:])
	case "corpus-report":
		err = cmdMemoryCorpusReport(args[1:])
	case "corpus-evaluate":
		err = cmdMemoryCorpusEvaluate(args[1:])
	default:
		usage()
		os.Exit(1)
	}
	if err != nil {
		fatal(err)
	}
}

// cmdMemoryPruneEvents previews workspace-scoped event retention by default.
// Permanent deletion requires the explicit -apply flag.
func cmdMemoryPruneEvents(args []string) error {
	fs := flag.NewFlagSet("memory prune-events", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "要清理的工作区，默认当前目录")
	beforeText := fs.String("before", "", "保留截止时间（RFC3339）；更早的 session events 将被清理")
	apply := fs.Bool("apply", false, "执行永久删除；默认只预览，不修改数据")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("memory prune-events 不接受额外参数: %v", fs.Args())
	}
	if strings.TrimSpace(*beforeText) == "" {
		return errors.New("必须指定 -before RFC3339")
	}
	before, err := time.Parse(time.RFC3339, *beforeText)
	if err != nil {
		return fmt.Errorf("解析 -before 失败（需要 RFC3339 时间及明确时区）: %w", err)
	}
	workspacePath, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		return err
	}
	store, err := sqlite.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("打开 Loom 数据库失败: %w", err)
	}
	defer store.Close()
	if !*apply {
		preview, err := store.PreviewSessionEventRetention(context.Background(), workspaceID, before)
		if err != nil {
			return fmt.Errorf("预览 session event 清理失败: %w", err)
		}
		fmt.Fprintf(os.Stderr, "DRY RUN：workspace=%s path=%s before=%s，匹配 %d 条可清理的 session events；未删除任何数据。\n",
			workspaceID, workspacePath, before.Format(time.RFC3339), preview.Events)
		fmt.Fprintln(os.Stderr, "仅清理非运行中且没有未完成 DAG step 的 job 历史；无法确认 workspace 归属的 orphan events 不会删除。确认范围后添加 -apply 才会永久删除 raw events 及其派生检索索引。")
		return nil
	}
	deleted, err := store.PruneSessionEventsBefore(context.Background(), workspaceID, before)
	if err != nil {
		return fmt.Errorf("清理 session events 失败: %w", err)
	}
	fmt.Fprintf(os.Stderr, "已清理 workspace=%s path=%s before=%s：删除 %d 条可清理的 session events。\n",
		workspaceID, workspacePath, before.Format(time.RFC3339), deleted)
	fmt.Fprintln(os.Stderr, "注意：jobs、steps、facts、usage 和用户自行创建的 exports/backups 未被删除。")
	return nil
}

// cmdMemoryPurgeWorkspace previews a database-scoped workspace purge by default.
// It does not remove Child execution directories or user-managed external copies.
func cmdMemoryPurgeWorkspace(args []string) error {
	fs := flag.NewFlagSet("memory purge-workspace", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "要清理的工作区，默认当前目录")
	apply := fs.Bool("apply", false, "执行永久删除；默认只预览，不修改数据")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("memory purge-workspace 不接受额外参数: %v", fs.Args())
	}
	workspacePath, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		return err
	}
	store, err := sqlite.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("打开 Loom 数据库失败: %w", err)
	}
	defer store.Close()

	if !*apply {
		preview, err := store.PreviewWorkspacePurge(context.Background(), workspaceID)
		if err != nil {
			return fmt.Errorf("预览 workspace 清理失败: %w", err)
		}
		fmt.Fprintf(os.Stderr, "DRY RUN：workspace=%s path=%s；不会删除任何数据。\n", workspaceID, workspacePath)
		fmt.Fprintln(os.Stderr, "执行 -apply 前必须停止所有使用该数据库的 Loom Worker/进程；purge 不会中止正在运行的 Agent/工具调用，也不会阻止其他进程在清理后重新写入。")
		fmt.Fprintf(os.Stderr, "可归属数据：jobs=%d steps=%d facts=%d usage=%d decisions=%d legacy_events=%d session_events=%d artifact_refs=%d artifact_blobs=%d delegation_plans=%d delegation_tasks=%d child_workspace_snapshots=%d immutable_reconciliations=%d\n",
			preview.Counts.Jobs, preview.Counts.Steps, preview.Counts.Facts, preview.Counts.Usage,
			preview.Counts.Decisions, preview.Counts.Events, preview.Counts.SessionEvents,
			preview.Counts.ArtifactRefs, preview.Counts.ArtifactBlobs,
			preview.Counts.DelegationPlans, preview.Counts.DelegationTasks,
			preview.Counts.WorkspaceSnapshots, preview.Counts.VerificationReconciliations)
		fmt.Fprintf(os.Stderr, "无法安全归属、不会删除：orphan_steps=%d orphan_facts=%d null_usage=%d orphan_usage=%d null_decisions=%d orphan_decisions=%d null_events=%d orphan_events=%d empty_prefix_session_events=%d orphan_session_events=%d\n",
			preview.Unattributable.OrphanSteps, preview.Unattributable.OrphanFacts,
			preview.Unattributable.NullUsage, preview.Unattributable.OrphanUsage,
			preview.Unattributable.NullDecisions, preview.Unattributable.OrphanDecisions,
			preview.Unattributable.NullEvents, preview.Unattributable.OrphanEvents,
			preview.Unattributable.EmptyPrefixSessionEvents, preview.Unattributable.OrphanSessionEvents)
		fmt.Fprintln(os.Stderr, "该操作仅清理 SQLite 中可归属的数据；Child job-workspaces 执行目录、当前工作区文件、用户自行复制的数据库、exports 和外部 backups 不会删除。不可变 reconciliation 记录会阻止清理。确认范围后添加 -apply 才会执行数据库清理。")
		return nil
	}

	fmt.Fprintln(os.Stderr, "警告：正在执行离线 Workspace 清理；请确保没有其他 Loom Worker/进程使用此数据库。")
	deleted, err := store.ApplyWorkspacePurge(context.Background(), workspaceID)
	if err != nil {
		return fmt.Errorf("执行 workspace 清理失败: %w", err)
	}
	fmt.Fprintf(os.Stderr, "已永久清理 workspace=%s path=%s：jobs=%d steps=%d facts=%d usage=%d decisions=%d legacy_events=%d session_events=%d artifact_refs=%d artifact_blobs=%d delegation_plans=%d delegation_tasks=%d child_workspace_snapshots=%d immutable_reconciliations=%d。\n",
		workspaceID, workspacePath, deleted.Jobs, deleted.Steps, deleted.Facts, deleted.Usage,
		deleted.Decisions, deleted.Events, deleted.SessionEvents, deleted.ArtifactRefs,
		deleted.ArtifactBlobs, deleted.DelegationPlans, deleted.DelegationTasks,
		deleted.WorkspaceSnapshots, deleted.VerificationReconciliations)
	fmt.Fprintln(os.Stderr, "注意：这是 SQLite 数据清理，不是完整磁盘擦除；Child job-workspaces 执行目录、当前工作区文件、无法归属的数据及用户自行复制的数据库、exports 和外部 backups 未被删除。")
	return nil
}

func cmdMemoryImport(args []string) error {
	fs := flag.NewFlagSet("memory import", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "导入目标工作区目录（必须显式指定且目录已存在）")
	inPath := fs.String("in", "", "Memory Export V2/V3 JSONL 归档文件")
	fs.Parse(args)
	if fs.NArg() != 0 {
		return fmt.Errorf("memory import 不接受额外参数: %v", fs.Args())
	}
	if strings.TrimSpace(*workDir) == "" {
		return errors.New("memory import 必须显式指定 -workdir")
	}
	if strings.TrimSpace(*inPath) == "" {
		return errors.New("memory import 必须指定 -in")
	}
	workspacePath, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		return err
	}
	info, err := os.Stat(workspacePath)
	if err != nil {
		return fmt.Errorf("检查目标工作区失败: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("导入目标工作区不是目录: %s", workspacePath)
	}
	in, err := os.Open(*inPath)
	if err != nil {
		return fmt.Errorf("打开记忆归档失败: %w", err)
	}
	defer in.Close()
	store, err := sqlite.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("打开 Loom 数据库失败: %w", err)
	}
	defer store.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	summary, err := store.ImportWorkspace(ctx, in, workspaceID, workspacePath)
	if err != nil {
		return fmt.Errorf("导入工作区记忆失败: %w", err)
	}
	fmt.Fprintf(os.Stderr, "已导入历史记忆到 workspace %s：jobs=%d steps=%d events=%d\n",
		workspaceID, summary.Jobs, summary.Steps, summary.Events)
	return nil
}

func cmdMemoryExport(args []string) error {
	fs := flag.NewFlagSet("memory export", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "要导出的工作区，默认当前目录")
	outPath := fs.String("out", "loom-memory.jsonl", "JSONL 导出文件路径；文件已存在时拒绝覆盖")
	fs.Parse(args)
	if fs.NArg() != 0 {
		return fmt.Errorf("memory export 不接受额外参数: %v", fs.Args())
	}

	workspacePath, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		return err
	}
	store, err := sqlite.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("打开 Loom 数据库失败: %w", err)
	}
	defer store.Close()

	var summary sqlite.ExportSummary
	if err := writeFileAtomicallyNoReplace(*outPath, func(out *os.File) error {
		var exportErr error
		summary, exportErr = store.ExportWorkspace(context.Background(), workspaceID, workspacePath, out)
		return exportErr
	}); err != nil {
		return fmt.Errorf("导出工作区记忆失败（不会覆盖已有文件）: %w", err)
	}
	fmt.Fprintf(os.Stderr, "已导出 workspace %s：jobs=%d steps=%d events=%d -> %s\n",
		workspaceID, summary.Jobs, summary.Steps, summary.Events, *outPath)
	return nil
}

func cmdWorker(args []string) {
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "此 Worker 服务的 workspace 根目录")
	concurrency := fs.Int("concurrency", 1, "最大并发 Job 数；v1 默认 1")
	poll := fs.Duration("poll", 250*time.Millisecond, "队列轮询间隔")
	jobTimeout := fs.Duration("job-timeout", 30*time.Minute, "单个 Job 的协作式取消期限；0 表示不限时")
	submitAddr := fs.String("submit", "127.0.0.1:8788", "本机任务提交 API 地址；空字符串关闭")
	ctlAddr := fs.String("ctl", "", "可选：开启本机控制 API，用于运行期 Steer 和人工审批")
	noLinUCB := fs.Bool("no-linucb", false, "关闭 LinUCB 模型路由学习")
	sandboxMode := fs.String("sandbox", "local", "工具执行隔离模式")
	sandboxImage := fs.String("image", "", "Docker/Podman 沙箱镜像")
	fs.Parse(args)
	if fs.NArg() != 0 {
		fatal(fmt.Errorf("worker 不接受额外参数: %v", fs.Args()))
	}
	if *concurrency != 1 {
		fatal(fmt.Errorf("当前 Worker 服务共享一个 App/Router，v1 只允许 -concurrency 1；多 Job 并发将在每 Job 独立 Runtime 后开放"))
	}
	if *jobTimeout < 0 {
		fatal(fmt.Errorf("-job-timeout 不能小于 0"))
	}
	root, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		fatal(err)
	}
	queueStore, err := sqlite.Open(*dbPath)
	if err != nil {
		fatal(fmt.Errorf("打开任务队列失败: %w", err))
	}
	sandbox := sandboxOpts{Mode: *sandboxMode, Image: *sandboxImage, Network: "none"}
	app, approver, asker, closeApp := buildApp(*dbPath, root, 0, nil, nil, *noLinUCB, sandbox, false)
	var submitListener interface{ Close() error }
	var stop context.CancelFunc
	cleanup := func() {
		if submitListener != nil {
			_ = submitListener.Close()
		}
		if stop != nil {
			stop()
		}
		_ = queueStore.Close()
		closeApp()
	}
	defer cleanup()
	if strings.TrimSpace(*ctlAddr) != "" {
		if err := configureControlServer(app, approver, asker, *ctlAddr); err != nil {
			cleanup()
			fatal(fmt.Errorf("启动本机控制 API 失败: %w", err))
		}
	}
	settingsPath, err := modelconfig.DefaultPath()
	if err != nil {
		cleanup()
		fatal(fmt.Errorf("解析本地模型配置路径失败: %w", err))
	}
	modelSettings, envOverride, err := modelconfig.StartupConfig(settingsPath)
	if err != nil {
		cleanup()
		fatal(fmt.Errorf("读取本地模型配置失败: %w", err))
	}
	settingsManager := modelconfig.NewManager(settingsPath, app.Router, modelSettings, envOverride)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	stop = cancel
	if strings.TrimSpace(*submitAddr) != "" {
		submission := &ctl.SubmissionServer{
			App: app, Queue: queueStore, History: queueStore, TokenBudget: queueStore, WorkspaceID: workspaceID, WorkspacePath: root, Addr: *submitAddr, Settings: settingsManager,
		}
		listener, err := submission.Listen()
		if err != nil {
			cleanup()
			fatal(fmt.Errorf("启动本机任务提交 API 失败: %w", err))
		}
		submitListener = listener
		go func() {
			if err := submission.Serve(listener); err != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "submission API:", err)
				stop()
			}
			_ = listener.Close()
		}()
		fmt.Fprintf(os.Stderr, "Loom workspace UI: http://%s/\nTasks API: http://%s/jobs (POST)\n", listener.Addr(), listener.Addr())
	}
	w := &worker.Worker{
		Store: queueStore, JobLock: app.JobLock, WorkspaceID: workspaceID, WorkspacePath: root, Concurrency: *concurrency, BatchSize: *concurrency, PollInterval: *poll, JobTimeout: *jobTimeout,
		ResumeJob: func(jobCtx context.Context, job sqlite.QueuedJob, lease *coord.JobLease) error {
			_, err := app.ResumeWithLease(jobCtx, job.ID, lease)
			return err
		},
		RunJob: func(jobCtx context.Context, job sqlite.QueuedJob, lease *coord.JobLease) error {
			if job.WorkspaceID != workspaceID {
				return fmt.Errorf("queued Job workspace does not match this worker")
			}
			if job.WorkspacePath == "" {
				return fmt.Errorf("queued Job has no workspace path")
			}
			jobRoot, err := filepath.Abs(job.WorkspacePath)
			if err != nil || filepath.Clean(jobRoot) != filepath.Clean(root) {
				return fmt.Errorf("queued Job workspace path does not match this worker")
			}
			agent := job.AgentName
			if strings.TrimSpace(agent) == "" {
				agent = "general"
			}
			_, err = app.RunReservedTaskWithLease(jobCtx, job.ID, agent, job.Task, lease)
			return err
		},
		OnError: func(err error) { fmt.Fprintln(os.Stderr, "worker:", err) },
	}
	fmt.Fprintf(os.Stderr, "Loom Worker started: workspace=%s concurrency=%d poll=%s\n", workspaceID, *concurrency, *poll)
	if err := w.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		cleanup()
		fatal(err)
	}
}

func cmdRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	task := fs.String("task", "", "要执行的任务描述")
	agentName := fs.String("agent", "general", "Tier1 单 Agent 路径使用的 agent 名字")
	budgetUSD := fs.Float64("budget", 0, "本次任务预算上限（美元），0 表示不限额")
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "code 包读写文件、跑命令的根目录，默认当前目录")
	ctlAddr := fs.String("ctl", "", "可选：开启一个控制端口（如 :8787）用于运行期 Steer，骨架演示用")
	noLinUCB := fs.Bool("no-linucb", false, "关闭 LinUCB 模型路由学习，退回固定降级链")
	sandboxMode := fs.String("sandbox", "local", "run_command 的执行隔离：local（默认，不隔离）/ docker / podman / bwrap（Linux）/ seatbelt（macOS）")
	sandboxImage := fs.String("image", "", "-sandbox docker/podman 时必须指定的镜像，例如 golang:1.23；bwrap/seatbelt 不使用")
	sandboxMem := fs.String("mem", "", "-sandbox docker/podman/bwrap 时的内存上限，例如 1g；为空不限制（对 seatbelt 无效，macOS 没有 cgroup）")
	sandboxCPUs := fs.String("cpus", "", "-sandbox docker/podman/bwrap 时的 CPU 上限，例如 2；为空不限制（对 seatbelt 无效）")
	sandboxPids := fs.Int("pids", 0, "-sandbox docker/podman/bwrap 时的进程数上限；<=0 不限制（对 seatbelt 无效）")
	sandboxNet := fs.String("net", "none", "-sandbox docker/podman/bwrap/seatbelt 时是否联网，none 表示断网（默认）；bwrap/seatbelt 下任何非 none/空值都视为联网")
	enableSelfheal := fs.Bool("selfheal", false, "开启异常检测规则引擎（docs/SELFHEAL.md）：连续工具失败/token或耗时突增时，"+
		"往当前任务 Steer 一条提醒。默认关闭——这是第一次真正启用 Hook 总线的新能力，默认关闭不影响现有行为")
	var mcpServers mcpFlags
	fs.Var(&mcpServers, "mcp", `连接一个 MCP 服务器，格式 name=command arg1 arg2，可重复传多次`)
	var pluginProcs pluginProcFlags
	fs.Var(&pluginProcs, "plugin", `连接一个 process 级插件子进程，格式 name=command arg1 arg2，可重复传多次（docs/PLUGIN_ISOLATION.md）`)
	fs.Parse(args)

	if *task == "" {
		usage()
		os.Exit(1)
	}
	sandbox := sandboxOpts{Mode: *sandboxMode, Image: *sandboxImage, Memory: *sandboxMem,
		CPUs: *sandboxCPUs, Pids: *sandboxPids, Network: *sandboxNet}
	app, approver, asker, closeFn := buildApp(*dbPath, *workDir, *budgetUSD, mcpServers, pluginProcs, *noLinUCB, sandbox, *enableSelfheal)
	defer closeFn()

	if err := configureControlServer(app, approver, asker, *ctlAddr); err != nil {
		closeFn()
		fatal(err)
	}
	if *ctlAddr == "" {
		fmt.Fprintln(os.Stderr, "提示：没有开 -ctl，write_file/run_command 这类需要确认的操作会直接被拒绝"+
			"（没有审批 UI 可以问）。想要能确认，加上 -ctl :8787 并在另一个终端用 loom approve 处理。")
	}

	out, err := app.RunTask(context.Background(), *agentName, *task)
	if err != nil {
		closeFn()
		fatal(err)
	}
	fmt.Println(out)
}

func cmdResume(args []string) {
	fs := flag.NewFlagSet("resume", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "code 包读写文件、跑命令的根目录，默认当前目录")
	ctlAddr := fs.String("ctl", "", "可选：开启控制端口，允许续跑任务进行人工审批")
	sandboxMode := fs.String("sandbox", "local", "run_command 的执行隔离：local（默认，不隔离）/ docker / podman / bwrap / seatbelt")
	sandboxImage := fs.String("image", "", "-sandbox docker/podman 时必须指定的镜像")
	sandboxMem := fs.String("mem", "", "-sandbox docker/podman/bwrap 时的内存上限")
	sandboxCPUs := fs.String("cpus", "", "-sandbox docker/podman/bwrap 时的 CPU 上限")
	sandboxPids := fs.Int("pids", 0, "-sandbox docker/podman/bwrap 时的进程数上限")
	sandboxNet := fs.String("net", "none", "-sandbox 容器/沙箱是否联网，none 表示断网")
	enableSelfheal := fs.Bool("selfheal", false, "开启异常检测规则引擎（docs/SELFHEAL.md），和 run 的同名参数含义一致，"+
		"resume 的任务如果是在 -selfheal 下跑起来的，续跑时应该传同一个值")
	var pluginProcs pluginProcFlags
	fs.Var(&pluginProcs, "plugin", `连接一个 process 级插件子进程，格式同 run 命令，续跑依赖该插件工具的步骤时需要传同一组`)
	fs.Parse(args)
	rest := fs.Args()
	if len(rest) < 1 {
		usage()
		os.Exit(1)
	}
	jobID := rest[0]
	sandbox := sandboxOpts{Mode: *sandboxMode, Image: *sandboxImage, Memory: *sandboxMem,
		CPUs: *sandboxCPUs, Pids: *sandboxPids, Network: *sandboxNet}
	app, approver, asker, closeFn := buildApp(*dbPath, *workDir, 0, nil, pluginProcs, false, sandbox, *enableSelfheal)
	defer closeFn()
	if err := configureControlServer(app, approver, asker, *ctlAddr); err != nil {
		closeFn()
		fatal(err)
	}
	if *ctlAddr == "" {
		fmt.Fprintln(os.Stderr, "提示：没有开 -ctl，续跑时遇到需要确认的工具会被拒绝。想要能确认，加上 -ctl :8787 并在另一个终端用 loom approve 处理。")
	}

	out, err := app.Resume(context.Background(), jobID)
	if err != nil {
		closeFn()
		fatal(err)
	}
	fmt.Println(out)
}

func cmdReconcile(args []string) {
	fs := flag.NewFlagSet("reconcile", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	workDir := fs.String("workdir", "", "当前 workspace 根目录")
	confirmNoSideEffect := fs.Bool("confirm-no-side-effect", false, "确认你已独立核实外部副作用没有发生")
	fs.Parse(args)
	rest := fs.Args()
	if len(rest) == 3 && rest[2] == "list" {
		// list path
	} else if len(rest) < 5 {
		usage()
		os.Exit(1)
	}
	jobID, stepID := rest[0], rest[1]

	root, workspaceID, err := resolveWorkspace(*workDir)
	if err != nil {
		fatal(err)
	}
	st, err := sqlite.Open(*dbPath)
	if err != nil {
		fatal(err)
	}
	defer st.Close()
	jobLock, err := coord.NewFileLock(*dbPath)
	if err != nil {
		fatal(fmt.Errorf("初始化跨进程任务锁失败: %w", err))
	}
	app := &loop.App{
		WorkspaceID: workspaceID, WorkspacePath: root,
		Store: st, EventLog: st, JobLock: jobLock,
	}

	if len(rest) == 3 && rest[2] == "list" {
		attempts, err := app.ListUnknownToolAttempts(context.Background(), jobID, stepID)
		if err != nil {
			fatal(err)
		}
		if len(attempts) == 0 {
			fmt.Println("当前步骤没有待核对的工具调用")
			return
		}
		for _, attempt := range attempts {
			startedAt := "unknown"
			if !attempt.StartedAt.IsZero() {
				startedAt = attempt.StartedAt.Format(time.RFC3339)
			}
			fmt.Printf("id=%s tool=%s started_at=%s idempotent=%t irreversible=%t\n  args: %s\n",
				attempt.ID, attempt.Name, startedAt, attempt.Idempotent, attempt.Irreversible, attempt.Args)
		}
		return
	}

	callID, resolution := rest[2], rest[3]
	detail := strings.Join(rest[4:], " ")
	if resolution == "not-executed" && !*confirmNoSideEffect {
		fatal(fmt.Errorf("not-executed 需要显式传入 -confirm-no-side-effect；只有独立核实副作用确实没有发生时才能这样选择"))
	}
	if resolution != "completed" && resolution != "not-executed" {
		fatal(fmt.Errorf("resolution 必须是 completed 或 not-executed"))
	}
	if *confirmNoSideEffect && resolution != "not-executed" {
		fatal(fmt.Errorf("-confirm-no-side-effect 只能与 not-executed 一起使用"))
	}
	if resolution == "not-executed" {
		fmt.Fprintln(os.Stderr, "警告：仅当你已独立核实外部副作用确实没有发生时才能继续；请确保没有其他进程正在续跑此任务。")
	}
	if err := app.ResolveToolAttempt(context.Background(), jobID, stepID, callID,
		strings.ReplaceAll(resolution, "-", "_"), detail); err != nil {
		fatal(err)
	}
	if stepID == "main" {
		fmt.Printf("已记录工具调用 %s 的核对结果。运行 loom resume %s 继续任务。\n", callID, jobID)
	} else {
		fmt.Printf("已记录工具调用 %s 的核对结果，步骤 %s 已重新开放。运行 loom resume %s 继续任务。\n", callID, stepID, jobID)
	}
}

func cmdSteer(args []string) {
	fs := flag.NewFlagSet("steer", flag.ExitOnError)
	ctlAddr := fs.String("ctl", ":8787", "目标进程开启的控制端口")
	interrupt := fs.Bool("interrupt", false, "是否中断当前任务（而不是转向）")
	step := fs.String("step", "", "目标是动态规划任务时必须指定（只重置这个步骤及其下游，Steer 影响范围重跑）；"+
		"目标是单 Agent 任务时不能指定，服务端会自动判断目标任务是哪一种，指定错了会收到明确报错")
	fs.Parse(args)
	rest := fs.Args()
	if len(rest) < 1 {
		usage()
		os.Exit(1)
	}
	jobID := rest[0]
	text := ""
	if len(rest) > 1 {
		text = rest[1]
	}
	body, _ := json.Marshal(map[string]any{"job": jobID, "text": text, "interrupt": *interrupt, "step": *step})
	resp, err := http.Post("http://localhost"+*ctlAddr+"/steer", "application/json", bytes.NewReader(body))
	if err != nil {
		fatal(err)
	}
	defer resp.Body.Close()
	fmt.Println("已发送，状态:", resp.Status)
}

func cmdApprove(args []string) {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	ctlAddr := fs.String("ctl", ":8787", "目标进程开启的控制端口")
	fs.Parse(args)
	rest := fs.Args()

	if len(rest) == 0 || rest[0] == "list" {
		resp, err := http.Get("http://localhost" + *ctlAddr + "/pending")
		if err != nil {
			fatal(err)
		}
		defer resp.Body.Close()
		var pending []map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&pending); err != nil {
			fatal(err)
		}
		if len(pending) == 0 {
			fmt.Println("当前没有等待审批的请求")
			return
		}
		for _, p := range pending {
			fmt.Printf("id=%v job=%v agent=%v tool=%v\n  原因: %v\n  参数: %v\n",
				p["id"], p["job"], p["agent"], p["tool"], p["reason"], p["args"])
		}
		return
	}

	id := rest[0]
	approve := true
	if len(rest) > 1 && (rest[1] == "no" || rest[1] == "n" || rest[1] == "reject") {
		approve = false
	}
	body, _ := json.Marshal(map[string]any{"id": id, "approve": approve, "note": "via loom approve"})
	resp, err := http.Post("http://localhost"+*ctlAddr+"/approve", "application/json", bytes.NewReader(body))
	if err != nil {
		fatal(err)
	}
	defer resp.Body.Close()
	fmt.Println("已发送，状态:", resp.Status)
}

func cmdAsk(args []string) {
	fs := flag.NewFlagSet("ask", flag.ExitOnError)
	ctlAddr := fs.String("ctl", ":8787", "目标进程开启的控制端口")
	fs.Parse(args)
	rest := fs.Args()

	if len(rest) == 0 || rest[0] == "list" {
		resp, err := http.Get("http://localhost" + *ctlAddr + "/pending-questions")
		if err != nil {
			fatal(err)
		}
		defer resp.Body.Close()
		var pending []map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&pending); err != nil {
			fatal(err)
		}
		if len(pending) == 0 {
			fmt.Println("当前没有等待回答的问题")
			return
		}
		for _, q := range pending {
			fmt.Printf("id=%v job=%v agent=%v\n  问题: %v\n  候选: %v\n",
				q["id"], q["job"], q["agent"], q["text"], q["options"])
		}
		return
	}

	if len(rest) < 2 {
		usage()
		os.Exit(1)
	}
	id, answer := rest[0], rest[1]
	body, _ := json.Marshal(map[string]any{"id": id, "text": answer})
	resp, err := http.Post("http://localhost"+*ctlAddr+"/answer", "application/json", bytes.NewReader(body))
	if err != nil {
		fatal(err)
	}
	defer resp.Body.Close()
	fmt.Println("已发送，状态:", resp.Status)
}

// buildPriceOnlyRouter 建一个只用来查价格的 Router：和 buildApp 读同一组 LOOM_* 环境变量，
// 但 Provider 是个永远不会被调用的占位函数，不需要真的有 API key——cmdOPE 只关心
// router.Router.Price()，不会真的调模型。LOOM_API_KEY 没配、或者模型/路由配置本身就
// 不完整时返回 nil，调用方（strongCheapByPrice）要能接受"没有价格表可查"的情况。
func buildPriceOnlyRouter() *router.Router {
	settingsPath, err := modelconfig.DefaultPath()
	if err != nil {
		return nil
	}
	settings, _, err := modelconfig.StartupConfig(settingsPath)
	if err != nil {
		return nil
	}
	model := settings.Model
	planModel := envOr("LOOM_PLAN_MODEL", model)
	reviewModel := envOr("LOOM_REVIEW_MODEL", model)
	r := router.New()
	noop := func(ctx context.Context, key, model string, req api.Request) (*api.Response, error) {
		return nil, fmt.Errorf("价格查询用的占位 Router 不能真的调用模型")
	}
	if err := r.Apply(router.Config{
		Providers: map[string]router.ChatFunc{"default": noop},
		Models: map[string]router.ModelSpec{
			"default": {Provider: "default", Name: model},
			"plan":    {Provider: "default", Name: planModel},
			"review":  {Provider: "default", Name: reviewModel},
		},
		Prices: modelPrices(settings, model, planModel, reviewModel),
		Routes: map[string][]string{"default": {"default"}, "plan": {"plan"}, "review": {"review"}},
	}); err != nil {
		return nil
	}
	return r
}

func modelPrices(settings modelconfig.Config, model, planModel, reviewModel string) map[string]router.Price {
	input, output, known := settings.UnitPrices()
	if !known {
		return map[string]router.Price{}
	}
	price := router.Price{In: input, Out: output}
	prices := map[string]router.Price{}
	if model == settings.Model {
		prices["default"] = price
	}
	if planModel == settings.Model {
		prices["plan"] = price
	}
	if reviewModel == settings.Model {
		prices["review"] = price
	}
	return prices
}

// strongCheapByPrice 按输出单价在候选里挑最贵和最便宜的模型（原样迁移 agentflow
// internal/app/ope.go 的 strongCheap 逻辑）。r 为 nil 或候选不在价格表里（Price 返回零值）
// 时退回 cands[0]，重复用同一个模型——调用方会在 s==c 时跳过 RuleHard 策略，不会因为
// "查不到价格"就产出一个没意义的对比。
func strongCheapByPrice(r *router.Router, cands []string) (strong, cheap string) {
	if len(cands) == 0 {
		return "", ""
	}
	strong, cheap = cands[0], cands[0]
	if r == nil {
		return
	}
	for _, m := range cands {
		if r.Price(m).Out > r.Price(strong).Out {
			strong = m
		}
		if r.Price(m).Out < r.Price(cheap).Out {
			cheap = m
		}
	}
	return
}

// cmdOPE：loom ope [-route code] [-days 30] [-lambda 0.3,0.5] [-strong gpt-4o] [-cheap gpt-4o-mini]
// 离线评估：用已经积累的决策日志（见 router.Router.Decisions），回答"如果当时用另一个
// 策略选模型，奖励大概会是多少"，不需要真的切换线上策略跑一遍。原样迁移 agentflow
// internal/app/ope.go 的流程：按路由分组 → 按时间切成训练/测试集 → 用训练集拟合奖励模型
// 和回放一个 LinUCB → 在测试集上对几个候选策略算 IPS/SNIPS/DR。
func cmdOPE(args []string) {
	fs := flag.NewFlagSet("ope", flag.ExitOnError)
	route := fs.String("route", "", "只评估这条路由（为空表示每条路由分别评估）")
	days := fs.Int("days", 30, "使用最近多少天的决策日志")
	lambdaStr := fs.String("lambda", "", "逗号分隔的 λ 列表，默认用当前配置的 Lambda")
	strongModel := fs.String("strong", "", "规则策略里的强模型别名，为空自动按单价挑最贵的")
	cheapModel := fs.String("cheap", "", "规则策略里的便宜模型别名，为空自动按单价挑最便宜的")
	clip := fs.Float64("clip", 20, "IPS 重要性权重截断")
	bootstrap := fs.Int("bootstrap", 300, "DR 置信区间的 bootstrap 重采样次数")
	split := fs.Float64("train", 0.7, "按时间切分的训练集比例")
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	fs.Parse(args)

	st, err := sqlite.Open(*dbPath)
	if err != nil {
		fatal(err)
	}
	defer st.Close()

	// 只为了查价格表而建一个 Router：不需要真的能调用模型（Provider 是个永远不会被调用的
	// 占位函数，没有配 Key），只要 Models/Prices/Routes 和 buildApp 用的是同一份配置，
	// Price() 查出来的价格就和真实运行时一致。读不到完整配置（比如环境变量没设）时
	// priceRouter 为 nil，自动选强/便宜模型会退回候选链第一个，不会报错中断整个命令。
	priceRouter := buildPriceOnlyRouter()

	lambdas := []float64{0.3}
	if *lambdaStr != "" {
		lambdas = nil
		for _, s := range strings.Split(*lambdaStr, ",") {
			var v float64
			if _, err := fmt.Sscanf(strings.TrimSpace(s), "%g", &v); err == nil {
				lambdas = append(lambdas, v)
			}
		}
	}
	if len(lambdas) == 0 {
		fatal(fmt.Errorf("-lambda 解析后是空的"))
	}

	routeCounts := st.DecisionRoutes()
	routes := []string{*route}
	if *route == "" {
		routes = nil
		for r, n := range routeCounts {
			if n >= 20 {
				routes = append(routes, r)
			}
		}
		sort.Strings(routes)
	}
	if len(routes) == 0 {
		fmt.Println("没有足够的决策日志（每条路由至少 20 条）。先跑一些开着 LinUCB 的任务，")
		fmt.Println("并且要是会触发 Router.Feedback 的路径（比如 coder_reviewed）才会真正积累日志。")
		return
	}

	since := time.Now().AddDate(0, 0, -*days)
	for _, rt := range routes {
		raw, err := st.ReadDecisions(rt, since)
		if err != nil {
			fmt.Println("读取失败：", err)
			return
		}
		logs, dropped := bandit.ValidateLogs(raw)
		if len(logs) < 20 {
			fmt.Printf("== route=%s：有效记录 %d 条（丢弃 %d），太少，跳过 ==\n\n", rt, len(logs), dropped)
			continue
		}
		cut := int(float64(len(logs)) * *split)
		cands := logs[len(logs)-1].Cands
		// -strong/-cheap 没指定时按单价自动挑最贵/最便宜的模型（和 agentflow 一致，用
		// router.Router.Price 查价格表，见上面 buildPriceOnlyRouter 的说明）；查不到价格表
		// （环境变量没配全）时退回候选链第一个，不会报错中断整个命令——s==c 时 RuleHard
		// 策略直接跳过（下面 if s != c 那行），不会拿一个没意义的"强模型=便宜模型"规则
		// 污染评估结果。
		s, c := *strongModel, *cheapModel
		if s == "" || c == "" {
			autoS, autoC := strongCheapByPrice(priceRouter, cands)
			if s == "" {
				s = autoS
			}
			if c == "" {
				c = autoC
			}
		}
		for _, lambda := range lambdas {
			tr := bandit.WithLambda(logs[:cut], lambda, 0.01)
			te := bandit.WithLambda(logs[cut:], lambda, 0.01)
			ev := &bandit.Evaluator{Clip: *clip, Bootstrap: *bootstrap, RM: bandit.FitRewardModel(tr)}
			lin := bandit.ReplayTrain(tr, 0.99)

			policies := []bandit.TargetPolicy{bandit.Static{}}
			for _, m := range cands {
				policies = append(policies, bandit.Always{Model: m})
			}
			if s != c {
				policies = append(policies, bandit.RuleHard{Strong: s, Cheap: c})
			}
			policies = append(policies,
				bandit.LinGreedy{Label: "linucb α=0", L: lin, Alpha: 0},
				bandit.LinGreedy{Label: "linucb α=0.6", L: lin, Alpha: 0.6})

			var ests []bandit.Estimate
			for _, p := range policies {
				ests = append(ests, ev.Evaluate(p, te))
			}
			var on float64
			for _, d := range te {
				on += d.Reward
			}
			fmt.Printf("== route=%s λ=%.2f  train=%d test=%d dropped=%d  线上实际平均奖励=%.3f ==\n",
				rt, lambda, len(tr), len(te), dropped, on/float64(len(te)))
			fmt.Print(bandit.Report(ests))
			fmt.Println("提示：优先看 DR；两个策略的置信区间重叠时还不能断定谁更好；ESS < 30 的结果不可靠。")
			fmt.Println()
		}
	}
}

// mcpFlags 支持 -mcp 重复传多次。两种格式：
//
//	name=command arg1 arg2          stdio 传输，命令和参数按空格分词
//	name=http://host/path            http 传输（Streamable HTTP），值以 http:// 或 https:// 开头就按这个解析
//
// http 传输暂时不能带自定义头（没有命令行语法留给它），需要鉴权头的服务器请用 LOOM_MCP_HTTP_HEADERS_<NAME>
// 环境变量，格式 "Key1: Value1||Key2: Value2"（双竖线分隔多个头）。
type mcpFlags []mcp.ServerConfig

func (m *mcpFlags) String() string { return fmt.Sprint(len(*m)) + " 个 MCP 服务器" }

// pluginProcFlags 和 mcpFlags 是同一种解析形状（-plugin 'name=command arg1 arg2'，
// 可重复传多次），对应 plugins/pluginproc.Pack 的装配——每一项变成一个独立子进程，
// Setup 时各自启动。
type pluginProcFlags []pluginproc.Pack

func (p *pluginProcFlags) String() string { return fmt.Sprint(len(*p)) + " 个 process 级插件" }

func (p *pluginProcFlags) Set(v string) error {
	eq := strings.Index(v, "=")
	if eq < 0 {
		return fmt.Errorf("格式应为 name=command arg1 arg2，收到: %q", v)
	}
	name, rest := v[:eq], strings.TrimSpace(v[eq+1:])
	if rest == "" {
		return fmt.Errorf("-plugin %s 没有指定命令", name)
	}
	fields := strings.Fields(rest)
	*p = append(*p, pluginproc.Pack{Name: name, Command: fields[0], Args: fields[1:]})
	return nil
}

func (m *mcpFlags) Set(v string) error {
	eq := strings.Index(v, "=")
	if eq < 0 {
		return fmt.Errorf("格式应为 name=command arg1 arg2 或 name=http://..., 收到: %q", v)
	}
	name, rest := v[:eq], strings.TrimSpace(v[eq+1:])
	if rest == "" {
		return fmt.Errorf("-mcp %s 没有指定命令或 URL", name)
	}
	if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
		*m = append(*m, mcp.ServerConfig{Name: name, URL: rest, Headers: httpHeadersFromEnv(name)})
		return nil
	}
	fields := strings.Fields(rest)
	*m = append(*m, mcp.ServerConfig{Name: name, Command: fields[0], Args: fields[1:]})
	return nil
}

// httpHeadersFromEnv 读 LOOM_MCP_HTTP_HEADERS_<NAME>（NAME 大写，非字母数字替换成下划线），
// 格式 "Key1: Value1||Key2: Value2"，没设置就返回 nil（无自定义头）。
func httpHeadersFromEnv(name string) map[string]string {
	key := "LOOM_MCP_HTTP_HEADERS_" + envSafeName(name)
	raw := os.Getenv(key)
	if raw == "" {
		return nil
	}
	headers := map[string]string{}
	for _, part := range strings.Split(raw, "||") {
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 {
			continue
		}
		headers[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

func envSafeName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// classifierCaller 把 router.Router.Do（api.Request/*api.Response）适配成
// bandit.ClassifierCaller（[]bandit.Msg/string），这样 bandit 包不需要认识 api.Message，
// 保持它只依赖自己定义的最小类型（见 classifier.go 的包注释）。
func classifierCaller(r *router.Router) bandit.ClassifierCaller {
	return func(ctx context.Context, route string, msgs []bandit.Msg) (string, error) {
		apiMsgs := make([]api.Message, len(msgs))
		for i, m := range msgs {
			apiMsgs[i] = api.Message{Role: m.Role, Content: m.Content}
		}
		// 断开"分类调用也要先被分类"的递归，见 router.WithNoClassify 的说明。
		ctx = router.WithNoClassify(ctx)
		resp, err := r.Do(ctx, api.Request{Route: route, Messages: apiMsgs})
		if err != nil {
			return "", err
		}
		return resp.Content, nil
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}
