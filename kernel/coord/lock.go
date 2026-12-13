// Package coord 定义 team profile 设计（docs/TEAM_PROFILE.md 第2.3节）里的 JobLock
// 协调原语：防止同一个 job 被两个进程同时执行（比如用户在两台机器上都敲了
// `loom resume <job_id>`）。接口本身属于 kernel，是协调轴（LOOM_COORD_PROFILE）
// 的 Seam；本文件只提供 personal profile 下的默认实现（单进程内存锁）。
//
// personal profile 下这个问题本来就不存在——单进程内没有"另一个进程"会抢同一个 job，
// 但仍然提供这个接口的实现，而不是让调用方（kernel/session 或 loop.App）用
// `if distributed { lock } else { 不锁 }` 这样的分支判断——调用方只认接口，不关心
// 当前是哪个 profile，这样以后接 distributed 实现（plugins/coord/postgres，用
// Postgres advisory lock）时，调用方代码不用改一行。
package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

// Locker 是 JobLock 的接口契约（对应设计文档的 JobLock 类型）。命名为 Locker 而不是
// JobLock，是为了避免和本包里 InProcessLock 这个具体类型的实现细节（它内部也用了一个
// map 加锁）在阅读时产生"类型名和接口名一样"的混淆——参照 kernel/api 里 Executor/
// FactStore 等接口的命名风格（名词，不加 er 后缀的也有，这里选 Locker 是因为
// "Lock"/"Lock 接口" 在英语里本身更自然读作"加锁者"）。
// JobLease is an ownership token returned only after a successful JobLock acquisition.
// Callers may pass it to execution code so the lock is not reacquired between queue claim
// and execution. A lease is valid only for its Job and until Release succeeds.
type JobLease struct {
	mu       sync.Mutex
	locker   Locker
	jobID    string
	holder   string
	released bool
}

// TryAcquireJobLease acquires a Job lock and returns a token proving ownership to
// downstream execution code. ok=false means another owner currently holds the lock.
func TryAcquireJobLease(ctx context.Context, locker Locker, jobID, holder string) (*JobLease, bool, error) {
	if locker == nil {
		return nil, false, fmt.Errorf("coord: JobLock is required")
	}
	if strings.TrimSpace(jobID) == "" || strings.TrimSpace(holder) == "" {
		return nil, false, fmt.Errorf("coord: job ID and holder are required")
	}
	ok, err := locker.Acquire(ctx, jobID, holder)
	if err != nil {
		return nil, false, fmt.Errorf("coord: acquire Job lock for %q: %w", jobID, err)
	}
	if !ok {
		return nil, false, nil
	}
	return &JobLease{locker: locker, jobID: jobID, holder: holder}, true, nil
}

// ValidFor reports whether this unreleased lease owns the requested Job.
func (l *JobLease) ValidFor(jobID string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.released && l.jobID == jobID
}

// Release relinquishes the lease independently of the execution context.
func (l *JobLease) Release() error {
	if l == nil {
		return fmt.Errorf("coord: nil Job lease")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return fmt.Errorf("coord: Job lease %q already released", l.jobID)
	}
	if err := l.locker.Release(context.Background(), l.jobID, l.holder); err != nil {
		return err
	}
	l.released = true
	return nil
}

type Locker interface {
	// Acquire 尝试获取某 job 的执行锁；ok=false 表示已被其他持有者持有（不是错误，
	// 是正常的"抢锁失败"结果，调用方应该据此决定拒绝这次 run/resume，而不是继续执行）。
	Acquire(ctx context.Context, jobID, holder string) (ok bool, err error)
	// Release 释放锁；holder 必须和 Acquire 时一致，否则返回错误（避免一个持有者
	// 误释放另一个持有者的锁——这在分布式实现里是真实风险，personal 的内存实现里
	// 只是出于保持行为一致才做同样的校验）。
	Release(ctx context.Context, jobID, holder string) error
	// Renew 续期：长任务需要定期续期，避免锁因为预期之外的超时被别的持有者误抢。
	// personal 的内存实现没有超时概念，Renew 是空操作（见下）。
	Renew(ctx context.Context, jobID, holder string, ttl time.Duration) error
}

// InProcessLock 是 personal profile 下的默认实现：一个 map 加一把 mutex，不跨进程、
// 不持久化、进程重启后所有锁自动释放（这正是 personal 场景期望的行为——不需要清理
// 残留锁的运维步骤）。
//
// 没有超时/TTL 概念：单进程内，持有者就是调用方自己的 goroutine，不存在"持有者崩溃
// 但锁没释放"的情况需要靠超时兜底（defer Release 足够）；Renew 因此是空操作，
// 只是为了满足 Locker 接口，不是遗漏。
type InProcessLock struct {
	mu      sync.Mutex
	holders map[string]string // jobID -> holder
}

