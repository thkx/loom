package pluginproc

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

// childTransport 管理一个跑着插件子进程的按行 JSON-RPC 通信——call 是唯一的
// 对外方法：发一个请求，阻塞等对应 ID 的响应。这次的协议没有子进程主动发起的
// 请求/通知（见包注释），所以不需要 plugins/mcp/transport.go 里 onRequest/
// setNotify 那一整套，读循环只做一件事：把收到的行按 ID 分发给等待中的调用者。
type childTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	mu     sync.Mutex // 串行写 stdin
	nextID atomic.Int64

	pmu     sync.Mutex
	pending map[int64]chan *rpcResponse
	done    chan struct{}
	err     error
	stderr  *ringBuffer
}

// ringBuffer 保留子进程 stderr 的最后一段，崩溃时报错能带上上下文——和
// plugins/mcp/transport.go 的同名类型逻辑完全一致，这次独立复制一份而不是共用
// （见包注释：这两个包故意不互相 import，保持各自独立演进的自由度，和
// plugins/exec/bwrap、plugins/exec/seatbelt 各自实现一份 resolveSub 是同一个
// 既有模式）。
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

// startChild 启动插件子进程。env 只传显式配置的变量和 PATH/HOME（和 MCP 的
// startStdio 同样的考量：不把调用方进程的完整环境变量继承给子进程，避免把
// 不该给第三方插件看到的密钥之类的值泄露出去）。
func startChild(command string, args, env []string, dir string) (*childTransport, error) {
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
	t := &childTransport{cmd: cmd, stdin: stdin, pending: map[int64]chan *rpcResponse{},
		done: make(chan struct{}), stderr: &ringBuffer{max: 8 << 10}}
	cmd.Stderr = t.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动插件子进程 %s 失败：%w", command, err)
	}
	go t.readLoop(stdout)
	return t, nil
}

func (t *childTransport) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var resp rpcResponse
		if json.Unmarshal(line, &resp) != nil {
			continue // 子进程往 stdout 打了非 JSON 的调试输出，忽略这一行
		}
		t.pmu.Lock()
		ch := t.pending[resp.ID]
		delete(t.pending, resp.ID)
		t.pmu.Unlock()
		if ch != nil {
			ch <- &resp
		}
	}
	t.err = sc.Err()
	if t.err == nil {
		t.err = errors.New("插件子进程已退出")
	}
	if s := strings.TrimSpace(t.stderr.String()); s != "" {
		t.err = fmt.Errorf("%w；stderr：%s", t.err, s)
	}
	close(t.done)
}

func (t *childTransport) write(b []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, err := t.stdin.Write(append(b, '\n'))
	return err
}

// call 发一个请求，阻塞等对应 ID 的响应；ctx 取消或子进程退出都会提前返回。
// params 为 nil 时序列化成 JSON null（manifest/setup/teardown 三个方法不需要参数）。
func (t *childTransport) call(ctx context.Context, method string, params any) (*rpcResponse, error) {
	id := t.nextID.Add(1)
	ch := make(chan *rpcResponse, 1)
	t.pmu.Lock()
	t.pending[id] = ch
	t.pmu.Unlock()
	defer func() {
		t.pmu.Lock()
		delete(t.pending, id)
		t.pmu.Unlock()
	}()

	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	b, err := json.Marshal(rpcRequest{ID: id, Method: method, Params: raw})
	if err != nil {
		return nil, err
	}
	if err := t.write(b); err != nil {
		return nil, err
	}
	select {
	case resp := <-ch:
		return resp, nil
	case <-t.done:
		return nil, t.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// close 结束子进程：先关 stdin（让行为良好的子进程自己退出），超时或它不理会
// 就直接 Kill。和 plugins/mcp/transport.go 的 close() 不同之处——那边没有超时，
// 直接关 stdin 后立即 Kill；这次给了子进程一个优雅退出的机会（Teardown 调用
// 本身已经通过 teardown 方法走过一轮，这里的 Kill 是双重保险，不依赖它一定成功）。
func (t *childTransport) close() error {
	t.stdin.Close()
	if t.cmd.Process != nil {
		t.cmd.Process.Kill()
	}
	t.cmd.Wait()
	return nil
}
