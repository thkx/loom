// Package keypool 原样迁移 agentflow internal/llm.KeyPool：轮询多个 API Key，
// 出错的 key 指数退避冷却，401 冷却更久。文档第 6 节建议细分 RateLimited/QuotaExhausted/AuthFailed，
// 这里先保留原有的"按 HTTP 状态码分级冷却"实现，状态分类留给 Report 的调用方传入 Status。
package keypool

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var ErrNoKey = errors.New("no available api key")

type KeyEntry struct{ ID, Value string }

type keyState struct {
	id        string
	key       string
	coolUntil time.Time
	fails     int
	lastErr   string
	lastUsed  time.Time
}

type KeyStatus struct {
	ID           string    `json:"id"`
	CoolingUntil time.Time `json:"cooling_until,omitempty"`
	Fails        int       `json:"fails"`
	LastErr      string    `json:"last_err,omitempty"`
	LastUsed     time.Time `json:"last_used,omitempty"`
}

// RetryableError 复用调用方传入的 HTTP 状态码来决定冷却时长。
type RetryableError struct {
	Status int
	Err    error
}

func (e *RetryableError) Error() string { return e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

type Pool struct {
	mu   sync.Mutex
	keys []*keyState
	idx  int
}

func New(keys []KeyEntry) *Pool {
	p := &Pool{}
	for _, k := range keys {
		if v := strings.TrimSpace(k.Value); v != "" {
			p.keys = append(p.keys, &keyState{id: k.ID, key: v})
		}
	}
	return p
}

func (p *Pool) Len() int { return len(p.keys) }

func (p *Pool) Acquire() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for i := 0; i < len(p.keys); i++ {
		j := (p.idx + i) % len(p.keys)
		if ks := p.keys[j]; now.After(ks.coolUntil) {
			p.idx = (j + 1) % len(p.keys)
			ks.lastUsed = now
			return ks.key, nil
		}
	}
	return "", ErrNoKey
}

func (p *Pool) Report(key string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ks := range p.keys {
		if ks.key != key {
			continue
		}
		if err == nil {
			ks.fails, ks.lastErr = 0, ""
			return
		}
		var re *RetryableError
		if !errors.As(err, &re) {
			return
		}
		ks.fails++
		if re.Status > 0 {
			ks.lastErr = fmt.Sprintf("http_%d", re.Status)
		} else {
			// Transport and response-decoding failures have no HTTP status.
			ks.lastErr = "retryable_error"
		}
		backoff := time.Duration(1<<minInt(ks.fails, 6)) * time.Second
		if re.Status == 401 || re.Status == 403 {
			backoff = time.Hour // 失效/鉴权错误：长时间禁用
		} else if re.Status == 402 {
			backoff = 24 * time.Hour // 额度用完：到下个周期再试
		}
		ks.coolUntil = time.Now().Add(backoff)
	}
}

func (p *Pool) Status() []KeyStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []KeyStatus
	for _, ks := range p.keys {
		s := KeyStatus{ID: ks.id, Fails: ks.fails, LastErr: ks.lastErr, LastUsed: ks.lastUsed}
		if time.Now().Before(ks.coolUntil) {
			s.CoolingUntil = ks.coolUntil
		}
		out = append(out, s)
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
