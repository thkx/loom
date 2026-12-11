// Package ctl 提供一个极简的进程内 HTTP 控制端口，用来在任务运行期间接收
// Steer/Interrupt 指令、人工审批、以及 ask_user 的回答（文档第 4 节、第 11 节"自愈与回滚"里
// "纠正动作要走和普通动作一样的审批路径"）。不是完整的 Web 前端（那是文档第 7 节 frontend Slot
// 的工作），只是让骨架版本的这些交互真正可以从另一个进程触发，而不只是单元测试里调用。
package ctl

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// Server.Identity 为 nil 时，身份校验完全跳过（docs/TEAM_PROFILE.md 第3.2节落地清单：
// personal profile 下，这个 HTTP 控制端口本身就是信任边界，能连上它就等同于有权限，
// 这是现有行为，不是新增的后门）。非 nil 时每个处理器开头都会走 authenticate——
// 这正是第3.2节指出的那处原设计没覆盖到的真实缺口："只在 Go 类型层面加
// IdentityProvider 不会真正生效，HTTP 端口本身必须同时加认证钩子"，否则 rbac 逻辑
// 从网络层面就能被绕过。认证方式选 HTTP Basic（标准做法，不需要话术上的创新）：
// credential 字段整体传给 IdentityProvider.Authenticate，具体怎么解析
// user:password（还是别的凑成一个 credential 字符串的方式）留给实现决定，这一层
// 只负责"有没有 Authorization 头、格式对不对"。
type ExecutionReader interface {
	ListExecutionJobs(limit int) ([]sqlite.ExecutionJob, error)
	LoadExecutionView(jobID string) (sqlite.ExecutionView, error)
}

type Server struct {
	App             *loop.App
	ExecutionReader ExecutionReader
	Approver        *approval.Approver // 为 nil 时 /approve 和 /pending 返回 404
	Asker           *approval.Asker    // 为 nil 时 /answer 和 /pending-questions 返回 404
	Addr            string
	Identity        api.IdentityProvider // 为 nil 时跳过身份校验（personal profile 默认）
}

type steerReq struct {
	Job       string `json:"job"`
	Text      string `json:"text"`
	Interrupt bool   `json:"interrupt"`
	Step      string `json:"step"` // 目标是 DAG 任务时必须非空（重置这个步骤及其下游）；
	// 目标是 Tier1 任务时必须留空，哪种情况由服务端判断，见 handleSteer
}

type resolveReq struct {
	ID      string `json:"id"`
	Approve bool   `json:"approve"`
	Note    string `json:"note"`
}

type answerReq struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Listen 在任务开始前完成地址绑定，确保控制端口不可用时不会让 Agent
// 进入一个实际上无人能够处理的审批等待。
func (s *Server) Listen() (net.Listener, error) {
	return listenLoopback(s.Addr)
}

// Serve 使用已经绑定的本机 listener 启动控制 API。
func (s *Server) Serve(listener net.Listener) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/steer", s.handleSteer)
	mux.HandleFunc("/pending", s.handlePending)
	mux.HandleFunc("/approve", s.handleApprove)
	mux.HandleFunc("/pending-questions", s.handlePendingQ)
	mux.HandleFunc("/executions", s.handleExecutions)
	mux.HandleFunc("/execution", s.handleExecution)
	mux.HandleFunc("/answer", s.handleAnswer)
	return http.Serve(listener, mux)
}

// Start 保留阻塞式启动入口，供不需要预先检查监听状态的调用方使用。
func (s *Server) Start() error {
	listener, err := s.Listen()
	if err != nil {
		return err
	}
	return s.Serve(listener)
}

// listenLoopback binds the personal-profile control API only to a loopback
// interface. An empty host (":8787") is normalized to 127.0.0.1; explicit
// wildcard or LAN addresses are rejected because the default server has no
// authentication and is intended to be a local trust boundary.
func listenLoopback(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("控制端口地址无效 %q: %w", addr, err)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		bound := listener.Addr().String()
		_ = listener.Close()
		return nil, fmt.Errorf("控制端口只能监听本机 loopback 地址，拒绝暴露未认证的控制 API: %s", bound)
	}
	return listener, nil
}