// NewInProcessLock 创建一个空的内存锁表。
func NewInProcessLock() *InProcessLock {
	return &InProcessLock{holders: map[string]string{}}
}

func (l *InProcessLock) Acquire(_ context.Context, jobID, holder string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, taken := l.holders[jobID]; taken {
		return false, nil
	}
	l.holders[jobID] = holder
	return true, nil
}

func (l *InProcessLock) Release(_ context.Context, jobID, holder string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur, ok := l.holders[jobID]
	if !ok {
		// 没有锁可释放：这不一定是 bug（比如调用方在 Acquire 失败后仍然调用了 defer
		// Release），但也不是正常路径，报错让调用方能注意到逻辑有问题。
		return fmt.Errorf("coord: job %q 没有被持有，无法释放", jobID)
	}
	if cur != holder {
		return fmt.Errorf("coord: job %q 当前持有者是 %q，不是 %q，拒绝释放", jobID, cur, holder)
	}
	delete(l.holders, jobID)
	return nil
}

func (l *InProcessLock) Renew(_ context.Context, _, _ string, _ time.Duration) error {
	return nil // 见类型注释：内存实现没有超时概念，续期无意义
}

// FileLock coordinates Job execution between independent Loom processes sharing
// the same local SQLite database. The lock directory is derived from the canonical
// database path so different working directories cannot create independent lock sets.
type FileLock struct {
	mu      sync.Mutex
	root    string
	holders map[string]fileLockHolder
}

type fileLockHolder struct {
	holder string
	lock   *flock.Flock
}

// NewFileLock creates a process-shared lock set for an existing SQLite database file.
// Network filesystems and hard-link aliases are outside this local-process guarantee.
func NewFileLock(databasePath string) (*FileLock, error) {
	if strings.TrimSpace(databasePath) == "" || databasePath == ":memory:" || strings.HasPrefix(databasePath, "file:") {
		return nil, fmt.Errorf("coord: file JobLock requires a filesystem SQLite database path")
	}
	absolute, err := filepath.Abs(databasePath)
	if err != nil {
		return nil, fmt.Errorf("coord: resolve database path: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("coord: canonicalize database path %q: %w", absolute, err)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return nil, fmt.Errorf("coord: inspect database path %q: %w", canonical, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("coord: database path %q is not a regular file", canonical)
	}
	root := canonical + ".locks"
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("coord: create JobLock directory: %w", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, fmt.Errorf("coord: secure JobLock directory: %w", err)
	}
	return &FileLock{root: root, holders: make(map[string]fileLockHolder)}, nil
}

func (l *FileLock) lockPath(jobID string) string {
	sum := sha256.Sum256([]byte(jobID))
	return filepath.Join(l.root, hex.EncodeToString(sum[:])+".lock")
}

func (l *FileLock) Acquire(ctx context.Context, jobID, holder string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, context.Cause(ctx)
	}
	if strings.TrimSpace(jobID) == "" || strings.TrimSpace(holder) == "" {
		return false, fmt.Errorf("coord: job ID and holder are required")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.holders[jobID]; exists {
		return false, nil
	}
	lock := flock.New(l.lockPath(jobID), flock.SetPermissions(0o600))
	ok, err := lock.TryLock()
	if err != nil {
		_ = lock.Unlock()
		return false, fmt.Errorf("coord: acquire file lock for job %q: %w", jobID, err)
	}
	if !ok {
		_ = lock.Unlock()
		return false, nil
	}
	l.holders[jobID] = fileLockHolder{holder: holder, lock: lock}
	return true, nil
}

func (l *FileLock) Release(_ context.Context, jobID, holder string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	current, ok := l.holders[jobID]
	if !ok {
		return fmt.Errorf("coord: job %q is not held by this FileLock", jobID)
	}
	if current.holder != holder {
		return fmt.Errorf("coord: job %q holder mismatch: have %q, got %q", jobID, current.holder, holder)
	}
	if err := current.lock.Unlock(); err != nil {
		return fmt.Errorf("coord: release file lock for job %q: %w", jobID, err)
	}
	delete(l.holders, jobID)
	return nil
}

// Renew has no lease to extend for an OS file lock. It verifies that this instance
// still owns a live lock; the kernel releases the lock automatically on process exit.
func (l *FileLock) Renew(_ context.Context, jobID, holder string, _ time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	current, ok := l.holders[jobID]
	if !ok || current.holder != holder {
		return fmt.Errorf("coord: cannot renew unowned job lock %q", jobID)
	}
	if !current.lock.Locked() {
		return fmt.Errorf("coord: OS lock for job %q is no longer held", jobID)
	}
	return nil
}
