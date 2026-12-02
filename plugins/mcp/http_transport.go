// httpTransport 实现 Streamable HTTP 传输：每条消息一个 POST，响应可能是一次性的 JSON，
// 也可能是单个/多个事件的 SSE（服务器选择用 SSE 通常是因为工具执行要花一些时间，想在
// 等待期间保持连接打开/发心跳，也可能会在流里反过来向客户端发请求——sampling/elicit 就是
// 这么用的）。原样迁移 agentflow internal/mcp/transport.go 的旧版分支思路，补上了：
//   - call 等待响应时，流里出现服务器主动发的请求（sampling/elicit）就单独起个 goroutine
//     处理并 POST 回复，不影响继续等待原本的响应；
//   - getStream：GET 打开一条服务器到客户端的通知流（订阅通知用，见 watch.go），
//     405/404 表示服务器不提供这个功能。
// 新版无状态协商（_meta 版本信息、Mcp-Method/Mcp-Name 头）没有迁移——这版只说旧版协议，
// 见 protocol.go 的包注释。
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrHTTPStatus 带上 HTTP 状态码和响应体，方便报错时看清是传输层问题还是 RPC 层错误。
type ErrHTTPStatus struct {
	Status int
	Body   []byte
	RPC    *RPCError
}

func (e *ErrHTTPStatus) Error() string {
	if e.RPC != nil {
		return fmt.Sprintf("HTTP %d：%s", e.Status, e.RPC.Error())
	}
	n := len(e.Body)
	if n > 300 {
		n = 300
	}
	return fmt.Sprintf("HTTP %d：%s", e.Status, strings.TrimSpace(string(e.Body[:n])))
}

// errStreamUnsupported：服务器不提供通知流（GET 返回 404/405），上层应该退回定时刷新
// 而不是把这当成真正的错误。
var errStreamUnsupported = errors.New("服务器不提供通知流")

// IsStreamUnsupported 暴露给调用方判断 Watch 失败是不是因为服务器压根没这个功能。
func IsStreamUnsupported(err error) bool { return errors.Is(err, errStreamUnsupported) }

type httpTransport struct {
	url       string
	headers   map[string]string // 比如 Authorization: Bearer ...
	hc        *http.Client
	nextID    atomic.Int64
	onRequest requestHandler // 服务器在 SSE 流里主动发请求时用它处理，可以为 nil

	smu     sync.Mutex
	session string // 旧版协议的 Mcp-Session-Id：第一次响应里服务器给了就记下来，后续请求带上
}

// newHTTP：不设整体超时，只限制等待响应头的时间——工具执行可能较久，服务器可能用 SSE
// 心跳保持连接；单次调用的真正超时由调用方的 ctx 控制。
func newHTTP(url string, headers map[string]string, headerTimeout time.Duration) *httpTransport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = headerTimeout
	return &httpTransport{url: url, headers: headers, hc: &http.Client{Transport: tr}}
}

func (t *httpTransport) setNotify(func(*rpcMessage)) {} // HTTP 上的通知只出现在 getStream 里，见 watch.go

func (t *httpTransport) post(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	t.smu.Lock()
	sid := t.session
	t.smu.Unlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
	return t.hc.Do(req)
}

func (t *httpTransport) call(ctx context.Context, method string, params any) (*rpcMessage, error) {
	id := t.nextID.Add(1)
	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	resp, err := t.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() // 提前返回时关闭响应：对服务器来说就是取消这次请求

	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.smu.Lock()
		t.session = sid
		t.smu.Unlock()
	}
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		e := &ErrHTTPStatus{Status: resp.StatusCode, Body: b}
		var m rpcMessage
		if json.Unmarshal(b, &m) == nil && m.Error != nil {
			e.RPC = m.Error
		}
		return nil, e
	}
	ct := resp.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "text/event-stream") {
		return t.readSSEServing(ctx, resp.Body, id)
	}
	var m rpcMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&m); err != nil {
		return nil, fmt.Errorf("MCP 响应不是合法的 JSON：%w", err)
	}
	return &m, nil
}

// readSSEServing 读取这次请求的 SSE 响应流，取出 id 匹配的那条消息；中间服务器主动发来的
// 请求（sampling/createMessage、elicitation/create）单独起 goroutine 处理并 POST 回复，
// 不阻塞继续读这个流——否则等用户回答 elicitation 的那几十秒会把整个调用卡死。
func (t *httpTransport) readSSEServing(ctx context.Context, r io.Reader, id int64) (*rpcMessage, error) {
	var got *rpcMessage
	err := readSSEEvents(r, func(m *rpcMessage) bool {
		if n, ok := parseID(m.ID); ok && m.isResponse() && n == id {
			got = m
			return true
		}
		if m.isRequest() {
			mm := *m
			go t.replyRequest(ctx, &mm)
		}
		return false
	})
	if got != nil {
		return got, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("SSE 流结束但没有收到匹配的响应")
}

func (t *httpTransport) replyRequest(ctx context.Context, m *rpcMessage) {
	h := t.onRequest
	if h == nil {
		h = defaultHandler
	}
	result, rpcErr := h(ctx, m.Method, m.Params)
	r := rpcReply{JSONRPC: "2.0", ID: m.ID, Error: rpcErr}
	if rpcErr == nil {
		r.Result = result
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	if resp, err := t.post(context.Background(), b); err == nil {
		resp.Body.Close()
	}
}

// readSSEEvents 逐个解析 SSE 事件里的 JSON-RPC 消息；onMsg 返回 true 就停止读流。
func readSSEEvents(r io.Reader, onMsg func(*rpcMessage) bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var data bytes.Buffer
	flush := func() bool {
		defer data.Reset()
		if data.Len() == 0 {
			return false
		}
		var m rpcMessage
		if json.Unmarshal(data.Bytes(), &m) != nil {
			return false
		}
		return onMsg(&m)
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if flush() {
				return nil
			}
		case strings.HasPrefix(line, ":"): // 注释/心跳
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if flush() {
		return nil
	}
	return sc.Err()
}

func (t *httpTransport) notify(ctx context.Context, method string, params any) error {
	body, err := json.Marshal(rpcNotification{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	resp, err := t.post(ctx, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("通知 %s 被拒绝：HTTP %d %s", method, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// getStream：GET 打开服务器到客户端的通知流（旧版协议，需要先有 call 建立的会话）。
// 404/405 表示服务器根本不提供——返回 errStreamUnsupported，调用方（Watch）应该退回
// 定时刷新而不是报错重试。阻塞直到 ctx 结束或流断开。
func (t *httpTransport) getStream(ctx context.Context, onNote func(*rpcMessage)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	t.smu.Lock()
	sid := t.session
	t.smu.Unlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	resp, err := t.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotFound {
		return errStreamUnsupported
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("通知流：HTTP %d", resp.StatusCode)
	}
	return readSSEEvents(resp.Body, func(m *rpcMessage) bool {
		if m.Method != "" && len(m.ID) == 0 {
			onNote(m)
		} else if m.isRequest() {
			mm := *m
			go t.replyRequest(ctx, &mm)
		}
		return false
	})
}

// close：旧版协议约定会话结束用 DELETE 通知服务器释放资源；没有会话（服务器没要求）就什么也不做。
func (t *httpTransport) close() error {
	t.smu.Lock()
	sid := t.session
	t.smu.Unlock()
	if sid == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.url, nil)
	if err != nil {
		return nil // 关闭阶段不值得为这种小事报错
	}
	req.Header.Set("Mcp-Session-Id", sid)
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	if resp, err := t.hc.Do(req); err == nil {
		resp.Body.Close()
	}
	return nil
}
