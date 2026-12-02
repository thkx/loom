package ctl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/approval"
)

// fakeIdentity 是 api.IdentityProvider 的可编程假实现——driveable from each test so we
// don't need a real Postgres-backed team implementation to exercise the HTTP auth logic.
type fakeIdentity struct {
	authFn func(ctx context.Context, credential string) (api.User, error)
	canFn  func(ctx context.Context, user api.User, tool string) (bool, error)
}

func (f *fakeIdentity) Authenticate(ctx context.Context, credential string) (api.User, error) {
	return f.authFn(ctx, credential)
}

func (f *fakeIdentity) CanApprove(ctx context.Context, user api.User, tool string) (bool, error) {
	return f.canFn(ctx, user, tool)
}

func basicAuthHeader(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// waitForPending polls until the approver has at least n pending requests, mirroring
// plugins/approval's own test helper (not exported, so re-implemented here) — avoids a
// fixed sleep that would be flaky under load.
func waitForPending(t *testing.T, a *approval.Approver, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(a.Pending()) >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d pending request(s)", n)
}

func TestHandlePendingSkipsAuthWhenIdentityIsNil(t *testing.T) {
	appr := approval.New(time.Minute)
	s := &Server{Approver: appr} // Identity left nil: personal profile, no auth required
	req := httptest.NewRequest(http.MethodGet, "/pending", nil)
	w := httptest.NewRecorder()
	s.handlePending(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 without any Authorization header, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandlePendingRejectsMissingCredentialsWhenIdentitySet(t *testing.T) {
	appr := approval.New(time.Minute)
	s := &Server{Approver: appr, Identity: &fakeIdentity{
		authFn: func(ctx context.Context, credential string) (api.User, error) {
			t.Fatal("Authenticate should not be called without an Authorization header")
			return api.User{}, nil
		},
	}}
	req := httptest.NewRequest(http.MethodGet, "/pending", nil)
	w := httptest.NewRecorder()
	s.handlePending(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 without credentials, got %d", w.Code)
	}
}

func TestHandlePendingRejectsFailedAuthentication(t *testing.T) {
	appr := approval.New(time.Minute)
	s := &Server{Approver: appr, Identity: &fakeIdentity{
		authFn: func(ctx context.Context, credential string) (api.User, error) {
			return api.User{}, errBadCredential{}
		},
	}}
	req := httptest.NewRequest(http.MethodGet, "/pending", nil)
	req.Header.Set("Authorization", basicAuthHeader("alice", "wrong-password"))
	w := httptest.NewRecorder()
	s.handlePending(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for a failed Authenticate call, got %d", w.Code)
	}
}

type errBadCredential struct{}

func (errBadCredential) Error() string { return "bad credential" }

func TestHandlePendingAllowsSuccessfulAuthentication(t *testing.T) {
	appr := approval.New(time.Minute)
	s := &Server{Approver: appr, Identity: &fakeIdentity{
		authFn: func(ctx context.Context, credential string) (api.User, error) {
			return api.User{ID: "alice", Name: "Alice", Role: "member"}, nil
		},
	}}
	req := httptest.NewRequest(http.MethodGet, "/pending", nil)
	req.Header.Set("Authorization", basicAuthHeader("alice", "correct-password"))
	w := httptest.NewRecorder()
	s.handlePending(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 for a successful Authenticate call, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleApproveFillsVerdictByFromAuthenticatedUser(t *testing.T) {
	appr := approval.New(time.Minute)
	var verdict approval.Verdict
	var gotTool string
	done := make(chan struct{})
	go func() {
		v, _ := appr.Request(context.Background(), "job1", "coder", "run_command", "{}", "runs a command")
		verdict = v
		close(done)
	}()
	waitForPending(t, appr, 1)
	pending := appr.Pending()
	if len(pending) != 1 {
		t.Fatalf("expected exactly 1 pending request, got %d", len(pending))
	}
	reqID := pending[0].ID

	s := &Server{Approver: appr, Identity: &fakeIdentity{
		authFn: func(ctx context.Context, credential string) (api.User, error) {
			return api.User{ID: "alice", Name: "Alice", Role: "approver"}, nil
		},
		canFn: func(ctx context.Context, user api.User, tool string) (bool, error) {
			gotTool = tool
			return true, nil
		},
	}}

	body, _ := json.Marshal(resolveReq{ID: reqID, Approve: true, Note: "looks fine"})
	httpReq := httptest.NewRequest(http.MethodPost, "/approve", bytes.NewReader(body))
	httpReq.Header.Set("Authorization", basicAuthHeader("alice", "pw"))
	w := httptest.NewRecorder()
	s.handleApprove(w, httpReq)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Request to resolve")
	}
	if verdict.By != "Alice" {
		t.Errorf("expected Verdict.By to be filled from the authenticated user's Name, got %q", verdict.By)
	}
	if gotTool != "run_command" {
		t.Errorf("expected CanApprove to receive the pending request's tool name, got %q", gotTool)
	}
}

func TestHandleApproveRejectsWhenCanApproveDenies(t *testing.T) {
	// 短超时：CanApprove 拒绝之后，这条待审批请求永远不会被 Resolve，用短超时让
	// Request 里的 goroutine 很快自己超时清理掉，不要让它挂一整分钟拖慢测试——但
	// 也不能短到和"断言发生前有没有恰好超时"产生竞态，留足够余量（测试本身的断言
	// 在 handleApprove 返回后立刻执行，不会真的等待这么久）。
	appr := approval.New(2 * time.Second)
	go appr.Request(context.Background(), "job1", "coder", "run_command", "{}", "runs a command")
	waitForPending(t, appr, 1)
	reqID := appr.Pending()[0].ID

	s := &Server{Approver: appr, Identity: &fakeIdentity{
		authFn: func(ctx context.Context, credential string) (api.User, error) {
			return api.User{ID: "bob", Name: "Bob", Role: "member"}, nil
		},
		canFn: func(ctx context.Context, user api.User, tool string) (bool, error) {
			return false, nil // Bob is not allowed to approve anything
		},
	}}

	body, _ := json.Marshal(resolveReq{ID: reqID, Approve: true})
	httpReq := httptest.NewRequest(http.MethodPost, "/approve", bytes.NewReader(body))
	httpReq.Header.Set("Authorization", basicAuthHeader("bob", "pw"))
	w := httptest.NewRecorder()
	s.handleApprove(w, httpReq)
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403 when CanApprove denies, got %d", w.Code)
	}
	// the request must still be pending -- a denied CanApprove must not resolve it.
	if len(appr.Pending()) != 1 {
		t.Errorf("expected the request to remain pending after a denied CanApprove, got %d pending", len(appr.Pending()))
	}
}

func TestToolForPendingRequestFindsTheRightTool(t *testing.T) {
	appr := approval.New(time.Minute)
	go appr.Request(context.Background(), "job1", "coder", "write_file", "{}", "writes a file")
	waitForPending(t, appr, 1)
	reqID := appr.Pending()[0].ID

	if got := toolForPendingRequest(appr, reqID); got != "write_file" {
		t.Errorf("expected 'write_file', got %q", got)
	}
	if got := toolForPendingRequest(appr, "nonexistent-id"); got != "" {
		t.Errorf("expected empty string for an unknown request ID, got %q", got)
	}
}


func TestListenLoopbackNormalizesWildcardHostToLocalhost(t *testing.T) {
	listener, err := listenLoopback(":0")
	if err != nil {
		t.Fatalf("listenLoopback(:0): %v", err)
	}
	defer listener.Close()

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.IsLoopback() {
		t.Fatalf("control listener must bind to loopback, got %v", listener.Addr())
	}
}

func TestListenLoopbackRejectsExplicitNonLoopbackAddress(t *testing.T) {
	listener, err := listenLoopback("0.0.0.0:0")
	if err == nil {
		listener.Close()
		t.Fatal("expected wildcard listener to be rejected")
	}
}
