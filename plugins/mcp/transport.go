package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
)

// transport 是 call/notify/close 的最小公共接口，stdioTransport 和 httpTransport
// 都实现它；Client 只认识这个接口，不关心具体走的是哪种传输。
type transport interface {
	call(ctx context.Context, method string, params any) (*rpcMessage, error)
	notify(ctx context.Context, method string, params any) error
	// setNotify 设置收到服务器通知（没有 id 的消息）时的回调，用于 Watch 订阅通知。
	// stdio 上所有通知都走主读循环，这是唯一能拿到它们的地方。
	setNotify(func(*rpcMessage))
	close() error
}

// requestHandler 处理服务器主动发来的请求（sampling/createMessage、elicitation/create、
// ping 等），在独立的 goroutine 里跑，可以安全地等待用户输入而不卡住读循环。
type requestHandler = func(ctx context.Context, method string, params json.RawMessage) (any, *RPCError)

// stdioTransport 启动一个 MCP 服务器子进程，按行收发 JSON-RPC 消息（stdio 传输，
// 原样迁移 agentflow internal/mcp/transport.go 的核心读写循环，这次补上了服务器主动发
// 请求/通知的处理——sampling/elicit（见 sampling.go/elicit.go）和订阅通知（见 watch.go）
// 都依赖这个）。
type stdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	mu     sync.Mutex // 串行写
	nextID atomic.Int64

	pmu     sync.Mutex
	pending map[int64]chan *rpcMessage
	done    chan struct{}
	err     error
	stderr  *ringBuffer

	onNote    atomic.Pointer[func(*rpcMessage)]
	onRequest requestHandler // 启动前设置好，之后只读，不会和读循环产生数据竞争
	rctx      context.Context
	cancel    context.CancelFunc
}

// ringBuffer 保留子进程 stderr 的最后一部分，方便报错时带上上下文（原样迁移）。
type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.max {
		r.buf = r.buf[len(r.buf)-r.max:]
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}

// startStdio 启动 MCP 服务器进程。env 只传显式配置的变量和 PATH/HOME，
// 不继承调用方进程的完整环境（避免把 API key 等敏感变量泄露给第三方 MCP 服务器）。
// onRequest 处理服务器主动发来的请求（可以为 nil，这时用 defaultHandler：只应答 ping）。
func startStdio(command string, args, env []string, dir string, onRequest requestHandler) (*stdioTransport, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8"}, env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	t := &stdioTransport{cmd: cmd, stdin: stdin, pending: map[int64]chan *rpcMessage{},
		done: make(chan struct{}), stderr: &ringBuffer{max: 8 << 10}, onRequest: onRequest}
	t.rctx, t.cancel = context.WithCancel(context.Background())
	cmd.Stderr = t.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 %s 失败：%w", command, err)
	}
	go t.readLoop(stdout)
	return t, nil
}

func (t *stdioTransport) setNotify(f func(*rpcMessage)) { t.onNote.Store(&f) }

func (t *stdioTransport) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m rpcMessage
		if json.Unmarshal(line, &m) != nil {
			continue // 有些服务器会往 stdout 打日志，忽略非 JSON 行
		}
		switch {
		case m.isResponse():
			if id, ok := parseID(m.ID); ok {
				t.pmu.Lock()
				ch := t.pending[id]
				delete(t.pending, id)
				t.pmu.Unlock()
				if ch != nil {
					ch <- &m
				}
			}
		case m.isRequest():
			// 服务器主动发来的请求（sampling/createMessage、elicitation/create、ping）。
			// 放到单独的 goroutine：等用户回答 elicitation 可能要几十秒，不能卡住读循环，
			// 否则这段时间里服务器的其它响应也收不到了。
			mm := m
			go t.reply(&mm)
		case m.Method != "":
			// 没有 id 的通知（工具/资源列表变化等，见 watch.go）。
			if f := t.onNote.Load(); f != nil {
				mm := m
				(*f)(&mm) // 回调必须很快返回（只投递，不能在这里发新请求），否则会卡住读循环
			}
		}
	}
	t.err = sc.Err()
	if t.err == nil {
		t.err = errors.New("MCP 服务器进程已退出")
	}
	if s := strings.TrimSpace(t.stderr.String()); s != "" {
		t.err = fmt.Errorf("%w；stderr：%s", t.err, s)
	}
	close(t.done)
}

func (m *rpcMessage) isRequest() bool { return len(m.ID) > 0 && m.Method != "" }

// reply 应答服务器主动发来的一个请求：交给 onRequest（没配就用 defaultHandler，
// 只应答 ping，其它一律回"不支持"），再把结果原样写回 stdin。
func (t *stdioTransport) reply(m *rpcMessage) {
	h := t.onRequest
	if h == nil {
		h = defaultHandler
	}
	result, rpcErr := h(t.rctx, m.Method, m.Params)
	r := rpcReply{JSONRPC: "2.0", ID: m.ID, Error: rpcErr}
	if rpcErr == nil {
		r.Result = result
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	t.write(b)
}

func defaultHandler(_ context.Context, method string, _ json.RawMessage) (any, *RPCError) {
	if method == "ping" {
		return map[string]any{}, nil
	}
	return nil, &RPCError{Code: CodeMethodNotFound, Message: "client does not support " + method}
}

func (t *stdioTransport) write(b []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, err := t.stdin.Write(append(b, '\n'))
	return err
}

// call 发送一个请求并阻塞等待对应 ID 的响应，ctx 取消或进程退出都会提前返回。
func (t *stdioTransport) call(ctx context.Context, method string, params any) (*rpcMessage, error) {
	id := t.nextID.Add(1)
	ch := make(chan *rpcMessage, 1)
	t.pmu.Lock()
	t.pending[id] = ch
	t.pmu.Unlock()
	defer func() {
		t.pmu.Lock()
		delete(t.pending, id)
		t.pmu.Unlock()
	}()

	b, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	if err := t.write(b); err != nil {
		return nil, err
	}
	select {
	case m := <-ch:
		return m, nil
	case <-t.done:
		return nil, t.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *stdioTransport) notify(_ context.Context, method string, params any) error {
	b, err := json.Marshal(rpcNotification{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	return t.write(b)
}

func (t *stdioTransport) close() error {
	t.cancel() // 结束正在等待用户回答（elicitation）的服务器请求处理协程
	t.stdin.Close()
	if t.cmd.Process != nil {
		t.cmd.Process.Kill()
	}
	t.cmd.Wait()
	return nil
}
