package session

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestRegistrySendRejectsAfterDone(t *testing.T) {
	r := NewRegistry()
	if _, _, err := r.StartUnique(context.Background(), "job"); err != nil {
		t.Fatal(err)
	}
	r.Done("job")

	if err := r.Send("job", Input{Mode: Steer, Text: "late"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Send after Done = %v, want ErrNotFound", err)
	}
}

func TestRegistrySendRacesSafelyWithDone(t *testing.T) {
	for i := 0; i < 200; i++ {
		r := NewRegistry()
		if _, _, err := r.StartUnique(context.Background(), "job"); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var sendErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			sendErr = r.Send("job", Input{Mode: Steer, Text: "concurrent"})
		}()
		go func() {
			defer wg.Done()
			<-start
			r.Done("job")
		}()
		close(start)
		wg.Wait()
		if sendErr != nil && !errors.Is(sendErr, ErrNotFound) {
			t.Fatalf("iteration %d: Send returned unexpected error: %v", i, sendErr)
		}
		if err := r.Send("job", Input{Mode: Queue, Text: "after completion"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("iteration %d: post-Done Send = %v, want ErrNotFound", i, err)
		}
	}
}

func TestRegistryStartUniqueRejectsDuplicateWithoutReplacingSession(t *testing.T) {
	r := NewRegistry()
	_, first, err := r.StartUnique(context.Background(), "job")
	if err != nil {
		t.Fatalf("first StartUnique: %v", err)
	}
	ctx, second, err := r.StartUnique(context.Background(), "job")
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate StartUnique error = %v, want ErrAlreadyExists", err)
	}
	if ctx != nil || second != nil {
		t.Fatal("duplicate StartUnique returned a context or Session")
	}
	current, err := r.Get("job")
	if err != nil || current != first {
		t.Fatalf("registered Session = %p, %v; want original %p", current, err, first)
	}
}

func TestRegistryDoneSessionDoesNotRemoveNewerSession(t *testing.T) {
	r := NewRegistry()
	_, first, err := r.StartUnique(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}
	r.Done("job")
	_, second, err := r.StartUnique(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}

	r.DoneSession(first)
	current, err := r.Get("job")
	if err != nil || current != second {
		t.Fatalf("stale DoneSession removed newer Session: got %p, %v; want %p", current, err, second)
	}
	r.DoneSession(second)
	if _, err := r.Get("job"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after DoneSession = %v, want ErrNotFound", err)
	}
}

func TestRegistryStartUniqueConcurrentDuplicate(t *testing.T) {
	r := NewRegistry()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var successes int
	var mu sync.Mutex
	var unexpected error
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, err := r.StartUnique(context.Background(), "job")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
			} else if !errors.Is(err, ErrAlreadyExists) {
				unexpected = err
			}
		}()
	}
	close(start)
	wg.Wait()
	if unexpected != nil {
		t.Fatalf("unexpected StartUnique error: %v", unexpected)
	}
	if successes != 1 {
		t.Fatalf("successful starts = %d, want exactly one", successes)
	}
}

func TestRegistryStartUniqueRejectsEmptyID(t *testing.T) {
	r := NewRegistry()
	if _, _, err := r.StartUnique(context.Background(), ""); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("StartUnique empty ID error = %v, want ErrInvalidID", err)
	}
}

func TestRegistrySendRejectsUnsupportedTarget(t *testing.T) {
	r := NewRegistry()
	ctx, sess, err := r.StartUnique(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}
	err = r.Send("job", Input{Mode: Steer, Text: "targeted", Target: "step-a"})
	if !errors.Is(err, ErrUnsupportedInputTarget) {
		t.Fatalf("Send with Target = %v, want ErrUnsupportedInputTarget", err)
	}
	if got := len(sess.Inbox); got != 0 {
		t.Fatalf("unsupported targeted input was queued: inbox length %d", got)
	}
	select {
	case <-ctx.Done():
		t.Fatal("unsupported targeted input unexpectedly canceled the session")
	default:
	}
}

func TestRegistrySendRejectsUnknownInputModes(t *testing.T) {
	for _, mode := range []InputMode{-1, 3, 99} {
		r := NewRegistry()
		ctx, sess, err := r.StartUnique(context.Background(), "job")
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Send("job", Input{Mode: mode, Text: "must not be queued"}); !errors.Is(err, ErrInvalidInputMode) {
			t.Fatalf("Send mode %d = %v, want ErrInvalidInputMode", mode, err)
		}
		if got := len(sess.Inbox); got != 0 {
			t.Fatalf("Send mode %d queued input despite rejection: inbox length %d", mode, got)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Send mode %d unexpectedly canceled the session", mode)
		default:
		}
	}
}
