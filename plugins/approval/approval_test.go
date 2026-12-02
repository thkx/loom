package approval

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRequestResolveApproved(t *testing.T) {
	a := New(time.Second)
	done := make(chan Verdict, 1)
	errCh := make(chan error, 1)
	go func() {
		v, err := a.Request(context.Background(), "job1", "coder", "write_file", "{}", "writes a file")
		errCh <- err
		done <- v
	}()

	// Wait for the request to actually be pending before resolving it, so this test
	// doesn't race Resolve against Request's own bookkeeping.
	waitForPending(t, a, 1)
	pending := a.Pending()
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending request, got %d", len(pending))
	}
	if !a.Resolve(pending[0].ID, Verdict{Approve: true, Note: "looks fine"}) {
		t.Fatal("expected Resolve to succeed for a pending request")
	}

	if err := <-errCh; err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	v := <-done
	if !v.Approve || v.Note != "looks fine" {
		t.Errorf("expected approved verdict with note, got %+v", v)
	}
}

func TestRequestResolveDeclined(t *testing.T) {
	a := New(time.Second)
	done := make(chan Verdict, 1)
	go func() {
		v, _ := a.Request(context.Background(), "job1", "coder", "run_command", "{}", "runs a command")
		done <- v
	}()
	waitForPending(t, a, 1)
	pending := a.Pending()
	a.Resolve(pending[0].ID, Verdict{Approve: false, Note: "too risky"})

	v := <-done
	if v.Approve || v.Note != "too risky" {
		t.Errorf("expected declined verdict with note, got %+v", v)
	}
}

func TestRequestTimesOutWithoutResolve(t *testing.T) {
	a := New(20 * time.Millisecond)
	_, err := a.Request(context.Background(), "job1", "coder", "run_command", "{}", "runs a command")
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
}

func TestRequestCanceledByContext(t *testing.T) {
	a := New(time.Minute) // long timeout, so cancellation is what actually resolves this
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := a.Request(ctx, "job1", "coder", "run_command", "{}", "runs a command")
		errCh <- err
	}()
	waitForPending(t, a, 1)
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected an error from a canceled context")
	}
}

func TestResolveUnknownIDReturnsFalse(t *testing.T) {
	a := New(time.Second)
	if a.Resolve("nonexistent", Verdict{Approve: true}) {
		t.Error("expected Resolve to return false for an unknown request id")
	}
}

func TestResolveTwiceSecondCallFails(t *testing.T) {
	a := New(time.Second)
	done := make(chan Verdict, 1)
	go func() {
		v, _ := a.Request(context.Background(), "job1", "coder", "run_command", "{}", "x")
		done <- v
	}()
	waitForPending(t, a, 1)
	pending := a.Pending()
	id := pending[0].ID
	if !a.Resolve(id, Verdict{Approve: true}) {
		t.Fatal("expected first Resolve to succeed")
	}
	<-done // drain so Request's deferred cleanup removes it from pending
	if a.Resolve(id, Verdict{Approve: true}) {
		t.Error("expected second Resolve on an already-resolved/removed request to fail")
	}
}

func TestAsAPIAdapterTranslatesVerdict(t *testing.T) {
	a := New(time.Second)
	apiApprover := a.AsAPI()
	done := make(chan struct{})
	var approved bool
	var note string
	var reqErr error
	go func() {
		approved, note, reqErr = apiApprover.Request(context.Background(), "job1", "coder", "write_file", "{}", "x")
		close(done)
	}()
	waitForPending(t, a, 1)
	pending := a.Pending()
	a.Resolve(pending[0].ID, Verdict{Approve: true, Note: "ok via adapter"})
	<-done
	if reqErr != nil {
		t.Fatalf("unexpected error: %v", reqErr)
	}
	if !approved || note != "ok via adapter" {
		t.Errorf("expected adapter to translate Verdict into (true, \"ok via adapter\"), got (%v, %q)", approved, note)
	}
}

// waitForPending polls until the approver has at least n pending requests, or fails the
// test after a short bound -- avoids a fixed sleep that would be flaky under load.
func waitForPending(t *testing.T, a *Approver, n int) {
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
