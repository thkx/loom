package ctl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/orchestrate/dag"
	"github.com/thkx/loom/plugins/orchestrate/delegation"
	"github.com/thkx/loom/plugins/orchestrate/loop"
	"github.com/thkx/loom/plugins/store/sqlite"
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

type reconciliationTestStore struct {
	parentTask string
	recorded   *sqlite.DelegationVerificationReconciliation
	err        error
}

func (s *reconciliationTestStore) JobStart(string, string, string, string) error     { return nil }
func (s *reconciliationTestStore) JobEnd(string, string, float64, any, string) error { return nil }
func (s *reconciliationTestStore) JobTask(id string) (string, error) {
	if id != "parent-1" {
		return "", errors.New("missing parent")
	}
	return s.parentTask, nil
}
func (s *reconciliationTestStore) JobExecutionMode(string) (string, error) { return "normal", nil }
func (s *reconciliationTestStore) JobWorkspace(string) (string, string, error) {
	return "workspace", "/tmp/workspace", nil
}
func (s *reconciliationTestStore) LoadSteps(string) (map[string]dag.StepRow, error) {
	return map[string]dag.StepRow{}, nil
}
func (s *reconciliationTestStore) SaveStep(string, string, string, string, string, string, string, []string) error {
	return nil
}
func (s *reconciliationTestStore) RecordDelegationVerificationReconciliation(
	_ context.Context, id, verificationID, parentJobID, toolCallID, taskID, outcome, actor, evidence string,
) (sqlite.DelegationVerificationReconciliation, error) {
	if s.err != nil {
		return sqlite.DelegationVerificationReconciliation{}, s.err
	}
	item := sqlite.DelegationVerificationReconciliation{
		ID: id, VerificationID: verificationID, ParentJobID: parentJobID,
		ToolCallID: toolCallID, TaskID: taskID, Outcome: outcome, Actor: actor, Evidence: evidence,
	}
	s.recorded = &item
	return item, nil
}

func reconciliationRequest(body url.Values) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "http://loom.local/reconcile", bytes.NewBufferString(body.Encode()))
	req.Host = "loom.local"
	req.Header.Set("Origin", "http://loom.local")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func TestHandleReconciliationUsesAuthenticatedActorAndExactSubmittedScope(t *testing.T) {
	store := &reconciliationTestStore{parentTask: "parent task"}
	var checkedPermission string
	identity := &fakeIdentity{
		authFn: func(context.Context, string) (api.User, error) {
			return api.User{ID: "user-42", Name: "Alice"}, nil
		},
		canFn: func(_ context.Context, _ api.User, tool string) (bool, error) {
			checkedPermission = tool
			return true, nil
		},
	}
	s := &Server{App: &loop.App{Store: store}, Identity: identity}
	body := url.Values{
		"parent_job_id":   {"parent-1"},
		"verification_id": {"verification-7"},
		"tool_call_id":    {"call-3"},
		"task_id":         {"task-2"},
		"outcome":         {"side_effects_absent"},
		"evidence":        {"Checked the external system and found no side effects."},
		"actor":           {"forged-admin"},
	}
	req := reconciliationRequest(body)
	req.Header.Set("Authorization", basicAuthHeader("alice", "pw"))
	w := httptest.NewRecorder()
	s.handleReconciliation(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect after append, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != "/ui/execution?job=parent-1" {
		t.Fatalf("unexpected post/redirect/get location %q", got)
	}
	if store.recorded == nil {
		t.Fatal("reconciliation was not recorded")
	}
	got := store.recorded
	if got.ParentJobID != "parent-1" || got.VerificationID != "verification-7" ||
		got.ToolCallID != "call-3" || got.TaskID != "task-2" ||
		got.Outcome != "side_effects_absent" || got.Actor != "user-42" ||
		got.Evidence != body.Get("evidence") {
		t.Fatalf("recorded reconciliation did not preserve validated scope/server identity: %+v", got)
	}
	if got.ID == "" || got.ID == "forged-admin" {
		t.Fatalf("reconciliation ID should be generated by the server: %q", got.ID)
	}
	if checkedPermission != "record_verification_reconciliation" {
		t.Fatalf("permission check used unexpected capability %q", checkedPermission)
	}
}

func TestHandleReconciliationRejectsCrossOriginAndSchemeMismatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
	}{
		{name: "host mismatch", origin: "http://attacker.example"},
		{name: "scheme mismatch", origin: "https://loom.local"},
		{name: "missing origin", origin: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &reconciliationTestStore{parentTask: "parent task"}
			s := &Server{App: &loop.App{Store: store}}
			body := url.Values{
				"parent_job_id": {"parent-1"}, "verification_id": {"verification-7"},
				"tool_call_id": {"call-3"}, "task_id": {"task-2"},
				"outcome": {"inconclusive"}, "evidence": {"Unable to determine."},
			}
			req := reconciliationRequest(body)
			if tc.origin == "" {
				req.Header.Del("Origin")
			} else {
				req.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			s.handleReconciliation(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("expected cross-origin rejection, got %d: %s", w.Code, w.Body.String())
			}
			if store.recorded != nil {
				t.Fatal("cross-origin request wrote a reconciliation")
			}
		})
	}
}

