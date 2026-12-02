package coord

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestInProcessLockAcquireRelease(t *testing.T) {
	l := NewInProcessLock()
	ctx := context.Background()

	ok, err := l.Acquire(ctx, "job-1", "holder-a")
	if err != nil || !ok {
		t.Fatalf("first Acquire should succeed, got ok=%v err=%v", ok, err)
	}

	ok, err = l.Acquire(ctx, "job-1", "holder-b")
	if err != nil {
		t.Fatalf("second Acquire should not error, got %v", err)
	}
	if ok {
		t.Fatal("second Acquire on an already-held job should fail (ok=false), got ok=true")
	}

	if err := l.Release(ctx, "job-1", "holder-a"); err != nil {
		t.Fatalf("Release by the actual holder should succeed, got %v", err)
	}

	ok, err = l.Acquire(ctx, "job-1", "holder-b")
	if err != nil || !ok {
		t.Fatalf("Acquire after Release should succeed, got ok=%v err=%v", ok, err)
	}
}

func TestInProcessLockReleaseWrongHolderRejected(t *testing.T) {
	l := NewInProcessLock()
	ctx := context.Background()

	if ok, err := l.Acquire(ctx, "job-1", "holder-a"); err != nil || !ok {
		t.Fatalf("Acquire should succeed, got ok=%v err=%v", ok, err)
	}

	if err := l.Release(ctx, "job-1", "holder-b"); err == nil {
		t.Fatal("Release by a non-holder should be rejected with an error, got nil")
	}

	// 锁应该仍然被 holder-a 持有——错误的 Release 调用不能把锁偷偷放掉。
	if ok, _ := l.Acquire(ctx, "job-1", "holder-c"); ok {
		t.Fatal("lock should still be held by holder-a after a rejected Release, but Acquire succeeded")
	}
}

func TestInProcessLockReleaseNeverHeldRejected(t *testing.T) {
	l := NewInProcessLock()
	ctx := context.Background()

	if err := l.Release(ctx, "job-never-acquired", "holder-a"); err == nil {
		t.Fatal("Release on a job that was never acquired should error, got nil")
	}
}

func TestInProcessLockRenewIsNoopAndNeverErrors(t *testing.T) {
	l := NewInProcessLock()
	ctx := context.Background()

	if ok, err := l.Acquire(ctx, "job-1", "holder-a"); err != nil || !ok {
		t.Fatalf("Acquire should succeed, got ok=%v err=%v", ok, err)
	}
	if err := l.Renew(ctx, "job-1", "holder-a", time.Minute); err != nil {
		t.Fatalf("Renew should be a no-op that never errors, got %v", err)
	}
	// Renew 对一个不存在的 job 也不应该报错（内存实现没有超时语义，见类型注释）。
	if err := l.Renew(ctx, "job-does-not-exist", "nobody", time.Minute); err != nil {
		t.Fatalf("Renew on an unknown job should still be a no-op, got %v", err)
	}
}

func TestInProcessLockConcurrentAcquireOnlyOneWins(t *testing.T) {
	l := NewInProcessLock()
	ctx := context.Background()

	const n = 50
	var wg sync.WaitGroup
	var winners int32
	var mu sync.Mutex
	var winnerHolder string

	for i := 0; i < n; i++ {
		wg.Add(1)
		holder := "holder-" + string(rune('A'+i%26)) + string(rune('0'+i/26))
		go func(holder string) {
			defer wg.Done()
			if ok, err := l.Acquire(ctx, "job-contended", holder); err == nil && ok {
				mu.Lock()
				winners++
				winnerHolder = holder
				mu.Unlock()
			}
		}(holder)
	}
	wg.Wait()

	if winners != 1 {
		t.Fatalf("exactly one goroutine should win the lock under concurrent Acquire, got %d winners", winners)
	}

	// 清理：用实际赢家释放，避免影响其他测试（本测试函数内部状态已足够验证，这里只是卫生习惯）。
	if winnerHolder != "" {
		_ = l.Release(ctx, "job-contended", winnerHolder)
	}
}