// authenticate 是五个处理器共用的身份校验入口：s.Identity 为 nil 时直接放行（返回
// 一个零值 User，调用方不应该依赖这个零值的字段内容——personal profile 下没有
// "谁调用了"这个概念，ok=true 只表示"不需要校验，继续处理这个请求"）。非 nil 时要求
// 请求带 HTTP Basic 凭据，解析失败或 Authenticate 报错都写 401 并返回 false，调用方
// 不应该继续处理请求。
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (api.User, bool) {
	if s.Identity == nil {
		return api.User{}, true
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="loom"`)
		http.Error(w, "需要身份校验", http.StatusUnauthorized)
		return api.User{}, false
	}
	u, err := s.Identity.Authenticate(r.Context(), user+":"+pass)
	if err != nil {
		http.Error(w, "身份校验失败: "+err.Error(), http.StatusUnauthorized)
		return api.User{}, false
	}
	return u, true
}

// handleSteer 把请求原样转给 App.Steer，自己不再判断该走 Reset 还是 Inbox——
// App 内部查 runningDAGs 就能确定路径（见 loop.App.Steer 的说明）。这个变化让一类之前
// "200 OK 但什么也没发生"的调用变成了明确的错误：对一个 DAG 任务不带 -step 调用
// Steer，之前会成功把文本塞进一个没人轮询的 Inbox，现在会直接收到 500 和报错信息。
func (s *Server) handleSteer(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req steerReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	err := s.App.Steer(req.Job, loop.SteerOptions{Text: req.Text, Interrupt: req.Interrupt, Step: req.Step})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fmt.Fprintln(w, "ok")
}

func (s *Server) handlePending(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if s.Approver == nil {
		http.Error(w, "没有配置审批器", http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(s.Approver.Pending())
}

// handleApprove 是五个路由里唯一在身份校验之外还要再过一道权限检查的：批准/拒绝
// 本身是一个有后果的操作（文档第3.3节），不是"连上了就能做"，所以 authenticate
// 通过之后还要调 CanApprove——两次检查职责不同，前者回答"你是谁"，后者回答
// "你能不能批准这一条"，不能合并成一次判断（personal profile 下 ImplicitIdentity
// 两个方法都直接放行，效果上和合并成一次没有区别，但接口形状上保持这个区分，
// 是为了 team 实现接进来时，"认识这个人"和"这个人够不够格"可以是两套完全独立的
// 判断逻辑，不需要互相知道对方内部怎么实现）。Verdict.By 这次真正填进了 User.Name
// 或 User.ID——之前硬编码成字符串 "user"，是 docs/TEAM_PROFILE.md 第3.2节指出的
// 第一处真实落差，这里补上。
func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if s.Approver == nil {
		http.Error(w, "没有配置审批器", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req resolveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	by := "user"
	if s.Identity != nil {
		tool := toolForPendingRequest(s.Approver, req.ID)
		canApprove, err := s.Identity.CanApprove(r.Context(), user, tool)
		if err != nil {
			http.Error(w, "权限校验失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if !canApprove {
			http.Error(w, "没有批准权限", http.StatusForbidden)
			return
		}
		by = user.Name
		if by == "" {
			by = user.ID
		}
	}
	ok2 := s.Approver.Resolve(req.ID, approval.Verdict{Approve: req.Approve, Note: req.Note, By: by})
	if !ok2 {
		http.Error(w, "请求不存在或已经被处理", http.StatusNotFound)
		return
	}
	fmt.Fprintln(w, "ok")
}

// toolForPendingRequest 查这条待审批请求对应的工具名，CanApprove 要知道"批准的是
// 哪个工具"才能做出有意义的判断（比如"approver 角色能批 write_file 但不能批
// run_command"这类细粒度规则——这次没有实现这种细粒度规则，CanApprove 的 personal
// 实现直接放行，但接口形状上要把工具名传过去，不能传一个 request ID 糊弄过去）。
// approval.Approver 没有暴露"按 ID 查单条"的方法，只有 Pending() 返回全部，这里
// 遍历一次换来不用改 approval 包的公开接口——Pending() 本身调用量很低（审批本来就
// 不频繁），线性查找的开销可以忽略。找不到就返回空字符串，CanApprove 的实现自己
// 决定怎么处理（这次的 ImplicitIdentity 不关心这个参数，直接放行）。
func toolForPendingRequest(a *approval.Approver, id string) string {
	for _, req := range a.Pending() {
		if req.ID == id {
			return req.Tool
		}
	}
	return ""
}

func (s *Server) handlePendingQ(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if s.Asker == nil {
		http.Error(w, "没有配置 asker", http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(s.Asker.Pending())
}

func (s *Server) handleAnswer(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if s.Asker == nil {
		http.Error(w, "没有配置 asker", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req answerReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !s.Asker.Answer(req.ID, req.Text) {
		http.Error(w, "问题不存在或已经被回答", http.StatusNotFound)
		return
	}
	fmt.Fprintln(w, "ok")
}

// handleExecutions returns bounded, sanitized recent Job summaries.
func (s *Server) handleExecutions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ExecutionReader == nil {
		http.Error(w, "execution read model unavailable", http.StatusNotFound)
		return
	}
	jobs, err := s.ExecutionReader.ListExecutionJobs(50)
	if err != nil {
		http.Error(w, "unable to load executions", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(jobs); err != nil {
		return
	}
}

// handleExecution returns one sanitized execution snapshot. Raw task text,
// prompts, model responses, tool payloads, and raw errors are not part of the
// ExecutionView contract and are never serialized by this endpoint.
func (s *Server) handleExecution(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ExecutionReader == nil {
		http.Error(w, "execution read model unavailable", http.StatusNotFound)
		return
	}
	jobID := strings.TrimSpace(r.URL.Query().Get("id"))
	if jobID == "" {
		http.Error(w, "execution id is required", http.StatusBadRequest)
		return
	}
	view, err := s.ExecutionReader.LoadExecutionView(jobID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "execution not found", http.StatusNotFound)
			return
		}
		http.Error(w, "unable to load execution", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(view); err != nil {
		return
	}
}