func TestHandleReconciliationRejectsMissingAuthAndInvalidStorageScope(t *testing.T) {
	body := url.Values{
		"parent_job_id": {"parent-1"}, "verification_id": {"verification-7"},
		"tool_call_id": {"call-3"}, "task_id": {"task-2"},
		"outcome": {"inconclusive"}, "evidence": {"Could not confirm the result."},
	}
	t.Run("missing credentials", func(t *testing.T) {
		store := &reconciliationTestStore{parentTask: "parent task"}
		s := &Server{App: &loop.App{Store: store}, Identity: &fakeIdentity{
			authFn: func(context.Context, string) (api.User, error) {
				t.Fatal("authentication should not be called without credentials")
				return api.User{}, nil
			},
		}}
		w := httptest.NewRecorder()
		s.handleReconciliation(w, reconciliationRequest(body))
		if w.Code != http.StatusUnauthorized || store.recorded != nil {
			t.Fatalf("expected auth rejection without write, got %d: %s", w.Code, w.Body.String())
		}
	})
	t.Run("scope rejected by storage", func(t *testing.T) {
		store := &reconciliationTestStore{parentTask: "parent task", err: errors.New("scope mismatch")}
		s := &Server{App: &loop.App{Store: store}}
		w := httptest.NewRecorder()
		s.handleReconciliation(w, reconciliationRequest(body))
		if w.Code != http.StatusConflict || store.recorded != nil {
			t.Fatalf("expected storage scope conflict, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestHandleReconciliationRequiresPermission(t *testing.T) {
	store := &reconciliationTestStore{parentTask: "parent task"}
	s := &Server{App: &loop.App{Store: store}, Identity: &fakeIdentity{
		authFn: func(context.Context, string) (api.User, error) {
			return api.User{ID: "member-1", Name: "Member"}, nil
		},
		canFn: func(_ context.Context, _ api.User, tool string) (bool, error) {
			if tool != "record_verification_reconciliation" {
				t.Fatalf("unexpected permission capability %q", tool)
			}
			return false, nil
		},
	}}
	body := url.Values{
		"parent_job_id": {"parent-1"}, "verification_id": {"verification-7"},
		"tool_call_id": {"call-3"}, "task_id": {"task-2"},
		"outcome": {"inconclusive"}, "evidence": {"Unable to determine."},
	}
	req := reconciliationRequest(body)
	req.Header.Set("Authorization", basicAuthHeader("member", "pw"))
	w := httptest.NewRecorder()
	s.handleReconciliation(w, req)
	if w.Code != http.StatusForbidden || store.recorded != nil {
		t.Fatalf("expected permission rejection without write, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleReconciliationRejectsOversizedEvidence(t *testing.T) {
	store := &reconciliationTestStore{parentTask: "parent task"}
	s := &Server{App: &loop.App{Store: store}}
	body := url.Values{
		"parent_job_id": {"parent-1"}, "verification_id": {"verification-7"},
		"tool_call_id": {"call-3"}, "task_id": {"task-2"},
		"outcome": {"inconclusive"}, "evidence": {strings.Repeat("x", 8193)},
	}
	w := httptest.NewRecorder()
	s.handleReconciliation(w, reconciliationRequest(body))
	if w.Code != http.StatusBadRequest || store.recorded != nil {
		t.Fatalf("expected oversized evidence rejection, got %d: %s", w.Code, w.Body.String())
	}
}

// TestHandleReconciliationPersistsThroughHTTPAndStoreReopen exercises the real
// HTTP handler and SQLite store together. The operator ledger must survive a
// process-style store reopen without rewriting the unresolved executor result.
func TestHandleReconciliationPersistsThroughHTTPAndStoreReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "loom.db")
	store, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open SQLite store: %v", err)
	}
	if err := store.JobStart("parent-http-reconcile", "parent task", "workspace", "/workspace"); err != nil {
		store.Close()
		t.Fatalf("start Parent Job: %v", err)
	}
	plan := delegation.Plan{Version: delegation.ContractVersion, Tasks: []delegation.Task{{
		ID: "build", Agent: "coder", Objective: "Build the requested change.",
		AcceptanceCriteria: []string{"go test ./... passes"},
	}}}
	if _, err := store.CreateDelegationPlan("parent-http-reconcile", "call-http-reconcile", plan,
		map[string]string{"build": "child-http-reconcile"}); err != nil {
		store.Close()
		t.Fatalf("create delegation plan: %v", err)
	}
	childID, _, _, err := store.EnsureDelegatedJob("parent-http-reconcile", "call-http-reconcile", "build")
	if err != nil {
		store.Close()
		t.Fatalf("create delegated Child Job: %v", err)
	}
	if err := store.SetJobExecutionPath(childID, filepath.Join(t.TempDir(), "child")); err != nil {
		store.Close()
		t.Fatalf("set Child workspace: %v", err)
	}
	artifact, err := store.CaptureArtifact(context.Background(), sqlite.ArtifactCapture{
		WorkspaceID: "workspace", RefID: "http-reconcile-artifact", JobID: childID,
		SourcePath: "dist/result.txt", FileName: "result.txt",
		Reader: strings.NewReader("built output"), MaxBytes: 1024,
	})
	if err != nil {
		store.Close()
		t.Fatalf("capture verification artifact: %v", err)
	}
	attempt := sqlite.DelegationVerification{
		ID: "verification-http-reconcile", ParentJobID: "parent-http-reconcile",
		ToolCallID: "call-http-reconcile", TaskID: "build", ChildJobID: childID,
		ArtifactRef: artifact.ID, ArtifactSHA256: artifact.SHA256,
		Criterion: "go test ./... passes", Command: "go", Args: []string{"test", "./..."},
		Executor: "*local.Executor", StartedAt: time.Now().UTC(),
	}
	if _, err := store.StartDelegationVerification(context.Background(), attempt); err != nil {
		store.Close()
		t.Fatalf("start verification attempt: %v", err)
	}
	if recovered, err := store.RecoverJob("parent-http-reconcile"); err != nil || recovered != 1 {
		store.Close()
		t.Fatalf("recover interrupted Parent Job: recovered=%d err=%v", recovered, err)
	}
	before, err := store.ListDelegationVerifications("parent-http-reconcile", "call-http-reconcile", "build")
	if err != nil || len(before) != 1 || before[0].Status != "unknown" {
		store.Close()
		t.Fatalf("verification must be unknown before operator reconciliation: rows=%+v err=%v", before, err)
	}

	s := &Server{App: &loop.App{Store: store}, Addr: "127.0.0.1:0"}
	listener, err := s.Listen()
	if err != nil {
		store.Close()
		t.Fatalf("listen for reconciliation HTTP integration: %v", err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- s.Serve(listener) }()
	defer func() {
		_ = listener.Close()
		<-serveDone
	}()
	body := url.Values{
		"parent_job_id":   {"parent-http-reconcile"},
		"verification_id": {"verification-http-reconcile"},
		"tool_call_id":    {"call-http-reconcile"},
		"task_id":         {"build"},
		"outcome":         {"side_effects_absent"},
		"evidence":        {"Checked the external system; no side effects were found."},
	}
	request, err := http.NewRequest(http.MethodPost,
		"http://"+listener.Addr().String()+"/reconcile", strings.NewReader(body.Encode()))
	if err != nil {
		store.Close()
		t.Fatalf("create reconciliation HTTP request: %v", err)
	}
	request.Header.Set("Origin", "http://"+listener.Addr().String())
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		store.Close()
		t.Fatalf("send reconciliation HTTP request: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		store.Close()
		t.Fatalf("HTTP reconciliation returned %d", response.StatusCode)
	}
	if got, want := response.Header.Get("Location"), "/ui/execution?job=parent-http-reconcile"; got != want {
		store.Close()
		t.Fatalf("unexpected reconciliation redirect %q, want %q", got, want)
	}
	records, err := store.ListDelegationVerificationReconciliations(
		"parent-http-reconcile", "call-http-reconcile", "build")
	if err != nil || len(records) != 1 {
		store.Close()
		t.Fatalf("HTTP handler did not persist one reconciliation: records=%+v err=%v", records, err)
	}
	if records[0].VerificationID != attempt.ID || records[0].Outcome != "side_effects_absent" ||
		records[0].Actor != "local-user" || records[0].Evidence != body.Get("evidence") {
		store.Close()
		t.Fatalf("persisted HTTP reconciliation lost its scope or evidence: %+v", records[0])
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close SQLite store before reopen: %v", err)
	}

	reopened, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen SQLite store: %v", err)
	}
	defer reopened.Close()
	persisted, err := reopened.ListDelegationVerificationReconciliations(
		"parent-http-reconcile", "call-http-reconcile", "build")
	if err != nil || len(persisted) != 1 || persisted[0].ID != records[0].ID ||
		persisted[0].Evidence != body.Get("evidence") {
		t.Fatalf("HTTP reconciliation did not survive store reopen: records=%+v err=%v", persisted, err)
	}
	after, err := reopened.ListDelegationVerifications("parent-http-reconcile", "call-http-reconcile", "build")
	if err != nil || len(after) != 1 || after[0].ID != attempt.ID || after[0].Status != "unknown" {
		t.Fatalf("operator reconciliation rewrote executor attempt after reopen: rows=%+v err=%v", after, err)
	}
}
