package session

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestRegistrySendRejectsAfterDone(t *testing.T) {
	r := NewRegistry()
	r.Start(context.Background(), "job")
	r.Done("job")

	if err := r.Send("job", Input{Mode: Steer, Text: "late"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Send after Done = %v, want ErrNotFound", err)
	}
}

func TestRegistrySendRacesSafelyWithDone(t *testing.T) {
	for i := 0; i < 200; i++ {
		r := NewRegistry()
		r.Start(context.Background(), "job")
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
