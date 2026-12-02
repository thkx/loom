package approval

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAskAnswer(t *testing.T) {
	a := NewAsker(time.Second)
	done := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		ans, err := a.Ask(context.Background(), "job1", "researcher", "what's the budget?", []string{"low", "high"})
		errCh <- err
		done <- ans
	}()

	waitForAskerPending(t, a, 1)
	pending := a.Pending()
	if len(pending) != 1 || pending[0].Text != "what's the budget?" {
		t.Fatalf("expected 1 pending question with the right text, got %+v", pending)
	}
	if !a.Answer(pending[0].ID, "high") {
		t.Fatal("expected Answer to succeed for a pending question")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ans := <-done; ans != "high" {
		t.Errorf("expected answer 'high', got %q", ans)
	}
}

func TestAskTimesOutWithoutAnswer(t *testing.T) {
	a := NewAsker(20 * time.Millisecond)
	_, err := a.Ask(context.Background(), "job1", "researcher", "question", nil)
	if !errors.Is(err, ErrAskTimeout) {
		t.Fatalf("expected ErrAskTimeout, got %v", err)
	}
}

func TestAskCanceledByContext(t *testing.T) {
	a := NewAsker(time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := a.Ask(ctx, "job1", "researcher", "question", nil)
		errCh <- err
	}()
	waitForAskerPending(t, a, 1)
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected an error from a canceled context")
	}
}

func TestAnswerUnknownIDReturnsFalse(t *testing.T) {
	a := NewAsker(time.Second)
	if a.Answer("nonexistent", "anything") {
		t.Error("expected Answer to return false for an unknown question id")
	}
}

func TestAskWithoutOptions(t *testing.T) {
	a := NewAsker(time.Second)
	done := make(chan string, 1)
	go func() {
		ans, _ := a.Ask(context.Background(), "job1", "researcher", "open-ended question", nil)
		done <- ans
	}()
	waitForAskerPending(t, a, 1)
	pending := a.Pending()
	if len(pending[0].Options) != 0 {
		t.Errorf("expected no options for an open-ended question, got %v", pending[0].Options)
	}
	a.Answer(pending[0].ID, "free-form answer")
	if ans := <-done; ans != "free-form answer" {
		t.Errorf("expected free-form answer, got %q", ans)
	}
}

func TestAskerSatisfiesAPIAsker(t *testing.T) {
	// Compile-time-ish check that NewAsker's result is usable wherever api.Asker is expected
	// (the real compile-time assertion lives in asker.go: var _ api.Asker = (*Asker)(nil)).
	a := NewAsker(time.Second)
	done := make(chan struct{})
	go func() {
		a.Ask(context.Background(), "job1", "agent", "q", nil)
		close(done)
	}()
	waitForAskerPending(t, a, 1)
	pending := a.Pending()
	a.Answer(pending[0].ID, "x")
	<-done
}

func waitForAskerPending(t *testing.T, a *Asker, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(a.Pending()) >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d pending question(s)", n)
}
